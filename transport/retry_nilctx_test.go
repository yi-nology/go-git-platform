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
	"time"
)

// TestRetryDo_NilContextDoesNotPanic pins issue #282: RetryConfig.Do accepts a
// nil ctx (the no-retry path tolerated it), so the retry path must normalize
// it at entry instead of dereferencing ctx.Err() on a nil interface after a
// failed run.
func TestRetryDo_NilContextDoesNotPanic(t *testing.T) {
	// Deliberately nil: the nil-ctx tolerance is the behavior under test.
	var nilCtx context.Context

	t.Run("retryable response exhausts without panic", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("busy"))
		}))
		defer srv.Close()

		req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		rc := &RetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}
		resp, body, err := rc.Do(nilCtx, srv.Client(), req, NoopLogger(), 1<<20)
		if err != nil {
			t.Fatalf("Do(nil ctx) err = %v, want nil (received response is not a transport error)", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("StatusCode = %d, want 503", resp.StatusCode)
		}
		if string(body) != "busy" {
			t.Errorf("buffered body = %q, want %q", body, "busy")
		}
		if got := calls.Load(); got != 2 {
			t.Errorf("attempts = %d, want 2", got)
		}
	})

	t.Run("network error exhausts without panic", func(t *testing.T) {
		fake := roundTripperFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial exploded")
		})
		hc := &http.Client{Transport: fake}
		req, err := http.NewRequest(http.MethodGet, "http://example.invalid/x", nil)
		if err != nil {
			t.Fatal(err)
		}
		rc := &RetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}
		if _, _, err := rc.Do(nilCtx, hc, req, nil, 1<<20); err == nil || !strings.Contains(err.Error(), "dial exploded") {
			t.Fatalf("Do(nil ctx) err = %v, want dial exploded", err)
		}
	})

	t.Run("no-retry path still accepts nil ctx", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ok"))
		}))
		defer srv.Close()
		req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		rc := &RetryConfig{MaxAttempts: 0}
		resp, body, err := rc.Do(nilCtx, srv.Client(), req, nil, 1<<20)
		if err != nil {
			t.Fatalf("Do(nil ctx) err = %v, want nil", err)
		}
		defer resp.Body.Close()
		if string(body) != "ok" {
			t.Errorf("body = %q, want ok", body)
		}
	})
}

// TestRetryConfigDo_NilContextKeepsRequestContext pins issue #315: a nil ctx
// means "use the request's own context" (req.Context() is never nil), so
// request-level cancellation and deadlines keep bounding the exchange instead
// of being silently overwritten with context.Background().
func TestRetryConfigDo_NilContextKeepsRequestContext(t *testing.T) {
	// Deliberately nil: the request's own context is the behavior under test.
	var nilCtx context.Context

	t.Run("retry path honors request context cancellation", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Wait for the request context to be canceled. The 300ms fallback
			// keeps a regression (context overwritten) failing the assertions
			// instead of hanging the test suite.
			select {
			case <-r.Context().Done():
			case <-time.After(300 * time.Millisecond):
				_, _ = w.Write([]byte("late"))
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithCancel(context.Background())
		timer := time.AfterFunc(20*time.Millisecond, cancel)
		defer timer.Stop()
		defer cancel()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		rc := &RetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}
		start := time.Now()
		_, _, err = rc.Do(nilCtx, srv.Client(), req, NoopLogger(), 1<<20)
		elapsed := time.Since(start)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Do(nil ctx) err = %v, want errors.Is(err, context.Canceled)", err)
		}
		if elapsed >= 300*time.Millisecond {
			t.Errorf("Do took %v; request context cancellation was not honored", elapsed)
		}
	})

	t.Run("no-retry fast path honors request context deadline", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(300 * time.Millisecond):
				_, _ = w.Write([]byte("late"))
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		rc := &RetryConfig{MaxAttempts: 0}
		start := time.Now()
		_, _, err = rc.Do(nilCtx, srv.Client(), req, NoopLogger(), 1<<20)
		elapsed := time.Since(start)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Do(nil ctx) err = %v, want errors.Is(err, context.DeadlineExceeded)", err)
		}
		if elapsed >= 300*time.Millisecond {
			t.Errorf("Do took %v; request context deadline was not honored", elapsed)
		}
	})

	t.Run("non-nil ctx still overrides the request context", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(300 * time.Millisecond):
				_, _ = w.Write([]byte("late"))
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithCancel(context.Background())
		timer := time.AfterFunc(20*time.Millisecond, cancel)
		defer timer.Stop()
		defer cancel()

		req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		rc := &RetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}
		_, _, err = rc.Do(ctx, srv.Client(), req, NoopLogger(), 1<<20)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Do(ctx) err = %v, want errors.Is(err, context.Canceled)", err)
		}
	})
}

// TestRetryLoop_NilContextNormalized pins the lower-level guard too: retryLoop
// itself must tolerate a nil ctx.
func TestRetryLoop_NilContextNormalized(t *testing.T) {
	var nilCtx context.Context
	req, err := http.NewRequest(http.MethodGet, "http://example.test/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	rc := &RetryConfig{MaxAttempts: 1}
	resp, _, err := rc.retryLoop(nilCtx, req, NoopLogger(),
		func() (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("ok")),
				Request:    req,
			}, nil
		},
		func(resp *http.Response) (*http.Response, []byte, bool, error) {
			body, readErr := readAndClose(resp, 1<<20)
			if readErr != nil {
				return nil, nil, false, readErr
			}
			return resp, body, false, nil
		})
	if err != nil {
		t.Fatalf("retryLoop(nil ctx) err = %v, want nil", err)
	}
	if resp == nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("resp = %v, want 200", resp)
	}
}
