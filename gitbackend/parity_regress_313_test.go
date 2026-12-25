package gitbackend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- #313：gogit Diff 对 glob/magic pathspec 不再静默空 patch ---

// TestGoGit_Diff_RejectsUnsupportedPathspecs 钉住 #313 的 Suggestion：gogit
// 对含 pathspec magic（前导 ":"）或 glob 元字符（* ? [）的 Paths 返回可
// 分类错误（errors.Is ErrPathspecUnsupported），native 按真实 pathspec 命中；
// 字面路径/目录前缀子集在 gogit 仍正常工作。
func TestGoGit_Diff_RejectsUnsupportedPathspecs(t *testing.T) {
	ctx := context.Background()
	repo := createTestRepo(t)
	base := headHash(t, repo)

	if err := os.MkdirAll(filepath.Join(repo, "b"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a // v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "b", "a.go"), []byte("package b // v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "b.txt"), []byte("b txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, repo, "add", ".")
	gitOutput(t, repo, "commit", "-q", "-m", "add files")
	commitP := headHash(t, repo)

	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)

	// 复现 issue：native 的 *.go 命中顶层与嵌套的 a.go；gogit 必须报错而不是
	// 返回空 patch + nil error。
	nativePatch, err := native.Diff(ctx, repo, DiffOptions{From: base, To: commitP, Paths: []string{"*.go"}})
	if err != nil {
		t.Fatalf("native Diff(*.go): %v", err)
	}
	for _, want := range []string{"a.go", "b/a.go"} {
		if !strings.Contains(nativePatch, want) {
			t.Fatalf("native Diff(*.go) must include %s, got:\n%s", want, nativePatch)
		}
	}
	gogitPatch, err := gogit.Diff(ctx, repo, DiffOptions{From: base, To: commitP, Paths: []string{"*.go"}})
	if err == nil {
		t.Fatalf("gogit Diff(*.go) returned nil error (patch=%q); must loudly reject unsupported pathspec", gogitPatch)
	}
	if !errors.Is(err, ErrPathspecUnsupported) {
		t.Fatalf("gogit Diff(*.go) error = %v, want errors.Is ErrPathspecUnsupported", err)
	}
	if gogitPatch != "" {
		t.Fatalf("gogit Diff(*.go) must not return a partial patch on rejection: %q", gogitPatch)
	}

	// 所有 magic / glob 形态在两处入口（commit diff 与 worktree diff）都拒绝。
	unsupported := []string{"*.go", "a?.go", "a[.]go", ":(glob)*.go", ":(exclude)a.go", ":!a.go"}
	for _, spec := range unsupported {
		t.Run("spec="+spec, func(t *testing.T) {
			if _, err := native.Diff(ctx, repo, DiffOptions{From: base, To: commitP, Paths: []string{spec}}); err != nil {
				t.Fatalf("native must evaluate %q: %v", spec, err)
			}
			_, err := gogit.Diff(ctx, repo, DiffOptions{From: base, To: commitP, Paths: []string{spec}})
			if err == nil || !errors.Is(err, ErrPathspecUnsupported) {
				t.Fatalf("gogit commit diff Paths=[%q] = %v, want ErrPathspecUnsupported", spec, err)
			}
			_, err = gogit.Diff(ctx, repo, DiffOptions{Paths: []string{spec}})
			if err == nil || !errors.Is(err, ErrPathspecUnsupported) {
				t.Fatalf("gogit worktree diff Paths=[%q] = %v, want ErrPathspecUnsupported", spec, err)
			}
		})
	}

	// 支持的子集（字面路径 / 目录前缀）在两后端都仍正常。
	t.Run("literal path and dir prefix still work", func(t *testing.T) {
		got, err := gogit.Diff(ctx, repo, DiffOptions{From: base, To: commitP, Paths: []string{"a.go"}})
		if err != nil {
			t.Fatalf("gogit Diff(a.go): %v", err)
		}
		if !strings.Contains(got, "a.go") || strings.Contains(got, "b.txt") {
			t.Fatalf("gogit Diff(a.go) must contain a.go only, got:\n%s", got)
		}
		dirPatch, err := gogit.Diff(ctx, repo, DiffOptions{From: base, To: commitP, Paths: []string{"b"}})
		if err != nil {
			t.Fatalf("gogit Diff(b): %v", err)
		}
		if !strings.Contains(dirPatch, "b/a.go") || strings.Contains(dirPatch, "diff --git a/a.go") || strings.Contains(dirPatch, "b.txt") {
			t.Fatalf("gogit Diff(b) must scope to directory b (b/a.go only), got:\n%s", dirPatch)
		}
	})
}
