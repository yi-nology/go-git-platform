package transport

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countingReadCloser is a streaming request body that records how many bytes
// were consumed — used to prove bodies are not read ahead of the first attempt.
type countingReadCloser struct {
	r    io.Reader
	read atomic.Int64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read.Add(int64(n))
	return n, err
}

func (c *countingReadCloser) Close() error { return nil }

// seekReplayBody is a request body implementing io.ReadCloser + io.ReadSeeker
// without a GetBody hook, exercising the seek-based replay path.
type seekReplayBody struct{ *bytes.Reader }

func (s *seekReplayBody) Close() error { return nil }

// TestRetryDo_MaxAttemptsOneSkipsReplayBuffering pins issue #284's single
// attempt rule: with MaxAttempts <= 1 no retry is possible, so ensureReplayable
// must not read a streaming body into memory before the first attempt.
func TestRetryDo_MaxAttemptsOneSkipsReplayBuffering(t *testing.T) {
	const payload = "stream-payload"
	stream := &countingReadCloser{r: strings.NewReader(payload)}
	var sawGetBody bool
	var readsBeforeAttempt int64
	fake := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		sawGetBody = req.GetBody != nil
		readsBeforeAttempt = stream.read.Load()
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		if string(raw) != payload {
			t.Errorf("server saw body %q, want %q", raw, payload)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("ok")),
			Request:    req,
		}, nil
	})
	req, err := http.NewRequest(http.MethodPost, "http://example.test/upload", stream)
	if err != nil {
		t.Fatal(err)
	}
	if req.GetBody != nil {
		t.Fatal("setup: arbitrary io.Reader should start with nil GetBody")
	}
	rc := &RetryConfig{MaxAttempts: 1}
	resp, body, err := rc.Do(context.Background(), &http.Client{Transport: fake}, req, NoopLogger(), 1<<20)
	if err != nil {
		t.Fatalf("Do() err = %v", err)
	}
	defer resp.Body.Close()
	if string(body) != "ok" {
		t.Errorf("buffered body = %q, want ok", body)
	}
	if sawGetBody {
		t.Error("ensureReplayable installed GetBody on a single-attempt request")
	}
	if readsBeforeAttempt != 0 {
		t.Errorf("stream was pre-read %d bytes before the first attempt", readsBeforeAttempt)
	}
}

// TestRetryingRoundTripper_MaxAttemptsOneSkipsReplayBuffering is the
// RoundTripper-path counterpart of the single-attempt rule.
func TestRetryingRoundTripper_MaxAttemptsOneSkipsReplayBuffering(t *testing.T) {
	const payload = "stream-payload"
	stream := &countingReadCloser{r: strings.NewReader(payload)}
	var sawGetBody bool
	var readsBeforeAttempt int64
	inner := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		sawGetBody = req.GetBody != nil
		readsBeforeAttempt = stream.read.Load()
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		if string(raw) != payload {
			t.Errorf("server saw body %q, want %q", raw, payload)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("ok")),
			Request:    req,
		}, nil
	})
	rt := &retryingRoundTripper{
		inner:       inner,
		cfg:         &RetryConfig{MaxAttempts: 1},
		logger:      NoopLogger(),
		maxBodySize: 1 << 20,
	}
	req, err := http.NewRequest(http.MethodPost, "http://example.test/upload", stream)
	if err != nil {
		t.Fatal(err)
	}
	if req.GetBody != nil {
		t.Fatal("setup: arbitrary io.Reader should start with nil GetBody")
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() err = %v", err)
	}
	defer resp.Body.Close()
	if sawGetBody {
		t.Error("ensureReplayable installed GetBody on a single-attempt request")
	}
	if readsBeforeAttempt != 0 {
		t.Errorf("stream was pre-read %d bytes before the first attempt", readsBeforeAttempt)
	}
}

// TestEnsureReplayable_StreamingBodyCap pins the bounded buffering: a
// non-replayable stream larger than the cap fails explicitly after reading at
// most cap+1 bytes instead of materializing the entire stream (issue #284).
func TestEnsureReplayable_StreamingBodyCap(t *testing.T) {
	stream := &countingReadCloser{r: strings.NewReader(strings.Repeat("x", 64))}
	req, err := http.NewRequest(http.MethodPut, "http://example.test/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Body = stream
	req.GetBody = nil

	err = ensureReplayable(req, 16)
	if err == nil || !strings.Contains(err.Error(), "replay buffer") {
		t.Fatalf("ensureReplayable() err = %v, want explicit replay-buffer cap error", err)
	}
	if got := stream.read.Load(); got > 17 {
		t.Errorf("read %d bytes, want at most cap+1 (17)", got)
	}
}

// TestRetryDo_ReplayBufferCapReturnsExplicitError exercises the cap through
// RetryConfig.Do: it must fail before any network attempt is made.
func TestRetryDo_ReplayBufferCapReturnsExplicitError(t *testing.T) {
	stream := &countingReadCloser{r: strings.NewReader(strings.Repeat("x", 64))}
	req, err := http.NewRequest(http.MethodPut, "http://example.invalid/upload", stream)
	if err != nil {
		t.Fatal(err)
	}
	rc := &RetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}
	_, _, err = rc.Do(context.Background(), http.DefaultClient, req, NoopLogger(), 16)
	if err == nil || !strings.Contains(err.Error(), "replay buffer") {
		t.Fatalf("Do() err = %v, want replay-buffer cap error", err)
	}
	if got := stream.read.Load(); got > 17 {
		t.Errorf("read %d bytes, want at most cap+1 (17)", got)
	}
}

