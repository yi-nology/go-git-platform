package gitbackend

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// BenchmarkGitBackendOperations measures the read paths that dominate
// mirror-sync and agent workloads on a moderately large working tree
// (200 files, 31 commits): working-tree status, commit-range diffs and the
// commit log. Both backends run against the same repository so the numbers
// are directly comparable.
func BenchmarkGitBackendOperations(b *testing.B) {
	dir := setupBenchRepo(b, 200, 30)
	native, err := NewNativeGitBackend(Options{})
	if err != nil {
		b.Skip("git not available:", err)
	}
	backends := []struct {
		name string
		b    GitBackend
	}{
		{"native", native},
		{"gogit", NewGoGitBackend(Options{})},
	}
	ctx := context.Background()

	for _, be := range backends {
		b.Run(be.name+"/status-clean", func(b *testing.B) {
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := be.b.GetStatus(ctx, dir); err != nil {
					b.Fatal(err)
				}
			}
		})
	}

	// Dirty the working tree without committing: status must scan every
	// modified file, which is the expensive case operators hit.
	for i := 0; i < 50; i++ {
		writeBenchFile(b, dir, i, "dirty")
	}
	for _, be := range backends {
		b.Run(be.name+"/status-dirty", func(b *testing.B) {
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := be.b.GetStatus(ctx, dir); err != nil {
					b.Fatal(err)
				}
			}
		})
	}

	for _, be := range backends {
		b.Run(be.name+"/diff-10-commits", func(b *testing.B) {
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := be.b.Diff(ctx, dir, DiffOptions{From: "HEAD~10", To: "HEAD"}); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(be.name+"/diffnames-10-commits", func(b *testing.B) {
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := be.b.DiffNames(ctx, dir, "HEAD~10", "HEAD"); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(be.name+"/commits-30", func(b *testing.B) {
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := be.b.GetCommitsBetween(ctx, dir, "HEAD~30", "HEAD"); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func setupBenchRepo(b *testing.B, files, commits int) string {
	b.Helper()
	dir := b.TempDir()
	benchGit(b, dir, "init", "--initial-branch=main")
	benchGit(b, dir, "config", "user.email", "bench@test.com")
	benchGit(b, dir, "config", "user.name", "Bench")
	for i := 0; i < files; i++ {
		writeBenchFile(b, dir, i, "v0")
	}
	benchGit(b, dir, "add", "-A")
	benchGit(b, dir, "commit", "-m", "initial")
	for c := 1; c <= commits; c++ {
		for i := 0; i < 5; i++ {
			writeBenchFile(b, dir, (c*5+i)%files, fmt.Sprintf("v%d", c))
		}
		benchGit(b, dir, "add", "-A")
		benchGit(b, dir, "commit", "-m", fmt.Sprintf("commit %d", c))
	}
	return dir
}

func writeBenchFile(b *testing.B, dir string, i int, content string) {
	b.Helper()
	path := filepath.Join(dir, fmt.Sprintf("dir%02d", i%10), fmt.Sprintf("file%03d.txt", i))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		b.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content+"\n"), 0o644); err != nil {
		b.Fatalf("write %s: %v", path, err)
	}
}

func benchGit(b *testing.B, dir string, args ...string) {
	b.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Bench", "GIT_AUTHOR_EMAIL=bench@test.com",
		"GIT_COMMITTER_NAME=Bench", "GIT_COMMITTER_EMAIL=bench@test.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		b.Fatalf("git %v: %v\n%s", args, err, out)
	}
}
