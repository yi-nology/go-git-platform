package main

import (
	"os/exec"
	"testing"
)

// TestRun drives the full local mirror scenario for both backends. It needs
// only the git binary; no network or credentials.
func TestRun(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available:", err)
	}
	for _, backend := range []string{"native", "gogit"} {
		t.Run(backend, func(t *testing.T) {
			if err := run(backend, t.TempDir(), true, false); err != nil {
				t.Fatalf("run(%s): %v", backend, err)
			}
		})
	}
}
