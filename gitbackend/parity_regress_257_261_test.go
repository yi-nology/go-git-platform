package gitbackend

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
)

// 本文件钉住 #257–#261 的跨后端奇偶 / 回归契约。

// --- #257：ListBranches 跨后端口径（IsCurrent / Hash / Email）---

// localBranchRows 返回非 remote 的真实分支行（跳过 native 游离 HEAD 的
// "(HEAD detached ...)" 伪分支）。
func localBranchRows(rows []BranchDetail) map[string]BranchDetail {
	out := map[string]BranchDetail{}
	for _, bd := range rows {
		if bd.IsRemote || strings.HasPrefix(bd.Name, "(HEAD detached") {
			continue
		}
		out[bd.Name] = bd
	}
	return out
}

// assertBranchFieldsParity 比较两后端共同真实分支的可比字段（Date 另行
// 解析口径一致，不在此比较——时区格式差异不是本 issue 的对象）。
func assertBranchFieldsParity(t *testing.T, nativeRows, gogitRows []BranchDetail) {
	t.Helper()
	nm, gm := localBranchRows(nativeRows), localBranchRows(gogitRows)
	if len(nm) != len(gm) {
		t.Fatalf("local branch set diverges: native=%v gogit=%v", nm, gm)
	}
	for name, n := range nm {
		g, ok := gm[name]
		if !ok {
			t.Fatalf("branch %q missing on gogit (native=%v)", name, nm)
		}
		if n.Name != g.Name || n.Hash != g.Hash || n.IsCurrent != g.IsCurrent ||
			n.IsRemote != g.IsRemote || n.Remote != g.Remote || n.Upstream != g.Upstream ||
			n.Author != g.Author || n.Email != g.Email || n.Message != g.Message {
			t.Errorf("branch %q diverges across backends:\n native=%+v\n gogit =%+v", name, n, g)
		}
	}
}

// TestParity_ListBranches_SameTipAndFieldShape：同 tip 多分支时只有真正
// checkout 的分支标 IsCurrent；两侧 Hash 都是 40 位全量 SHA、Email 都不带
// 尖括号。
func TestParity_ListBranches_SameTipAndFieldShape(t *testing.T) {
	ctx := context.Background()
	repo := createTestRepo(t)
	main := currentBranch(t, repo)
	tip := commitFile(t, repo, "second.txt", "second", "second")
	older := gitOutput(t, repo, "rev-parse", "HEAD~1")
	gitOutput(t, repo, "branch", "same-tip")
	gitOutput(t, repo, "branch", "behind", "HEAD~1")

	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	nativeRows, err := native.ListBranches(ctx, repo)
	if err != nil {
		t.Fatalf("native ListBranches: %v", err)
	}
	gogitRows, err := gogit.ListBranches(ctx, repo)
	if err != nil {
		t.Fatalf("gogit ListBranches: %v", err)
	}

	wantHash := map[string]string{main: tip, "same-tip": tip, "behind": older}
	for _, tc := range []struct {
		name string
		rows []BranchDetail
	}{
		{"native", nativeRows},
		{"gogit", gogitRows},
	} {
		rows := localBranchRows(tc.rows)
		currents := 0
		for name, bd := range rows {
			if bd.IsCurrent {
				currents++
				if name != main {
					t.Errorf("%s: IsCurrent set on %q, want only %q", tc.name, name, main)
				}
			}
			if bd.Hash != wantHash[name] || len(bd.Hash) != 40 {
				t.Errorf("%s: %q Hash = %q (len %d), want full 40-char %q", tc.name, name, bd.Hash, len(bd.Hash), wantHash[name])
			}
			if bd.Email != "test@test.com" {
				t.Errorf("%s: %q Email = %q, want bare address without angle brackets", tc.name, name, bd.Email)
			}
			if bd.Author != "Test" {
				t.Errorf("%s: %q Author = %q, want Test", tc.name, name, bd.Author)
			}
		}
		if currents != 1 {
			t.Errorf("%s: %d branches marked IsCurrent, want exactly 1", tc.name, currents)
		}
		if len(rows) != 3 {
			t.Errorf("%s: expected 3 local branches, got %v", tc.name, rows)
		}
	}
	assertBranchFieldsParity(t, nativeRows, gogitRows)
}

