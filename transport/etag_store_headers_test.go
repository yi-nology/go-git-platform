package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestETagStoreDropsHopByHopAndCookieHeaders(t *testing.T) {
	cache := NewETagCache(4)
	req := httptest.NewRequest(http.MethodGet, "http://example.com/data", nil)
	h := make(http.Header)
	h.Set("ETag", `"v1"`)
	h.Set("Content-Type", "application/json")
	h.Set("X-Custom", "keep")
	h.Set("Set-Cookie", "session=stale; Path=/")
	h.Set("Keep-Alive", "timeout=5")
	h.Set("Proxy-Authenticate", "Basic")
	h.Set("Connection", "X-Hop")
	h.Set("X-Hop", "drop")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader("ok")),
	}
	cache.store(req, resp, []byte("ok"))

	e, err := cache.entries.Get(context.Background(), cache.etagKey(req))
	if err != nil || e == nil {
		t.Fatalf("cached entry missing: %v", err)
	}
	for _, name := range []string{
		"Connection", "X-Hop", "Keep-Alive", "Proxy-Authenticate",
		"Set-Cookie", "Content-Encoding", "Content-Length",
	} {
		if v := e.header.Get(name); v != "" {
			t.Errorf("stored header %s=%q must be dropped", name, v)
		}
	}
	if got := e.header.Get("X-Custom"); got != "keep" {
		t.Errorf("end-to-end header lost: X-Custom=%q", got)
	}
	if got := e.synthesize(req).Header.Get("Set-Cookie"); got != "" {
		t.Errorf("synthesized replay re-issued Set-Cookie=%q", got)
	}
}
