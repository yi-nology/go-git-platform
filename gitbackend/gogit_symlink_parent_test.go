package gitbackend

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestEnsureSafeWorktreePath pins the parent-component guard: the final
// component may be a symlink (callers intentionally replace it), but any
// symlinked ancestor or escaping relative path must be rejected — otherwise
// os.MkdirAll/os.OpenFile/os.Remove follow the link outside the repository.
func TestEnsureSafeWorktreePath(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "real", "dir"), 0o750); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		rel     string
		wantErr bool
	}{
		{"plain file", "a.txt", false},
		{"real parents", "real/dir/a.txt", false},
		{"missing parents are creatable", "new/dir/a.txt", false},
		{"final symlink is allowed", "link", false},
		{"symlinked parent", "link/a.txt", true},
		{"escape", "../a.txt", true},
		{"absolute", string(filepath.Separator) + "tmp/a.txt", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ensureSafeWorktreePath(root, tc.rel)
			if tc.wantErr && err == nil {
				t.Fatalf("ensureSafeWorktreePath(%q) = nil, want error", tc.rel)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ensureSafeWorktreePath(%q) = %v, want nil", tc.rel, err)
			}
		})
	}
}

// TestGoGit_CheckoutFiles_DoesNotWriteThroughSymlinkedParent pins the P0
// case the final-component test missed: restoring "link/evil.txt" while the
// worktree's "link" is a symlink to an outside directory must be refused,
// never followed (arbitrary write outside the repository).
func TestGoGit_CheckoutFiles_DoesNotWriteThroughSymlinkedParent(t *testing.T) {
	b := newTestGoGitBackend(t)
	repo := createTestRepo(t)

	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("SAFE"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Commit A: "link" is a symlink to the outside directory.
	if err := os.Symlink(outside, filepath.Join(repo, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	gitOutput(t, repo, "add", "link")
	gitOutput(t, repo, "commit", "-m", "add link")
	linkCommit := headHash(t, repo)

	// Commit B: "link" is a real directory containing evil.txt.
	if err := os.Remove(filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "link"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "link", "evil.txt"), []byte("pwned"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, "add", "-A")
	gitOutput(t, repo, "commit", "-m", "replace link with directory")
	dirCommit := headHash(t, repo)

	// Put the symlink back in the worktree (HEAD = A).
	gitOutput(t, repo, "reset", "--hard", linkCommit)
	if fi, err := os.Lstat(filepath.Join(repo, "link")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("setup: expected a symlink, got %v (%v)", fi, err)
	}

	err := b.CheckoutFiles(context.Background(), repo, dirCommit, []string{"link/evil.txt"})
	if err == nil {
		t.Fatal("CheckoutFiles wrote through a symlinked parent; want refusal")
	}
	if data, rerr := os.ReadFile(victim); rerr != nil || string(data) != "SAFE" {
		t.Fatalf("symlink target was written through: content=%q err=%v", data, rerr)
	}
	if _, serr := os.Stat(filepath.Join(outside, "evil.txt")); !os.IsNotExist(serr) {
		t.Fatalf("outside/evil.txt exists (err=%v); worktree write escaped the repository", serr)
	}
}
