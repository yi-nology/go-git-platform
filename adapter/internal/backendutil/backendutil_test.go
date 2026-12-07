package backendutil

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
	"github.com/yi-nology/go-git-platform/transport"
)

// TestMapRetryConfig_PlusOneConversion guards the off-by-one mapping between
// provider.RetryConfig (counts retries) and transport.RetryConfig (counts
// total attempts): MaxRetries=2 must become MaxAttempts=3.
func TestMapRetryConfig_PlusOneConversion(t *testing.T) {
	rc := &provider.RetryConfig{MaxRetries: 2, BaseDelay: time.Second, MaxDelay: 10 * time.Second, RetryOn: []int{409}}
	got := MapRetryConfig(rc)
	if got == nil {
		t.Fatal("expected non-nil transport retry config")
	}
	if got.MaxAttempts != 3 {
		t.Errorf("MaxAttempts: expected 3 (MaxRetries+1), got %d", got.MaxAttempts)
	}
	if got.BaseDelay != time.Second || got.MaxDelay != 10*time.Second {
		t.Errorf("delays not carried over: %+v", got)
	}
	if len(got.Statuses) != 1 || got.Statuses[0] != 409 {
		t.Errorf("statuses not carried over: %+v", got.Statuses)
	}
}

func TestMapRetryConfig_Nil(t *testing.T) {
	if got := MapRetryConfig(nil); got != nil {
		t.Errorf("expected nil for nil input, got %+v", got)
	}
}

func TestDefaultBaseURL(t *testing.T) {
	if got := DefaultBaseURL("", "https://def.example.com"); got != "https://def.example.com" {
		t.Errorf("expected default, got %q", got)
	}
	if got := DefaultBaseURL("https://custom.example.com", "https://def.example.com"); got != "https://custom.example.com" {
		t.Errorf("expected custom to win, got %q", got)
	}
}

