package gitbackend

import (
	"context"
	"slices"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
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

// wildcardLeaseSetup 构造 issue #312 的探针现场：origin 有 a、b 两分支，本地
// b 被 amend 成非快进（远端 b 未变，lease 有效）。nonFFA 时本地 a 也被改写成
// 非快进（未 lease 的兄弟 ref）。
func wildcardLeaseSetup(t *testing.T, nonFFA bool) (origin, clone, remoteA, remoteB string) {
	t.Helper()
	origin = bareOrigin(t)
	seed := t.TempDir()
	gitOutput(t, seed, "init", "--initial-branch=main")
	gitOutput(t, seed, "config", "user.email", "test@test.com")
	gitOutput(t, seed, "config", "user.name", "Test")
	gitOutput(t, seed, "remote", "add", "origin", origin)
	commitFile(t, seed, "base.txt", "base", "base")
	gitOutput(t, seed, "push", "-q", "origin", "main")

	gitOutput(t, seed, "checkout", "-q", "-b", "a")
	commitFile(t, seed, "a.txt", "a v1", "a v1")
	gitOutput(t, seed, "push", "-q", "origin", "a")
	remoteA = gitOutput(t, seed, "rev-parse", "a")

	gitOutput(t, seed, "checkout", "-q", "-b", "b", "main")
	commitFile(t, seed, "b.txt", "b v1", "b v1")
	gitOutput(t, seed, "push", "-q", "origin", "b")
	remoteB = gitOutput(t, seed, "rev-parse", "b")

	clone = t.TempDir()
	cloneRepo(t, origin, clone)
	gitOutput(t, clone, "checkout", "-q", "-b", "b", "origin/b")
	gitOutput(t, clone, "commit", "--amend", "-q", "-m", "rewritten b")
	if nonFFA {
		gitOutput(t, clone, "checkout", "-q", "-b", "a", "origin/a")
		gitOutput(t, clone, "commit", "--amend", "-q", "-m", "rewritten a")
	}
	return origin, clone, remoteA, remoteB
}

// TestParity_PushForceWithLeaseWildcardRefSpec 通配 refspec 下的 lease（#312）：
// native 的 `git push --force-with-lease=refs/heads/b:<sha> origin
// 'refs/heads/*:refs/heads/*'` 条件强推 b、其余 ref 只允许快进；gogit 必须
// 一致（旧实现给通配 spec 一律不加 "+"，被 lease 的 b 非快进时整次推送在
// 客户端中止）。
func TestParity_PushForceWithLeaseWildcardRefSpec(t *testing.T) {
	ctx := context.Background()
	type backend struct {
		name string
		push func(PushOptions) (*PushResult, error)
	}
	backends := []backend{
		{"native", func(o PushOptions) (*PushResult, error) { return newTestNativeBackend(t).Push(ctx, o) }},
		{"gogit", func(o PushOptions) (*PushResult, error) { return newTestGoGitBackend(t).Push(ctx, o) }},
	}

	// 被 lease 的 b 非快进、远端未变 ⇒ 条件强推成功；main 与 a 未变，不列出。
	for _, refspec := range []string{"refs/heads/*:refs/heads/*"} {
		t.Run("leased ref force-updated/"+refspec, func(t *testing.T) {
			got := map[string][]string{}
			for _, be := range backends {
				origin, clone, _, remoteB := wildcardLeaseSetup(t, false)
				res, err := be.push(PushOptions{
					RepoPath:       clone,
					Remote:         "origin",
					RefSpecs:       []string{refspec},
					ForceWithLease: map[string]string{"refs/heads/b": remoteB},
				})
				if err != nil {
					t.Fatalf("%s: force-with-lease under wildcard refspec must succeed, got %v", be.name, err)
				}
				if gotB, wantB := gitOutput(t, origin, "rev-parse", "refs/heads/b"), gitOutput(t, clone, "rev-parse", "refs/heads/b"); gotB != wantB {
					t.Fatalf("%s: remote b = %s, want force-updated %s", be.name, gotB, wantB)
				}
				got[be.name] = res.PushedRefs
			}
			if !slices.Equal(got["native"], got["gogit"]) {
				t.Fatalf("PushedRefs split: native=%v gogit=%v", got["native"], got["gogit"])
			}
			if !slices.Equal(got["gogit"], []string{"b"}) {
				t.Fatalf("PushedRefs = %v, want [b]", got["gogit"])
			}
		})
	}

	// 未 lease 的兄弟 a 非快进 ⇒ 仍被拒，且远端 a 不被覆盖。
	t.Run("unleased non-fast-forward sibling still rejected", func(t *testing.T) {
		for _, be := range backends {
			origin, clone, remoteA, remoteB := wildcardLeaseSetup(t, true)
			_, err := be.push(PushOptions{
				RepoPath:       clone,
				Remote:         "origin",
				RefSpecs:       []string{"refs/heads/*:refs/heads/*"},
				ForceWithLease: map[string]string{"refs/heads/b": remoteB},
			})
			if err == nil {
				t.Fatalf("%s: unleased ref a is non-fast-forward, push must be refused", be.name)
			}
			if got := gitOutput(t, origin, "rev-parse", "refs/heads/a"); got != remoteA {
				t.Fatalf("%s: unleased ref a was overwritten: %s, want %s", be.name, got, remoteA)
			}
		}
	})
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

// TestExpandLeaseRefSpecs 通配/空目的展开与 lease 覆盖（#312）：通配 refspec
// 按本地 refs 排序展开为逐 ref 的显式 spec，空目的 `src:` 归一为 `src:src`；
// 再由 applyLeaseForce 只给被 lease 的目的 ref 加 "+"（兄弟 ref 保持快进）。
// 注：`src:` 在 git 侧是非法 refspec（native 直接报 fatal: invalid refspec），
// 空目的归一按本单裁定仅在 gogit 侧生效，不构成跨后端 parity 断言。
func TestExpandLeaseRefSpecs(t *testing.T) {
	local := map[string]plumbing.Hash{
		"refs/heads/b": plumbing.NewHash("1111111111111111111111111111111111111111"),
		"refs/heads/c": plumbing.NewHash("2222222222222222222222222222222222222222"),
		"refs/tags/v1": plumbing.NewHash("3333333333333333333333333333333333333333"),
	}
	lease := map[string]string{"refs/heads/b": "4444444444444444444444444444444444444444"}

	if got, want := expandLeaseRefSpecs([]string{"refs/heads/*:refs/heads/*"}, lease, local),
		[]string{"refs/heads/b:refs/heads/b", "refs/heads/c:refs/heads/c"}; !slices.Equal(got, want) {
		t.Fatalf("wildcard expansion = %v, want %v", got, want)
	}
	if got, want := applyLeaseForce(expandLeaseRefSpecs([]string{"refs/heads/*:refs/heads/*"}, lease, local), lease),
		[]string{"+refs/heads/b:refs/heads/b", "refs/heads/c:refs/heads/c"}; !slices.Equal(got, want) {
		t.Fatalf("wildcard + lease = %v, want %v", got, want)
	}
	// 已带 "+" 的显式 spec 保持强制（不被 lease 打回快进）。
	if got, want := applyLeaseForce(expandLeaseRefSpecs([]string{"+refs/heads/*:refs/heads/*"}, lease, local), lease),
		[]string{"+refs/heads/b:refs/heads/b", "+refs/heads/c:refs/heads/c"}; !slices.Equal(got, want) {
		t.Fatalf("forced wildcard + lease = %v, want %v", got, want)
	}
	// 空目的归一为 src:src，并接受 lease 覆盖。
	if got, want := applyLeaseForce(expandLeaseRefSpecs([]string{"refs/heads/b:"}, lease, local), lease),
		[]string{"+refs/heads/b:refs/heads/b"}; !slices.Equal(got, want) {
		t.Fatalf("empty dst + lease = %v, want %v", got, want)
	}
	// 无 lease 时原样返回（普通推送的 spec 形态不变）。
	if got := expandLeaseRefSpecs([]string{"refs/heads/*:refs/heads/*"}, nil, local); !slices.Equal(got, []string{"refs/heads/*:refs/heads/*"}) {
		t.Fatalf("no lease must leave refspecs untouched, got %v", got)
	}
}
