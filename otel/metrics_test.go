package otel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func newTestRecorder(t *testing.T, opts ...Option) (*Recorder, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	rec, err := NewRecorder(provider.Meter("test"), opts...)
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	return rec, reader
}

func collect(t *testing.T, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	return rm
}

func findMetrics(t *testing.T, rm metricdata.ResourceMetrics, name string) metricdata.Metrics {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == name {
				return m
			}
		}
	}
	t.Fatalf("metric %q not found", name)
	return metricdata.Metrics{}
}

func attrsToMap(set attribute.Set) map[string]string {
	out := make(map[string]string)
	for _, kv := range set.ToSlice() {
		out[string(kv.Key)] = kv.Value.String()
	}
	return out
}

func TestRecorderEmitsRequestAndDuration(t *testing.T) {
	rec, reader := newTestRecorder(t)
	// ObserveRequest receives the already-classified path label; the
	// ResponseHook is what applies the classifier (covered separately).
	rec.ObserveRequest(http.MethodGet, "/api/v4/projects/{id}/commits/{id}", 200, 150*time.Millisecond, nil)
	rm := collect(t, reader)

	requests := findMetrics(t, rm, InstrumentRequests)
	sum, ok := requests.Data.(metricdata.Sum[int64])
	if !ok || len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 1 {
		t.Fatalf("requests data = %#v", requests.Data)
	}
	attrs := attrsToMap(sum.DataPoints[0].Attributes)
	if attrs["http.request.method"] != http.MethodGet {
		t.Errorf("method attr = %q", attrs["http.request.method"])
	}
	if attrs["url.template"] != "/api/v4/projects/{id}/commits/{id}" {
		t.Errorf("path attr = %q", attrs["url.template"])
	}
	if attrs["http.response.status_code"] != "200" || attrs["http.response.status_class"] != "2xx" {
		t.Errorf("status attrs = %v", attrs)
	}

	duration := findMetrics(t, rm, InstrumentDuration)
	hist, ok := duration.Data.(metricdata.Histogram[float64])
	if !ok || len(hist.DataPoints) != 1 {
		t.Fatalf("duration data = %#v", duration.Data)
	}
	if hist.DataPoints[0].Count != 1 || hist.DataPoints[0].Sum < 0.149 || hist.DataPoints[0].Sum > 0.151 {
		t.Errorf("duration point = %+v", hist.DataPoints[0])
	}
}

func TestRecorderRecordsFailures(t *testing.T) {
	rec, reader := newTestRecorder(t)
	rec.ObserveRequest(http.MethodGet, "/repos/o/r", 0, time.Second, context.DeadlineExceeded)
	rec.ObserveRequest(http.MethodPost, "/repos/o/r/pulls", 500, 2*time.Second, nil)
	rec.ObserveRequest(http.MethodGet, "/repos/o/r/missing", 404, 10*time.Millisecond, nil)
	rm := collect(t, reader)

	failures := findMetrics(t, rm, InstrumentFailures)
	sum, ok := failures.Data.(metricdata.Sum[int64])
	if !ok || len(sum.DataPoints) != 3 {
		t.Fatalf("failures data = %#v", failures.Data)
	}
	byType := map[string]int64{}
	for _, dp := range sum.DataPoints {
		byType[attrsToMap(dp.Attributes)["error.type"]] += dp.Value
	}
	if byType["timeout"] != 1 || byType["http_5xx"] != 1 || byType["http_4xx"] != 1 {
		t.Fatalf("failure types = %v", byType)
	}
}

func TestRecorderHookObservesExchanges(t *testing.T) {
	rec, reader := newTestRecorder(t)
	hook := rec.Hook()
	req := httptest.NewRequest(http.MethodGet, "/repos/o/r/pulls/42/files", nil)
	hook(context.Background(), req, &http.Response{StatusCode: 404}, 25*time.Millisecond, nil)
	rm := collect(t, reader)

	sum, ok := findMetrics(t, rm, InstrumentRequests).Data.(metricdata.Sum[int64])
	if !ok || len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 1 {
		t.Fatalf("hook request count = %#v", sum)
	}
	if got := attrsToMap(sum.DataPoints[0].Attributes)["url.template"]; got != "/repos/o/r/pulls/{id}/files" {
		t.Errorf("hook path = %q", got)
	}
	failures, ok := findMetrics(t, rm, InstrumentFailures).Data.(metricdata.Sum[int64])
	if !ok || len(failures.DataPoints) != 1 || failures.DataPoints[0].Value != 1 {
		t.Fatalf("hook failure count = %#v", failures)
	}
}

func TestWithClassifier(t *testing.T) {
	rec, reader := newTestRecorder(t, WithClassifier(func(*http.Request) string { return "custom-route" }))
	req := httptest.NewRequest(http.MethodPost, "/anything/123", nil)
	rec.Hook()(context.Background(), req, &http.Response{StatusCode: 201}, time.Millisecond, nil)
	rm := collect(t, reader)
	sum, ok := findMetrics(t, rm, InstrumentRequests).Data.(metricdata.Sum[int64])
	if !ok || len(sum.DataPoints) != 1 {
		t.Fatalf("requests = %#v", sum)
	}
	if got := attrsToMap(sum.DataPoints[0].Attributes)["url.template"]; got != "custom-route" {
		t.Fatalf("classifier override = %q", got)
	}
}

func TestNewRecorderNilMeter(t *testing.T) {
	if _, err := NewRecorder(nil); err == nil {
		t.Fatal("nil meter must be rejected")
	}
}

func TestStatusClass(t *testing.T) {
	for status, want := range map[int]string{
		0: "error", 99: "error", 100: "1xx", 200: "2xx", 302: "3xx", 404: "4xx", 500: "5xx", 600: "error",
	} {
		if got := statusClass(status); got != want {
			t.Errorf("statusClass(%d) = %q, want %q", status, got, want)
		}
	}
}

func TestErrorType(t *testing.T) {
	cases := []struct {
		err    error
		status int
		want   string
	}{
		{context.Canceled, 0, "canceled"},
		{context.DeadlineExceeded, 0, "timeout"},
		{errors.New("boom"), 0, "error"},
		{nil, 0, "network"},
		{nil, 503, "http_5xx"},
		{nil, 401, "http_4xx"},
	}
	for _, c := range cases {
		if got := errorType(c.err, c.status); got != c.want {
			t.Errorf("errorType(%v, %d) = %q, want %q", c.err, c.status, got, c.want)
		}
	}
}
