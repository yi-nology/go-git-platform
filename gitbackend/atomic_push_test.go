package gitbackend

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// setupAtomicPush 构造「一个可快进 ref + 一个非快进 ref」的推送现场:
// good 分支可快进,main 被 amend 改写(非快进、无 force 会被拒)。
// 非原子推送会出现 good 已更新、main 被拒的部分成功;--atomic 必须全拒绝。
func setupAtomicPush(t *testing.T) (origin, clone string) {
	t.Helper()
	origin = bareOrigin(t)
	seed := t.TempDir()
	gitOutput(t, seed, "init", "--initial-branch=main")
	gitOutput(t, seed, "config", "user.email", "test@test.com")
	gitOutput(t, seed, "config", "user.name", "Test")
	gitOutput(t, seed, "remote", "add", "origin", origin)
	commitFile(t, seed, "base.txt", "base", "base")
	gitOutput(t, seed, "push", "-q", "origin", "main")
	gitOutput(t, seed, "checkout", "-b", "good")
	commitFile(t, seed, "good.txt", "v1", "good v1")
	gitOutput(t, seed, "push", "-q", "origin", "good")
	gitOutput(t, seed, "checkout", "main")

	clone = t.TempDir()
	cloneRepo(t, origin, clone)
	gitOutput(t, clone, "checkout", "-b", "good", "origin/good")
	commitFile(t, clone, "good.txt", "v2", "good fast-forward")
	gitOutput(t, clone, "checkout", "main")
	// amend 改写本地 main(origin/main 仍指旧 root)⇒ 非快进。
	gitOutput(t, clone, "commit", "--amend", "-m", "rewritten main")
	return origin, clone
}

// TestNative_PushNonAtomicPartialUpdate 基线:不带 --atomic 时,可快进的
// good 分支会被更新,非快进 main 被拒(部分成功)。
func TestNative_PushNonAtomicPartialUpdate(t *testing.T) {
	b := newTestNativeBackend(t)
	ctx := context.Background()
	origin, clone := setupAtomicPush(t)
	before := gitOutput(t, origin, "rev-parse", "refs/heads/good")

	res, err := b.Push(ctx, PushOptions{
		RepoPath: clone, Remote: "origin",
		RefSpecs: []string{"refs/heads/good:refs/heads/good", "refs/heads/main:refs/heads/main"},
	})
	if err == nil {
		t.Fatal("expected non-fast-forward rejection")
	}
	var gitErr *GitError
	if !errors.As(err, &gitErr) {
		t.Fatalf("error %T is not a *GitError: %v", err, err)
	}
	// Partial success must be visible next to the error: good was accepted,
	// main was rejected with a per-ref report line.
	if res == nil || !slices.Contains(res.PushedRefs, "good") {
		t.Fatalf("partial result = %+v, want PushedRefs containing good", res)
	}
	if len(res.Errors) == 0 {
		t.Fatalf("partial result = %+v, want per-ref rejection lines", res)
	}
	after := gitOutput(t, origin, "rev-parse", "refs/heads/good")
	if after == before {
		t.Fatalf("without --atomic: good should have been partially updated (before=%s after=%s)", before, after)
	}
}

// TestNative_PushAtomicAllOrNothing --atomic:任一 ref 被拒则不更新任何 ref。
func TestNative_PushAtomicAllOrNothing(t *testing.T) {
	b := newTestNativeBackend(t)
	ctx := context.Background()
	origin, clone := setupAtomicPush(t)
	before := gitOutput(t, origin, "rev-parse", "refs/heads/good")

	_, err := b.Push(ctx, PushOptions{
		RepoPath: clone, Remote: "origin", Atomic: true,
		RefSpecs: []string{"refs/heads/good:refs/heads/good", "refs/heads/main:refs/heads/main"},
	})
	if err == nil {
		t.Fatal("expected atomic push to fail on the non-fast-forward ref")
	}
	after := gitOutput(t, origin, "rev-parse", "refs/heads/good")
	if after != before {
		t.Fatalf("atomic push must not partially update refs (before=%s after=%s)", before, after)
	}
}

