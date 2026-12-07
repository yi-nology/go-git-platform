package gitbackend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestGoGit_CherryPick_ConflictingContentIsConflict pins the data-loss fix:
// a picked commit that modifies a file the target branch also modified must
// return ErrMergeConflict instead of overwriting the target's committed
// content (the old per-path apply silently reverted it).
func TestGoGit_CherryPick_ConflictingContentIsConflict(t *testing.T) {
	b := newTestGoGitBackend(t)
	repo := createTestRepo(t)
	ctx := context.Background()
	gitOutput(t, repo, "branch", "-M", "main")

	commitFile(t, repo, "f.txt", "base", "base")
	gitOutput(t, repo, "checkout", "-b", "feature")
	feat := commitFile(t, repo, "f.txt", "feature", "feature change")
	gitOutput(t, repo, "checkout", "main")
	commitFile(t, repo, "f.txt", "main", "main change")

	err := b.CherryPick(ctx, repo, feat)
	if !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("CherryPick = %v, want ErrMergeConflict", err)
	}
	if data, rerr := os.ReadFile(filepath.Join(repo, "f.txt")); rerr != nil || string(data) != "main" {
		t.Fatalf("target content was overwritten: %q (%v), want main", data, rerr)
	}
}

// TestGoGit_CherryPick_ConflictLeavesEarlierFilesUntouched pins the
// all-or-nothing pre-scan: the picked commit adds aaa-clean.txt (clean insert)
// and modifies zzz-conflict.txt (target-side overlap). The old sequential
// apply wrote and staged the clean file before discovering the conflict,
// leaving a half-applied pick with no commit. Every entry must be checked
// before the first worktree write.
func TestGoGit_CherryPick_ConflictLeavesEarlierFilesUntouched(t *testing.T) {
	b := newTestGoGitBackend(t)
	repo := createTestRepo(t)
	ctx := context.Background()
	gitOutput(t, repo, "branch", "-M", "main")

	commitFile(t, repo, "zzz-conflict.txt", "base", "base")
	gitOutput(t, repo, "checkout", "-b", "feature")
	if err := os.WriteFile(filepath.Join(repo, "aaa-clean.txt"), []byte("clean"), 0o644); err != nil {
		t.Fatalf("write aaa-clean.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "zzz-conflict.txt"), []byte("feature"), 0o644); err != nil {
		t.Fatalf("write zzz-conflict.txt: %v", err)
	}
	gitOutput(t, repo, "add", "-A")
	gitOutput(t, repo, "commit", "-m", "feature change")
	feat := headHash(t, repo)
	gitOutput(t, repo, "checkout", "main")
	commitFile(t, repo, "zzz-conflict.txt", "main", "main change")

	err := b.CherryPick(ctx, repo, feat)
	if !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("CherryPick = %v, want ErrMergeConflict", err)
	}
	if _, serr := os.Stat(filepath.Join(repo, "aaa-clean.txt")); !os.IsNotExist(serr) {
		t.Fatalf("aa-clean.txt was written before conflict detection: %v", serr)
	}
	if out := gitOutput(t, repo, "status", "--porcelain"); out != "" {
		t.Fatalf("worktree not clean after refused pick:\n%s", out)
	}
	if data, rerr := os.ReadFile(filepath.Join(repo, "zzz-conflict.txt")); rerr != nil || string(data) != "main" {
		t.Fatalf("target content was overwritten: %q (%v), want main", data, rerr)
	}
}

// TestGoGit_Rebase_ConflictingContentIsConflict pins the same fix on the
// rebase path: replaying a commit over an onto side that changed the same
// file must stop as a conflict, never silently revert the onto content.
func TestGoGit_Rebase_ConflictingContentIsConflict(t *testing.T) {
	b := newTestGoGitBackend(t)
	repo := createTestRepo(t)
	ctx := context.Background()
	gitOutput(t, repo, "branch", "-M", "main")

	commitFile(t, repo, "f.txt", "base", "base")
	gitOutput(t, repo, "checkout", "-b", "feature")
	commitFile(t, repo, "f.txt", "feature", "feature change")
	gitOutput(t, repo, "checkout", "main")
	commitFile(t, repo, "f.txt", "main", "main change")

	gitOutput(t, repo, "checkout", "feature")
	err := b.Rebase(ctx, repo, "main")
	if !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("Rebase = %v, want ErrMergeConflict", err)
	}
	if data, rerr := os.ReadFile(filepath.Join(repo, "f.txt")); rerr != nil || string(data) != "main" {
		t.Fatalf("onto content was overwritten: %q (%v), want main", data, rerr)
	}
}

// TestGoGit_Rebase_SameFileSequentialReplayStaysClean is the negative
// control: when the onto side did not touch the file, replaying multiple
// commits that each modify it must still succeed (the conflict check
// compares the target tip against the picked commit's parent, not against
// the original pre-rebase head).
func TestGoGit_Rebase_SameFileSequentialReplayStaysClean(t *testing.T) {
	b := newTestGoGitBackend(t)
	repo := createTestRepo(t)
	ctx := context.Background()
	gitOutput(t, repo, "branch", "-M", "main")

	commitFile(t, repo, "f.txt", "base", "base")
	gitOutput(t, repo, "checkout", "-b", "feature")
	commitFile(t, repo, "f.txt", "one", "first")
	commitFile(t, repo, "f.txt", "two", "second")
	gitOutput(t, repo, "checkout", "main")
	commitFile(t, repo, "other.txt", "onto", "onto change")

	gitOutput(t, repo, "checkout", "feature")
	if err := b.Rebase(ctx, repo, "main"); err != nil {
		t.Fatalf("Rebase: %v", err)
	}
	if data, rerr := os.ReadFile(filepath.Join(repo, "f.txt")); rerr != nil || string(data) != "two" {
		t.Fatalf("replayed content = %q (%v), want two", data, rerr)
	}
	if data, rerr := os.ReadFile(filepath.Join(repo, "other.txt")); rerr != nil || string(data) != "onto" {
		t.Fatalf("onto-only file = %q (%v), want onto", data, rerr)
	}
}
