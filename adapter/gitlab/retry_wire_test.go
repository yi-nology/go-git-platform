package gitlab_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

func newProviderWithRetry(t *testing.T, srv *httptest.Server, rc *provider.RetryConfig) provider.Provider {
	t.Helper()
	p, err := provider.NewProvider(provider.Config{
		Platform:    model.PlatformGitLab,
		BaseURL:     srv.URL,
		Token:       "test-token",
		RetryConfig: rc,
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	return p
}

// TestRetry_NoBuiltinSDKRetryOnNilConfig pins issue #249: client-go's built-in
// retryablehttp defaults (RetryMax 5 on 5xx for every method) must be disabled
// so provider.RetryConfig solely owns retry. With RetryConfig nil a persistent
// 502 is attempted exactly once — pre-fix it was 1 + 5 attempts.
func TestRetry_NoBuiltinSDKRetryOnNilConfig(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	p := newProviderWithRetry(t, srv, nil)
	if _, err := p.ListRepos(context.Background(), provider.ListRepoOptions{}); err == nil {
		t.Fatal("persistent 502 must surface an error")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("RetryConfig nil: 502 must be attempted once, got %d wire calls (go-gitlab built-in retry is active)", got)
	}
}

// TestRetry_NilConfigNeverReplaysPostOn5xx pins the write-safety half of #249:
// a non-idempotent POST answered with 502 must not be replayed automatically
// when retry is disabled.
func TestRetry_NilConfigNeverReplaysPostOn5xx(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	p := newProviderWithRetry(t, srv, nil)
	if _, err := p.CreateRepo(context.Background(), "", provider.CreateRepoOptions{Name: "repo"}); err == nil {
		t.Fatal("persistent 502 on POST must surface an error")
	}
	if got := posts.Load(); got != 1 {
		t.Fatalf("POST on 5xx must not be replayed: got %d POSTs", got)
	}
}

// TestRetry_ConfiguredPolicyNotMultipliedBySDK pins the stacking half of #249:
// RetryConfig{MaxRetries: 2} means the transport layer makes 1 + 2 attempts on
// an idempotent GET; pre-fix the SDK's outer 6 attempts multiplied this up to
// 18 wire calls.
func TestRetry_ConfiguredPolicyNotMultipliedBySDK(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	p := newProviderWithRetry(t, srv, &provider.RetryConfig{
		MaxRetries: 2,
		BaseDelay:  time.Millisecond,
		MaxDelay:   5 * time.Millisecond,
	})
	if _, err := p.ListRepos(context.Background(), provider.ListRepoOptions{}); err == nil {
		t.Fatal("persistent 502 must surface an error")
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("MaxRetries=2 on GET 5xx: want exactly 3 wire calls (1 + 2 transport retries), got %d", got)
	}
}

// TestRetry_ConfiguredPolicyStillNeverReplaysPost pins that disabling the SDK
// retry does not make a configured transport policy replay writes: POST is
// still attempted once on 5xx (provider.RetryConfig has no write opt-in).
func TestRetry_ConfiguredPolicyStillNeverReplaysPost(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	p := newProviderWithRetry(t, srv, &provider.RetryConfig{
		MaxRetries: 2,
		BaseDelay:  time.Millisecond,
		MaxDelay:   5 * time.Millisecond,
	})
	if _, err := p.CreateRepo(context.Background(), "", provider.CreateRepoOptions{Name: "repo"}); err == nil {
		t.Fatal("persistent 502 on POST must surface an error")
	}
	if got := posts.Load(); got != 1 {
		t.Fatalf("POST on 5xx must not be replayed even with RetryConfig set: got %d POSTs", got)
	}
}