// TestParity_ListBranches_DetachedHead：游离 HEAD 下没有任何真实分支是
// current（native 只把 "(HEAD detached ...)" 伪条目标 current；gogit 不列
// 该伪条目）。
func TestParity_ListBranches_DetachedHead(t *testing.T) {
	ctx := context.Background()
	repo := createTestRepo(t)
	main := currentBranch(t, repo)
	tip := headHash(t, repo)
	gitOutput(t, repo, "branch", "same-tip")
	gitOutput(t, repo, "checkout", "-q", "--detach", "HEAD")

	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	nativeRows, err := native.ListBranches(ctx, repo)
	if err != nil {
		t.Fatalf("native ListBranches: %v", err)
	}
	gogitRows, err := gogit.ListBranches(ctx, repo)
	if err != nil {
		t.Fatalf("gogit ListBranches: %v", err)
	}

	nativePseudo, gogitPseudo := 0, 0
	for _, tc := range []struct {
		name string
		rows []BranchDetail
	}{
		{"native", nativeRows},
		{"gogit", gogitRows},
	} {
		for _, bd := range tc.rows {
			if bd.IsRemote {
				continue
			}
			if strings.HasPrefix(bd.Name, "(HEAD detached") {
				if tc.name == "native" {
					nativePseudo++
				} else {
					gogitPseudo++
				}
				if !bd.IsCurrent {
					t.Errorf("%s: detached pseudo entry %q must be current", tc.name, bd.Name)
				}
				continue
			}
			if bd.IsCurrent {
				t.Errorf("%s: real branch %q marked IsCurrent on detached HEAD", tc.name, bd.Name)
			}
			if bd.Hash != tip || len(bd.Hash) != 40 {
				t.Errorf("%s: %q Hash = %q (len %d), want %q", tc.name, bd.Name, bd.Hash, len(bd.Hash), tip)
			}
			if bd.Email != "test@test.com" {
				t.Errorf("%s: %q Email = %q, want bare address", tc.name, bd.Name, bd.Email)
			}
		}
	}
	for _, bd := range nativeRows {
		if !bd.IsRemote && bd.Name == main && bd.IsCurrent {
			t.Errorf("native: checked-out-before branch %q still current on detached HEAD", main)
		}
	}
	if nativePseudo != 1 {
		t.Errorf("native: expected exactly one detached pseudo entry, got %d (rows=%v)", nativePseudo, nativeRows)
	}
	if gogitPseudo != 0 {
		t.Errorf("gogit: unexpected detached pseudo entry count %d", gogitPseudo)
	}
	assertBranchFieldsParity(t, nativeRows, gogitRows)
}

// --- #258：gogit GetCommit/CherryPick 接受任意 rev ---

// TestParity_GetCommit_AcceptsRevs：HEAD / 分支名 / 短 SHA / 全 SHA / tag
// 在两后端解析到同一提交。
func TestParity_GetCommit_AcceptsRevs(t *testing.T) {
	ctx := context.Background()
	repo := createTestRepo(t)
	main := currentBranch(t, repo)
	tip := commitFile(t, repo, "a.txt", "a", "second")
	gitOutput(t, repo, "tag", "v-tag")

	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	for _, rev := range []string{"HEAD", main, tip[:8], tip, "v-tag"} {
		nc, nerr := native.GetCommit(ctx, repo, rev)
		if nerr != nil {
			t.Fatalf("native GetCommit(%q): %v", rev, nerr)
		}
		gc, gerr := gogit.GetCommit(ctx, repo, rev)
		if gerr != nil {
			t.Errorf("gogit GetCommit(%q): %v", rev, gerr)
			continue
		}
		if gc.Hash != tip || gc.Hash != nc.Hash {
			t.Errorf("GetCommit(%q): gogit Hash=%q native Hash=%q want %q", rev, gc.Hash, nc.Hash, tip)
		}
		if gc.Message != nc.Message || gc.Message != "second" {
			t.Errorf("GetCommit(%q): gogit Message=%q native=%q want %q", rev, gc.Message, nc.Message, "second")
		}
		if gc.Author != nc.Author || gc.Author != "Test" {
			t.Errorf("GetCommit(%q): gogit Author=%q native=%q want Test", rev, gc.Author, nc.Author)
		}
	}
	if _, err := gogit.GetCommit(ctx, repo, "no-such-rev"); err == nil {
		t.Error("gogit GetCommit(no-such-rev) = nil error, want failure")
	}
}

