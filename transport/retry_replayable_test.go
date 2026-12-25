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

// TestRetryDo_MaxAttemptsOnePreparesReplayBody pins issue #314: a retry
// config with MaxAttempts == 1 still prepares replayable bodies so net/http
// keeps following 307/308 for a request body (the #284 skip made GetBody nil
// and surfaced the redirect to the caller).
func TestRetryDo_MaxAttemptsOnePreparesReplayBody(t *testing.T) {
	const payload = "stream-payload"
	stream := &countingReadCloser{r: strings.NewReader(payload)}
	var sawGetBody bool
	fake := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		sawGetBody = req.GetBody != nil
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
	req, err := http.NewRequest(http.MethodPut, "http://example.test/upload", stream)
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
	if !sawGetBody {
		t.Error("single-attempt config must still install GetBody for a body within the replay cap")
	}
}

// TestRetryingRoundTripper_MaxAttemptsOnePreparesReplayBody is the
// RoundTripper-path counterpart of the #314 single-attempt rule.
func TestRetryingRoundTripper_MaxAttemptsOnePreparesReplayBody(t *testing.T) {
	const payload = "stream-payload"
	stream := &countingReadCloser{r: strings.NewReader(payload)}
	var sawGetBody bool
	inner := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		sawGetBody = req.GetBody != nil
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
	req, err := http.NewRequest(http.MethodPut, "http://example.test/upload", stream)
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
	if !sawGetBody {
		t.Error("single-attempt config must still install GetBody for a body within the replay cap")
	}
}

// TestEnsureReplayable_OverCapStreamStaysStreamable pins the #314 contract:
// a non-seekable stream larger than the cap is neither failed nor buffered
// beyond cap+1; the consumed prefix is handed back so the full stream still
// reaches the wire, GetBody stays nil and replayable is false (issue #284's
// bound stays: at most cap+1 bytes are read ahead).
func TestEnsureReplayable_OverCapStreamStaysStreamable(t *testing.T) {
	payload := strings.Repeat("x", 64)
	stream := &countingReadCloser{r: strings.NewReader(payload)}
	req, err := http.NewRequest(http.MethodPut, "http://example.test/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Body = stream
	req.GetBody = nil

	replayable, err := ensureReplayable(req, 16)
	if err != nil {
		t.Fatalf("ensureReplayable() err = %v, want nil (over-cap stream must not fail)", err)
	}
	if replayable {
		t.Fatal("replayable = true, want false for an over-cap non-seekable stream")
	}
	if req.GetBody != nil {
		t.Fatal("GetBody must stay nil for an over-cap non-seekable stream")
	}
	if got := stream.read.Load(); got > 17 {
		t.Errorf("read %d bytes ahead, want at most cap+1 (17)", got)
	}
	raw, readErr := io.ReadAll(req.Body)
	if readErr != nil {
		t.Fatalf("read streamed body: %v", readErr)
	}
	if string(raw) != payload {
		t.Fatalf("streamed body length = %d, want full original payload (%d bytes)", len(raw), len(payload))
	}
	if closeErr := req.Body.Close(); closeErr != nil {
		t.Fatalf("Close() = %v, want nil", closeErr)
	}
}

// TestRetryDo_OverCapStreamingBodyStreamsOnceWithWarning exercises the #314
// over-cap path through RetryConfig.Do: the upload streams in full, the retry
// budget is collapsed to a single attempt, the received 5xx is returned and
// exactly one warning is logged.
func TestRetryDo_OverCapStreamingBodyStreamsOnceWithWarning(t *testing.T) {
	payload := strings.Repeat("x", 64)
	stream := &countingReadCloser{r: strings.NewReader(payload)}
	var requests atomic.Int32
	var received atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		n, _ := io.Copy(io.Discard, r.Body)
		received.Add(n)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("busy"))
	}))
	defer srv.Close()

	var warnings atomic.Int32
	var warnMsg atomic.Value
	logger := LoggerFunc{WarnFunc: func(msg string, _ ...any) {
		warnings.Add(1)
		warnMsg.Store(msg)
	}}

	req, err := http.NewRequest(http.MethodPut, srv.URL+"/upload", stream)
	if err != nil {
		t.Fatal(err)
	}
	if req.GetBody != nil {
		t.Fatal("setup: arbitrary io.Reader should start with nil GetBody")
	}
	rc := &RetryConfig{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}
	resp, body, err := rc.Do(context.Background(), srv.Client(), req, logger, 16)
	if err != nil {
		t.Fatalf("Do() err = %v, want the received 500 response instead of a hard failure", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("StatusCode = %d, want 500", resp.StatusCode)
	}
	if string(body) != "busy" {
		t.Errorf("buffered body = %q, want busy", body)
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("server requests = %d, want exactly 1 (over-cap body runs single-attempt)", got)
	}
	if got := received.Load(); got != int64(len(payload)) {
		t.Errorf("server received %d bytes, want %d (stream must not be truncated)", got, len(payload))
	}
	if req.GetBody != nil {
		t.Error("GetBody must stay nil for an over-cap non-seekable stream")
	}
	if got := warnings.Load(); got != 1 {
		t.Errorf("warnings = %d, want 1", got)
	}
	if msg, _ := warnMsg.Load().(string); !strings.Contains(msg, "replay buffer") {
		t.Errorf("warning = %q, want it to mention the replay buffer", msg)
	}
}

