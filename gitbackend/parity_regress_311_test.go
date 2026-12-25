package gitbackend

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage"
)

// 本文件是 issue #311 的跨后端（native / gogit）回归测试：commit walker 的
// 排序（merge / 交叉合并 / 无关历史 / 相同时间戳）、浅克隆（depth 1/3）与
// divergence-bounded 成本。以 native 的 git 行为为真值。

// --- 测试夹具辅助 ---

// newDatedRepo 建一个带本地身份的仓库（不建初始提交），供固定时间戳的历史
// 夹具使用：排序测试不能依赖墙钟秒级分辨率。
func newDatedRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitOutput(t, dir, "init", "--initial-branch=main")
	gitOutput(t, dir, "config", "user.email", "test@test.com")
	gitOutput(t, dir, "config", "user.name", "Test")
	return dir
}

// commitFileAt 写文件并用固定 author/committer 日期提交，返回新 HEAD。
func commitFileAt(t *testing.T, dir, name, content, msg, date string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	gitOutput(t, dir, "add", name)
	gitAt(t, dir, date, "commit", "-q", "-m", msg)
	return headHash(t, dir)
}

// gitAt 以固定 author/committer 日期执行 git 命令（供建提交/合并夹具）。
func gitAt(t *testing.T, dir, date string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@test.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@test.com",
		"GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// commitInfoHashes 提取 CommitInfo 的哈希序。
func commitInfoHashes(cs []CommitInfo) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Hash)
	}
	return out
}

// assertCommitOrderParity 断言两后端的 GetCommitsBetween 返回逐条同序，
// 并返回该顺序供调用方断言期望值。
func assertCommitOrderParity(t *testing.T, repo, from, to string) []string {
	t.Helper()
	ctx := context.Background()
	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	nc, err := native.GetCommitsBetween(ctx, repo, from, to)
	if err != nil {
		t.Fatalf("native GetCommitsBetween(%q, %q): %v", from, to, err)
	}
	gc, err := gogit.GetCommitsBetween(ctx, repo, from, to)
	if err != nil {
		t.Fatalf("gogit GetCommitsBetween(%q, %q): %v", from, to, err)
	}
	nh := commitInfoHashes(nc)
	gh := commitInfoHashes(gc)
	if !slices.Equal(nh, gh) {
		t.Fatalf("commit order split (from=%q to=%q):\n native = %v\n gogit  = %v", from, to, nh, gh)
	}
	// native 的 git log 序是契约真值。
	logArgs := []string{"log", "--format=%H"}
	if from != "" {
		logArgs = append(logArgs, from+".."+to)
	} else {
		logArgs = append(logArgs, to)
	}
	if want := strings.Fields(gitOutput(t, repo, logArgs...)); !slices.Equal(nh, want) {
		t.Fatalf("native order != git log order for from=%q to=%q:\n native = %v\n git log = %v", from, to, nh, want)
	}
	return nh
}

// --- #311：commit walker 排序 / 分叉 / 浅克隆 / 成本 ---

// mergeHistoryOrderedFixture 构造 issue 复现场景：B 为基；
// main 上 M1(t2)；side 上 S1(t9)；M = merge(M1, S1)(t10)。
func mergeHistoryOrderedFixture(t *testing.T) (repo, base, m1, s1, merge string) {
	t.Helper()
	repo = newDatedRepo(t)
	base = commitFileAt(t, repo, "base.txt", "base", "B", "2026-01-01T00:00:01Z")
	m1 = commitFileAt(t, repo, "m1.txt", "m1", "M1", "2026-01-01T00:00:02Z")
	gitOutput(t, repo, "checkout", "-q", "-b", "side", base)
	s1 = commitFileAt(t, repo, "s1.txt", "s1", "S1", "2026-01-01T00:00:09Z")
	gitOutput(t, repo, "checkout", "-q", "main")
	gitAt(t, repo, "2026-01-01T00:00:10Z", "merge", "-q", "--no-ff", "side", "-m", "M")
	merge = headHash(t, repo)
	return repo, base, m1, s1, merge
}

