package transport

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/oekit/pkg/cache"
	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/httpjson"
)

// DefaultETagEntries is the default maximum number of responses kept in an
// ETagCache.
const DefaultETagEntries = 128

// DefaultMaxCachedBodySize caps how large a response body may be to enter
// the ETag cache (1 MiB). Larger bodies (archives, tarballs, huge diffs)
// are fetched in full every time; only their pages'-worth of JSON metadata
// benefit from conditional requests.
const DefaultMaxCachedBodySize = 1024 * 1024

// cacheHitHeader marks responses served from the ETag cache so response
// hooks and callers can distinguish a network 200 from a cached one.
const cacheHitHeader = "X-Go-Git-Platform-Cache"

// ETagCache implements HTTP conditional requests (RFC 9110 §13) for the
// transport pipeline. When attached to a Client (Client.ETag), GET requests
// carry If-None-Match with the stored validator; a 304 answer is
// transparently turned back into the cached 200 response, so callers and
// third-party SDK decoders see an ordinary response while the platform
// skips serializing the body. On the platforms that meter conditional
// requests favorably (GitHub's 304s do not count against the rate-limit
// budget) this materially raises sustainable polling rates — e.g.
// wait-for-CI loops re-reading commit statuses every few seconds.
//
// Semantics and deliberate simplifications:
//
//   - Only GET requests are cached.
//   - The cache key includes the URL, the Accept header, and the
//     Authorization header, so token rotation naturally partitions the
//     cache and Accept variants never cross-contaminate. Shared-token
//     multi-tenant deployments add a tenant dimension via WithKeyScope
//     (#172) — Authorization alone cannot separate tenants there.
//   - Responses carrying Cache-Control: no-store are never cached.
//   - Entries are bounded by count (LRU) and by body size.
//   - Vary is honored: each entry snapshots the request's values for the
//     Vary-listed headers the key does not already cover, and the validator
//     is only replayed when the current request matches that snapshot. A
//     `Vary: *` response is never cached. This protects negotiated variants
//     (GitHub sends Vary: ..., X-Requested-With) without disabling
//     conditional requests on servers that use Vary.
//
// An ETagCache is safe for concurrent use.
//
// 存储委托上游 oekit/pkg/cache 的 LocalCache（TTL=0 不过期 + 容量上限 + 读命中
// 提升顺序的 LRU 淘汰），本类型只保留 ETag 语义（条件请求、304 回放、条目体积
// 上限与 no-store 排除）。
type ETagCache struct {
	entries     *cache.LocalCache[etagEntry]
	maxBodySize int64
	// keyScope optionally injects an extra tenant/principal dimension into
	// the cache key (#172). nil = key composition identical to the default
	// (method+URL+Accept+Authorization+PRIVATE-TOKEN). Shared-token
	// deployments (e.g. one GitHub App installation serving multiple
	// tenants) set this so the same URL under different tenant contexts
	// never replays another tenant's cached 304 body.
	keyScope func(*http.Request) string
}

// ETagCacheOption customizes an ETagCache at construction time.
type ETagCacheOption func(*ETagCache)

// WithKeyScope injects a request-derived scope value (typically the tenant
// or principal id) as an additional dimension of the cache key. The
// function runs on every conditional-request lookup and store; returning
// the empty string means "no scope" and falls back to the default key
// byte-for-byte. Nil is a no-op. Safe for concurrent use — fn is called
// from concurrent request paths and must be race-free.
//
// Default (no option) keeps the historical key composition exactly:
// token rotation already partitions per-tenant tokens; this knob exists
// for the shared-token multi-tenant form where Authorization cannot
// separate tenants (issue #172).
func WithKeyScope(fn func(*http.Request) string) ETagCacheOption {
	return func(c *ETagCache) { c.keyScope = fn }
}

type etagEntry struct {
	etag   string
	header http.Header
	body   []byte
	// vary snapshots the request header values named by the response's
	// Vary header (minus the ones the cache key already represents).
	// A conditional replay is allowed only when the current request
	// matches every snapshot — a 304 confirms the validator for the
	// current variant, but the cached bytes must belong to that same
	// variant too.
	vary []varyField
}

// varyField is one Vary-named request header and the values this entry was
// stored under.
type varyField struct {
	name   string
	values []string
}