// TestParity_CherryPick_AcceptsRevs：分支名 / 短 SHA / tag 作为 cherry-pick
// 的 rev 在两后端一致生效；未知 rev 报错。
func TestParity_CherryPick_AcceptsRevs(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		mk   func(t *testing.T) GitBackend
	}{
		{"native", func(t *testing.T) GitBackend { return newTestNativeBackend(t) }},
		{"gogit", func(t *testing.T) GitBackend { return newTestGoGitBackend(t) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.mk(t)
			repo := createTestRepo(t)
			main := currentBranch(t, repo)

			// 分支名 rev。
			gitOutput(t, repo, "checkout", "-q", "-b", "pick-by-branch")
			commitFile(t, repo, "b.txt", "branch", "pick branch")
			gitOutput(t, repo, "checkout", "-q", main)
			if err := b.CherryPick(ctx, repo, "pick-by-branch"); err != nil {
				t.Fatalf("CherryPick(branch): %v", err)
			}
			if got := gitOutput(t, repo, "log", "-1", "--pretty=%s"); got != "pick branch" {
				t.Errorf("branch rev: HEAD subject = %q, want pick branch", got)
			}

			// 短 SHA rev。
			gitOutput(t, repo, "checkout", "-q", "-b", "pick-by-sha")
			shaTip := commitFile(t, repo, "s.txt", "sha", "pick sha")
			gitOutput(t, repo, "checkout", "-q", main)
			if err := b.CherryPick(ctx, repo, shaTip[:8]); err != nil {
				t.Fatalf("CherryPick(short sha): %v", err)
			}
			if got := gitOutput(t, repo, "log", "-1", "--pretty=%s"); got != "pick sha" {
				t.Errorf("short SHA rev: HEAD subject = %q, want pick sha", got)
			}

			// tag rev。
			gitOutput(t, repo, "checkout", "-q", "-b", "pick-by-tag")
			commitFile(t, repo, "t.txt", "tag", "pick tag")
			gitOutput(t, repo, "tag", "pick-tag")
			gitOutput(t, repo, "checkout", "-q", main)
			if err := b.CherryPick(ctx, repo, "pick-tag"); err != nil {
				t.Fatalf("CherryPick(tag): %v", err)
			}
			if got := gitOutput(t, repo, "log", "-1", "--pretty=%s"); got != "pick tag" {
				t.Errorf("tag rev: HEAD subject = %q, want pick tag", got)
			}

			if err := b.CherryPick(ctx, repo, "no-such-rev"); err == nil {
				t.Error("CherryPick(no-such-rev) = nil, want failure")
			}
		})
	}
}

// --- #259：native 错误哨兵在 locale 变化 / linked worktree 下不丢 ---