// TestParity_GetCommitsBetween_MergeHistoryOrder 是 issue 的排序复现：
// native `git log B..M` = [M S1 M1]（S1 的 committer 时间晚于 M1）。
// 旧 gogit 的 preorder 给 [M M1 S1]，且 #311 前无任何时间排序。
func TestParity_GetCommitsBetween_MergeHistoryOrder(t *testing.T) {
	repo, base, m1, s1, merge := mergeHistoryOrderedFixture(t)
	got := assertCommitOrderParity(t, repo, base, merge)
	want := []string{merge, s1, m1}
	if !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v (both backends)", got, want)
	}
	// 全史（空 from）也必须双后端同序：committer 时间降序。
	full := assertCommitOrderParity(t, repo, "", merge)
	wantFull := []string{merge, s1, m1, base}
	if !slices.Equal(full, wantFull) {
		t.Fatalf("full history order = %v, want %v", full, wantFull)
	}
}

// TestParity_GetCommitsBetween_CrissCross 构造交叉合并（a 与 b 各合并对方
// 一次，产生两个 merge-base A1/B1）：范围提交与 ahead/behind 均须对齐。
func TestParity_GetCommitsBetween_CrissCross(t *testing.T) {
	ctx := context.Background()
	repo := newDatedRepo(t)
	base := commitFileAt(t, repo, "base.txt", "base", "B", "2026-01-01T00:00:01Z")

	gitOutput(t, repo, "checkout", "-q", "-b", "a", base)
	a1 := commitFileAt(t, repo, "a1.txt", "a1", "A1", "2026-01-01T00:00:02Z")
	gitOutput(t, repo, "checkout", "-q", "-b", "b", base)
	b1 := commitFileAt(t, repo, "b1.txt", "b1", "B1", "2026-01-01T00:00:03Z")

	// A2 = merge(A1, B1)；B2 = merge(B1, A1)：两个独立的交叉合并。
	gitOutput(t, repo, "checkout", "-q", "a")
	gitAt(t, repo, "2026-01-01T00:00:04Z", "merge", "-q", "--no-ff", b1, "-m", "A2")
	a2 := headHash(t, repo)
	gitOutput(t, repo, "checkout", "-q", "b")
	gitAt(t, repo, "2026-01-01T00:00:05Z", "merge", "-q", "--no-ff", a1, "-m", "B2")

	gitOutput(t, repo, "checkout", "-q", "a")
	a3 := commitFileAt(t, repo, "a3.txt", "a3", "A3", "2026-01-01T00:00:06Z")
	gitOutput(t, repo, "checkout", "-q", "b")
	b3 := commitFileAt(t, repo, "b3.txt", "b3", "B3", "2026-01-01T00:00:07Z")

	// 两个 merge-base（A1、B1）必须都被排除：A 侧独有 = {A3, A2}。
	got := assertCommitOrderParity(t, repo, b3, a3)
	want := []string{a3, a2}
	if !slices.Equal(got, want) {
		t.Fatalf("criss-cross exclusive commits = %v, want %v", got, want)
	}

	// ahead/behind：两后端均 2/2（旧实现靠单 merge-base 会算错）。
	gitOutput(t, repo, "update-ref", "refs/remotes/origin/b", b3)
	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	na, nb, err := native.GetBranchSyncInfo(ctx, repo, "a", "origin/b")
	if err != nil {
		t.Fatalf("native GetBranchSyncInfo: %v", err)
	}
	ga, gb, err := gogit.GetBranchSyncInfo(ctx, repo, "a", "origin/b")
	if err != nil {
		t.Fatalf("gogit GetBranchSyncInfo: %v", err)
	}
	if na != 2 || nb != 2 {
		t.Fatalf("native ahead/behind = %d/%d, want 2/2 (ahead=%s behind=%s)", na, nb, a3, b3)
	}
	if ga != na || gb != nb {
		t.Fatalf("ahead/behind split: gogit=%d/%d native=%d/%d", ga, gb, na, nb)
	}
}

