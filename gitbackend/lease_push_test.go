package gitbackend

import (
	"context"
	"testing"
)

// leaseSetup 构造强推现场:origin/main=expected,clone 把 main amend 成非快进。
func leaseSetup(t *testing.T) (origin, seed, clone, expected string) {
	t.Helper()
	origin = bareOrigin(t)
	seed = t.TempDir()
	gitOutput(t, seed, "init", "--initial-branch=main")
	gitOutput(t, seed, "config", "user.email", "test@test.com")
	gitOutput(t, seed, "config", "user.name", "Test")
	gitOutput(t, seed, "remote", "add", "origin", origin)
	commitFile(t, seed, "base.txt", "base", "base")
	gitOutput(t, seed, "push", "-q", "origin", "main")

	clone = t.TempDir()
	cloneRepo(t, origin, clone)
	gitOutput(t, clone, "commit", "--amend", "-m", "rewritten")
	expected = gitOutput(t, origin, "rev-parse", "refs/heads/main")
	return origin, seed, clone, expected
}

// TestNative_PushForceWithLeaseSuccess 期望 SHA 未变 ⇒ 条件强推成功。
func TestNative_PushForceWithLeaseSuccess(t *testing.T) {
	b := newTestNativeBackend(t)
	origin, _, clone, expected := leaseSetup(t)

	if _, err := b.Push(context.Background(), PushOptions{
		RepoPath: clone, Remote: "origin",
		RefSpecs:       []string{"refs/heads/main:refs/heads/main"},
		ForceWithLease: map[string]string{"refs/heads/main": expected},
	}); err != nil {
		t.Fatalf("force-with-lease: %v", err)
	}
	want := gitOutput(t, clone, "rev-parse", "refs/heads/main")
	if got := gitOutput(t, origin, "rev-parse", "refs/heads/main"); got != want {
		t.Errorf("origin main = %s, want %s", got, want)
	}
}

// TestNative_PushForceWithLeaseMismatch 期望 SHA 期间被推进 ⇒ 拒绝覆盖。
func TestNative_PushForceWithLeaseMismatch(t *testing.T) {
	b := newTestNativeBackend(t)
	origin, seed, clone, expected := leaseSetup(t)
	// 目标端前进:expected 失效。
	commitFile(t, seed, "concurrent.txt", "x", "concurrent update")
	gitOutput(t, seed, "push", "-q", "origin", "main")
	advanced := gitOutput(t, origin, "rev-parse", "refs/heads/main")

	_, err := b.Push(context.Background(), PushOptions{
		RepoPath: clone, Remote: "origin",
		RefSpecs:       []string{"refs/heads/main:refs/heads/main"},
		ForceWithLease: map[string]string{"refs/heads/main": expected},
	})
	if err == nil {
		t.Fatal("expected force-with-lease rejection after remote advanced")
	}
	if got := gitOutput(t, origin, "rev-parse", "refs/heads/main"); got != advanced {
		t.Errorf("remote must stay at %s, got %s", advanced, got)
	}
}

// TestGoGit_PushForceWithLeaseMismatch gogit 同样执行目标端 CAS。
func TestGoGit_PushForceWithLeaseMismatch(t *testing.T) {
	b := newTestGoGitBackend(t)
	origin, seed, clone, expected := leaseSetup(t)
	commitFile(t, seed, "concurrent.txt", "x", "concurrent update")
	gitOutput(t, seed, "push", "-q", "origin", "main")
	advanced := gitOutput(t, origin, "rev-parse", "refs/heads/main")

	_, err := b.Push(context.Background(), PushOptions{
		RepoPath: clone, Remote: "origin",
		RefSpecs:       []string{"refs/heads/main:refs/heads/main"},
		ForceWithLease: map[string]string{"refs/heads/main": expected},
	})
	if err == nil {
		t.Fatal("expected gogit force-with-lease rejection")
	}
	if got := gitOutput(t, origin, "rev-parse", "refs/heads/main"); got != advanced {
		t.Errorf("remote must stay at %s, got %s", advanced, got)
	}
}

// TestPushForceWithLeaseValidation 冲突/非法/多 ref 期望值全部 fail-fast。
func TestPushForceWithLeaseValidation(t *testing.T) {
	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	ctx := context.Background()
	sha := "0123456789abcdef0123456789abcdef01234567"

	if _, err := native.Push(ctx, PushOptions{
		RepoPath: t.TempDir(), Remote: "origin", Force: true,
		ForceWithLease: map[string]string{"refs/heads/main": sha},
	}); err == nil {
		t.Error("native: Force + ForceWithLease must fail")
	}
	if _, err := gogit.Push(ctx, PushOptions{
		RepoPath: t.TempDir(), Remote: "origin", Force: true,
		ForceWithLease: map[string]string{"refs/heads/main": sha},
	}); err == nil {
		t.Error("gogit: Force + ForceWithLease must fail")
	}
	if _, err := native.Push(ctx, PushOptions{
		RepoPath: t.TempDir(), Remote: "origin",
		ForceWithLease: map[string]string{"main": sha},
	}); err == nil {
		t.Error("native: ref must be a full refs/ name")
	}
	if refs := requireRemoteRefs(map[string]string{
		"refs/heads/a": sha, "refs/heads/b": sha,
	}); len(refs) != 2 {
		t.Errorf("gogit multi-ref lease must map to 2 RequireRemoteRefs, got %v", refs)
	}
	if _, err := gogit.Push(ctx, PushOptions{
		RepoPath: t.TempDir(), Remote: "origin",
		ForceWithLease: map[string]string{"refs/heads/main": sha + sha}, // 64 位
	}); err == nil {
		t.Error("gogit: 64-hex SHA must fail (go-git is SHA-1)")
	}
}