// TestRetryDo_OverCapStreamingBodyNotRetriedOnNetworkError pins the no-replay
// guard on network errors too: a drained over-cap stream must get exactly one
// attempt even for an idempotent method.
func TestRetryDo_OverCapStreamingBodyNotRetriedOnNetworkError(t *testing.T) {
	payload := strings.Repeat("y", 64)
	stream := &countingReadCloser{r: strings.NewReader(payload)}
	var calls atomic.Int32
	var received atomic.Int64
	fake := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		n, _ := io.Copy(io.Discard, req.Body)
		received.Add(n)
		return nil, io.ErrUnexpectedEOF
	})
	req, err := http.NewRequest(http.MethodPut, "http://example.test/upload", stream)
	if err != nil {
		t.Fatal(err)
	}
	rc := &RetryConfig{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond}
	_, _, err = rc.Do(context.Background(), &http.Client{Transport: fake}, req, NoopLogger(), 16)
	if err == nil || !strings.Contains(err.Error(), io.ErrUnexpectedEOF.Error()) {
		t.Fatalf("Do() err = %v, want io.ErrUnexpectedEOF surfaced", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("attempts = %d, want exactly 1 (non-replayable body must not be retried)", got)
	}
	if got := received.Load(); got != int64(len(payload)) {
		t.Errorf("received %d bytes, want %d", got, len(payload))
	}
}

// TestRetryingRoundTripper_OverCapStreamingBodyStreamsOnce is the
// RoundTripper-path counterpart: the stream is sent once, the inner transport
// is invoked exactly once even on a retryable 5xx, and one warning is logged.
func TestRetryingRoundTripper_OverCapStreamingBodyStreamsOnce(t *testing.T) {
	payload := strings.Repeat("x", 64)
	stream := &countingReadCloser{r: strings.NewReader(payload)}
	var calls atomic.Int32
	var received atomic.Int64
	inner := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		n, _ := io.Copy(io.Discard, req.Body)
		received.Add(n)
		return &http.Response{
			StatusCode: http.StatusInternalServerError,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("busy")),
			Request:    req,
		}, nil
	})
	var warnings atomic.Int32
	rt := &retryingRoundTripper{
		inner:       inner,
		cfg:         &RetryConfig{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond},
		logger:      LoggerFunc{WarnFunc: func(string, ...any) { warnings.Add(1) }},
		maxBodySize: 16,
	}
	req, err := http.NewRequest(http.MethodPut, "http://example.test/upload", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Body = stream
	req.GetBody = nil
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() err = %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("StatusCode = %d, want 500", resp.StatusCode)
	}
	raw, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		t.Fatalf("read response body: %v", readErr)
	}
	if string(raw) != "busy" {
		t.Errorf("response body = %q, want busy", raw)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("inner calls = %d, want exactly 1", got)
	}
	if got := received.Load(); got != int64(len(payload)) {
		t.Errorf("inner received %d bytes, want %d", got, len(payload))
	}
	if req.GetBody != nil {
		t.Error("GetBody must stay nil for an over-cap non-seekable stream")
	}
	if got := warnings.Load(); got != 1 {
		t.Errorf("warnings = %d, want 1", got)
	}
}

// lazyStreamBody yields n bytes without materializing the payload; used to
// prove a >DefaultMaxBodySize non-seekable upload still goes through.
type lazyStreamBody struct {
	remaining int64
}

func (b *lazyStreamBody) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if int64(n) > b.remaining {
		n = int(b.remaining)
	}
	for i := 0; i < n; i++ {
		p[i] = 'x'
	}
	b.remaining -= int64(n)
	return n, nil
}

func (b *lazyStreamBody) Close() error { return nil }