// TestParity_GetCommitsBetween_UnrelatedHistories：无共同祖先时范围 = 目标
// 侧全史，两后端同序；ahead/behind = 各自全史计数。
func TestParity_GetCommitsBetween_UnrelatedHistories(t *testing.T) {
	ctx := context.Background()
	repo := newDatedRepo(t)
	mainTip := commitFileAt(t, repo, "main.txt", "main", "main", "2026-01-01T00:00:01Z")

	gitOutput(t, repo, "checkout", "-q", "--orphan", "other")
	gitOutput(t, repo, "rm", "-q", "-rf", ".")
	r1 := commitFileAt(t, repo, "r1.txt", "r1", "R1", "2026-01-01T00:00:02Z")
	r2 := commitFileAt(t, repo, "r2.txt", "r2", "R2", "2026-01-01T00:00:03Z")

	got := assertCommitOrderParity(t, repo, mainTip, r2)
	want := []string{r2, r1}
	if !slices.Equal(got, want) {
		t.Fatalf("unrelated range = %v, want %v", got, want)
	}

	gitOutput(t, repo, "update-ref", "refs/remotes/origin/main", mainTip)
	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	na, nb, err := native.GetBranchSyncInfo(ctx, repo, "other", "origin/main")
	if err != nil {
		t.Fatalf("native GetBranchSyncInfo: %v", err)
	}
	ga, gb, err := gogit.GetBranchSyncInfo(ctx, repo, "other", "origin/main")
	if err != nil {
		t.Fatalf("gogit GetBranchSyncInfo: %v", err)
	}
	if na != 2 || nb != 1 {
		t.Fatalf("native ahead/behind = %d/%d, want 2/1", na, nb)
	}
	if ga != na || gb != nb {
		t.Fatalf("ahead/behind split: gogit=%d/%d native=%d/%d", ga, gb, na, nb)
	}
}

// TestParity_GetCommitsBetween_IdenticalTimestamps：所有提交同一 committer
// 时间戳时，两后端必须同序（等时间戳保持 git log 的发现序：merge 在前、
// 第一父先于第二父）且重复调用确定。
func TestParity_GetCommitsBetween_IdenticalTimestamps(t *testing.T) {
	ts := "2026-01-01T00:00:01Z"
	repo := newDatedRepo(t)
	base := commitFileAt(t, repo, "base.txt", "base", "B", ts)
	m1 := commitFileAt(t, repo, "m1.txt", "m1", "M1", ts)
	gitOutput(t, repo, "checkout", "-q", "-b", "side", base)
	s1 := commitFileAt(t, repo, "s1.txt", "s1", "S1", ts)
	gitOutput(t, repo, "checkout", "-q", "main")
	gitAt(t, repo, ts, "merge", "-q", "--no-ff", "side", "-m", "M")
	merge := headHash(t, repo)

	got := assertCommitOrderParity(t, repo, base, merge)
	want := []string{merge, m1, s1}
	if !slices.Equal(got, want) {
		t.Fatalf("identical-timestamp order = %v, want %v (git log date order)", got, want)
	}
	// 确定性：同一调用重复两次结果逐条一致（排除 map 迭代等非确定性）。
	ctx := context.Background()
	gogit := newTestGoGitBackend(t)
	for i := 0; i < 3; i++ {
		again, err := gogit.GetCommitsBetween(ctx, repo, base, merge)
		if err != nil {
			t.Fatalf("gogit GetCommitsBetween: %v", err)
		}
		if h := commitInfoHashes(again); !slices.Equal(h, want) {
			t.Fatalf("run %d: gogit order = %v, want deterministic %v", i, h, want)
		}
	}
}

// shallowCloneFixture 在 bare origin 上造 5 个线性提交并做 depth 浅克隆，
// 再在克隆里加一个本地提交（issue 的复现现场）。
func shallowCloneFixture(t *testing.T, depth int) (origin, clone, localHash string) {
	t.Helper()
	origin = bareOrigin(t)
	seed := t.TempDir()
	gitOutput(t, seed, "init", "--initial-branch=main")
	gitOutput(t, seed, "config", "user.email", "test@test.com")
	gitOutput(t, seed, "config", "user.name", "Test")
	gitOutput(t, seed, "remote", "add", "origin", origin)
	commitFile(t, seed, "base.txt", "base", "c0")
	gitOutput(t, seed, "push", "-q", "origin", "main")
	for i := 1; i <= 5; i++ {
		commitFile(t, seed, fmt.Sprintf("f%d.txt", i), fmt.Sprintf("v%d", i), fmt.Sprintf("c%d", i))
	}
	gitOutput(t, seed, "push", "-q", "origin", "main")

	clone = t.TempDir()
	if out, err := exec.Command("git", "clone", "-q", "--depth", strconv.Itoa(depth), "file://"+origin, clone).CombinedOutput(); err != nil {
		t.Fatalf("git clone --depth %d: %v\n%s", depth, err, out)
	}
	gitOutput(t, clone, "config", "user.email", "test@test.com")
	gitOutput(t, clone, "config", "user.name", "Test")
	localHash = commitFile(t, clone, "local.txt", "local", "local work")
	return origin, clone, localHash
}