func TestNormalizeBaseURL(t *testing.T) {
	cases := map[string]string{
		"https://gitea.example.com/":        "https://gitea.example.com",
		"https://gitea.example.com/api/v1":  "https://gitea.example.com",
		"https://gitea.example.com/api/v1/": "https://gitea.example.com",
		"https://gitea.example.com":         "https://gitea.example.com",
	}
	for in, want := range cases {
		if got := NormalizeBaseURL(in); got != want {
			t.Errorf("NormalizeBaseURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestConvertHooks_Nil(t *testing.T) {
	if got := ConvertHooks(nil); got != nil {
		t.Errorf("expected nil for nil hooks, got %+v", got)
	}
}

// TestConvertHooks_RequestContextPropagates pins the provider-level
// RequestHook contract: the context returned by a request hook must reach
// later request hooks, the response hooks, and the actual HTTP request.
// A prior implementation discarded the return value ("_ = hook(ctx, req)"),
// so tenant/trace values injected via context.WithValue were silently lost.
func TestConvertHooks_RequestContextPropagates(t *testing.T) {
	type ctxKey struct{}
	const want = "tenant-42"

	var secondSaw, secondReqCtx, responseSaw any

	hooks := &provider.Hooks{}
	hooks.AddRequestHook(func(ctx context.Context, req *http.Request) context.Context {
		return context.WithValue(ctx, ctxKey{}, want)
	})
	hooks.AddRequestHook(func(ctx context.Context, req *http.Request) context.Context {
		secondSaw = ctx.Value(ctxKey{})
		secondReqCtx = req.Context().Value(ctxKey{})
		return nil // nil means "keep the current context"
	})
	hooks.AddResponseHook(func(ctx context.Context, req *http.Request, resp *http.Response, d time.Duration, err error) {
		responseSaw = ctx.Value(ctxKey{})
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := provider.Config{Platform: model.PlatformGitHub, BaseURL: srv.URL, Token: "test", Hooks: hooks}
	client := NewTransportClient(cfg, srv.URL, "")
	if _, err := client.Do(context.Background(), &transport.Request{Method: http.MethodGet, Path: "/ctx"}); err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if secondSaw != want {
		t.Errorf("second request hook context value = %v, want %q (hook return value was discarded)", secondSaw, want)
	}
	if secondReqCtx != want {
		t.Errorf("second request hook req.Context() value = %v, want %q (rebound context not visible on the request)", secondReqCtx, want)
	}
	if responseSaw != want {
		t.Errorf("response hook context value = %v, want %q (context did not reach the response phase)", responseSaw, want)
	}
}

// TestConditionalCache_KeyScopeReachesProviderConfig is the provider-level
// counterpart of transport#172: ETagKeyScope must survive the
// provider.Config → ConditionalCache → transport.WithKeyScope path. Without
// the wiring the second tenant (same URL, shared token, no Vary header)
// would replay the first tenant's cached body.
func TestConditionalCache_KeyScopeReachesProviderConfig(t *testing.T) {
	var total, conditional atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total.Add(1)
		tenant := r.Header.Get("X-Tenant")
		w.Header().Set("ETag", `"shared-etag"`)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("If-None-Match") == `"shared-etag"` {
			conditional.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(`{"tenant":"` + tenant + `"}`))
	}))
	defer srv.Close()

	cfg := provider.Config{
		Platform:            model.PlatformGitHub,
		BaseURL:             srv.URL,
		Token:               "shared-token",
		ConditionalRequests: true,
		ETagKeyScope:        func(r *http.Request) string { return r.Header.Get("X-Tenant") },
	}
	client := NewTransportClient(cfg, srv.URL, "")

	get := func(tenant string) string {
		resp, err := client.Do(context.Background(), &transport.Request{
			Method:  http.MethodGet,
			Path:    "/data",
			Headers: http.Header{"X-Tenant": []string{tenant}},
		})
		if err != nil {
			t.Fatalf("GET tenant %s: %v", tenant, err)
		}
		return string(resp.Body)
	}

	if body := get("a"); body != `{"tenant":"a"}` {
		t.Fatalf("tenant a first = %q", body)
	}
	if body := get("a"); body != `{"tenant":"a"}` {
		t.Fatalf("tenant a second = %q", body)
	}
	// Same URL + same token + no Vary header: only ETagKeyScope separates
	// the tenants here.
	if body := get("b"); body != `{"tenant":"b"}` {
		t.Fatalf("tenant b replayed tenant a's cached body: %q", body)
	}
	if body := get("b"); body != `{"tenant":"b"}` {
		t.Fatalf("tenant b second = %q", body)
	}
	if got := total.Load(); got != 4 {
		t.Fatalf("server saw %d requests, want 4", got)
	}
	if got := conditional.Load(); got != 2 {
		t.Fatalf("server saw %d conditional requests, want 2 (one per tenant)", got)
	}
}

func TestHTTPTransport_SecureDefault(t *testing.T) {
	// When SkipTLS is false we must get the default transport (verification on).
	if HTTPTransport(false) == nil {
		t.Fatal("expected non-nil transport")
	}
}

// TestParseNumberHelpers_RejectWithInvalidInput pins issue #165: every
// malformed issue/PR/milestone number rejection must carry
// provider.ErrInvalidInput on the error chain (same classification as the
// 400/422 write-side rejections) while keeping the structured ProviderError
// face (platform, op, status 0). 规则二 forbids message-text matching.
func TestParseNumberHelpers_RejectWithInvalidInput(t *testing.T) {
	const platform = model.PlatformGitHub
	cases := []struct {
		name string
		op   string
		call func() error
	}{
		{"ParseIssueNumber", "GetIssue", func() error {
			_, err := ParseIssueNumber(platform, "GetIssue", "not-a-number")
			return err
		}},
		{"ParseIssueNumber64", "ListIssues", func() error {
			_, err := ParseIssueNumber64(platform, "ListIssues", "1x")
			return err
		}},
		{"ParsePRNumber", "GetCR", func() error {
			_, err := ParsePRNumber(platform, "GetCR", "")
			return err
		}},
		{"ParsePRNumber64", "MergeCR", func() error {
			_, err := ParsePRNumber64(platform, "MergeCR", "1.5")
			return err
		}},
		{"ParseMilestoneNumber", "GetMilestone", func() error {
			_, err := ParseMilestoneNumber(platform, "GetMilestone", "m1")
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			if err == nil {
				t.Fatal("malformed number must be rejected")
			}
			if !errors.Is(err, provider.ErrInvalidInput) {
				t.Errorf("errors.Is(err, ErrInvalidInput) = false for %v, want true", err)
			}
			var pe *provider.ProviderError
			if !errors.As(err, &pe) {
				t.Fatalf("err type %T, want *provider.ProviderError", err)
			}
			if pe.Platform != platform || pe.Op != tc.op {
				t.Errorf("ProviderError = {%s %s}, want {%s %s}", pe.Platform, pe.Op, platform, tc.op)
			}
			if pe.StatusCode != 0 {
				t.Errorf("StatusCode = %d, want 0 (pre-wire rejection)", pe.StatusCode)
			}
		})
	}
}

// TestParseNumberHelpers_AcceptNumeric pins that the classification change
// adds matchability only — numeric inputs still parse on the success path.
func TestParseNumberHelpers_AcceptNumeric(t *testing.T) {
	if n, err := ParseIssueNumber(model.PlatformGitHub, "GetIssue", "42"); err != nil || n != 42 {
		t.Errorf("ParseIssueNumber(42) = (%d, %v), want (42, nil)", n, err)
	}
	if n, err := ParseIssueNumber64(model.PlatformGitLab, "GetIssue", "42"); err != nil || n != 42 {
		t.Errorf("ParseIssueNumber64(42) = (%d, %v), want (42, nil)", n, err)
	}
	if n, err := ParsePRNumber(model.PlatformGitee, "GetCR", "42"); err != nil || n != 42 {
		t.Errorf("ParsePRNumber(42) = (%d, %v), want (42, nil)", n, err)
	}
	if n, err := ParsePRNumber64(model.PlatformGitLab, "GetCR", "42"); err != nil || n != 42 {
		t.Errorf("ParsePRNumber64(42) = (%d, %v), want (42, nil)", n, err)
	}
	if n, err := ParseMilestoneNumber(model.PlatformGitHub, "GetMilestone", "42"); err != nil || n != 42 {
		t.Errorf("ParseMilestoneNumber(42) = (%d, %v), want (42, nil)", n, err)
	}
}

// TestSDKHTTPClient_RefusesBodyOnTLSDowngrade pins the body half of the
// downgrade guard: a 307/308 preserves the request body, which can carry
// credentials (deploy-key material, webhook secrets). Stripping headers and
// query is not enough — a TLS downgrade must not transmit the body in
// cleartext.
func TestSDKHTTPClient_RefusesBodyOnTLSDowngrade(t *testing.T) {
	hc := SDKHTTPClient(transport.NewClient("https://example.com", transport.None{}), false)
	if hc.CheckRedirect == nil {
		t.Fatal("SDKHTTPClient must install CheckRedirect")
	}

	first, err := http.NewRequest(http.MethodPost, "https://example.com/x", strings.NewReader("secret-body"))
	if err != nil {
		t.Fatal(err)
	}
	downgraded, err := http.NewRequest(http.MethodPost, "http://example.com/x?access_token=SECRET", strings.NewReader("secret-body"))
	if err != nil {
		t.Fatal(err)
	}
	downgraded.Response = &http.Response{Request: first}
	if err := hc.CheckRedirect(downgraded, []*http.Request{first}); err == nil {
		t.Fatal("https→http redirect of a request with a body must be refused")
	}
	// The refusal is returned through net/http's *url.Error, which embeds the
	// redirect URL: credential query parameters must be stripped first.
	if strings.Contains(downgraded.URL.RawQuery, "SECRET") {
		t.Fatalf("refused redirect kept credential query: %q", downgraded.URL.RawQuery)
	}

	// A bodyless GET downgrade is still followed after credential stripping.
	getFirst, _ := http.NewRequest(http.MethodGet, "https://example.com/x", nil)
	getDown, _ := http.NewRequest(http.MethodGet, "http://example.com/x", nil)
	getDown.Header.Set("PRIVATE-TOKEN", "secret")
	// net/http attaches the redirect response to the new request before
	// invoking CheckRedirect; the stripper walks that chain to find the
	// origin host.
	getDown.Response = &http.Response{Request: getFirst}
	if err := hc.CheckRedirect(getDown, []*http.Request{getFirst}); err != nil {
		t.Fatalf("bodyless downgrade must still follow: %v", err)
	}
	if getDown.Header.Get("PRIVATE-TOKEN") != "" {
		t.Fatal("downgrade must still strip credentials on a bodyless request")
	}
}
