package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newTruncatedResponseServer declares 100 bytes of Content-Length but writes
// only 5, so reading the response body fails with io.ErrUnexpectedEOF.
func newTruncatedResponseServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("short"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
}

// TestRetryDo_ClassifyFailurePreservesCauseAndResponse pins issue #285: a
// classify failure (body read error) on the retry-enabled path must preserve
// the original error chain (errors.Is(io.ErrUnexpectedEOF)) and return the
// received response, exactly like the no-retry fast path.
func TestRetryDo_ClassifyFailurePreservesCauseAndResponse(t *testing.T) {
	srv := newTruncatedResponseServer()
	defer srv.Close()

	cases := []struct {
		name string
		rc   *RetryConfig
	}{
		{name: "retry disabled", rc: nil},
		{name: "retry enabled MaxAttempts 2", rc: &RetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}},
		{name: "retry enabled MaxAttempts 1", rc: &RetryConfig{MaxAttempts: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, body, err := tc.rc.Do(context.Background(), srv.Client(), req, NoopLogger(), 1<<20)
			if err == nil {
				t.Fatal("Do() err = nil, want truncated body error")
			}
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("err = %v (%T), want errors.Is(io.ErrUnexpectedEOF)", err, err)
			}
			if resp == nil {
				t.Fatal("resp = nil, want the received response alongside the error")
			}
			if resp.StatusCode != http.StatusOK {
				t.Errorf("StatusCode = %d, want 200", resp.StatusCode)
			}
			if body != nil {
				t.Errorf("body = %q, want nil on classify failure", body)
			}
		})
	}
}

// TestRetryDo_ClassifyOversizePreservesResponseAndError pins the maxBodySize
// classify error shape on both paths: response preserved, error still carries
// the size-limit message.
func TestRetryDo_ClassifyOversizePreservesResponseAndError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 64)))
	}))
	defer srv.Close()

	cases := []struct {
		name string
		rc   *RetryConfig
	}{
		{name: "retry disabled", rc: nil},
		{name: "retry enabled", rc: &RetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, body, err := tc.rc.Do(context.Background(), srv.Client(), req, NoopLogger(), 16)
			if err == nil || !strings.Contains(err.Error(), "exceeds maximum size") {
				t.Fatalf("Do() err = %v, want body-size limit error", err)
			}
			if resp == nil {
				t.Fatal("resp = nil, want the received response alongside the error")
			}
			if body != nil {
				t.Errorf("body = %q, want nil on oversize", body)
			}
		})
	}
}

// TestRetryingRoundTripper_ClassifyFailurePreservesCause pins the
// RoundTripper path too: errors.Is reaches the underlying reason instead of
// being collapsed into the unexported marker text.
func TestRetryingRoundTripper_ClassifyFailurePreservesCause(t *testing.T) {
	inner := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		// A retryable status makes the RoundTripper classify path buffer the
		// body, which is where the truncated read surfaces.
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Header:     make(http.Header),
			Body:       io.NopCloser(&truncatedBody{remaining: 5}),
			Request:    req,
		}, nil
	})
	rt := &retryingRoundTripper{
		inner:       inner,
		cfg:         &RetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond},
		logger:      NoopLogger(),
		maxBodySize: 1 << 20,
	}
	req := httptest.NewRequest(http.MethodGet, "http://example.com/x", nil)
	resp, err := rt.RoundTrip(req)
	if err == nil {
		t.Fatal("RoundTrip() err = nil, want body read error")
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err = %v (%T), want errors.Is(io.ErrUnexpectedEOF)", err, err)
	}
	if resp == nil {
		t.Fatal("resp = nil, want the received response alongside the error")
	}
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("StatusCode = %d, want 502", resp.StatusCode)
	}
}

// truncatedBody yields n bytes then fails with io.ErrUnexpectedEOF.
type truncatedBody struct {
	remaining int
}

func (b *truncatedBody) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		return 0, io.ErrUnexpectedEOF
	}
	n := len(p)
	if n > b.remaining {
		n = b.remaining
	}
	for i := 0; i < n; i++ {
		p[i] = 'x'
	}
	b.remaining -= n
	return n, nil
}
