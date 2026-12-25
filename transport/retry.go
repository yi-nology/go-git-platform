package transport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"time"

	"github.com/oekit/concurrency/retry"
	"github.com/oekit/concurrency/retry/httpx"
	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/httpjson"
)

// RetryConfig controls exponential-backoff retry on transient HTTP failures.
//
// A request is retried when the response status is in {429, 5xx} or matches
// one of the Statuses entries, plus the header-aware rate-limit 403 case
// (see canRetryResponse). The delay between attempts is
//
//	delay = min(BaseDelay * 2^(attempt-1), MaxDelay) * jitter
//
// where jitter is uniform in [d, d*1.25) — multiplicative, single-sided
// upward (upstream concurrency/retry's ratio-jitter contract; the retry
// engine is upstream retry.DoValue since v1.14.0, so backoff sequence,
// MaxDelay cap, hint priority and ctx handling have exactly one
// implementation). A Retry-After header on the response, if present and
// parseable, takes precedence over the calculated delay — the hint replaces
// the delay, is clamped to MaxDelay so a hostile header cannot suspend the
// caller for an unbounded time, and never receives jitter (a server hint is
// a direct instruction for its rate-limit window).
//
// Retries are method-aware. Only idempotent methods
// {GET, HEAD, PUT, DELETE, OPTIONS, TRACE} are retried on retryable statuses or
// ambiguous network errors. A non-idempotent request (e.g. POST) that already
// reached the server must not be replayed: a 502 after a successful create
// would duplicate the resource. Non-idempotent requests are therefore only
// retried when the error proves the request never went out on the wire (DNS
// resolution or dial failure). Set RetryWrite to opt in to status-based
// retries for writes.
type RetryConfig struct {
	// MaxAttempts is the total number of attempts (including the first).
	// <= 0 disables retry.
	MaxAttempts int
	// BaseDelay is the initial backoff delay. Defaults to 500ms when <= 0.
	BaseDelay time.Duration
	// MaxDelay caps the backoff delay. Defaults to 30s when <= 0. It also
	// caps any Retry-After header sent by the server.
	MaxDelay time.Duration
	// Statuses lists extra status codes that should trigger a retry, in
	// addition to the default 429 and 5xx.
	Statuses []int
	// RetryWrite re-enables status-based retries for non-idempotent methods
	// (POST, PATCH, ...). It is false by default because replaying a write
	// after "executed but failed" (e.g. 502 on resource creation) can
	// duplicate server-side effects. Set it only when the target APIs are
	// known to deduplicate writes or tolerate duplicates.
	RetryWrite bool
}

// DefaultRetryConfig returns a sane default: 3 attempts, 500ms base, 30s cap.
func DefaultRetryConfig() RetryConfig {
	return RetryConfig{
		MaxAttempts: 3,
		BaseDelay:   500 * time.Millisecond,
		MaxDelay:    30 * time.Second,
	}
}