// TestRetryingRoundTripper_StreamingBodyCapError exercises the same cap on the
// RoundTripper path and pins that the inner transport is never invoked.
func TestRetryingRoundTripper_StreamingBodyCapError(t *testing.T) {
	stream := &countingReadCloser{r: strings.NewReader(strings.Repeat("x", 64))}
	innerCalled := false
	inner := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		innerCalled = true
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header), Request: req}, nil
	})
	rt := &retryingRoundTripper{
		inner:       inner,
		cfg:         &RetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond},
		logger:      NoopLogger(),
		maxBodySize: 16,
	}
	req, err := http.NewRequest(http.MethodPut, "http://example.test/upload", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Body = stream
	req.GetBody = nil
	_, err = rt.RoundTrip(req)
	if err == nil || !strings.Contains(err.Error(), "replay buffer") {
		t.Fatalf("RoundTrip() err = %v, want replay-buffer cap error", err)
	}
	if innerCalled {
		t.Error("inner transport was called despite the oversize streaming body")
	}
}

// TestEnsureReplayable_ReadSeekerReplaysWithoutBuffering pins the io.ReadSeeker
// branch: a tiny cap must not matter because the seeker is rewound, not read
// into memory.
func TestEnsureReplayable_ReadSeekerReplaysWithoutBuffering(t *testing.T) {
	const payload = "streaming-seeker-payload"
	req, err := http.NewRequest(http.MethodPut, "http://example.test/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Body = &seekReplayBody{Reader: bytes.NewReader([]byte(payload))}
	req.GetBody = nil

	if err := ensureReplayable(req, 4); err != nil {
		t.Fatalf("ensureReplayable() on ReadSeeker err = %v, want nil (must not buffer)", err)
	}
	if req.GetBody == nil {
		t.Fatal("GetBody was not installed for the ReadSeeker body")
	}
	first, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("read attempt 1: %v", err)
	}
	if string(first) != payload {
		t.Fatalf("attempt 1 body = %q, want %q", first, payload)
	}
	if err := resetBody(req); err != nil {
		t.Fatalf("resetBody: %v", err)
	}
	second, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("read attempt 2: %v", err)
	}
	if string(second) != payload {
		t.Fatalf("attempt 2 body = %q, want %q", second, payload)
	}
}

// TestRetryingRoundTripper_ReadSeekerBodyReplaysWithoutBuffering replays an
// oversized-for-cap seeker body across a retry without buffering it.
func TestRetryingRoundTripper_ReadSeekerBodyReplaysWithoutBuffering(t *testing.T) {
	const payload = "streaming-seeker-payload"
	var mu sync.Mutex
	var bodies []string
	inner := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		bodies = append(bodies, string(raw))
		status := http.StatusOK
		if len(bodies) == 1 {
			status = http.StatusInternalServerError
		}
		mu.Unlock()
		return &http.Response{
			StatusCode: status,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("resp")),
			Request:    req,
		}, nil
	})
	rt := &retryingRoundTripper{
		inner:       inner,
		cfg:         &RetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond},
		logger:      NoopLogger(),
		maxBodySize: 4, // tiny cap: only passes if the seeker is not buffered
	}
	req := httptest.NewRequest(http.MethodPut, "http://example.com/x", nil)
	req.Body = &seekReplayBody{Reader: bytes.NewReader([]byte(payload))}
	req.GetBody = nil

	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() err = %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("StatusCode = %d, want 200", resp.StatusCode)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 || bodies[0] != payload || bodies[1] != payload {
		t.Fatalf("bodies = %q, want payload replayed on both attempts", bodies)
	}
}

// TestClientDo_ReadSeekerRequestBodyReplaysWithoutBuffering covers the
// buildRequest wiring: a Client Request.Body implementing io.ReadSeeker gets a
// seek-based GetBody even though http.NewRequest wraps arbitrary readers.
func TestClientDo_ReadSeekerRequestBodyReplaysWithoutBuffering(t *testing.T) {
	const payload = "streaming-seeker-payload"
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		attempt := len(bodies)
		mu.Unlock()
		if attempt == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("no"))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, None{},
		WithRetry(&RetryConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}),
		WithMaxBodySize(4), // tiny response cap; "ok" fits, seeker must not be buffered
	)
	resp, err := c.Do(context.Background(), &Request{
		Method: http.MethodPut,
		Path:   "/upload",
		Body:   &seekReplayBody{Reader: bytes.NewReader([]byte(payload))},
	})
	if err != nil {
		t.Fatalf("Do() err = %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("StatusCode = %d, want 200", resp.StatusCode)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 || bodies[0] != payload || bodies[1] != payload {
		t.Fatalf("bodies = %q, want payload replayed on both attempts", bodies)
	}
}