// TestNative_PushAtomicSuccess 全部 ref 可更新时 --atomic 正常成功。
func TestNative_PushAtomicSuccess(t *testing.T) {
	b := newTestNativeBackend(t)
	ctx := context.Background()
	origin, clone := setupAtomicPush(t)

	res, err := b.Push(ctx, PushOptions{
		RepoPath: clone, Remote: "origin", Atomic: true, Force: true,
		RefSpecs: []string{"refs/heads/good:refs/heads/good", "refs/heads/main:refs/heads/main"},
	})
	if err != nil {
		t.Fatalf("atomic force push: %v", err)
	}
	if res == nil {
		t.Fatal("nil PushResult")
	}
	wantGood := gitOutput(t, clone, "rev-parse", "refs/heads/good")
	if got := gitOutput(t, origin, "rev-parse", "refs/heads/good"); got != wantGood {
		t.Errorf("good ref = %s, want %s", got, wantGood)
	}
}

// TestGoGit_PushAtomicUnsupported gogit 无法保证原子性（go-git 在服务端未
// 通告 atomic 时静默省略）:请求 Atomic 必须 fail-closed,错误仍需保持
// *GitError 契约（errors.As / errors.Is 双可判）。
func TestGoGit_PushAtomicUnsupported(t *testing.T) {
	b := newTestGoGitBackend(t)
	_, err := b.Push(context.Background(), PushOptions{
		RepoPath: t.TempDir(), Remote: "origin", Atomic: true,
	})
	if !errors.Is(err, ErrAtomicPushUnsupported) {
		t.Fatalf("err = %v, want errors.Is(ErrAtomicPushUnsupported)", err)
	}
	var gitErr *GitError
	if !errors.As(err, &gitErr) || gitErr.Op != "Push" {
		t.Fatalf("err = %T %v, want *GitError with Op=Push", err, err)
	}
}

// TestPushAtomicUnsupportedClassification pins the native stderr classifier:
// git's stable refusal is the only signal the remote does not implement
// --atomic, and it must map to the recoverable sentinel (ordinary failures
// must not).
func TestPushAtomicUnsupportedClassification(t *testing.T) {
	if !pushAtomicUnsupported("fatal: the receiving end does not support --atomic push") {
		t.Fatal("atomic capability refusal must be classified")
	}
	if pushAtomicUnsupported(" ! [rejected] main -> main (non-fast-forward)") {
		t.Fatal("ordinary rejection must not be classified as atomic-unsupported")
	}
}

// TestParsePushErrors pins the per-ref error collection used for partial
// push results.
func TestParsePushErrors(t *testing.T) {
	out := "To origin\n" +
		" ! [rejected]        main -> main (non-fast-forward)\n" +
		"   abc1234..def5678  good -> good\n" +
		" ! [remote rejected] topic -> topic (hook declined)\n"
	got := parsePushErrors(out)
	want := []string{
		"! [rejected]        main -> main (non-fast-forward)",
		"! [remote rejected] topic -> topic (hook declined)",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("parsePushErrors = %v, want %v", got, want)
	}
}

// TestSupportsAtomicPushCapability 能力探测接口:调用方据此决定是否请求
// 原子推送(native=true / gogit=false,见 SupportsAtomicPush 的 fail-closed
// 语义),不需要类型断言具体后端。
func TestSupportsAtomicPushCapability(t *testing.T) {
	type capability interface{ SupportsAtomicPush() bool }
	native := newTestNativeBackend(t)
	if c, ok := any(native).(capability); !ok || !c.SupportsAtomicPush() {
		t.Fatal("native backend must report atomic push support")
	}
	gogit := newTestGoGitBackend(t)
	if c, ok := any(gogit).(capability); !ok || c.SupportsAtomicPush() {
		t.Fatal("gogit backend must report no atomic push support")
	}
}
