package transport

import (
	"context"
	"net/http"
	"testing"
)

// TestRetry_NilRequestURLDoesNotPanic pins the logging-path guard: a request
// with a nil URL makes http.Client.Do return an error; the retry logger must
// propagate it instead of dereferencing req.URL.
func TestRetry_NilRequestURLDoesNotPanic(t *testing.T) {
	rc := DefaultRetryConfig()
	rc.MaxAttempts = 1
	req := &http.Request{Method: http.MethodGet}
	if _, _, err := rc.Do(context.Background(), http.DefaultClient, req, NoopLogger(), 1<<20); err == nil {
		t.Fatal("expected an error for a nil Request.URL")
	}
}