// requestNotSent reports whether err proves the request never reached the
// network. DNS resolution and dialing both happen before any request bytes
// are written, so failures there cannot have executed the operation
// server-side, and a replay is safe even for non-idempotent requests.
func requestNotSent(err error) bool {
	if err == nil {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var opErr *net.OpError
	return errors.As(err, &opErr) && opErr.Op == "dial"
}

// methodRetryable reports whether requests with req's method are eligible for
// unconditional retries (idempotent methods, or writes when RetryWrite is on).
func (rc *RetryConfig) methodRetryable(req *http.Request) bool {
	if req == nil {
		return false
	}
	// 方法集单源（concurrency v0.43.0 retry.IdempotentMethod）：RFC 9110
	// 幂等集（GET/HEAD/OPTIONS/PUT/DELETE）+ TRACE 重放安全门。本地不再
	// 持有第二份 map——增删方法只改上游一处（#129 跨实例重放教训）。
	return retry.IdempotentMethod(req.Method) || rc.RetryWrite
}

// canRetryStatus reports whether a received response with the given status
// may trigger a retry for req. Both the status and the method must qualify:
// ShouldRetry alone is not sufficient, because a non-idempotent request that
// was already executed (it produced a response) must not be replayed.
func (rc *RetryConfig) canRetryStatus(req *http.Request, status int) bool {
	if !rc.ShouldRetry(status) {
		return false
	}
	return rc.methodRetryable(req)
}

// canRetryResponse reports whether a received response may trigger a retry
// for req. It extends canRetryStatus with the header-aware rate-limit case
// (isRateLimitedStatus — GitHub answers primary limits with 403 +
// X-RateLimit-Remaining: 0 and secondary limits with 403 + Retry-After);
// the method idempotency gate still applies, so a POST carrying rate-limit
// headers is not replayed any more than a plain 429 POST would be. A bare
// 403 is an authorization failure and never retries. Call sites that only
// know the status code (not the headers) must keep using canRetryStatus.
func (rc *RetryConfig) canRetryResponse(req *http.Request, resp *http.Response) bool {
	if resp == nil {
		return false
	}
	if rc.canRetryStatus(req, resp.StatusCode) {
		return true
	}
	return isRateLimitedStatus(resp.StatusCode, resp.Header) && rc.methodRetryable(req)
}

// canRetryNetworkError reports whether a transport-level error may trigger a
// retry for req. Idempotent methods (or writes with RetryWrite) always retry;
// non-idempotent methods retry only when the error proves the request was
// never sent (DNS/dial failure), so the operation cannot have run remotely.
func (rc *RetryConfig) canRetryNetworkError(req *http.Request, err error) bool {
	if rc.methodRetryable(req) {
		return true
	}
	return requestNotSent(err)
}

// ShouldRetry reports whether the given status code should trigger a retry.
// This is the status-only predicate; call sites that know the request must
// additionally gate on the method via canRetryStatus. The 429/5xx core is
// delegated to httpx.Retryable (oekit/concurrency#15); Rate-limited 403s are
// deliberately absent here — they depend on response headers and are handled
// by canRetryResponse, keeping this exported signature status-only.
func (rc *RetryConfig) ShouldRetry(status int) bool {
	if httpx.Retryable(status) {
		return true
	}
	for _, s := range rc.Statuses {
		if s == status {
			return true
		}
	}
	return false
}

// resolvedMaxDelay returns the effective backoff cap: MaxDelay, or the 30s
// default when unset or non-positive.
func (rc *RetryConfig) resolvedMaxDelay() time.Duration {
	if rc.MaxDelay <= 0 {
		return 30 * time.Second
	}
	return rc.MaxDelay
}

// baseDelay returns the effective backoff base: BaseDelay, or the 500ms
// default when unset or non-positive.
func (rc *RetryConfig) baseDelay() time.Duration {
	if rc.BaseDelay <= 0 {
		return 500 * time.Millisecond
	}
	return rc.BaseDelay
}

// parseRetryAfter parses a Retry-After header value per RFC 9110 §10.2.3:
// either a non-negative integer number of seconds or an HTTP-date. It returns
// the delay measured from now and whether the value was parseable.
func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	// 委托 oekit pkg/httpjson.ParseRetryAfter（全矩阵唯一规范实现；
	// concurrency v0.53.0 删除了 retry/httpx 的兼容薄转发）：RFC 7231
	// 双形态（delay-seconds + HTTP-date 三格式序），负秒数不可解析、过去
	// 时刻钳 0、OWS 修剪（较手写版改进）。
	return httpjson.ParseRetryAfter(v, now)
}

// Backoff returns the delay to wait before the given attempt (1-indexed, so
// Backoff(1) is the delay before the first retry). The Retry-After header on
// resp, if set and parseable, takes precedence — the hint replaces the
// computed delay, is clamped to the resolved MaxDelay so an unbounded
// server-provided delay cannot hang the caller, and carries no jitter. The
// computed path is exponential with single-sided upward ratio jitter
// ([d, d*1.25) — upstream concurrency/retry's ratio-jitter contract, the
// same sequence the retry engine runs).
func (rc *RetryConfig) Backoff(attempt int, resp *http.Response) time.Duration {
	maxd := rc.resolvedMaxDelay()
	if resp != nil && resp.Header != nil {
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			if d, ok := parseRetryAfter(ra, time.Now()); ok {
				return min(d, maxd)
			}
		}
	}

	base := rc.baseDelay()
	exp := math.Pow(2, float64(attempt-1))
	delay := time.Duration(float64(base) * exp)
	if delay > maxd || delay < 0 {
		delay = maxd
	}
	// Ratio jitter, single-sided upward: [d, d*1.25) — mirrors the upstream
	// retry engine's JitterRatio=0.25 so this exported preview and the loop
	// agree on the delay distribution.
	jitter := 1 + rand.Float64()*0.25
	return time.Duration(float64(delay) * jitter)
}