// varyCoveredByKey lists the request headers whose variation the cache key
// already represents (or which cannot change the stored representation):
// Accept/Authorization/PRIVATE-TOKEN are part of etagKey, and
// Accept-Encoding is irrelevant because bodies are stored decoded (identity)
// and requests carrying an explicit Accept-Encoding are not cached at all.
var varyCoveredByKey = map[string]bool{
	"accept":          true,
	"authorization":   true,
	"private-token":   true,
	"accept-encoding": true,
}

// varySnapshot captures the request values for every Vary-listed header not
// covered by the cache key. ok is false for `Vary: *`, which forbids any
// cached reuse.
func varySnapshot(req *http.Request, h http.Header) (fields []varyField, ok bool) {
	seen := make(map[string]bool)
	for _, line := range h.Values("Vary") {
		for _, raw := range strings.Split(line, ",") {
			name := strings.TrimSpace(raw)
			if name == "" {
				continue
			}
			if name == "*" {
				return nil, false
			}
			key := strings.ToLower(name)
			if seen[key] {
				continue
			}
			seen[key] = true
			if varyCoveredByKey[key] {
				continue
			}
			fields = append(fields, varyField{
				name:   http.CanonicalHeaderKey(name),
				values: append([]string(nil), req.Header.Values(name)...),
			})
		}
	}
	return fields, true
}

// hasWildcardVary reports whether the response forbids cached reuse with
// `Vary: *`.
func hasWildcardVary(h http.Header) bool {
	for _, line := range h.Values("Vary") {
		for _, f := range strings.Split(line, ",") {
			if strings.TrimSpace(f) == "*" {
				return true
			}
		}
	}
	return false
}

// varyMatches reports whether req carries the same Vary-listed header values
// the entry was stored under.
func (e etagEntry) varyMatches(req *http.Request) bool {
	for _, v := range e.vary {
		cur := req.Header.Values(v.name)
		if len(cur) != len(v.values) {
			return false
		}
		for i, got := range cur {
			if got != v.values[i] {
				return false
			}
		}
	}
	return true
}

