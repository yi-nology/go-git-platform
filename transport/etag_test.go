package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// newETagServer returns a server answering GET /data with an ETag and
// honoring If-None-Match, plus counters for total and conditional hits.
func newETagServer(body string, extraHeaders map[string]string) (*httptest.Server, *atomic.Int64, *atomic.Int64) {
	var total, conditional atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		for k, v := range extraHeaders {
			w.Header().Set(k, v)
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("If-None-Match") == `"v1"` {
			conditional.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	return srv, &total, &conditional
}

func TestETagDoPathServes304FromCache(t *testing.T) {
	srv, total, conditional := newETagServer(`{"v":1}`, nil)
	defer srv.Close()

	c := NewClient(srv.URL, None{})
	c.etag = NewETagCache(0)

	resp, err := c.Do(t.Context(), &Request{Method: "GET", Path: "/data"})
	if err != nil {
		t.Fatalf("first Do: %v", err)
	}
	if got := string(resp.Body); got != `{"v":1}` {
		t.Fatalf("first body = %q", got)
	}
	if resp.Header.Get(cacheHitHeader) == "hit" {
		t.Fatal("first response must not be a cache hit")
	}

	resp, err = c.Do(t.Context(), &Request{Method: "GET", Path: "/data"})
	if err != nil {
		t.Fatalf("second Do: %v", err)
	}
	if got := string(resp.Body); got != `{"v":1}` {
		t.Fatalf("second body = %q, want cached body", got)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second status = %d, want 200 (synthesized)", resp.StatusCode)
	}
	if resp.Header.Get(cacheHitHeader) != "hit" {
		t.Fatal("second response missing cache-hit marker")
	}
	if got := total.Load(); got != 2 {
		t.Fatalf("server saw %d requests, want 2", got)
	}
	if got := conditional.Load(); got != 1 {
		t.Fatalf("server saw %d conditional requests, want 1", got)
	}
}

func TestETagRoundTripperPathServes304FromCache(t *testing.T) {
	srv, total, conditional := newETagServer(`{"v":2}`, nil)
	defer srv.Close()

	c := NewClient(srv.URL, None{}, WithTransport(srv.Client().Transport))
	c.etag = NewETagCache(0)
	hc := &http.Client{Transport: c.RoundTripper()}

	get := func() (string, http.Header) {
		resp, err := hc.Get(srv.URL + "/data")
		if err != nil {
			t.Fatalf("GET: %v", err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b), resp.Header
	}

	body, h := get()
	if body != `{"v":2}` {
		t.Fatalf("first body = %q", body)
	}
	if h.Get(cacheHitHeader) == "hit" {
		t.Fatal("first response must not be a cache hit")
	}
	body, h = get()
	if body != `{"v":2}` {
		t.Fatalf("second body = %q, want cached body", body)
	}
	if h.Get(cacheHitHeader) != "hit" {
		t.Fatal("second response missing cache-hit marker")
	}
	if got := conditional.Load(); got != 1 {
		t.Fatalf("server saw %d conditional requests, want 1", got)
	}
	if got := total.Load(); got != 2 {
		t.Fatalf("server saw %d requests, want 2", got)
	}
}

func TestETagSkipsNoStore(t *testing.T) {
	srv, _, conditional := newETagServer(`{"v":3}`, map[string]string{"Cache-Control": "no-store"})
	defer srv.Close()

	c := NewClient(srv.URL, None{})
	c.etag = NewETagCache(0)
	for range 3 {
		if _, err := c.Do(t.Context(), &Request{Method: "GET", Path: "/data"}); err != nil {
			t.Fatalf("Do: %v", err)
		}
	}
	if got := conditional.Load(); got != 0 {
		t.Fatalf("no-store response was cached (%d conditional requests)", got)
	}
	if c.etag.Len() != 0 {
		t.Fatalf("cache holds %d entries, want 0", c.etag.Len())
	}
}

func TestETagSkipsNonGET(t *testing.T) {
	srv, total, conditional := newETagServer(`{"v":4}`, nil)
	defer srv.Close()

	c := NewClient(srv.URL, None{})
	c.etag = NewETagCache(0)
	for range 2 {
		if _, err := c.Do(t.Context(), &Request{Method: "POST", Path: "/data", Body: map[string]any{}}); err != nil {
			t.Fatalf("Do: %v", err)
		}
	}
	if got := conditional.Load(); got != 0 {
		t.Fatalf("POST was conditionally requested (%d times)", got)
	}
	if got := total.Load(); got != 2 {
		t.Fatalf("server saw %d requests, want 2", got)
	}
}

func TestETagSkipsOversizedBodies(t *testing.T) {
	big := `{"pad":"` + strings.Repeat("x", 2*DefaultMaxCachedBodySize) + `"}`
	srv, _, conditional := newETagServer(big, nil)
	defer srv.Close()

	c := NewClient(srv.URL, None{})
	c.etag = NewETagCache(0)
	for range 2 {
		resp, err := c.Do(t.Context(), &Request{Method: "GET", Path: "/data"})
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		if int64(len(resp.Body)) <= DefaultMaxCachedBodySize {
			t.Fatal("test body unexpectedly small")
		}
	}
	if got := conditional.Load(); got != 0 {
		t.Fatalf("oversized body was cached (%d conditional requests)", got)
	}
}

func TestETagTokenRotationPartitionsCache(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		w.Header().Set("ETag", `"v1"`)
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = io.WriteString(w, `{"v":1}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, None{})
	c.etag = NewETagCache(0)
	c.auth = TokenSourceAuth{Source: StaticTokenSource("t1")}

	if _, err := c.Do(t.Context(), &Request{Method: "GET", Path: "/data"}); err != nil {
		t.Fatalf("Do t1: %v", err)
	}
	// Same URL, different token: the cached entry for t1 must not be reused.
	c.auth = TokenSourceAuth{Source: StaticTokenSource("t2")}
	resp, err := c.Do(t.Context(), &Request{Method: "GET", Path: "/data"})
	if err != nil {
		t.Fatalf("Do t2: %v", err)
	}
	if resp.Header.Get(cacheHitHeader) == "hit" {
		t.Fatal("entry cached under t1 was served for t2")
	}
	if len(seen) != 2 || seen[0] != "Bearer t1" || seen[1] != "Bearer t2" {
		t.Fatalf("authorizations seen = %v", seen)
	}
}

func TestETagOversizedKnownLengthStreamsThrough(t *testing.T) {
	big := `{"pad":"` + strings.Repeat("x", 2*DefaultMaxCachedBodySize) + `"}`
	srv, _, conditional := newETagServer(big, nil)
	defer srv.Close()

	c := NewClient(srv.URL, None{}, WithTransport(srv.Client().Transport))
	c.etag = NewETagCache(0)
	hc := &http.Client{Transport: c.RoundTripper()}

	resp, err := hc.Get(srv.URL + "/data")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, resp.Body)
	if err != nil {
		t.Fatalf("stream oversized body: %v", err)
	}
	if n != int64(len(big)) {
		t.Fatalf("streamed %d bytes, want %d (must not truncate or buffer-cap)", n, len(big))
	}
	if c.etag.Len() != 0 {
		t.Fatalf("cache holds %d entries, want 0", c.etag.Len())
	}
	if got := conditional.Load(); got != 0 {
		t.Fatalf("oversized body was cached (%d conditional requests)", got)
	}
}

func TestETagOversizedChunkedBodyStreamsThrough(t *testing.T) {
	// No Content-Length (chunked): the cap+1 probe must detect overflow and
	// replay prefix + remainder so the caller still receives every byte.
	big := `{"pad":"` + strings.Repeat("y", 2*DefaultMaxCachedBodySize) + `"}`
	srv, _, _ := newETagServer(big, nil)
	defer srv.Close()

	c := NewClient(srv.URL, None{}, WithTransport(srv.Client().Transport))
	c.etag = NewETagCache(0)
	hc := &http.Client{Transport: c.RoundTripper()}

	resp, err := hc.Get(srv.URL + "/data")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, resp.Body)
	if err != nil {
		t.Fatalf("stream chunked oversized body: %v", err)
	}
	if n != int64(len(big)) {
		t.Fatalf("streamed %d bytes, want %d", n, len(big))
	}
	if c.etag.Len() != 0 {
		t.Fatalf("cache holds %d entries, want 0", c.etag.Len())
	}
}

func TestETagMidBodyReadErrorSurfaces(t *testing.T) {
	// A body that fails mid-read must surface as a transport error on the
	// RoundTripper path — never as a silently truncated 200.
	failing := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		h := http.Header{}
		h.Set("ETag", `"v1"`)
		h.Set("Content-Type", "application/json")
		body := io.NopCloser(io.MultiReader(
			strings.NewReader(`{"partial":`),
			&errReader{},
		))
		return &http.Response{StatusCode: 200, Header: h, Body: body, ContentLength: -1}, nil
	})
	c := NewClient("https://example.invalid", None{})
	c.transport = failing
	c.etag = NewETagCache(0)
	hc := &http.Client{Transport: c.RoundTripper()}

	resp, err := hc.Get("https://example.invalid/data")
	if err == nil {
		// The error may arrive on first body read instead of RoundTrip;
		// either way the caller must see it.
		_, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr == nil {
			t.Fatal("mid-body failure swallowed: neither RoundTrip nor read reported it")
		}
		return
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, want the underlying read error", err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errBoom }

var errBoom = errorString("boom")

type errorString string

func (e errorString) Error() string { return string(e) }

func TestETagNoStoreInDirectiveList(t *testing.T) {
	srv, _, conditional := newETagServer(`{"v":1}`, map[string]string{"Cache-Control": "private, no-store, max-age=0"})
	defer srv.Close()

	c := NewClient(srv.URL, None{})
	c.etag = NewETagCache(0)
	for range 2 {
		if _, err := c.Do(t.Context(), &Request{Method: "GET", Path: "/data"}); err != nil {
			t.Fatalf("Do: %v", err)
		}
	}
	if got := conditional.Load(); got != 0 {
		t.Fatalf("no-store inside a directive list was cached (%d conditional requests)", got)
	}
}

func TestETagExplicitAcceptEncodingNotCached(t *testing.T) {
	srv, _, conditional := newETagServer(`{"v":1}`, nil)
	defer srv.Close()

	c := NewClient(srv.URL, None{})
	c.etag = NewETagCache(0)
	for range 2 {
		if _, err := c.Do(t.Context(), &Request{
			Method: "GET", Path: "/data",
			Headers: http.Header{"Accept-Encoding": []string{"gzip"}},
		}); err != nil {
			t.Fatalf("Do: %v", err)
		}
	}
	if got := conditional.Load(); got != 0 {
		t.Fatalf("explicitly-encoded response was cached (%d conditional requests)", got)
	}
	if c.etag.Len() != 0 {
		t.Fatalf("cache holds %d entries, want 0", c.etag.Len())
	}
}

// TestETagCallerSupplied304PassesThrough pins the caller-validator contract:
// when the caller supplies its own If-None-Match (no injected marker), a 304
// is the caller's answer and must be returned untouched — not a cache miss,
// not a synthesized body.
func TestETagCallerSupplied304PassesThrough(t *testing.T) {
	c := NewETagCache(1)
	req := httptest.NewRequest(http.MethodGet, "/data", nil)
	req.Header.Set("If-None-Match", `"caller-validator"`)
	resp := &http.Response{StatusCode: http.StatusNotModified, Body: http.NoBody}

	out, err := c.processRT(req, resp)
	if err != nil {
		t.Fatalf("caller-supplied 304 must pass through, got error %v", err)
	}
	if out == nil || out.StatusCode != http.StatusNotModified {
		t.Fatalf("out = %+v, want the original 304", out)
	}
}

// TestETagInjected304WithoutEntryIsAnError keeps the sentinel contract for
// the cache's own validators: a 304 for a validator applyConditional injected
// whose entry disappeared must surface ErrETagEntryGone so the round-tripper
// can self-heal.
func TestETagInjected304WithoutEntryIsAnError(t *testing.T) {
	c := NewETagCache(1)
	req := httptest.NewRequest(http.MethodGet, "/data", nil)
	req.Header.Set("If-None-Match", `"v1"`)
	markETagInjected(req, `"v1"`)
	resp := &http.Response{StatusCode: http.StatusNotModified, Body: http.NoBody}

	_, err := c.processRT(req, resp)
	if err == nil {
		t.Fatal("304 for an injected validator with no cached entry must be ErrETagEntryGone")
	}
	if !errors.Is(err, ErrETagEntryGone) {
		t.Fatalf("err = %v, want the ErrETagEntryGone sentinel (stdlib Is chain)", err)
	}
}

// TestETag304MissSelfHealsUnconditionally drives the issue #31 race
// end-to-end: the validator is evicted from the bounded LRU while its 304
// is in flight (the stub transport evicts exactly there, like concurrent
// walks would). RoundTrip must detect ErrETagEntryGone, strip the
// validator, re-send unconditionally once, and hand the caller a clean
// 200 — with the cache repopulated so later conditional requests work.
func TestETag304MissSelfHealsUnconditionally(t *testing.T) {
	var cache *ETagCache
	var sawConditional []bool
	calls := 0
	var raced atomic.Bool
	stub := roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		conditional := r.Header.Get("If-None-Match") != ""
		sawConditional = append(sawConditional, conditional)
		if conditional {
			// The race window, once: evict the entry while the 304 is "in
			// transit" — what concurrent walks do to a bounded LRU. Later
			// conditional requests hit a populated cache and 304 cleanly.
			if raced.CompareAndSwap(false, true) {
				_ = cache.entries.Del(context.Background(), etagKey(r))
			}
			return &http.Response{StatusCode: http.StatusNotModified, Header: http.Header{}, Body: http.NoBody}, nil
		}
		h := http.Header{}
		h.Set("ETag", `"v1"`)
		h.Set("Content-Type", "application/json")
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        h,
			Body:          io.NopCloser(strings.NewReader(`{"v":1}`)),
			ContentLength: int64(len(`{"v":1}`)),
		}, nil
	})
	c := NewClient("https://example.invalid", None{}, WithTransport(stub))
	cache = NewETagCache(4)
	c.etag = cache
	hc := &http.Client{Transport: c.RoundTripper()}

	// Prime: unconditional 200 lands in the cache.
	resp, err := hc.Get("https://example.invalid/data")
	if err != nil {
		t.Fatalf("prime GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("prime status = %d", resp.StatusCode)
	}

	// Race round: conditional 304 with the entry evicted underneath — must
	// self-heal, never surface as an error.
	resp, err = hc.Get("https://example.invalid/data")
	if err != nil {
		t.Fatalf("race GET must self-heal, got error: %v", err)
	}
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		t.Fatalf("read healed body: %v", readErr)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healed status = %d, want a clean 200", resp.StatusCode)
	}
	if string(body) != `{"v":1}` {
		t.Fatalf("healed body = %q", body)
	}
	if resp.Header.Get(cacheHitHeader) == "hit" {
		t.Fatal("healed response must be the network 200, not a synthesized hit")
	}
	if calls != 3 {
		t.Fatalf("transport saw %d calls, want 3 (prime, evicted 304, unconditional resend)", calls)
	}
	if len(sawConditional) != 3 || sawConditional[0] || !sawConditional[1] || sawConditional[2] {
		t.Fatalf("conditional header per call = %v, want [false true false]", sawConditional)
	}
	if cache.Len() != 1 {
		t.Fatalf("cache holds %d entries after heal, want 1 (repopulated)", cache.Len())
	}

	// Steady state: the repopulated entry serves 304s from cache again.
	resp, err = hc.Get("https://example.invalid/data")
	if err != nil {
		t.Fatalf("steady GET: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.Header.Get(cacheHitHeader) != "hit" || string(body) != `{"v":1}` {
		t.Fatalf("steady state must serve the synthesized 200, got header=%q body=%q",
			resp.Header.Get(cacheHitHeader), body)
	}
	if calls != 4 {
		t.Fatalf("steady-state conditional hit still hit the wire (calls=%d)", calls)
	}
}

// v1.0.6 修复钉子：cacheable 拒绝非协商 Content-Encoding 的响应（CDN 未
// 协商直接发 br/zstd 时 Go 只自动解自己协商的 gzip，缓存会把编码体当
// identity 重放）。
func TestETagCache_CacheableRejectsUnpromptedContentEncoding(t *testing.T) {
	c := NewETagCache(8)
	req := httptest.NewRequest(http.MethodGet, "http://example.com/x", nil)
	base := http.Header{}
	base.Set("ETag", `"v1"`) // Set 走规范形键；map 字面量 "ETag" 会被 Get 规范化查询漏掉
	encoded := base.Clone()
	encoded.Set("Content-Encoding", "br")
	if c.cacheable(req, &http.Response{StatusCode: 200, Header: encoded}) {
		t.Fatal("unprompted Content-Encoding response must not be cacheable")
	}
	if !c.cacheable(req, &http.Response{StatusCode: 200, Header: base}) {
		t.Fatal("identity response must remain cacheable")
	}
}

// ===== #172：ETag 缓存键租户维度（WithKeyScope） =====

// TestETagKey_DefaultByteIdentical 回归红线：未注入 scope 时缓存键与
// httpjson.CanonicalETagKey 的既有三 vary 形态逐字节一致（#172 验收：
// 「缺省（无 scope 注入）行为与现状逐字节一致」）。
func TestETagKey_DefaultByteIdentical(t *testing.T) {
	c := NewETagCache(8)
	req := httptest.NewRequest(http.MethodGet, "http://example.com/x", nil)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("PRIVATE-TOKEN", "")
	if got, want := c.etagKey(req), etagKey(req); got != want {
		t.Fatalf("default key drifted:\n got=%q\nwant=%q", got, want)
	}
}

// TestETagKey_ScopePartitionsAndEmptyFallback 钉 scope 的键语义：
// 不同 scope 分键、同 scope 同键、空串 scope 回退缺省形态（逐字节）。
func TestETagKey_ScopePartitionsAndEmptyFallback(t *testing.T) {
	c := NewETagCache(8, WithKeyScope(func(r *http.Request) string {
		return r.Header.Get("X-Tenant")
	}))
	req := func(tenant string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "http://example.com/x", nil)
		r.Header.Set("Authorization", "Bearer shared-token")
		if tenant != "" {
			r.Header.Set("X-Tenant", tenant)
		}
		return r
	}

	base := c.etagKey(req(""))
	if want := etagKey(req("")); base != want {
		t.Fatalf("empty scope must fall back to default key:\n got=%q\nwant=%q", base, want)
	}
	a1, a2, b := c.etagKey(req("tenant-a")), c.etagKey(req("tenant-a")), c.etagKey(req("tenant-b"))
	if a1 != a2 {
		t.Fatalf("same scope must share key: %q vs %q", a1, a2)
	}
	if a1 == b {
		t.Fatal("different scopes must not share key")
	}
	if a1 == base || b == base {
		t.Fatal("non-empty scope must differ from default key")
	}
}

// TestETagTenantScopePreventsCrossTenantReplay 端到端：#172 的泄漏场景——
// 共享 token 形态下同 URL 不同租户。注入 scope 后 B 租户不得命中 A 的
// 条目（不得携带 A 的 If-None-Match、不得回放 A 的响应体）。
func TestETagTenantScopePreventsCrossTenantReplay(t *testing.T) {
	var total, conditional atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		tenant := r.Header.Get("X-Tenant")
		w.Header().Set("ETag", `"v1"`) // 故意让两租户同 ETag（共享 token 的现实形态）
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("If-None-Match") == `"v1"` {
			conditional.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = io.WriteString(w, `{"tenant":"`+tenant+`"}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, None{}, WithTransport(srv.Client().Transport))
	c.etag = NewETagCache(0, WithKeyScope(func(r *http.Request) string {
		return r.Header.Get("X-Tenant")
	}))
	hc := &http.Client{Transport: c.RoundTripper()}

	get := func(tenant string) (string, http.Header) {
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/data", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer shared-token")
		req.Header.Set("X-Tenant", tenant)
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatalf("GET tenant %s: %v", tenant, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b), resp.Header
	}

	// A 首读：网络 200 并落缓存。
	if body, h := get("tenant-a"); body != `{"tenant":"tenant-a"}` || h.Get(cacheHitHeader) == "hit" {
		t.Fatalf("tenant-a first read: body=%q hit=%v", body, h.Get(cacheHitHeader))
	}
	// A 二读：304 回放（scope 不破既有命中）。
	if body, h := get("tenant-a"); body != `{"tenant":"tenant-a"}` || h.Get(cacheHitHeader) != "hit" {
		t.Fatalf("tenant-a second read must hit cache: body=%q hit=%v", body, h.Get(cacheHitHeader))
	}
	// B 首读：同 URL 同 token 但不同租户——必须走网络拿自己的体，
	// 绝不能回放 A 的缓存。
	if body, h := get("tenant-b"); body != `{"tenant":"tenant-b"}` || h.Get(cacheHitHeader) == "hit" {
		t.Fatalf("tenant-b must not replay tenant-a entry: body=%q hit=%v", body, h.Get(cacheHitHeader))
	}
	// B 二读：自己的条目 304 回放。
	if body, h := get("tenant-b"); body != `{"tenant":"tenant-b"}` || h.Get(cacheHitHeader) != "hit" {
		t.Fatalf("tenant-b second read must hit its own cache: body=%q hit=%v", body, h.Get(cacheHitHeader))
	}
	if got := total.Load(); got != 4 {
		t.Fatalf("server saw %d requests, want 4", got)
	}
	if got := conditional.Load(); got != 2 {
		t.Fatalf("server saw %d conditional requests, want 2 (one per tenant)", got)
	}
}

// ===== Vary 匹配（评审：未知 Vary 不得跨变体重放） =====

// TestETagVarySnapshotPreventsVariantReplay pins the Vary guard: the entry
// is stored under the request's values for Vary-listed headers, and a
// request with different values must not carry the stored validator. The
// server deliberately reuses one ETag across variants (the worst case): a
// wrong conditional would get a 304 and replay the other variant's body.
func TestETagVarySnapshotPreventsVariantReplay(t *testing.T) {
	var total, conditional atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		variant := r.Header.Get("X-Variant")
		w.Header().Set("ETag", `"same-etag"`)
		w.Header().Set("Vary", "X-Variant")
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("If-None-Match") == `"same-etag"` {
			conditional.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = io.WriteString(w, `{"variant":"`+variant+`"}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, None{}, WithTransport(srv.Client().Transport))
	c.etag = NewETagCache(8)

	get := func(variant string) string {
		req := &Request{Method: "GET", Path: "/data", Headers: http.Header{"X-Variant": []string{variant}}}
		resp, err := c.Do(t.Context(), req)
		if err != nil {
			t.Fatalf("GET variant %s: %v", variant, err)
		}
		return string(resp.Body)
	}

	if body := get("a"); body != `{"variant":"a"}` {
		t.Fatalf("variant a first body = %q", body)
	}
	// Same variant again: the snapshot matches, so a conditional 304 replay
	// must still work (Vary does not disable caching).
	resp, err := c.Do(t.Context(), &Request{Method: "GET", Path: "/data", Headers: http.Header{"X-Variant": []string{"a"}}})
	if err != nil {
		t.Fatalf("variant a second GET: %v", err)
	}
	if string(resp.Body) != `{"variant":"a"}` || resp.Header.Get(cacheHitHeader) != "hit" {
		t.Fatalf("variant a second read must hit cache: body=%q hit=%q", resp.Body, resp.Header.Get(cacheHitHeader))
	}
	// Different variant: must go to the wire, never carry the stored
	// validator (which would 304 and replay variant a's body).
	if body := get("b"); body != `{"variant":"b"}` {
		t.Fatalf("variant b must not replay variant a's body: got %q", body)
	}
	if got := total.Load(); got != 3 {
		t.Fatalf("server saw %d requests, want 3", got)
	}
	if got := conditional.Load(); got != 1 {
		t.Fatalf("server saw %d conditional requests, want 1 (same-variant only)", got)
	}
}

// TestETagVaryCoveredFieldsDoNotDisableCaching pins the GitHub shape
// (`Vary: Accept, Accept-Encoding, X-Requested-With`): fields the key already
// represents (and the decoded-body-irrelevant Accept-Encoding) must not
// disable conditional requests.
func TestETagVaryCoveredFieldsDoNotDisableCaching(t *testing.T) {
	srv, _, conditional := newETagServer(`{"v":9}`, map[string]string{
		"Vary": "Accept, Accept-Encoding, X-Requested-With",
	})
	defer srv.Close()

	c := NewClient(srv.URL, None{})
	c.etag = NewETagCache(0)

	for i := 1; i <= 2; i++ {
		if _, err := c.Do(t.Context(), &Request{Method: "GET", Path: "/data"}); err != nil {
			t.Fatalf("GET %d: %v", i, err)
		}
	}
	if got := conditional.Load(); got != 1 {
		t.Fatalf("server saw %d conditional requests, want 1 (GitHub-like Vary must keep caching)", got)
	}
}

// TestETagWildcardVaryNotCached pins `Vary: *`: no reuse is provable, so the
// response must not enter the cache and no later request may carry a
// validator.
func TestETagWildcardVaryNotCached(t *testing.T) {
	srv, _, conditional := newETagServer(`{"v":10}`, map[string]string{"Vary": "*"})
	defer srv.Close()

	c := NewClient(srv.URL, None{})
	c.etag = NewETagCache(0)

	for i := 1; i <= 2; i++ {
		if _, err := c.Do(t.Context(), &Request{Method: "GET", Path: "/data"}); err != nil {
			t.Fatalf("GET %d: %v", i, err)
		}
	}
	if got := c.etag.Len(); got != 0 {
		t.Fatalf("Vary:* response entered the cache (%d entries)", got)
	}
	if got := conditional.Load(); got != 0 {
		t.Fatalf("server saw %d conditional requests, want 0", got)
	}
}

// TestETagVaryOverwriteRaceCannotReplayOtherVariant pins the receive-side
// Vary/validator guard: while variant a's conditional 304 is in flight,
// variant b overwrites the single cache slot (same key). Replaying whatever
// the slot now holds would hand a the b body — the cross-variant leak the
// Vary feature exists to prevent. The client must detect the mismatch,
// self-heal with an unconditional GET, and return a's own body.
func TestETagVaryOverwriteRaceCannotReplayOtherVariant(t *testing.T) {
	block := make(chan struct{})
	started := make(chan struct{})
	rt := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		variant := req.Header.Get("X-Variant")
		mk := func(status int, body string) *http.Response {
			h := http.Header{}
			h.Set("Vary", "X-Variant")
			h.Set("ETag", `"shared"`)
			return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
		}
		if variant == "a" && req.Header.Get("If-None-Match") == `"shared"` {
			close(started)
			<-block
			return mk(http.StatusNotModified, ""), nil
		}
		return mk(http.StatusOK, `{"variant":"`+variant+`"}`), nil
	})
	c := NewClient("http://example.invalid", None{}, WithTransport(rt))
	c.etag = NewETagCache(8)

	do := func(variant string) (string, error) {
		resp, err := c.Do(context.Background(), &Request{
			Method:  "GET",
			Path:    "/data",
			Headers: http.Header{"X-Variant": []string{variant}},
		})
		if err != nil {
			return "", err
		}
		return string(resp.Body), nil
	}

	if body, err := do("a"); err != nil || body != `{"variant":"a"}` {
		t.Fatalf("prime variant a: body=%q err=%v", body, err)
	}
	type result struct {
		body string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		body, err := do("a")
		done <- result{body: body, err: err}
	}()
	<-started

	// Same URL/key, different Vary value: this overwrites the single slot.
	if body, err := do("b"); err != nil || body != `{"variant":"b"}` {
		t.Fatalf("variant b: body=%q err=%v", body, err)
	}
	close(block)

	res := <-done
	if res.err != nil {
		t.Fatalf("variant a conditional: %v", res.err)
	}
	if res.body != `{"variant":"a"}` {
		t.Fatalf("variant a replayed %q — cross-variant leak", res.body)
	}
}

// TestETagRequestNoStoreNotCached pins RFC 9111 §5.2.1.5 on the request
// side: Cache-Control: no-store in the request forbids storing the response.
func TestETagRequestNoStoreNotCached(t *testing.T) {
	srv, _, conditional := newETagServer(`{"v":11}`, nil)
	defer srv.Close()

	c := NewClient(srv.URL, None{})
	c.etag = NewETagCache(0)

	for i := 1; i <= 2; i++ {
		_, err := c.Do(t.Context(), &Request{
			Method:  "GET",
			Path:    "/data",
			Headers: http.Header{"Cache-Control": []string{"no-store"}},
		})
		if err != nil {
			t.Fatalf("GET %d: %v", i, err)
		}
	}
	if got := c.etag.Len(); got != 0 {
		t.Fatalf("request no-store response entered the cache (%d entries)", got)
	}
	if got := conditional.Load(); got != 0 {
		t.Fatalf("server saw %d conditional requests, want 0", got)
	}
}
