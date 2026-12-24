package githubapp

import (
	"context"
	"sync"
	"time"

	"github.com/oekit/concurrency/async"
	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/secretx"

	"github.com/yi-nology/go-git-platform/transport"
)

// DefaultTokenTTL is the assumed validity of an installation token when the
// response omits expires_at. GitHub issues one-hour tokens; assuming the
// documented default is strictly safer than caching forever.
const DefaultTokenTTL = time.Hour

// DefaultRefreshMargin is how long before ExpiresAt a replacement token is
// fetched. GitHub rejects tokens the instant they expire, so a token used
// at 59:59.9 fails; refreshing a minute early keeps in-flight requests that
// obtained the token moments ago inside its validity window.
const DefaultRefreshMargin = time.Minute

// InstallationTokenSource is a caching TokenSource over
// FetchInstallationToken: it fetches an installation access token once,
// serves it until shortly before its expires_at, and only then mints a
// fresh JWT and fetches a replacement. Concurrent callers collapse onto a
// single fetch (the first one wins, the rest reuse its result), so wiring
// this straight into provider.Config.TokenSource costs one JWT signature
// plus one POST per hour — not per request.
//
// The cached token rests in a secretx.SecureString (XOR-obfuscated at rest,
// zeroed before every replace): a memory-scan mitigation, sized to what an
// installation token needs — the plaintext still materializes per request to
// ride in the Authorization header, but the long-lived at-rest copy is no
// longer a contiguous heap string.
//
//	src := githubapp.NewInstallationTokenSource("", appID, installationID, pem)
//	p, err := provider.NewProvider(provider.Config{
//	    Platform:    model.PlatformGitHub,
//	    TokenSource: src, // satisfies provider.TokenSource structurally
//	})
//
// Refresh failures return the error and leave the cache untouched, so the
// next call retries; a token already cached is never served past its
// expiry.
type InstallationTokenSource struct {
	APIBase        string
	AppID          int64
	InstallationID int64
	PrivateKeyPEM  string
	// RefreshMargin, when positive, overrides DefaultRefreshMargin. Tests
	// use small values to exercise the expiry paths without sleeping.
	RefreshMargin time.Duration
	// FallbackTTL, when positive, overrides DefaultTokenTTL for responses
	// without expires_at.
	FallbackTTL time.Duration

	mu        sync.Mutex
	token     *secretx.SecureString
	expiresAt time.Time
	// refresh is non-nil while a shared mint is in flight; waiters block on
	// it (selecting on their own ctx) instead of serializing behind the mutex.
	refresh chan struct{}
	// lastErr records the outcome of the last shared mint so its waiters
	// share the failure instead of each re-running the fetch.
	lastErr error
}

// refreshTimeout bounds one shared mint independently of the caller that
// happened to start it: a waiter's deadline must not abort the shared fetch,
// and a hung token endpoint must not pin the refresh forever.
const refreshTimeout = 30 * time.Second

// compile-time guarantee: usable wherever a transport (or the structurally
// identical provider) TokenSource is accepted.
var _ transport.TokenSource = (*InstallationTokenSource)(nil)

// NewInstallationTokenSource builds a source for one app installation.
// apiBase follows FetchInstallationToken's rules (empty = GitHub public
// API; GHES passes its own /api/v3 root).
func NewInstallationTokenSource(apiBase string, appID, installationID int64, privateKeyPEM string) *InstallationTokenSource {
	return &InstallationTokenSource{
		APIBase:        apiBase,
		AppID:          appID,
		InstallationID: installationID,
		PrivateKeyPEM:  privateKeyPEM,
	}
}

