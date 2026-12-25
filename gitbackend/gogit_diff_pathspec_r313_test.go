package gitbackend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGoGit_Diff_GlobPathspec_FailLoud #313：gogit 只实现 git pathspec 的
// 字面路径/目录前缀子集，glob（* ? [）与 magic（: 前缀）会静默匹配不到任何
// 文件、返回空 patch + nil error——调用方会误判「该模式下无变更」；native
// 把 spec 交给 `git diff -- <paths>`，同一 spec 命中真实文件。裁定：gogit
// 对无法求值的 spec 明确报错（errors.Is(err, errors.ErrUnsupported)，文本
// 指向 native 后端），字面路径行为不变。
func TestGoGit_Diff_GlobPathspec_FailLoud(t *testing.T) {
	ctx := context.Background()
	gogit := newTestGoGitBackend(t)
	native := newTestNativeBackend(t)

	repo := createTestRepo(t)
	base := headHash(t, repo)
	commitFile(t, repo, "a.go", "package a\n", "add a.go")
	commitFile(t, repo, "b.txt", "b\n", "add b.txt")
	to := headHash(t, repo)

	// native oracle：glob 是真实 pathspec，命中 a.go。
	patch, err := native.Diff(ctx, repo, DiffOptions{From: base, To: to, Paths: []string{"*.go"}})
	if err != nil {
		t.Fatalf("native Diff(*.go): %v", err)
	}
	if !strings.Contains(patch, "diff --git a/a.go b/a.go") || strings.Contains(patch, "b.txt") {
		t.Fatalf("native oracle must filter to a.go, got:\n%s", patch)
	}

	// 提交间 diff 与工作区 diff 两条路径都必须 fail-loud。
	for _, spec := range []string{"*.go", ":(glob)**/*.go", "a?.go", "[ab].go"} {
		_, err := gogit.Diff(ctx, repo, DiffOptions{From: base, To: to, Paths: []string{spec}})
		if err == nil {
			t.Fatalf("gogit commit Diff(Paths=%q) returned nil error (silent empty patch)", spec)
		}
		if !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("gogit commit Diff(Paths=%q) err = %v, want errors.ErrUnsupported", spec, err)
		}
		if !strings.Contains(err.Error(), "native") {
			t.Fatalf("gogit commit Diff(Paths=%q) err = %v, must point at the native backend", spec, err)
		}
	}

	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n// edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = gogit.Diff(ctx, repo, DiffOptions{Paths: []string{"*.go"}})
	if err == nil {
		t.Fatal("gogit worktree Diff(Paths=*.go) returned nil error (silent empty patch)")
	}
	if !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("gogit worktree Diff err = %v, want errors.ErrUnsupported", err)
	}

	// 字面路径子集行为不变（提交间 + 工作区）。
	literal, err := gogit.Diff(ctx, repo, DiffOptions{From: base, To: to, Paths: []string{"a.go"}})
	if err != nil {
		t.Fatalf("gogit commit Diff(Paths=a.go): %v", err)
	}
	if !strings.Contains(literal, "diff --git a/a.go b/a.go") || strings.Contains(literal, "b.txt") {
		t.Fatalf("literal commit diff must contain only a.go, got:\n%s", literal)
	}
	wt, err := gogit.Diff(ctx, repo, DiffOptions{Paths: []string{"a.go"}})
	if err != nil {
		t.Fatalf("gogit worktree Diff(Paths=a.go): %v", err)
	}
	if !strings.Contains(wt, "diff --git a/a.go b/a.go") || !strings.Contains(wt, "// edited") {
		t.Fatalf("literal worktree diff must show the edited a.go, got:\n%s", wt)
	}
}