// TestSupportsMultiRefForceWithLeaseCapability 多 ref 逐 ref 期望值的能力
// 探测:native=true / gogit=false(go-git 结构只带一个)。
func TestSupportsMultiRefForceWithLeaseCapability(t *testing.T) {
	type capability interface{ SupportsMultiRefForceWithLease() bool }
	native := newTestNativeBackend(t)
	if c, ok := any(native).(capability); !ok || !c.SupportsMultiRefForceWithLease() {
		t.Fatal("native backend must report multi-ref force-with-lease support")
	}
	gogit := newTestGoGitBackend(t)
	if c, ok := any(gogit).(capability); !ok || !c.SupportsMultiRefForceWithLease() {
		t.Fatal("gogit backend implements multi-ref lease via RequireRemoteRefs")
	}
}

// multiLeaseSetup 两个分支都可非快进更新,返回 origin 上两 ref 的当前 SHA。
func multiLeaseSetup(t *testing.T) (origin, clone string, shas map[string]string) {
	t.Helper()
	origin = bareOrigin(t)
	seed := t.TempDir()
	gitOutput(t, seed, "init", "--initial-branch=main")
	gitOutput(t, seed, "config", "user.email", "test@test.com")
	gitOutput(t, seed, "config", "user.name", "Test")
	gitOutput(t, seed, "remote", "add", "origin", origin)
	commitFile(t, seed, "base.txt", "base", "base")
	gitOutput(t, seed, "push", "-q", "origin", "main")
	gitOutput(t, seed, "checkout", "-b", "b")
	commitFile(t, seed, "b.txt", "v1", "b v1")
	gitOutput(t, seed, "push", "-q", "origin", "b")
	gitOutput(t, seed, "checkout", "main")

	clone = t.TempDir()
	cloneRepo(t, origin, clone)
	gitOutput(t, clone, "commit", "--amend", "-m", "rewritten main")
	gitOutput(t, clone, "checkout", "-b", "b", "origin/b")
	gitOutput(t, clone, "commit", "--amend", "-m", "rewritten b")

	shas = map[string]string{
		"refs/heads/main": gitOutput(t, origin, "rev-parse", "refs/heads/main"),
		"refs/heads/b":    gitOutput(t, origin, "rev-parse", "refs/heads/b"),
	}
	return origin, clone, shas
}

// TestGoGit_PushForceWithLeaseMulti gogit 通过 RequireRemoteRefs 支持多 ref
// 逐 ref 条件推送:全部期望匹配 ⇒ 成功;任一远端推进 ⇒ 整次拒绝。
func TestGoGit_PushForceWithLeaseMulti(t *testing.T) {
	b := newTestGoGitBackend(t)
	ctx := context.Background()

	t.Run("全部匹配则成功", func(t *testing.T) {
		origin, clone, shas := multiLeaseSetup(t)
		if _, err := b.Push(ctx, PushOptions{
			RepoPath:       clone,
			Remote:         "origin",
			RefSpecs:       []string{"refs/heads/main:refs/heads/main", "refs/heads/b:refs/heads/b"},
			ForceWithLease: shas,
		}); err != nil {
			t.Fatalf("multi force-with-lease: %v", err)
		}
		if got, want := gitOutput(t, origin, "rev-parse", "refs/heads/main"), gitOutput(t, clone, "rev-parse", "refs/heads/main"); got != want {
			t.Errorf("origin main = %s, want %s", got, want)
		}
	})

	t.Run("任一失配则整体拒绝", func(t *testing.T) {
		origin, clone, shas := multiLeaseSetup(t)
		// 远端 b 前进 ⇒ b 的期望失效。
		gitOutput(t, clone, "checkout", "b")
		commitFile(t, clone, "b.txt", "v3", "advance b")
		gitOutput(t, clone, "push", "-q", "--force", "origin", "b")
		advanced := gitOutput(t, origin, "rev-parse", "refs/heads/b")
		mainBefore := gitOutput(t, origin, "rev-parse", "refs/heads/main")

		_, err := b.Push(ctx, PushOptions{
			RepoPath:       clone,
			Remote:         "origin",
			RefSpecs:       []string{"refs/heads/main:refs/heads/main", "refs/heads/b:refs/heads/b"},
			ForceWithLease: shas, // b 的旧期望
		})
		if err == nil {
			t.Fatal("expected multi-ref lease rejection")
		}
		if got := gitOutput(t, origin, "rev-parse", "refs/heads/main"); got != mainBefore {
			t.Errorf("main must not be updated when another leased ref mismatches (got %s want %s)", got, mainBefore)
		}
		if got := gitOutput(t, origin, "rev-parse", "refs/heads/b"); got != advanced {
			t.Errorf("b must stay at %s, got %s", advanced, got)
		}
	})
}