// TestParity_ShallowClone_Depth：depth 1 与 depth 3 的浅克隆 + 一个本地提交。
// 旧 gogit 走到浅克隆边界就下探被裁剪的父对象：depth 3 曾可用、v1.20.5
// GetStatus 静默 0/0、GetBranchSyncInfo/GetCommitsBetween 报 object not found。
// 期望两后端都给出 1/0 且 GetCommitsBetween 不触碰边界外对象。
func TestParity_ShallowClone_Depth(t *testing.T) {
	ctx := context.Background()
	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	for _, depth := range []int{1, 3} {
		t.Run("depth"+strconv.Itoa(depth), func(t *testing.T) {
			_, clone, localHash := shallowCloneFixture(t, depth)
			if b, err := os.ReadFile(filepath.Join(clone, ".git", "shallow")); err != nil || len(strings.TrimSpace(string(b))) == 0 {
				t.Fatalf("fixture must be a shallow clone (.git/shallow): %v %q", err, b)
			}
			upstreamTip := gitOutput(t, clone, "rev-parse", "origin/main")

			// GetStatus ahead/behind = 1/0（旧 gogit 在 depth 3 上静默 0/0）。
			for name, b := range map[string]GitBackend{"native": native, "gogit": gogit} {
				st, err := b.GetStatus(ctx, clone)
				if err != nil {
					t.Fatalf("%s GetStatus: %v", name, err)
				}
				if st.Ahead != 1 || st.Behind != 0 {
					t.Fatalf("%s GetStatus ahead/behind = %d/%d, want 1/0", name, st.Ahead, st.Behind)
				}
			}

			// GetBranchSyncInfo = 1/0，不得 object not found。
			na, nb, err := native.GetBranchSyncInfo(ctx, clone, "main", "origin/main")
			if err != nil {
				t.Fatalf("native GetBranchSyncInfo: %v", err)
			}
			ga, gb, err := gogit.GetBranchSyncInfo(ctx, clone, "main", "origin/main")
			if err != nil {
				t.Fatalf("gogit GetBranchSyncInfo on shallow clone: %v", err)
			}
			if na != 1 || nb != 0 || ga != na || gb != nb {
				t.Fatalf("GetBranchSyncInfo split: native=%d/%d gogit=%d/%d, want 1/0", na, nb, ga, gb)
			}

			// 范围提交 = 本地那一个提交。
			got := assertCommitOrderParity(t, clone, upstreamTip, "main")
			if !slices.Equal(got, []string{localHash}) {
				t.Fatalf("origin/main..main = %v, want [%s]", got, localHash)
			}

			// 空 from 的全史遍历停在浅克隆边界：长度 = depth + 1（本地提交）。
			nh := commitInfoHashes(mustCommits(t, native, ctx, clone, "", "main"))
			gh := commitInfoHashes(mustCommits(t, gogit, ctx, clone, "", "main"))
			if !slices.Equal(nh, gh) {
				t.Fatalf("shallow full-history split: native=%v gogit=%v", nh, gh)
			}
			if len(gh) != depth+1 {
				t.Fatalf("shallow full history length = %d, want %d (depth %d + local commit): %v", len(gh), depth+1, depth, gh)
			}
			if gh[0] != localHash {
				t.Fatalf("newest commit = %s, want local %s", gh[0], localHash)
			}
		})
	}
}

func mustCommits(t *testing.T, b CommitOps, ctx context.Context, repo, from, to string) []CommitInfo {
	t.Helper()
	cs, err := b.GetCommitsBetween(ctx, repo, from, to)
	if err != nil {
		t.Fatalf("GetCommitsBetween(%q, %q): %v", from, to, err)
	}
	return cs
}

// countingStorer 统计 go-git 从存储加载的对象数（每次 EncodedObject 记一次），
// 用来把「遍历成本与分叉规模成正比、而非与仓库全史成正比」钉成回归。
type countingStorer struct {
	storage.Storer
	loads int
}

func (s *countingStorer) EncodedObject(t plumbing.ObjectType, h plumbing.Hash) (plumbing.EncodedObject, error) {
	s.loads++
	return s.Storer.EncodedObject(t, h)
}