// ensureReplayable makes req's body replayable across retry attempts and
// 307/308 redirects, returning whether the body ended up replayable:
//   - a body that already has GetBody is left untouched;
//   - an io.ReadSeeker body is rewound via GetBody without ever being
//     materialized in memory (streaming contract preserved);
//   - any other streaming body is buffered once, bounded by maxBytes
//     (falling back to DefaultMaxBodySize when maxBytes <= 0); within the
//     cap GetBody is installed so retries and redirects can replay it
//     (issue #284 keeps the buffer bound and the ReadSeeker path unbuffered);
//   - a non-seekable stream larger than maxBytes is neither failed nor
//     buffered further: the already-read cap+1 prefix is prepended back so
//     the request streams as-is, GetBody stays nil and false is returned.
//     Callers log one warning and the retry loop grants that request a
//     single attempt (a drained stream would otherwise replay as an empty
//     body, issue #314).
//
// Requests without a body are left untouched. Both retry adapters
// (RetryConfig.Do and retryingRoundTripper) run this whenever a retry config
// with positive MaxAttempts is active — including MaxAttempts == 1, because
// net/http needs GetBody to follow 307/308 for a request body.
func ensureReplayable(req *http.Request, maxBytes int64) (bool, error) {
	if req.Body == nil || req.Body == http.NoBody || req.GetBody != nil {
		return true, nil
	}
	if rs, ok := req.Body.(io.ReadSeeker); ok {
		if err := installSeekReplay(req, rs); err == nil {
			return true, nil
		}
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBodySize
	}
	limit := maxBytes
	if maxBytes < 1<<63-1 {
		limit = maxBytes + 1
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, limit))
	if err != nil {
		return false, err
	}
	if int64(len(raw)) > maxBytes {
		// Over the replay cap: keep the upload streamable instead of failing
		// it. Re-attach the consumed prefix ahead of the untouched remainder,
		// leave GetBody nil, and let the caller disable retries for it (#314).
		req.Body = &prefixedReadCloser{
			Reader: io.MultiReader(bytes.NewReader(raw), req.Body),
			closer: req.Body,
		}
		return false, nil
	}
	_ = req.Body.Close()
	req.Body = io.NopCloser(bytes.NewReader(raw))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	return true, nil
}

// prefixedReadCloser streams an already-consumed prefix ahead of the
// underlying body and forwards Close to it. Used by ensureReplayable when a
// non-seekable stream exceeds the replay buffer: the speculative cap+1 read
// is handed back so the original stream continues without loss or extra
// buffering.
type prefixedReadCloser struct {
	io.Reader
	closer io.Closer
}

// Close closes the underlying body.
func (p *prefixedReadCloser) Close() error {
	if p.closer == nil {
		return nil
	}
	return p.closer.Close()
}

// requestBodyReplayable reports whether req's body can be re-sent: a request
// without a body is trivially replayable, and a request with a body needs
// GetBody (installed by ensureReplayable, http.NewRequest, or the caller).
func requestBodyReplayable(req *http.Request) bool {
	if req == nil || req.Body == nil || req.Body == http.NoBody {
		return true
	}
	return req.GetBody != nil
}

// warnReplayDisabled emits the single warning for a request whose body
// exceeded the replay buffer and therefore runs with retries disabled.
func warnReplayDisabled(logger Logger, req *http.Request, maxBodySize int64) {
	if logger == nil || req == nil {
		return
	}
	limit := maxBodySize
	if limit <= 0 {
		limit = DefaultMaxBodySize
	}
	logger.Warn("transport retry: request body exceeds replay buffer; sending once without retries",
		"method", req.Method,
		"url", requestURLForLog(req),
		"limit", limit,
	)
}