// TestNative_LocaleForcedToC_SentinelsStable：用一个「只有 LC_ALL=C 且
// LANGUAGE=C 才转发真 git」的包装脚本模拟 gettext 本地化（否则输出非英文
// stderr 并退出 128）。旧实现继承父进程 locale ⇒ 包装脚本走本地化分支，
// 所有基于英文子串的哨兵分类全部丢失；修复后强制 C locale ⇒ 哨兵稳定。
func TestNative_LocaleForcedToC_SentinelsStable(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available:", err)
	}
	b := newTestNativeBackend(t)
	repo := createTestRepo(t)
	main := currentBranch(t, repo)
	gitOutput(t, repo, "tag", "v1")

	wrapper := filepath.Join(t.TempDir(), "git")
	quotedGit := strings.ReplaceAll(realGit, "'", "'\\''")
	script := "#!/bin/sh\n" +
		"if [ \"${LC_ALL:-}\" = \"C\" ] && [ \"${LANGUAGE:-}\" = \"C\" ]; then\n" +
		"  exec '" + quotedGit + "' \"$@\"\n" +
		"fi\n" +
		"printf 'fatal: message localisee (non-English)\n' >&2\n" +
		"exit 128\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatalf("write git wrapper: %v", err)
	}

	// 父进程 locale 设置为非 C：runGitEnvText 必须在子进程 env 末尾覆盖。
	t.Setenv("LC_ALL", "fr_FR.UTF-8")
	t.Setenv("LANGUAGE", "fr")
	t.Setenv("LANG", "fr_FR.UTF-8")
	b.gitPath = wrapper

	ctx := context.Background()
	if err := b.DeleteBranch(ctx, repo, "missing"); !errors.Is(err, ErrBranchNotFound) {
		t.Errorf("DeleteBranch(missing) = %v, want ErrBranchNotFound", err)
	}
	if err := b.CreateBranch(ctx, repo, main, ""); !errors.Is(err, ErrBranchExists) {
		t.Errorf("CreateBranch(existing) = %v, want ErrBranchExists", err)
	}
	if err := b.CreateTag(ctx, repo, "v1", ""); !errors.Is(err, ErrTagExists) {
		t.Errorf("CreateTag(existing) = %v, want ErrTagExists", err)
	}
	if _, err := b.GetFileAtRevision(ctx, repo, "missing.txt", "HEAD"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("GetFileAtRevision(missing) = %v, want ErrFileNotFound", err)
	}
	if _, err := b.GetBlob(ctx, repo, "HEAD", "missing.txt"); !errors.Is(err, ErrFileNotFound) {
		t.Errorf("GetBlob(missing) = %v, want ErrFileNotFound", err)
	}
}

// TestNative_DeleteBranch_LinkedWorktreeBranchInUse：被 linked worktree
// checkout 的分支，git 2.30+ 的 stderr 是 "cannot delete branch 'x' used by
// worktree at ..."（不含 "checked out"）——必须仍分类成 ErrBranchInUse。
func TestNative_DeleteBranch_LinkedWorktreeBranchInUse(t *testing.T) {
	b := newTestNativeBackend(t)
	repo := createTestRepo(t)
	gitOutput(t, repo, "branch", "HEADER")
	wt := filepath.Join(t.TempDir(), "wt")
	gitOutput(t, repo, "worktree", "add", wt, "HEADER")

	err := b.DeleteBranch(context.Background(), repo, "HEADER")
	if !errors.Is(err, ErrBranchInUse) {
		t.Fatalf("DeleteBranch(worktree branch) = %v, want ErrBranchInUse", err)
	}
	if got := gitOutput(t, repo, "rev-parse", "--verify", "refs/heads/HEADER"); got == "" {
		t.Error("linked-worktree branch ref was deleted despite refusal")
	}
}

// --- #260：FetchResult / mirror PushedRefs 顺序确定 ---

// TestDiffFetchRefs_DeterministicSortedOrder：共享分类引擎对 map 输入输出
// 按字典序排序，多次调用（map 迭代顺序随机）结果逐项一致。
func TestDiffFetchRefs_DeterministicSortedOrder(t *testing.T) {
	before := map[string]string{
		"refs/remotes/origin/zeta":   "1",
		"refs/remotes/origin/mango":  "1",
		"refs/remotes/origin/alpha":  "1",
		"refs/remotes/origin/gone-b": "1",
		"refs/remotes/origin/main":   "m1",
		"refs/tags/v1":               "t1",
		"refs/tags/untouched-legacy": "t0",
	}
	after := map[string]string{
		"refs/remotes/origin/zeta":   "2",
		"refs/remotes/origin/alpha":  "2",
		"refs/remotes/origin/zebra":  "n",
		"refs/remotes/origin/beta":   "n",
		"refs/remotes/origin/main":   "m1",
		"refs/tags/v1":               "t1",
		"refs/tags/v2":               "t2",
		"refs/tags/v10":              "t3",
		"refs/tags/untouched-legacy": "t0",
	}
	want := FetchResult{
		FetchedRefs: []string{
			"refs/remotes/origin/alpha",
			"refs/remotes/origin/beta",
			"refs/remotes/origin/zebra",
			"refs/remotes/origin/zeta",
			"refs/tags/v10",
			"refs/tags/v2",
		},
		NewBranches:   []string{"beta", "zebra"},
		UpdatedBranch: []string{"alpha", "zeta"},
		DeletedBranch: []string{"gone-b", "mango"},
		NewTags:       []string{"v10", "v2"},
	}
	for i := 0; i < 64; i++ {
		got := diffFetchRefs("origin", before, after)
		if !slices.Equal(got.FetchedRefs, want.FetchedRefs) ||
			!slices.Equal(got.NewBranches, want.NewBranches) ||
			!slices.Equal(got.UpdatedBranch, want.UpdatedBranch) ||
			!slices.Equal(got.DeletedBranch, want.DeletedBranch) ||
			!slices.Equal(got.NewTags, want.NewTags) {
			t.Fatalf("iteration %d: non-deterministic/unsorted FetchResult:\n got=%+v\nwant=%+v", i, got, want)
		}
	}
}