// buildDatedCommitRepo 用 go-git plumbing 直接写对象（避免 2000 次 git
// 子进程）：线性 main 链 + 3 个分叉提交。
func buildDatedCommitRepo(t *testing.T) (dir string, mainTip, sideTip plumbing.Hash) {
	t.Helper()
	dir = t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatalf("PlainInit: %v", err)
	}
	st := repo.Storer

	treeObj := st.NewEncodedObject()
	if err := (&object.Tree{}).Encode(treeObj); err != nil {
		t.Fatalf("encode empty tree: %v", err)
	}
	treeHash, err := st.SetEncodedObject(treeObj)
	if err != nil {
		t.Fatalf("store empty tree: %v", err)
	}

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mk := func(parent plumbing.Hash, i int) plumbing.Hash {
		sig := object.Signature{Name: "Test", Email: "test@test.com", When: base.Add(time.Duration(i) * time.Second)}
		c := &object.Commit{
			Author:       sig,
			Committer:    sig,
			Message:      fmt.Sprintf("commit %d", i),
			TreeHash:     treeHash,
			ParentHashes: nil,
		}
		if parent != plumbing.ZeroHash {
			c.ParentHashes = []plumbing.Hash{parent}
		}
		obj := st.NewEncodedObject()
		if err := c.Encode(obj); err != nil {
			t.Fatalf("encode commit %d: %v", i, err)
		}
		h, err := st.SetEncodedObject(obj)
		if err != nil {
			t.Fatalf("store commit %d: %v", i, err)
		}
		return h
	}

	const total = 2000
	prev := plumbing.ZeroHash
	for i := 0; i < total; i++ {
		prev = mk(prev, i)
	}
	mainTip = prev
	for i := 0; i < 3; i++ {
		prev = mk(prev, total+i)
	}
	sideTip = prev

	if err := st.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName("main"), mainTip)); err != nil {
		t.Fatal(err)
	}
	if err := st.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName("side"), sideTip)); err != nil {
		t.Fatal(err)
	}
	if err := st.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName("main"))); err != nil {
		t.Fatal(err)
	}
	return dir, mainTip, sideTip
}

// TestGoGit_CommitWalk_BoundedCost：2000 提交历史 + 3 提交分叉，对象加载计数
// 必须与分叉规模同阶，而不是与 2000 条全史同阶（旧实现两条 reachableCommitSet
// 会把双侧全史都物化）。
func TestGoGit_CommitWalk_BoundedCost(t *testing.T) {
	dir, mainTip, sideTip := buildDatedCommitRepo(t)
	open, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatalf("PlainOpen: %v", err)
	}
	counter := &countingStorer{Storer: open.Storer}
	open.Storer = counter

	// ahead/behind: side 比 main 多 3 个提交，main 侧 0 个。
	ahead, behind, err := aheadBehindOf(open, sideTip, mainTip)
	if err != nil {
		t.Fatalf("aheadBehindOf: %v", err)
	}
	if ahead != 3 || behind != 0 {
		t.Fatalf("ahead/behind = %d/%d, want 3/0", ahead, behind)
	}
	if counter.loads > 16 {
		t.Fatalf("aheadBehindOf loaded %d objects for a 3-commit divergence in a 2000-commit history; cost must be divergence-bounded", counter.loads)
	}

	// 反向。
	counter.loads = 0
	ahead, behind, err = aheadBehindOf(open, mainTip, sideTip)
	if err != nil {
		t.Fatalf("aheadBehindOf reverse: %v", err)
	}
	if ahead != 0 || behind != 3 {
		t.Fatalf("reverse ahead/behind = %d/%d, want 0/3", ahead, behind)
	}
	if counter.loads > 16 {
		t.Fatalf("reverse aheadBehindOf loaded %d objects; cost must be divergence-bounded", counter.loads)
	}

	// GetCommitsBetween 路径（commonBases + reachableCommits）同样有界。
	counter.loads = 0
	walk, err := newCommitWalk(open)
	if err != nil {
		t.Fatalf("newCommitWalk: %v", err)
	}
	bases, err := walk.commonBases(mainTip, sideTip)
	if err != nil {
		t.Fatalf("commonBases: %v", err)
	}
	commits, err := walk.reachableCommits(sideTip, bases)
	if err != nil {
		t.Fatalf("reachableCommits: %v", err)
	}
	if len(commits) != 3 {
		t.Fatalf("exclusive commits = %d, want 3", len(commits))
	}
	if commits[0].Hash != sideTip {
		t.Fatalf("first commit = %s, want tip %s", commits[0].Hash, sideTip)
	}
	if counter.loads > 16 {
		t.Fatalf("range walk loaded %d objects for a 3-commit divergence; cost must be divergence-bounded", counter.loads)
	}
}
