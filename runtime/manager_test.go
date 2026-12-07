package runtime_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	_ "github.com/yi-nology/go-git-platform/adapter/all"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/runtime"

	"github.com/yi-nology/go-git-platform/provider"
)

func TestNewManager(t *testing.T) {
	m := runtime.NewManager(30 * time.Minute)
	if m == nil {
		t.Fatal("expected non-nil manager")
	}
	if m.Len() != 0 {
		t.Errorf("expected 0 cached providers, got %d", m.Len())
	}
}

func TestManager_Get_CachesProvider(t *testing.T) {
	m := runtime.NewManager(30 * time.Minute)
	cfg := provider.Config{
		Platform: model.PlatformGitHub,
		Token:    "test-token",
	}

	p1, err := m.Get(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if m.Len() != 1 {
		t.Errorf("expected 1 cached provider, got %d", m.Len())
	}

	p2, err := m.Get(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if m.Len() != 1 {
		t.Errorf("expected 1 cached provider after second get, got %d", m.Len())
	}
	if p1 != p2 {
		t.Error("expected same provider instance from cache")
	}
}

func TestManager_Get_DifferentConfigs(t *testing.T) {
	m := runtime.NewManager(30 * time.Minute)

	p1, err := m.Get(provider.Config{Platform: model.PlatformGitHub, Token: "token-1"})
	if err != nil {
		t.Fatal(err)
	}

	p2, err := m.Get(provider.Config{Platform: model.PlatformGitHub, Token: "token-2"})
	if err != nil {
		t.Fatal(err)
	}

	if m.Len() != 2 {
		t.Errorf("expected 2 cached providers, got %d", m.Len())
	}
	if p1 == p2 {
		t.Error("expected different provider instances for different tokens")
	}
}

func TestManager_GetByURL(t *testing.T) {
	m := runtime.NewManager(30 * time.Minute)

	p, err := m.GetByURL("https://github.com/owner/repo.git", "test-token")
	if err != nil {
		t.Fatal(err)
	}
	if p.Platform() != model.PlatformGitHub {
		t.Errorf("expected GitHub, got %s", p.Platform())
	}
	if m.Len() != 1 {
		t.Errorf("expected 1 cached provider, got %d", m.Len())
	}
}

func TestManager_GetByURL_SameURL(t *testing.T) {
	m := runtime.NewManager(30 * time.Minute)

	p1, err := m.GetByURL("https://github.com/owner/repo.git", "test-token")
	if err != nil {
		t.Fatal(err)
	}

	p2, err := m.GetByURL("https://github.com/owner/repo.git", "test-token")
	if err != nil {
		t.Fatal(err)
	}

	if p1 != p2 {
		t.Error("expected same provider instance for same URL")
	}
}

func TestManager_GetByURL_InvalidURL(t *testing.T) {
	m := runtime.NewManager(30 * time.Minute)

	_, err := m.GetByURL("://invalid", "test-token")
	if err == nil {
		t.Error("expected error for invalid URL")
	}
}

func TestManager_Remove(t *testing.T) {
	m := runtime.NewManager(30 * time.Minute)
	cfg := provider.Config{Platform: model.PlatformGitHub, Token: "test-token"}

	_, err := m.Get(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if m.Len() != 1 {
		t.Fatalf("expected 1, got %d", m.Len())
	}

	m.Remove(cfg)
	if m.Len() != 0 {
		t.Errorf("expected 0 after remove, got %d", m.Len())
	}
}

func TestManager_Purge(t *testing.T) {
	m := runtime.NewManager(30 * time.Minute)

	m.Get(provider.Config{Platform: model.PlatformGitHub, Token: "token-1"})
	m.Get(provider.Config{Platform: model.PlatformGitLab, Token: "token-2"})
	if m.Len() != 2 {
		t.Fatalf("expected 2, got %d", m.Len())
	}

	m.Purge()
	if m.Len() != 0 {
		t.Errorf("expected 0 after purge, got %d", m.Len())
	}
}

func TestManager_Cleanup(t *testing.T) {
	m := runtime.NewManager(50 * time.Millisecond)

	m.Get(provider.Config{Platform: model.PlatformGitHub, Token: "test-token"})
	if m.Len() != 1 {
		t.Fatalf("expected 1, got %d", m.Len())
	}

	time.Sleep(100 * time.Millisecond)
	m.Cleanup()
	if m.Len() != 0 {
		t.Errorf("expected 0 after cleanup, got %d", m.Len())
	}
}

func TestManager_Cleanup_NoExpiry(t *testing.T) {
	m := runtime.NewManager(0) // no expiry

	m.Get(provider.Config{Platform: model.PlatformGitHub, Token: "test-token"})
	time.Sleep(10 * time.Millisecond)
	m.Cleanup()
	if m.Len() != 1 {
		t.Errorf("expected 1 (no expiry), got %d", m.Len())
	}
}

func TestManager_Get_UnsupportedPlatform(t *testing.T) {
	m := runtime.NewManager(30 * time.Minute)

	_, err := m.Get(provider.Config{Platform: model.Platform("unsupported")})
	if err == nil {
		t.Error("expected error for unsupported platform")
	}
	if m.Len() != 0 {
		t.Errorf("expected 0 cached providers after error, got %d", m.Len())
	}
}

// redactingTokenSource is a value-typed TokenSource whose String() hides the
// credential (a common secret-wrapper pattern).
type redactingTokenSource struct{ token string }

func (s redactingTokenSource) Token(context.Context) (string, error) { return s.token, nil }
func (s redactingTokenSource) String() string                        { return "***" }

// TestManager_ValueTokenSourceIdentityIgnoresStringer pins issue #66 for
// value-typed sources: cache identity must come from the value's fields, not
// from String()/Format() — otherwise every redacting source hashes to "***"
// and two different credentials share one provider.
func TestManager_ValueTokenSourceIdentityIgnoresStringer(t *testing.T) {
	m := runtime.NewManager(time.Minute)
	cfg := func(tok string) provider.Config {
		return provider.Config{Platform: model.PlatformGitHub, TokenSource: redactingTokenSource{token: tok}}
	}
	a, err := m.Get(cfg("token-a"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Get(cfg("token-b"))
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("different value TokenSources with a redacting Stringer shared a provider")
	}
	a2, err := m.Get(cfg("token-a"))
	if err != nil {
		t.Fatal(err)
	}
	if a != a2 {
		t.Fatal("equal value TokenSources must share a provider")
	}
}

// TestManager_ETagKeyScopeIdentity pins the scope-sharing rules: closures are
// not comparable, so sharing is keyed by the explicit ETagKeyScopeID; a
// scoped config without an ID is never cached (fresh provider per Get).
func TestManager_ETagKeyScopeIdentity(t *testing.T) {
	m := runtime.NewManager(time.Minute)
	scope := func(id string) func(*http.Request) string {
		return func(*http.Request) string { return id }
	}
	base := provider.Config{Platform: model.PlatformGitHub, Token: "shared", ConditionalRequests: true}

	a := base
	a.ETagKeyScope, a.ETagKeyScopeID = scope("a"), "tenant-a"
	b := base
	b.ETagKeyScope, b.ETagKeyScopeID = scope("b"), "tenant-b"
	pa, err := m.Get(a)
	if err != nil {
		t.Fatal(err)
	}
	pb, err := m.Get(b)
	if err != nil {
		t.Fatal(err)
	}
	if pa == pb {
		t.Fatal("different ETagKeyScopeID values shared a provider")
	}
	if m.Len() != 2 {
		t.Fatalf("cache size = %d, want 2", m.Len())
	}

	// No ID: never cached, even for repeated identical configs.
	c := base
	c.ETagKeyScope = scope("c")
	pc1, err := m.Get(c)
	if err != nil {
		t.Fatal(err)
	}
	pc2, err := m.Get(c)
	if err != nil {
		t.Fatal(err)
	}
	if pc1 == pc2 {
		t.Fatal("scoped config without ETagKeyScopeID must not share a provider")
	}
	if m.Len() != 2 {
		t.Fatalf("uncached scoped config polluted the cache (size %d)", m.Len())
	}
}

// funcTokenSource is a function-typed TokenSource: every evaluation of a
// method value/closure is a distinct value with no comparable identity.
type funcTokenSource func(context.Context) (string, error)

func (f funcTokenSource) Token(ctx context.Context) (string, error) { return f(ctx) }

// TestManager_FuncTokenSourceNotCached pins the no-growth policy for
// function-valued configs: a per-value cache key would be safe but would store
// a fresh provider per Get (unbounded growth), so such configs bypass the
// cache entirely.
func TestManager_FuncTokenSourceNotCached(t *testing.T) {
	m := runtime.NewManager(time.Minute)
	cfg := provider.Config{
		Platform:    model.PlatformGitHub,
		TokenSource: funcTokenSource(func(context.Context) (string, error) { return "t", nil }),
	}
	p1, err := m.Get(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := m.Get(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if p1 == p2 {
		t.Fatal("function-valued TokenSource must not be shared via the cache")
	}
	if m.Len() != 0 {
		t.Fatalf("function-valued config polluted the cache (size %d)", m.Len())
	}
	m.Remove(cfg) // no-op, must not panic or touch another key
}

// funcBackedLogger is a non-comparable Logger (struct with a func field): a
// per-value key would grow the cache once per Get just like a bare func.
type funcBackedLogger struct{ log func(string, ...any) }

func (l funcBackedLogger) Debug(msg string, kv ...any) { l.log(msg, kv...) }
func (l funcBackedLogger) Info(msg string, kv ...any)  { l.log(msg, kv...) }
func (l funcBackedLogger) Warn(msg string, kv ...any)  { l.log(msg, kv...) }
func (l funcBackedLogger) Error(msg string, kv ...any) { l.log(msg, kv...) }

// TestManager_NonComparableLoggerNotCached extends the no-growth policy to
// non-comparable composites embedding a func: reflect cannot compare them
// either, so caching would mint a key per call.
func TestManager_NonComparableLoggerNotCached(t *testing.T) {
	m := runtime.NewManager(time.Minute)
	cfg := provider.Config{
		Platform: model.PlatformGitHub,
		Logger:   funcBackedLogger{log: func(string, ...any) {}},
	}
	p1, err := m.Get(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := m.Get(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if p1 == p2 {
		t.Fatal("non-comparable Logger must not be shared via the cache")
	}
	if m.Len() != 0 {
		t.Fatalf("non-comparable config polluted the cache (size %d)", m.Len())
	}
}
