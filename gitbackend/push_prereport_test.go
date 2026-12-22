package gitbackend

import (
	"context"
	"testing"
)

// TestNative_PushPreReportFailureReturnsNilResult pins the porcelain-only
// contract: when git fails before emitting any --porcelain row (unknown remote,
// auth/connect failure), no PushResult is synthesized from human-format output.
func TestNative_PushPreReportFailureReturnsNilResult(t *testing.T) {
	b := newTestNativeBackend(t)
	repo := t.TempDir()
	gitOutput(t, repo, "init", "--initial-branch=main")
	gitOutput(t, repo, "config", "user.email", "test@test.com")
	gitOutput(t, repo, "config", "user.name", "Test")
	commitFile(t, repo, "a.txt", "a", "init")

	res, err := b.Push(context.Background(), PushOptions{
		RepoPath: repo,
		Remote:   "missing-remote",
		RefSpecs: []string{"main:refs/heads/main"},
	})
	if err == nil {
		t.Fatal("push to an unknown remote must fail")
	}
	if res != nil {
		t.Fatalf("pre-report failure must not synthesize a PushResult, got %+v", res)
	}
}