// installSeekReplay wires req.GetBody to rewind rs to its current offset so a
// streaming io.ReadSeeker can be replayed across retries without buffering.
// Close is a no-op (io.NopCloser), matching http.NewRequest's treatment of
// caller-owned readers so a rewind remains possible after an attempt finishes.
func installSeekReplay(req *http.Request, rs io.ReadSeeker) error {
	start, err := rs.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	req.Body = io.NopCloser(rs)
	req.GetBody = func() (io.ReadCloser, error) {
		if _, err := rs.Seek(start, io.SeekStart); err != nil {
			return nil, err
		}
		return io.NopCloser(rs), nil
	}
	return nil
}

// resetBody rewinds req's body for the next attempt via the GetBody hook
// installed by ensureReplayable (or by http.NewRequest for in-memory bodies).
func resetBody(req *http.Request) error {
	if req.GetBody == nil {
		return nil
	}
	body, err := req.GetBody()
	if err != nil {
		return err
	}
	req.Body = body
	return nil
}

// retryMarker carries one attempt's outcome through retry.DoValue's error
// channel so the upstream engine (the single owner of the backoff sequence,
// hint priority, MaxDelay cap, jitter and ctx handling) can drive the loop:
//
//   - network marker: the attempt failed at transport level (err sanitized);
//     Retryable consults canRetryNetworkError, DelayHint has no hint.
//   - response marker: a response arrived and classify judged it retryable;
//     it carries the response for Retry-After hint extraction and the final
//     "budget exhausted, hand back the response" contract.
//
// A marker with stop=true is final: Retryable answers false and upstream
// hands the error straight back.
type retryMarker struct {
	resp   *http.Response
	body   []byte
	netErr error
	cause  error
	stop   bool
	reason string
}

func (m *retryMarker) Error() string {
	if m.stop {
		if m.cause != nil {
			if m.reason != "" {
				return "transport: " + m.reason + ": " + m.cause.Error()
			}
			return m.cause.Error()
		}
		return "transport: " + m.reason
	}
	if m.netErr != nil {
		return "transport: retryable network outcome"
	}
	return "transport: retryable response outcome"
}

// Unwrap preserves the original cause chain (e.g. io.ErrUnexpectedEOF from a
// body read failure) for errors.Is/As callers instead of flattening it into
// the marker's text (issue #285).
func (m *retryMarker) Unwrap() error {
	if m.cause != nil {
		return m.cause
	}
	return m.netErr
}

// attemptResult is the successful (final) shape fn returns to DoValue.
type attemptResult struct {
	resp *http.Response
	body []byte
}