// TestMirrorPushedRefs_DeterministicSortedOrder：mirror 推送结果切片来自
// map 差分，必须排序输出。
func TestMirrorPushedRefs_DeterministicSortedOrder(t *testing.T) {
	h1 := plumbing.NewHash("1111111111111111111111111111111111111111")
	h2 := plumbing.NewHash("2222222222222222222222222222222222222222")
	h3 := plumbing.NewHash("3333333333333333333333333333333333333333")
	local := map[string]plumbing.Hash{
		"refs/heads/zeta":  h2,
		"refs/heads/alpha": h2,
		"refs/heads/mid":   h2,
		"refs/heads/main":  h1,
		"refs/tags/v2":     h3,
	}
	before := map[string]plumbing.Hash{
		"refs/heads/main":    h1,
		"refs/heads/removed": h1,
		"refs/tags/v1":       h1,
	}
	want := []string{"alpha", "mid", "removed", "v1", "v2", "zeta"}
	for i := 0; i < 64; i++ {
		if got := mirrorPushedRefs(local, before); !slices.Equal(got, want) {
			t.Fatalf("iteration %d: PushedRefs = %v, want %v", i, got, want)
		}
	}
}

// TestParity_Fetch_MultiRefSortedOrder：多 ref fetch 的 FetchResult 各切片
// 在两后端都按字典序输出（不是 map 迭代序）。
func TestParity_Fetch_MultiRefSortedOrder(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		mk   func(t *testing.T) GitBackend
	}{
		{"native", func(t *testing.T) GitBackend { return newTestNativeBackend(t) }},
		{"gogit", func(t *testing.T) GitBackend { return newTestGoGitBackend(t) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.mk(t)
			origin := bareOrigin(t)
			seed := t.TempDir()
			gitOutput(t, seed, "init", "--initial-branch=main")
			gitOutput(t, seed, "config", "user.email", "test@test.com")
			gitOutput(t, seed, "config", "user.name", "Test")
			gitOutput(t, seed, "remote", "add", "origin", origin)
			commitFile(t, seed, "a.txt", "one", "first")
			gitOutput(t, seed, "push", "-q", "origin", "main")
			clone := t.TempDir()
			cloneRepo(t, origin, clone)
			// 去掉 clone 自带的 refs/remotes/origin/HEAD 符号引用并禁止
			// fetch 重建它（git >= 2.46 默认会重建）：本测试只针对分支/tag
			// 排序；符号引用的追踪差异不属于 #260。
			gitOutput(t, clone, "config", "remote.origin.followRemoteHEAD", "never")
			gitOutput(t, clone, "remote", "set-head", "origin", "-d")

			// clone 之后远端才长出非字母序的多个分支、tag，并前进 main。
			for _, n := range []string{"zeta", "alpha", "mid"} {
				gitOutput(t, seed, "branch", n)
			}
			for _, n := range []string{"v2", "v10", "v1"} {
				gitOutput(t, seed, "tag", n)
			}
			commitFile(t, seed, "a.txt", "two", "second")
			gitOutput(t, seed, "push", "-q", "origin", "main", "zeta", "alpha", "mid", "v2", "v10", "v1")

			res, err := b.Fetch(ctx, FetchOptions{RepoPath: clone, Tags: true})
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if want := []string{"alpha", "mid", "zeta"}; !slices.Equal(res.NewBranches, want) {
				t.Errorf("NewBranches = %v, want sorted %v", res.NewBranches, want)
			}
			if want := []string{"v1", "v10", "v2"}; !slices.Equal(res.NewTags, want) {
				t.Errorf("NewTags = %v, want sorted %v", res.NewTags, want)
			}
			if want := []string{"main"}; !slices.Equal(res.UpdatedBranch, want) {
				t.Errorf("UpdatedBranch = %v, want %v", res.UpdatedBranch, want)
			}
			if len(res.DeletedBranch) != 0 {
				t.Errorf("DeletedBranch = %v, want empty", res.DeletedBranch)
			}
			wantFetched := []string{
				"refs/remotes/origin/alpha",
				"refs/remotes/origin/main",
				"refs/remotes/origin/mid",
				"refs/remotes/origin/zeta",
				"refs/tags/v1",
				"refs/tags/v10",
				"refs/tags/v2",
			}
			if !slices.Equal(res.FetchedRefs, wantFetched) {
				t.Errorf("FetchedRefs = %v, want sorted %v", res.FetchedRefs, wantFetched)
			}
		})
	}
}

