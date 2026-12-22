package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClient_DoRaw(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/raw":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("raw\x00bytes"))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"missing"}`))
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, None{})

	body, err := c.DoRaw(context.Background(), &Request{Method: http.MethodGet, Path: "/raw"})
	if err != nil {
		t.Fatalf("DoRaw: %v", err)
	}
	if string(body) != "raw\x00bytes" {
		t.Fatalf("DoRaw body = %q, want raw bytes preserved", body)
	}
	if _, err := c.DoRaw(context.Background(), &Request{Method: http.MethodGet, Path: "/missing"}); err == nil {
		t.Fatal("DoRaw must surface non-2xx responses as an error")
	}
}

// TestClient_OptionsWiring pins the public ClientOption constructors that
// callers (and backendutil) use to build the request pipeline: timeout, hooks,
// rate limiter and ETag cache must all be installed by NewClient.
func TestClient_OptionsWiring(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	var reqHooks, respHooks int
	hooks := &Hooks{
		Request: []RequestHook{func(context.Context, *http.Request) error {
			reqHooks++
			return nil
		}},
		Response: []ResponseHook{func(context.Context, *http.Request, *http.Response, time.Duration, error) {
			respHooks++
		}},
	}
	c := NewClient(srv.URL, None{},
		WithTimeout(2*time.Second),
		WithHooks(hooks),
		WithLimiter(NewRateLimiter(WithRPS(1000))),
		WithETag(NewETagCache(4)),
	)
	for i := 0; i < 2; i++ {
		body, err := c.DoRaw(context.Background(), &Request{Method: http.MethodGet, Path: "/etag"})
		if err != nil {
			t.Fatalf("DoRaw #%d: %v", i+1, err)
		}
		if string(body) != "ok" {
			t.Fatalf("DoRaw #%d body = %q", i+1, body)
		}
	}
	if reqHooks != 2 || respHooks != 2 {
		t.Fatalf("hooks called req=%d resp=%d, want 2/2", reqHooks, respHooks)
	}
}