// TestRetryDo_OverDefaultCapStreamUploadSucceeds pins the v1.20.0 regression
// from issue #314: with the default retry config (MaxAttempts 3) a streaming
// upload larger than DefaultMaxBodySize (10 MiB) is streamed as-is instead of
// failing with a replay-buffer error.
func TestRetryDo_OverDefaultCapStreamUploadSucceeds(t *testing.T) {
	const size = DefaultMaxBodySize + 1
	var received atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		received.Store(n)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	req, err := http.NewRequest(http.MethodPut, srv.URL+"/upload", &lazyStreamBody{remaining: size})
	if err != nil {
		t.Fatal(err)
	}
	if req.GetBody != nil {
		t.Fatal("setup: lazyStreamBody should start with nil GetBody")
	}
	rc := DefaultRetryConfig()
	resp, body, err := rc.Do(context.Background(), srv.Client(), req, NoopLogger(), 0)
	if err != nil {
		t.Fatalf("Do() err = %v, want nil (a >10MiB stream must stream as-is)", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("StatusCode = %d, want 200", resp.StatusCode)
	}
	if string(body) != "ok" {
		t.Errorf("buffered body = %q, want ok", body)
	}
	if got := received.Load(); got != size {
		t.Errorf("server received %d bytes, want %d", got, size)
	}
	if req.GetBody != nil {
		t.Error("GetBody must stay nil for an over-cap non-seekable stream")
	}
}

// TestRetryDo_MaxAttemptsOneFollowsRedirectWithBody pins the other half of
// issue #314: a single-attempt retry config still follows 307/308 for a
// request body because ensureReplayable installs GetBody.
func TestRetryDo_MaxAttemptsOneFollowsRedirectWithBody(t *testing.T) {
	const payload = "redirect-body-payload"
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		for _, tc := range []struct {
			name string
			body func() io.ReadCloser
		}{
			{"seekable", func() io.ReadCloser {
				return &seekReplayBody{Reader: bytes.NewReader([]byte(payload))}
			}},
			{"buffered within cap", func() io.ReadCloser {
				return &countingReadCloser{r: strings.NewReader(payload)}
			}},
		} {
			t.Run(http.StatusText(status)+"/"+tc.name, func(t *testing.T) {
				var mu sync.Mutex
				var finals []string
				mux := http.NewServeMux()
				mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, "/final", status)
				})
				mux.HandleFunc("/final", func(w http.ResponseWriter, r *http.Request) {
					raw, _ := io.ReadAll(r.Body)
					mu.Lock()
					finals = append(finals, string(raw))
					mu.Unlock()
					_, _ = w.Write([]byte("done"))
				})
				srv := httptest.NewServer(mux)
				defer srv.Close()

				req, err := http.NewRequest(http.MethodPut, srv.URL+"/upload", nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Body = tc.body()
				req.GetBody = nil

				rc := &RetryConfig{MaxAttempts: 1}
				resp, body, err := rc.Do(context.Background(), srv.Client(), req, NoopLogger(), 1<<20)
				if err != nil {
					t.Fatalf("Do() err = %v", err)
				}
				defer resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("StatusCode = %d, want 200 (redirect was not followed)", resp.StatusCode)
				}
				if string(body) != "done" {
					t.Errorf("body = %q, want done", body)
				}
				mu.Lock()
				defer mu.Unlock()
				if len(finals) != 1 || finals[0] != payload {
					t.Fatalf("redirect target bodies = %q, want %q", finals, payload)
				}
			})
		}
	}
}

// TestRetryingRoundTripper_MaxAttemptsOneFollowsRedirectWithBody covers the
// same #314 redirect guarantee on the RoundTripper path used by SDK clients.
func TestRetryingRoundTripper_MaxAttemptsOneFollowsRedirectWithBody(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			const payload = "roundtripper-redirect-body"
			var mu sync.Mutex
			var finals []string
			mux := http.NewServeMux()
			mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/final", status)
			})
			mux.HandleFunc("/final", func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				mu.Lock()
				finals = append(finals, string(raw))
				mu.Unlock()
				_, _ = w.Write([]byte("done"))
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()

			c := NewClient(srv.URL, nil,
				WithRetry(&RetryConfig{MaxAttempts: 1}),
				WithMaxBodySize(1<<20),
			)
			httpCli := &http.Client{Transport: c.NewRetryingRoundTripper()}
			req, err := http.NewRequest(http.MethodPut, srv.URL+"/upload",
				&countingReadCloser{r: strings.NewReader(payload)})
			if err != nil {
				t.Fatal(err)
			}
			if req.GetBody != nil {
				t.Fatal("setup: arbitrary io.Reader should start with nil GetBody")
			}
			resp, err := httpCli.Do(req)
			if err != nil {
				t.Fatalf("httpClient.Do() err = %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("StatusCode = %d, want 200 (redirect was not followed)", resp.StatusCode)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(finals) != 1 || finals[0] != payload {
				t.Fatalf("redirect target bodies = %q, want %q", finals, payload)
			}
		})
	}
}

// TestRetryDo_MaxAttemptsOneOverCapRedirectNotFollowed pins the documented
// trade-off: a non-seekable over-cap body has no GetBody, so a 307/308
// redirect response is surfaced (the upload itself still succeeds).
func TestRetryDo_MaxAttemptsOneOverCapRedirectNotFollowed(t *testing.T) {
	const payload = "over-cap-redirect-body"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/final", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()

	req, err := http.NewRequest(http.MethodPut, srv.URL+"/upload", &countingReadCloser{r: strings.NewReader(payload)})
	if err != nil {
		t.Fatal(err)
	}
	rc := &RetryConfig{MaxAttempts: 1}
	resp, _, err := rc.Do(context.Background(), srv.Client(), req, NoopLogger(), 8)
	if err != nil {
		t.Fatalf("Do() err = %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("StatusCode = %d, want 307 (no GetBody for an over-cap stream)", resp.StatusCode)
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

	replayable, err := ensureReplayable(req, 4)
	if err != nil {
		t.Fatalf("ensureReplayable() on ReadSeeker err = %v, want nil (must not buffer)", err)
	}
	if !replayable {
		t.Fatal("ensureReplayable() replayable = false, want true for a ReadSeeker")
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
