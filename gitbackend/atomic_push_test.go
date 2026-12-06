package gitbackend

import (
	"context"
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

	_, err := b.Push(ctx, PushOptions{
		RepoPath: clone, Remote: "origin",
		RefSpecs: []string{"refs/heads/good:refs/heads/good", "refs/heads/main:refs/heads/main"},
	})
	if err == nil {
		t.Fatal("expected non-fast-forward rejection")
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

// TestGoGit_PushAtomicUnsupported gogit 没有跨 ref 事务:请求 Atomic 必须
// fail-closed,不静默退化为部分成功。
func TestGoGit_PushAtomicUnsupported(t *testing.T) {
	b := newTestGoGitBackend(t)
	_, err := b.Push(context.Background(), PushOptions{
		RepoPath: t.TempDir(), Remote: "origin", Atomic: true,
	})
	if err == nil || err != ErrAtomicPushUnsupported {
		t.Fatalf("err = %v, want ErrAtomicPushUnsupported", err)
	}
}

// TestSupportsAtomicPushCapability 能力探测接口:调用方据此决定是否请求
// 原子推送(native=true / gogit=false),不需要类型断言具体后端。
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