// NewETagCache builds a cache holding at most maxEntries responses with
// bodies up to DefaultMaxCachedBodySize. maxEntries <= 0 uses
// DefaultETagEntries. Options are applied after defaults; the zero-option
// call keeps the historical single-argument behavior byte-for-byte.
func NewETagCache(maxEntries int, opts ...ETagCacheOption) *ETagCache {
	if maxEntries <= 0 {
		maxEntries = DefaultETagEntries
	}
	c := &ETagCache{
		entries: cache.NewLocalCache[etagEntry](cache.LocalConfig[etagEntry]{
			MaxSize:     maxEntries,
			EvictPolicy: cache.EvictLRU,
			// 条目不过期（TTL=0）⇒ 无需后台清扫协程，容量淘汰由 MaxSize 驱动。
			NoBackgroundSweep: true,
		}),
		maxBodySize: DefaultMaxCachedBodySize,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// Len reports the number of cached responses (for tests and diagnostics).
func (c *ETagCache) Len() int { return c.entries.Size() }

// etagKey scopes a cache entry to the exact request shape: method+URL plus
// the Accept, Authorization and PRIVATE-TOKEN (GitLab) headers. Authorization
// participates so a refreshed token (different access scopes or identity)
// never serves another principal's cached payload. 键构造委托 pkg#290 落地的
// httpjson.CanonicalETagKey（\n 分段无歧义；vary 集合按本仓平台面固定）。
func etagKey(req *http.Request) string {
	return httpjson.CanonicalETagKey(req.Method, req.URL.String(),
		req.Header.Get("Accept"),
		req.Header.Get("Authorization"),
		req.Header.Get("PRIVATE-TOKEN"))
}

// etagKey applies the optional tenant/principal scope on top of the default
// key (#172). The scope is appended as one more newline-delimited vary
// value — the same canonical form CanonicalETagKey produces — so a nil
// keyScope or an empty scope string yields the default key byte-for-byte.
func (c *ETagCache) etagKey(req *http.Request) string {
	base := etagKey(req)
	if c == nil || c.keyScope == nil {
		return base
	}
	scope := strings.TrimSpace(c.keyScope(req))
	if scope == "" {
		return base
	}
	return base + "\n" + scope
}

// applyConditional adds If-None-Match to req when a cached validator
// exists for it. It must run after authentication (Authorization is part
// of the cache key) and is a no-op when req already carries
// If-None-Match. Safe on a nil cache.
//
// The injected validator is recorded in the request context: the receive
// path may only replay a cached body for a 304 it caused. A caller-supplied
// If-None-Match is the caller's own conditional request — its 304 is
// returned untouched.
func (c *ETagCache) applyConditional(req *http.Request) {
	if c == nil || req.Method != http.MethodGet || req.Header.Get("If-None-Match") != "" {
		return
	}
	if e, err := c.entries.Get(context.Background(), c.etagKey(req)); err == nil && e != nil && e.varyMatches(req) {
		req.Header.Set("If-None-Match", e.etag)
		markETagInjected(req, e.etag)
	}
}

// etagInjectedKey carries the validator applyConditional injected into the
// request context. Context values never reach the wire.
type etagInjectedKey struct{}

func markETagInjected(req *http.Request, validator string) {
	*req = *req.WithContext(context.WithValue(req.Context(), etagInjectedKey{}, validator))
}

func injectedValidator(req *http.Request) (string, bool) {
	v, ok := req.Context().Value(etagInjectedKey{}).(string)
	return v, ok
}

// cacheable reports whether resp may be stored for this req. Requests that
// carry an explicit Accept-Encoding are excluded: only Go's transparent
// gzip delivers bodies decoded (with the header stripped), so an explicitly
// negotiated encoding would be stored verbatim while the replay strips the
// Content-Encoding header — handing callers encoded bytes labeled identity.
// A response that is STILL encoded without any negotiation (a CDN sending
// `Content-Encoding: br` unprompted) is excluded by the Content-Encoding
// check below: Go's transport only auto-decodes the gzip it negotiated
// itself, so any non-empty Content-Encoding means the body is not the
// identity representation and must not be cached (v1.0.6 修复).
func (c *ETagCache) cacheable(req *http.Request, resp *http.Response) bool {
	return req.Method == http.MethodGet &&
		resp.StatusCode == http.StatusOK &&
		resp.Header.Get("ETag") != "" &&
		req.Header.Get("Accept-Encoding") == "" &&
		resp.Header.Get("Content-Encoding") == "" &&
		!hasWildcardVary(resp.Header) &&
		// RFC 9111 §5.2.1.5: a request carrying no-store forbids storing
		// the response as well (checked on BOTH sides).
		!hasNoStoreDirective(req.Header) &&
		!hasNoStoreDirective(resp.Header)
}

// hasNoStoreDirective reports whether any Cache-Control directive list on
// the response contains no-store (case-insensitive, comma-separated lists
// included: "private, no-store" must not be cached either).
func hasNoStoreDirective(h http.Header) bool {
	for _, v := range h.Values("Cache-Control") {
		for _, d := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(d), "no-store") {
				return true
			}
		}
	}
	return false
}

// storedResponseHeaders clones resp.Header for cache replay. Content-Encoding
// and Content-Length are dropped (bodies are stored decoded and the synthesized
// response recomputes the length); connection-scoped hop-by-hop headers are
// dropped per RFC 9111 §3.1 (including headers named by Connection); and
// Set-Cookie is dropped so a synthesized 304 replay cannot re-issue a stale
// cookie to the caller.
func storedResponseHeaders(h http.Header) http.Header {
	stored := h.Clone()
	for _, v := range h.Values("Connection") {
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				stored.Del(name)
			}
		}
	}
	for _, name := range []string{
		"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"TE", "Trailer", "Transfer-Encoding", "Upgrade",
		"Content-Encoding", "Content-Length", "Set-Cookie",
	} {
		stored.Del(name)
	}
	return stored
}

// store caches body for req/resp.
func (c *ETagCache) store(req *http.Request, resp *http.Response, body []byte) {
	if !c.cacheable(req, resp) || int64(len(body)) > c.maxBodySize {
		return
	}
	vary, ok := varySnapshot(req, resp.Header)
	if !ok {
		return
	}
	entry := etagEntry{
		etag:   resp.Header.Get("ETag"),
		header: storedResponseHeaders(resp.Header),
		body:   append([]byte(nil), body...),
		vary:   vary,
	}
	_ = c.entries.Set(context.Background(), c.etagKey(req), &entry)
}

