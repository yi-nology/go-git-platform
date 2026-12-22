package gitbackend

import (
	"runtime"
	"testing"
)

// TestGitSSHTargets_FetchAllEnumeratesConfiguredRemotes covers the fetch --all
// target resolution path: every configured remote is inspected, https remotes
// are skipped, and each SSH remote contributes its host:port pin target.
func TestGitSSHTargets_FetchAllEnumeratesConfiguredRemotes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX git behavior parity")
	}
	b := &NativeGitBackend{gitPath: "git", logger: NewNoopLogger()}
	repo := createTestRepo(t)
	gitOutput(t, repo, "remote", "add", "origin", "git@github.com:o/r.git")
	gitOutput(t, repo, "remote", "add", "mirror", "ssh://git@example.com:2222/o/r.git")
	gitOutput(t, repo, "remote", "add", "web", "https://github.com/o/r.git")

	targets, applies := b.gitSSHTargets(repo, []string{"fetch", "--all"})
	if !applies {
		t.Fatal("fetch must be classified as a network subcommand")
	}
	got := make(map[string]int, len(targets))
	for _, tg := range targets {
		got[tg.host] = tg.port
	}
	if len(got) != 2 || got["github.com"] != 22 || got["example.com"] != 2222 {
		t.Fatalf("fetch --all targets = %+v, want github.com:22 + example.com:2222 (https remote skipped)", targets)
	}
}
