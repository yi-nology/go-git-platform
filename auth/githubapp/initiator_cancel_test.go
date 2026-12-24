package githubapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestInstallationTokenSource_InitiatorCancellation pins that the caller that
// started a shared refresh honors its own ctx promptly, while the detached
// mint keeps running in the background for later callers (issue #278).
func TestInstallationTokenSource_InitiatorCancellation(t *testing.T) {
	var fetches atomic.Int64
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		close(started)
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"token":"ghs_1"}`)
	}))
	defer srv.Close()
	src := NewInstallationTokenSource(srv.URL, 42, 7, testKeyPEM(t, false))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := src.Token(ctx)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("detached mint did not reach the token endpoint")
	}

	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("initiator err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("initiator ignored its own ctx cancellation while minting")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("initiator blocked %v despite ctx cancellation", elapsed)
	}

	// Releasing the endpoint lets the detached mint finish and populate the
	// cache; a later caller must reuse it without a second fetch.
	close(release)
	waitCtx, cancelWait := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelWait()
	tok, err := src.Token(waitCtx)
	if err != nil {
		t.Fatalf("later Token: %v", err)
	}
	if tok != "ghs_1" {
		t.Fatalf("token = %q, want ghs_1", tok)
	}
	if got := fetches.Load(); got != 1 {
		t.Fatalf("upstream fetches = %d, want 1 shared mint", got)
	}
}