// retryLoop is the single retry engine behind both entry points
// (RetryConfig.Do for the Client.Do path, retryingRoundTripper for SDK
// wiring). attempt issues one attempt; classify consumes the response — it
// decides retryability, captures the body the engine should keep for a
// possible replay, and leaves the response in its final shape for the caller
// when retryable is false.
//
// The engine itself is upstream retry.DoValue (concurrency v0.46+): backoff
// sequence, DelayHint priority (Retry-After replaces the delay, capped by
// MaxDelay, jitter-free), ratio jitter, the Retryable gate and ctx
// cancellation all have exactly one implementation there. This adapter owns
// the HTTP-specific concerns upstream cannot know: body replay (GetBody
// rewind), the idempotency/network-error gates, URL sanitization, per-attempt
// logging, and the "a received response is not a transport error" exhaustion
// contract.
//
// Return contract: a nil error with a non-nil resp means "final upstream
// response, body in the shape classify left it"; a non-nil error means no
// usable response. Context cancellation during backoff closes the last
// response body and returns ctx.Err().
func (rc *RetryConfig) retryLoop(
	ctx context.Context,
	req *http.Request,
	logger Logger,
	attempt func() (*http.Response, error),
	classify func(*http.Response) (*http.Response, []byte, bool, error),
) (*http.Response, []byte, error) {
	// Nil ctx means "use the request's own context" (issue #315; the #282
	// nil-interface guard stays): the retry path calls ctx.Err() after
	// exhaustion, so a nil ctx must never be dereferenced.
	if ctx == nil {
		if req != nil {
			ctx = req.Context()
		} else {
			ctx = context.Background()
		}
	}
	// 外部调用方（导出的 RetryConfig.Do）可能传 nil Logger——仓内全传
	// NoopLogger，但导出边界与兄弟面（Client.log/Hooks）一致做 nil 安全。
	if logger == nil {
		logger = NoopLogger()
	}
	// A request whose body is not replayable gets exactly one attempt: a
	// retry would re-send the drained stream as an empty body (issue #314).
	// Both retry adapters prepare replayable bodies before entering the loop;
	// a non-seekable stream over the replay cap stays non-replayable by
	// design. Its first outcome is final, so no retry warning is logged.
	attempts := rc.MaxAttempts
	singleAttemptOnly := false
	if !requestBodyReplayable(req) {
		attempts = 1
		singleAttemptOnly = rc.MaxAttempts > 1
	}
	var lastResp *http.Response

	res, err := retry.DoValue(ctx, retry.Config{
		Attempts:    attempts,
		Delay:       rc.baseDelay(),
		Exponential: true,
		MaxDelay:    rc.resolvedMaxDelay(),
		JitterRatio: retryJitterRatio,
		DelayHint: func(e error) (time.Duration, bool) {
			m, ok := e.(*retryMarker)
			if !ok || m.resp == nil || m.resp.Header == nil {
				return 0, false
			}
			if ra := m.resp.Header.Get("Retry-After"); ra != "" {
				return httpjson.ParseRetryAfter(ra, time.Now())
			}
			return 0, false
		},
		Retryable: func(e error) bool {
			m, ok := e.(*retryMarker)
			return ok && !m.stop
		},
	}, func(attemptN int) (*attemptResult, error) {
		if attemptN > 1 {
			if err := resetBody(req); err != nil {
				return nil, &retryMarker{stop: true, cause: err, reason: "body rewind failed"}
			}
		}
		resp, aerr := attempt()
		if aerr != nil {
			// The attempt is frequently client.Do, whose *url.Error embeds
			// the raw URL (query included). Redact before logging or
			// returning: query tokens must never reach logs or error text.
			aerr = sanitizeURLError(aerr)
			if singleAttemptOnly {
				// No-replay body: the network error is final.
				return nil, &retryMarker{netErr: aerr, stop: true, reason: "no-replay body"}
			}
			logger.Warn("transport retry: network error",
				"method", req.Method,
				"url", requestURLForLog(req),
				"attempt", attemptN,
				"err", aerr,
			)
			if !rc.canRetryNetworkError(req, aerr) {
				// Non-idempotent request with an ambiguous or already-executed
				// outcome: replaying could duplicate a server-side effect.
				return nil, &retryMarker{netErr: aerr, stop: true, reason: "no-retry network outcome"}
			}
			return nil, &retryMarker{netErr: aerr}
		}
		out, body, retryable, cerr := classify(resp)
		if cerr != nil {
			// Carry the original cause (and the response whose body read /
			// cap check failed) instead of flattening the error into text
			// (issue #285).
			return nil, &retryMarker{stop: true, resp: resp, cause: cerr, reason: "classify failed"}
		}
		lastResp = out
		if retryable && singleAttemptOnly {
			// No-replay body: a retryable status is the final response —
			// re-attach the buffered body like the exhaustion path does.
			if body != nil {
				out.Body = io.NopCloser(bytes.NewReader(body))
			}
			return &attemptResult{resp: out, body: body}, nil
		}
		if retryable {
			logger.Warn("transport retry: retryable status",
				"method", req.Method,
				"url", requestURLForLog(req),
				"status", out.StatusCode,
				"attempt", attemptN,
			)
			return nil, &retryMarker{resp: out, body: body}
		}
		return &attemptResult{resp: out, body: body}, nil
	})
	if err == nil {
		return res.resp, res.body, nil
	}
	if cErr := ctx.Err(); cErr != nil && errors.Is(err, cErr) {
		// Backoff was cut short by cancellation: mirror the legacy contract
		// — close whatever response classify left behind and surface ctx.Err.
		if lastResp != nil {
			_ = lastResp.Body.Close()
		}
		if m, ok := err.(*retryMarker); ok && m.cause != nil {
			return m.resp, nil, wrapMarkerCause(m)
		}
		return nil, nil, err
	}
	m, ok := err.(*retryMarker)
	if !ok {
		return nil, nil, err
	}
	if m.stop && m.netErr != nil {
		// No-retry network outcome: the sanitized error itself is the answer.
		return nil, nil, m.netErr
	}
	if m.stop {
		if m.cause != nil {
			// Preserve the original error chain and hand back the received
			// response where one exists (mirrors the no-retry fast path).
			return m.resp, nil, wrapMarkerCause(m)
		}
		return nil, nil, err
	}
	if m.netErr != nil {
		// Budget exhausted with no usable response ever received: the last
		// network error is the outcome.
		return nil, nil, m.netErr
	}
	// Budget exhausted after receiving responses: hand back the final
	// upstream response with its buffered body re-attached for one read —
	// a received response is not a transport error.
	if m.body != nil {
		m.resp.Body = io.NopCloser(bytes.NewReader(m.body))
	}
	return m.resp, m.body, nil
}