// --- #261：RebaseContinue 状态校验 ---

// TestGoGit_RebaseContinue_InvalidStateFailsLoudly：损坏/越界的 rebase 状态
// 必须显式失败并保留状态目录与已暂存的冲突解决，绝不能清状态并报成功。
func TestGoGit_RebaseContinue_InvalidStateFailsLoudly(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name        string
		msgnum, end string
	}{
		{"non-numeric msgnum", "x", "1"},
		{"non-numeric end", "0", "oops"},
		{"msgnum equals len", "1", "1"},
		{"msgnum beyond len", "2", "1"},
		{"negative msgnum", "-1", "1"},
		{"end disagrees with replay list", "0", "5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := newTestGoGitBackend(t)
			repo, main, topicTip := rebaseSetup(t)
			mainTip := gitOutput(t, repo, "rev-parse", main)

			// 暂停态夹具：分支移到 onto、冲突解决已暂存（dirty），state 记录回放位。
			gitOutput(t, repo, "checkout", "-q", "-B", "topic", main)
			if err := os.WriteFile(filepath.Join(repo, "topic.txt"), []byte("topic work"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitOutput(t, repo, "add", "topic.txt")
			stateDir := filepath.Join(repo, ".git", "rebase-merge")
			if err := os.MkdirAll(stateDir, 0o750); err != nil {
				t.Fatal(err)
			}
			write := func(name, value string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(stateDir, name), []byte(value), 0o600); err != nil {
					t.Fatalf("write %s: %v", name, err)
				}
			}
			write("orig-head", topicTip)
			write("onto", mainTip)
			write("head-name", "refs/heads/topic")
			write("msgnum", tc.msgnum)
			write("end", tc.end)

			err := b.RebaseContinue(ctx, repo)
			if err == nil {
				t.Fatal("RebaseContinue with corrupt/out-of-range state returned nil; want loud failure")
			}
			if !errors.Is(err, errInvalidRebaseState) {
				t.Errorf("error = %v, want errors.Is(err, errInvalidRebaseState)", err)
			}
			if _, statErr := os.Stat(stateDir); statErr != nil {
				t.Errorf("rebase state dir was removed on failure: %v", statErr)
			}
			if got := headHash(t, repo); got != mainTip {
				t.Errorf("HEAD = %s after failed RebaseContinue, want onto %s (no commit may be made)", got, mainTip)
			}
			if got := gitOutput(t, repo, "log", "-1", "--pretty=%s"); got != "main work" {
				t.Errorf("HEAD commit subject = %q, want main work (resolved commit must not be committed)", got)
			}
			if st := gitOutput(t, repo, "status", "--porcelain"); !strings.Contains(st, "topic.txt") {
				t.Errorf("staged conflict resolution lost: status=%q", st)
			}
		})
	}
}
