package mcpserver

import (
	"testing"
	"time"
)

// TestWaitTimeoutBounds pins the bounded-wait contract: 0 selects the 600s
// default, negative (previously "unbounded") is rejected, and the maximum is
// enforced (also preventing int64-duration overflow).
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
	if _, err := waitTimeout(-1); err == nil {
		t.Fatal("negative timeout_seconds must be rejected (no unbounded waits)")
	}
	if d, err := waitTimeout(0); err != nil || d != 10*time.Minute {
		t.Fatalf("waitTimeout(0) = %v, %v; want the 10m default", d, err)
	}
	if d, err := waitTimeout(maxWaitSeconds); err != nil || d != 10*time.Minute {
		t.Fatalf("waitTimeout(max) = %v, %v; want 10m", d, err)
	}
}