// wrapMarkerCause re-attaches the marker's reason prefix to its original
// cause with a %w chain so errors.Is/As reach the underlying error.
func wrapMarkerCause(m *retryMarker) error {
	if m.reason == "" {
		return m.cause
	}
	return oekiterrors.Wrap(m.cause, "transport: "+m.reason)
}

// retryJitterRatio mirrors the ratio-jitter the upstream engine applies to
// the computed backoff path: delay ∈ [d, d*(1+ratio)). The exported
// Backoff() preview uses the same constant so documentation and engine agree.
const retryJitterRatio = 0.25

// Do executes a single request through the underlying client, applying the
// configured retry policy. The response body is fully read so it can be
// replayed across attempts. The returned http.Response has a fresh body
// reader attached so the caller can read it once and then receive io.EOF.
//
// Retries respect the request method: see RetryConfig for the exact rules.
// This is the buffered-body adapter over retryLoop (the single engine shared
// with the RoundTripper path).
func (rc *RetryConfig) Do(ctx context.Context, client *http.Client, req *http.Request, logger Logger, maxBodySize int64) (*http.Response, []byte, error) {
	if req == nil {
		return nil, nil, oekiterrors.Newf("transport: nil request")
	}
	// Nil ctx means "use the request's own context" (issue #315; req.Context()
	// is never nil, and #282 still guards the nil interface). Do not overwrite
	// the request's own context in that case: request-level cancellation and
	// deadlines must stay in force.
	if ctx == nil {
		ctx = req.Context()
	} else {
		// A non-nil ctx bounds the HTTP exchange itself (attempts then carry
		// it via WithContext), not merely the backoff sleeps between attempts.
		req = req.WithContext(ctx)
	}
	if rc == nil || rc.MaxAttempts <= 0 {
		resp, err := client.Do(req)
		if err != nil {
			return nil, nil, sanitizeURLError(err)
		}
		body, readErr := readAndClose(resp, maxBodySize)
		if readErr != nil {
			return resp, body, readErr
		}
		// readAndClose closes the upstream body; re-attach the buffered copy
		// so the documented "fresh body reader" contract holds on this path
		// too (the retry paths already do this).
		resp.Body = io.NopCloser(bytes.NewReader(body))
		return resp, body, nil
	}
	// Prepare the body whenever a retry config is active — including
	// MaxAttempts == 1, where GetBody is still what lets the underlying
	// http.Client follow 307/308 for a request body (issue #314). A
	// non-seekable stream over the replay cap stays streamable with GetBody
	// nil; retryLoop then grants it a single attempt.
	replayable, err := ensureReplayable(req, maxBodySize)
	if err != nil {
		return nil, nil, err
	}
	if !replayable && rc.MaxAttempts > 1 {
		warnReplayDisabled(logger, req, maxBodySize)
	}
	return rc.retryLoop(ctx, req, logger,
		func() (*http.Response, error) { return client.Do(req) },
		func(resp *http.Response) (*http.Response, []byte, bool, error) {
			body, err := readAndClose(resp, maxBodySize)
			if err != nil {
				return nil, nil, false, err
			}
			if !rc.canRetryResponse(req, resp) {
				resp.Body = io.NopCloser(bytes.NewReader(body))
				return resp, body, false, nil
			}
			return resp, body, true, nil
		})
}