// Token returns a currently-valid installation access token, fetching or
// refreshing as needed. It is safe for concurrent use.
func (s *InstallationTokenSource) Token(ctx context.Context) (string, error) {
	for {
		s.mu.Lock()
		if cur := s.cachedToken(); cur != "" && time.Now().Add(s.margin()).Before(s.expiresAt) {
			s.mu.Unlock()
			return cur, nil
		}
		wait := s.refresh
		launched := false
		if wait == nil {
			// Do not let an already-canceled caller become the initiator of a
			// detached 30s refresh.
			if err := ctx.Err(); err != nil {
				s.mu.Unlock()
				return "", err
			}
			wait = make(chan struct{})
			s.refresh = wait
			s.lastErr = nil
			launched = true
			s.mu.Unlock()
			// The shared mint is detached from this caller's cancellation
			// (bounded by refreshTimeout) so it keeps serving waiters; the
			// initiator itself falls through to the same ctx-aware wait as
			// every other caller (issue #278).
			async.GoSafeLabeled("githubapp.token-refresh", func() { s.mint(ctx, wait) })
		} else {
			// Someone else is minting: wait on the shared attempt, honoring
			// this caller's ctx. The mutex is not held while waiting.
			s.mu.Unlock()
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		s.mu.Lock()
		sharedErr := s.lastErr
		stillRefreshing := s.refresh != nil
		cached := s.cachedToken()
		expiresAt := s.expiresAt
		s.mu.Unlock()
		if stillRefreshing {
			continue // a newer attempt began; wait for it too
		}
		if sharedErr != nil {
			// No usable token remains: stale-if-error clears lastErr, so a
			// non-nil sharedErr is the flight's failure shared by everyone.
			return "", sharedErr
		}
		// A flight that failed inside the refresh margin deliberately
		// serves the still-valid stale token (issue #46). Waiters must
		// share that outcome — otherwise every waiter re-enters the
		// margin branch and runs its own serialized 30s fetch while a
		// perfectly usable token sits in the cache. The initiator accepts
		// whatever its own flight produced even when the minted token is
		// already within/past its expiry (same as the pre-refactor direct
		// return), so an expired-token test does not re-mint forever.
		if cached != "" && (launched || time.Now().Before(expiresAt)) {
			return cached, nil
		}
		continue
	}
}

// mint runs one shared token fetch. It is detached from the initiating
// caller's cancellation (bounded by refreshTimeout) so that caller's deadline
// cannot abort the attempt everyone is waiting on. Callers observe the outcome
// through the cache/lastErr after ch closes; ch is always closed on return.
func (s *InstallationTokenSource) mint(ctx context.Context, ch chan struct{}) {
	// Registered before the panic cleanup so it runs last (LIFO): waiters
	// woken by the close observe the final cache/lastErr state.
	defer close(ch)
	defer func() {
		if r := recover(); r != nil {
			// Never leave waiters on a closed channel with refresh still set
			// (they would spin on stillRefreshing); surface the panic as an
			// error and re-panic for async.GoSafeLabeled to record.
			s.mu.Lock()
			s.lastErr = oekiterrors.Newf("githubapp: token refresh panicked: %v", r)
			s.refresh = nil
			s.mu.Unlock()
			panic(r)
		}
	}()
	// DetachedWithTimeout（concurrency#459）= WithoutCancel + WithTimeout 两步
	// 拼装的单源原语：脱离发起方取消、保留 values/trace、30s 截止上界不变。
	fctx, cancel := async.DetachedWithTimeout(ctx, refreshTimeout)
	defer cancel()
	token, expiresAt, err := fetchInstallationToken(fctx, s.APIBase, s.AppID, s.InstallationID, s.PrivateKeyPEM)

	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		// stale-if-error（issue #46）：margin 窗口内的刷新失败（5xx/超时/
		// DNS 抖动）不得丢弃仍然有效的缓存 token——那会让 margin 内的每次
		// API 调用都报错，尽管手里握着 GitHub 仍会接受的凭据。只要缓存
		// 未过真实过期时间就继续用（并留告警），没有可用凭据时才报错。
		if cur := s.cachedToken(); cur != "" && time.Now().Before(s.expiresAt) {
			s.lastErr = nil
			s.refresh = nil
			return
		}
		// 缓存保持原样：本次失败不清旧值，下一次调用照常重试。
		s.lastErr = err
		s.refresh = nil
		return
	}
	if expiresAt.IsZero() {
		expiresAt = time.Now().Add(s.fallbackTTL())
	}
	s.setToken(token)
	s.expiresAt = expiresAt
	s.lastErr = nil
	s.refresh = nil
}

// cachedToken is the nil-safe reader for the obfuscated-at-rest token holder.
// The struct's exported fields make zero-value usage plausible, so a nil
// *SecureString means "nothing cached" instead of a panic.
func (s *InstallationTokenSource) cachedToken() string {
	if s.token == nil {
		return ""
	}
	return s.token.Get()
}

// setToken stores a freshly fetched token; Set zeroes the previous value's
// obfuscated storage before overwriting. Nil-safe for zero-value usage.
func (s *InstallationTokenSource) setToken(tok string) {
	if s.token == nil {
		s.token = secretx.NewSecureString(tok)
		return
	}
	s.token.Set(tok)
}

// ExpiresAt reports when the cached token expires (zero value when nothing
// has been fetched yet) — for dashboards and tests.
func (s *InstallationTokenSource) ExpiresAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.expiresAt
}

func (s *InstallationTokenSource) margin() time.Duration {
	if s.RefreshMargin > 0 {
		return s.RefreshMargin
	}
	return DefaultRefreshMargin
}

func (s *InstallationTokenSource) fallbackTTL() time.Duration {
	if s.FallbackTTL > 0 {
		return s.FallbackTTL
	}
	return DefaultTokenTTL
}
