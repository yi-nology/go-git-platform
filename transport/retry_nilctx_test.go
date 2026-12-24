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