// synthesize rebuilds a 200 response for a 304 using the cached entry. The
// cache-hit marker header lets response hooks observe conditional hits.
func (e etagEntry) synthesize(req *http.Request) *http.Response {
	h := e.header.Clone()
	h.Set(cacheHitHeader, "hit")
	return &http.Response{
		Status:        http.StatusText(http.StatusOK),
		StatusCode:    http.StatusOK,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(e.body)),
		ContentLength: int64(len(e.body)),
		Request:       req,
	}
}

// ErrETagEntryGone is the sentinel behind the 304-with-no-local-entry race:
// the bounded LRU can evict the validator between applyConditional and the
// 304's arrival (concurrent walks over DefaultETagEntries=128 evict fast).
// Callers of Client.Do rarely see it — the RoundTrip path detects the
// sentinel and re-sends the request unconditionally once (in-process
// self-heal, issue #31); it stays exported so custom RoundTrippers and
// observers can recognize the condition.
var ErrETagEntryGone = oekiterrors.New("conditional request answered 304 but the cached entry is gone")

// processRT handles a completed exchange whose body is still streaming: 304s
// are replaced by the cached 200 (or fail, see below), and cacheable 200s are
// buffered up to the entry-size cap and re-wrapped for single consumption by
// the caller. Responses that are not cacheable — including any body known or
// discovered to exceed the cap — stream through untouched, preserving the
// memory bounds and streaming contract of the underlying transport. Both the
// Client.Do path and the SDK RoundTripper path run through here, so the
// conditional-request semantics exist in exactly one implementation.
func (c *ETagCache) processRT(req *http.Request, resp *http.Response) (*http.Response, error) {
	if c == nil || resp == nil || resp.Body == nil {
		return resp, nil
	}
	if resp.StatusCode == http.StatusNotModified {
		injected, ours := injectedValidator(req)
		if !ours {
			// The caller brought its own validator: the 304 is the answer,
			// not a cache miss. Replaying a stored body here would ignore
			// the caller's variant/validator entirely.
			return resp, nil
		}
		e, err := c.entries.Get(context.Background(), c.etagKey(req))
		if err != nil || e == nil || req.Method != http.MethodGet ||
			e.etag != injected || !e.varyMatches(req) {
			// The entry was evicted, overwritten by another variant, or the
			// 304 confirms a validator this entry no longer holds. Replaying
			// would cross variants/validators; surface the miss so the
			// round-tripper can re-send unconditionally.
			_ = resp.Body.Close()
			return nil, oekiterrors.Newf("transport: conditional request for %s: %w", requestURLForLog(req), ErrETagEntryGone)
		}
		_ = resp.Body.Close()
		return e.synthesize(req), nil
	}
	if !c.cacheable(req, resp) {
		return resp, nil
	}
	// Declared length already over the cap: never buffer, just stream.
	if resp.ContentLength > c.maxBodySize {
		return resp, nil
	}
	// Read at most cap+1 bytes: the +1 distinguishes "fits" from "too
	// big" without committing to buffer an unbounded body.
	head, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBodySize+1))
	if err != nil {
		// A mid-body failure must surface as a transport error, never as a
		// silently truncated 200.
		_ = resp.Body.Close()
		return nil, err
	}
	if int64(len(head)) > c.maxBodySize {
		// Too big to cache: replay the prefix concatenated with the unread
		// remainder so the caller still sees every byte, streamed.
		resp.Body = readCloser{Reader: io.MultiReader(bytes.NewReader(head), resp.Body), Closer: resp.Body}
		return resp, nil
	}
	_ = resp.Body.Close()
	c.store(req, resp, head)
	resp.Body = io.NopCloser(bytes.NewReader(head))
	resp.ContentLength = int64(len(head))
	resp.Header.Del("Content-Encoding")
	resp.Header.Set("Content-Length", strconv.Itoa(len(head)))
	return resp, nil
}

// readCloser pairs an io.Reader (e.g. an io.MultiReader over buffered and
// live bytes) with the original response body's closer.
type readCloser struct {
	io.Reader
	io.Closer
}
