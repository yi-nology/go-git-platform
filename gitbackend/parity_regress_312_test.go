package gitbackend

import (
	"context"
	"slices"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
)

// --- #312：通配 refspec + ForceWithLease ---

// wildcardLeaseSetup 构造「origin 有 main/a/b；本地 a 快进、b 被 amend 成
// 非快进」的现场，返回 origin、clone 与远端 b 的期望 SHA。
func wildcardLeaseSetup(t *testing.T) (origin, seed, clone string, remote map[string]string) {
	t.Helper()
	origin = bareOrigin(t)
	seed = t.TempDir()
	gitOutput(t, seed, "init", "--initial-branch=main")
	gitOutput(t, seed, "config", "user.email", "test@test.com")
	gitOutput(t, seed, "config", "user.name", "Test")
	gitOutput(t, seed, "remote", "add", "origin", origin)
	commitFile(t, seed, "base.txt", "base", "base")
	gitOutput(t, seed, "push", "-q", "origin", "main")

	gitOutput(t, seed, "checkout", "-q", "-b", "a")
	commitFile(t, seed, "a.txt", "a v1", "a v1")
	gitOutput(t, seed, "push", "-q", "origin", "a")

	gitOutput(t, seed, "checkout", "-q", "-b", "b", "main")
	commitFile(t, seed, "b.txt", "b v1", "b v1")
	gitOutput(t, seed, "push", "-q", "origin", "b")
	gitOutput(t, seed, "checkout", "-q", "main")

	clone = t.TempDir()
	cloneRepo(t, origin, clone)

	// 本地 a：快进（未 lease，应被允许快进）。
	gitOutput(t, clone, "checkout", "-q", "-b", "a", "origin/a")
	commitFile(t, clone, "a.txt", "a v2", "a v2")
	// 本地 b：amend 成非快进（被 lease，应被条件强推）。
	gitOutput(t, clone, "checkout", "-q", "-b", "b", "origin/b")
	gitOutput(t, clone, "commit", "--amend", "-q", "-m", "rewritten b")
	gitOutput(t, clone, "checkout", "-q", "main")

	remote = map[string]string{"refs/heads/b": gitOutput(t, origin, "rev-parse", "refs/heads/b")}
	return origin, seed, clone, remote
}

// TestGoGit_ExpandLeaseRefSpecs 单测展开语义：通配/空目的展开成逐 ref 显式
// spec，删除与无匹配保持原样，前导 "+" 保留。
func TestGoGit_ExpandLeaseRefSpecs(t *testing.T) {
	local := map[string]plumbing.Hash{
		"refs/heads/a":          plumbing.NewHash("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"),
		"refs/heads/b":          plumbing.NewHash("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"),
		"refs/remotes/origin/a": plumbing.NewHash("cccccccccccccccccccccccccccccccccccccccc"),
	}
	got := expandLeaseRefSpecs([]string{
		"refs/heads/*:refs/heads/*",
		"+refs/heads/*:refs/heads/*",
		"refs/heads/a",
		"refs/heads/b:",
		"refs/heads/*",
		"a",
		":refs/heads/a",
		"refs/heads/nope",
	}, local)
	want := []string{
		"refs/heads/a:refs/heads/a",
		"refs/heads/b:refs/heads/b",
		"+refs/heads/a:refs/heads/a",
		"+refs/heads/b:refs/heads/b",
		"refs/heads/a:refs/heads/a",
		"refs/heads/b:refs/heads/b",
		"refs/heads/a:refs/heads/a",
		"refs/heads/b:refs/heads/b",
		"refs/heads/a:refs/heads/a",
		":refs/heads/a",
		"refs/heads/nope",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("expanded specs = %v\nwant             = %v", got, want)
	}
}

// TestParity_PushWildcardWithForceWithLease 是 issue #312 的复现：
// RefSpecs=[refs/heads/*:refs/heads/*] + lease 单 ref b，本地 b 非快进。
// native 条件强推 b 成功；旧 gogit 因通配 spec 不匹配 lease 而把 b 当
// 快进-only，整次 push 客户端报 non-fast-forward。期望两后端都成功、
// 远端 b 被强推到本地值、未 lease 的快进兄弟 a 也正常更新。
func TestParity_PushWildcardWithForceWithLease(t *testing.T) {
	ctx := context.Background()
	for name, b := range map[string]CoreOps{
		"native": newTestNativeBackend(t),
		"gogit":  newTestGoGitBackend(t),
	} {
		t.Run(name+" leased ref is force-updated", func(t *testing.T) {
			origin, _, clone, remote := wildcardLeaseSetup(t)
			res, err := b.Push(ctx, PushOptions{
				RepoPath:       clone,
				Remote:         "origin",
				RefSpecs:       []string{"refs/heads/*:refs/heads/*"},
				ForceWithLease: remote,
			})
			if err != nil {
				t.Fatalf("wildcard push with lease on b must succeed: %v", err)
			}
			if res == nil {
				t.Fatal("PushResult = nil, want a report")
			}
			if got, want := gitOutput(t, origin, "rev-parse", "refs/heads/b"), gitOutput(t, clone, "rev-parse", "refs/heads/b"); got != want {
				t.Fatalf("leased ref b on origin = %s, want force-updated %s", got, want)
			}
			if got, want := gitOutput(t, origin, "rev-parse", "refs/heads/a"), gitOutput(t, clone, "rev-parse", "refs/heads/a"); got != want {
				t.Fatalf("unleased fast-forward sibling a on origin = %s, want %s", got, want)
			}
			if !slices.Contains(res.PushedRefs, "b") {
				t.Fatalf("PushedRefs = %v, want to contain leased ref b", res.PushedRefs)
			}
		})

		t.Run(name+" unleased non-FF sibling is still rejected", func(t *testing.T) {
			origin, seed, clone, remote := wildcardLeaseSetup(t)
			// 远端 a 被别处推进 ⇒ 本地 a 变成非快进（且没有 lease）。
			gitOutput(t, seed, "checkout", "-q", "a")
			commitFile(t, seed, "a.txt", "a remote", "advance a remotely")
			gitOutput(t, seed, "push", "-q", "origin", "a")
			advancedA := gitOutput(t, origin, "rev-parse", "refs/heads/a")

			_, err := b.Push(ctx, PushOptions{
				RepoPath:       clone,
				Remote:         "origin",
				RefSpecs:       []string{"refs/heads/*:refs/heads/*"},
				ForceWithLease: remote, // 只 lease b，a 未 lease
			})
			if err == nil {
				t.Fatal("push must fail: unleased sibling a is non-fast-forward on the remote")
			}
			// 安全不变量：未 lease 的 a 绝不能被通配 + lease 误强推覆盖。
			if got := gitOutput(t, origin, "rev-parse", "refs/heads/a"); got != advancedA {
				t.Fatalf("unleased sibling a was overwritten: origin a = %s, want %s", got, advancedA)
			}
		})
	}
}
