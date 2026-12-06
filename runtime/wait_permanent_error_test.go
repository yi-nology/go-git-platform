package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// TestWaitForCommitStatusPermanentAuthErrorReturnsImmediately pins the
// diagnosis fix: a revoked token / missing permission (401/403) must surface
// as the real error immediately instead of burning the wait budget and
// reporting ErrWaitTimedOut.
func TestWaitForCommitStatusPermanentAuthErrorReturnsImmediately(t *testing.T) {
	fake := &waitFakeProvider{
		err: provider.New(model.PlatformGitHub, "ListCommitStatuses", 401, "bad credentials"),
	}
	start := time.Now()
	_, err := WaitForCommitStatus(context.Background(), fake, "o", "r", "sha",
		WaitOptions{Interval: time.Millisecond, Timeout: 2 * time.Second})
	if err == nil {
		t.Fatal("expected the auth error")
	}
	if errors.Is(err, ErrWaitTimedOut) {
		t.Fatalf("permanent 401 surfaced as a timeout: %v", err)
	}
	var pe *provider.ProviderError
	if !errors.As(err, &pe) || pe.StatusCode != 401 {
		t.Fatalf("err = %v, want the underlying 401 ProviderError", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("permanent error took %v, want an immediate return", elapsed)
	}
}
