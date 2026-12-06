package mcpserver

import (
	"testing"
	"time"
)

// TestWaitTimeoutBounds pins the overflow guard: time.Duration is int64
// nanoseconds, so a huge positive timeout_seconds would wrap negative and
// WaitForCommitStatus would treat it as "no budget" (indefinite poll).
func TestWaitTimeoutBounds(t *testing.T) {
	if _, err := waitTimeout(maxWaitSeconds + 1); err == nil {
		t.Fatal("timeout above the maximum must be rejected")
	}
	if _, err := waitTimeout(10_000_000_000); err == nil {
		t.Fatal("overflow-inducing timeout must be rejected")
	}
	if d, err := waitTimeout(600); err != nil || d != 10*time.Minute {
		t.Fatalf("waitTimeout(600) = %v, %v; want 10m, nil", d, err)
	}
	if d, err := waitTimeout(-1); err != nil || d >= 0 {
		t.Fatalf("waitTimeout(-1) = %v, %v; want a negative (unbounded) duration", d, err)
	}
	if d, err := waitTimeout(maxWaitSeconds); err != nil || d <= 0 {
		t.Fatalf("waitTimeout(max) = %v, %v; want positive", d, err)
	}
}
