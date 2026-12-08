// Package otel adapts the go-git-platform transport observation surface to
// OpenTelemetry. It lives in its own module so the root SDK stays free of
// OpenTelemetry dependencies: consumers that already run an OTel pipeline
// import this package; everyone else keeps the dependency-free core.
//
// Wiring (the hook observes every HTTP exchange, including requests made by
// wrapped third-party platform SDKs):
//
//	mp := sdkmetric.NewMeterProvider(...)
//	rec, err := otel.NewRecorder(mp.Meter("go-git-platform"))
//	if err != nil { ... }
//	cfg := provider.Config{
//	    // ...
//	    Hooks: &provider.Hooks{
//	        Response: []provider.ResponseHook{rec.Hook()},
//	    },
//	}
//
// The recorder emits three instruments:
//
//	git_platform.http.client.requests  counter   {request}
//	git_platform.http.client.duration  histogram s
//	git_platform.http.client.failures  counter   {failure}
//
// Paths are reduced to a low-cardinality template by transport/metrics'
// classifer (repo names are kept; numeric/hex identifiers collapse to {id}).
package otel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"

	"github.com/yi-nology/go-git-platform/transport"
	"github.com/yi-nology/go-git-platform/transport/metrics"
)

// Default instrument names. They are stable API for dashboards and alerts.
const (
	InstrumentRequests = "git_platform.http.client.requests"
	InstrumentDuration = "git_platform.http.client.duration"
	InstrumentFailures = "git_platform.http.client.failures"
)

// Recorder implements transport/metrics.Recorder over an OpenTelemetry meter.
// It is safe for concurrent use.
type Recorder struct {
	requests otelmetric.Int64Counter
	duration otelmetric.Float64Histogram
	failures otelmetric.Int64Counter
	classify func(*http.Request) string
}

// Option configures a Recorder.
type Option func(*config)

type config struct {
	classify func(*http.Request) string
}

// WithClassifier overrides the request-path label. The default is
// transport/metrics.ClassifyPath. Pass a custom function to collapse
// deployment-specific segments (or to keep raw paths in single-tenant
// installations).
func WithClassifier(f func(*http.Request) string) Option {
	return func(c *config) {
		if f != nil {
			c.classify = f
		}
	}
}

// NewRecorder builds the adapter. meter is usually the consumer's
// instrumentation-scope meter, e.g. mp.Meter("go-git-platform").
func NewRecorder(meter otelmetric.Meter, opts ...Option) (*Recorder, error) {
	if meter == nil {
		return nil, errors.New("otel: nil meter")
	}
	cfg := config{classify: func(req *http.Request) string {
		return metrics.ClassifyPath(req.URL.Path)
	}}
	for _, opt := range opts {
		opt(&cfg)
	}

	requests, err := meter.Int64Counter(
		InstrumentRequests,
		otelmetric.WithDescription("Completed HTTP requests to git platform APIs"),
		otelmetric.WithUnit("{request}"),
	)
	if err != nil {
		return nil, fmt.Errorf("otel: requests counter: %w", err)
	}
	duration, err := meter.Float64Histogram(
		InstrumentDuration,
		otelmetric.WithDescription("End-to-end duration of git platform API requests (including retries)"),
		otelmetric.WithUnit("s"),
	)
	if err != nil {
		return nil, fmt.Errorf("otel: duration histogram: %w", err)
	}
	failures, err := meter.Int64Counter(
		InstrumentFailures,
		otelmetric.WithDescription("Failed git platform API requests (network error, 4xx or 5xx)"),
		otelmetric.WithUnit("{failure}"),
	)
	if err != nil {
		return nil, fmt.Errorf("otel: failures counter: %w", err)
	}
	return &Recorder{
		requests: requests,
		duration: duration,
		failures: failures,
		classify: cfg.classify,
	}, nil
}

// Hook returns the transport response hook that feeds this recorder. Mount
// it on provider.Config.Hooks (or transport.Hooks).
func (r *Recorder) Hook() transport.ResponseHook {
	return metrics.ResponseHook(r, r.classify)
}

// ObserveRequest implements transport/metrics.Recorder.
func (r *Recorder) ObserveRequest(method, path string, status int, elapsed time.Duration, err error) {
	// The request context may already be canceled; observation must still be
	// recorded. OTel's synchronous instruments are non-blocking.
	ctx := context.Background()

	base := []attribute.KeyValue{
		attribute.String("http.request.method", method),
		attribute.String("url.template", path),
	}
	r.duration.Record(ctx, elapsed.Seconds(), otelmetric.WithAttributes(base...))

	requestAttrs := append(append([]attribute.KeyValue{}, base...),
		attribute.Int("http.response.status_code", status),
		attribute.String("http.response.status_class", statusClass(status)),
	)
	r.requests.Add(ctx, 1, otelmetric.WithAttributes(requestAttrs...))

	if status == 0 || status >= 400 || err != nil {
		failureAttrs := append(append([]attribute.KeyValue{}, base...),
			attribute.String("error.type", errorType(err, status)),
		)
		r.failures.Add(ctx, 1, otelmetric.WithAttributes(failureAttrs...))
	}
}

// statusClass maps an HTTP status onto the bounded 1xx..5xx vocabulary;
// status 0 means the exchange failed before a response.
func statusClass(status int) string {
	switch {
	case status >= 100 && status <= 599:
		return fmt.Sprintf("%dxx", status/100)
	default:
		return "error"
	}
}

// errorType is a small, bounded classification for alerts: cancellation,
// timeout, network, HTTP 4xx/5xx or a generic error.
func errorType(err error, status int) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	switch {
	case err != nil:
		return "error"
	case status == 0:
		return "network"
	case status >= 500:
		return "http_5xx"
	default:
		return "http_4xx"
	}
}
