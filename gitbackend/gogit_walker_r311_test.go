package gitbackend

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 本文件是 issue #311（gogit 提交遍历器：浅克隆回归 + 合并历史排序 + 成本全史）
// 的回归测试。git 行为是 oracle：夹具的期望值先经真实 git 命令实测
// （git log / git rev-list --left-right --count），再钉进断言。

// gitEnvOutput 与 gitOutput 相同，但允许追加 GIT_* 环境变量（日期控制）。
func gitEnvOutput(t *testing.T, dir string, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@test.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@test.com",
	)
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// dateEnv 返回把 author/committer 日期钉到 when 的 GIT_*_DATE 环境变量。
func dateEnv(when time.Time) []string {
	s := when.Format("2006-01-02T15:04:05Z")
	return []string{"GIT_AUTHOR_DATE=" + s, "GIT_COMMITTER_DATE=" + s}
}

// commitFileAt 等价 commitFile，但把提交时间钉到 when（顺序敏感断言必须用
// 不同的 committer 时间，不能靠排序掩盖差异——#311 裁定）。
func commitFileAt(t *testing.T, dir, name, content, msg string, when time.Time) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, dir, "add", name)
	gitEnvOutput(t, dir, dateEnv(when), "commit", "-q", "-m", msg)
	return headHash(t, dir)
}

// mergeAt 在当前分支上 --no-ff 合并 branch，提交时间钉到 when。
func mergeAt(t *testing.T, dir, branch, msg string, when time.Time) {
	t.Helper()
	gitEnvOutput(t, dir, dateEnv(when), "merge", "-q", "--no-ff", branch, "-m", msg)
}

// mergeHistoryDatedFixture 构造（committer 时间互不相同）：
//
//	B(t1) → main: M1(t2)；B → side: S1(t9)；M = merge(M1, S1)（t10）
//
// git log B..M = [M, S1, M1]（实测）。返回仓库路径与各提交 hash。
func mergeHistoryDatedFixture(t *testing.T) (repo, baseHash, mHash, m1Hash, s1Hash string) {
	t.Helper()
	repo = t.TempDir()
	gitOutput(t, repo, "init", "--initial-branch=main")
	gitOutput(t, repo, "config", "user.email", "test@test.com")
	gitOutput(t, repo, "config", "user.name", "Test")
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	baseHash = commitFileAt(t, repo, "base.txt", "base", "B", t0.Add(time.Second))
	gitOutput(t, repo, "branch", "side")
	m1Hash = commitFileAt(t, repo, "m1.txt", "m1", "M1", t0.Add(2*time.Second))
	gitOutput(t, repo, "checkout", "-q", "side")
	s1Hash = commitFileAt(t, repo, "s1.txt", "s1", "S1", t0.Add(9*time.Second))
	gitOutput(t, repo, "checkout", "-q", "main")
	mergeAt(t, repo, "side", "M", t0.Add(10*time.Second))
	mHash = headHash(t, repo)
	return repo, baseHash, mHash, m1Hash, s1Hash
}

// TestGoGit_GetCommitsBetween_MergeHistory_NewestFirst 钉住 iface.go 的排序
// 契约：merge 历史上 gogit 必须逐项等于 `git log A..B`（native 的输出）。
// v1.20.5 的实现走 DFS 先序迭代器、不按提交时间排序，输出 [M, M1, S1]——
// 本用例在旧实现上必红。
func TestGoGit_GetCommitsBetween_MergeHistory_NewestFirst(t *testing.T) {
	ctx := context.Background()
	repo, baseHash, mHash, m1Hash, s1Hash := mergeHistoryDatedFixture(t)

	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)

	want, err := native.GetCommitsBetween(ctx, repo, baseHash, mHash)
	require.NoError(t, err)
	require.Len(t, want, 3, "native oracle: git log B..M = [M, S1, M1]")
	assert.Equal(t, mHash, want[0].Hash, "oracle: merge commit M newest")
	assert.Equal(t, s1Hash, want[1].Hash, "oracle: side S1 (t9)")
	assert.Equal(t, m1Hash, want[2].Hash, "oracle: main M1 (t2)")

	got, err := gogit.GetCommitsBetween(ctx, repo, baseHash, mHash)
	require.NoError(t, err)
	require.Len(t, got, len(want), "gogit 与 native 结果条数不一致")
	for i := range want {
		assert.Equal(t, want[i].Hash, got[i].Hash,
			"gogit 顺序与 git log（native）在第 %d 项分裂：gogit=%v native=%v", i, hashesOf(got), hashesOf(want))
	}
}

// hashesOf 提取 hash 列表，供断言信息展示。
func hashesOf(cs []CommitInfo) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Hash)
	}
	return out
}

// TestParity_GetCommitsBetween_MergeHistory_SameSecondTies 脚本化仓库的常态
// 是全部提交同一秒：git log 的同秒次序 = 日期有序队列的插入序（父序），
// 实测 [M, M1, S1]。gogit 的遍历器必须复现同一队列语义，双后端逐项一致。
func TestParity_GetCommitsBetween_MergeHistory_SameSecondTies(t *testing.T) {
	ctx := context.Background()
	// mergeHistoryFixture 同包已有（同秒提交），直接复用。
	repo, aHash, mHash := mergeHistoryFixture(t)
	xHash := gitOutput(t, repo, "rev-parse", "main^2")
	yHash := gitOutput(t, repo, "rev-parse", "main^1")

	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	nc, err := native.GetCommitsBetween(ctx, repo, aHash, mHash)
	require.NoError(t, err)
	gc, err := gogit.GetCommitsBetween(ctx, repo, aHash, mHash)
	require.NoError(t, err)
	require.Len(t, nc, 3)
	require.Len(t, gc, len(nc), "同秒平局下 gogit 条数与 native 不一致")
	for i := range nc {
		assert.Equal(t, nc[i].Hash, gc[i].Hash, "同秒平局次序在第 %d 项分裂：native=%v gogit=%v", i, hashesOf(nc), hashesOf(gc))
	}
	// 集合完整性：M、X、Y 三条，base 排除（已在 mergeHistoryFixture 钉过集合，
	// 这里钉同秒次序）。
	assert.ElementsMatch(t, []string{mHash, xHash, yHash}, hashesOf(gc))
}

// crissCrossFixture 构造双 merge-base 的 criss-cross：
//
//	B → main: A1, A2；B → side: Y1, Y2
//	MX = merge(A2, Y2)（main 上）；MY = merge(Y2, A2)（side 上）
//
// merge-base(MX, MY) = {A2, Y2}（两个公共祖先）。返回 repo 与 MX/MY hash。
func crissCrossFixture(t *testing.T) (repo, mx, my string) {
	t.Helper()
	repo = t.TempDir()
	gitOutput(t, repo, "init", "--initial-branch=main")
	gitOutput(t, repo, "config", "user.email", "test@test.com")
	gitOutput(t, repo, "config", "user.name", "Test")
	t0 := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	commitFileAt(t, repo, "base.txt", "base", "B", t0)
	gitOutput(t, repo, "branch", "side")
	commitFileAt(t, repo, "a1.txt", "a1", "A1", t0.Add(time.Second))
	a2 := commitFileAt(t, repo, "a2.txt", "a2", "A2", t0.Add(2*time.Second))
	gitOutput(t, repo, "checkout", "-q", "side")
	commitFileAt(t, repo, "y1.txt", "y1", "Y1", t0.Add(3*time.Second))
	commitFileAt(t, repo, "y2.txt", "y2", "Y2", t0.Add(4*time.Second))
	gitOutput(t, repo, "checkout", "-q", "main")
	mergeAt(t, repo, "side", "MX", t0.Add(5*time.Second))
	mx = headHash(t, repo)
	// 交叉：side 上合并的是 A2 本身（main 合并前的 tip），不是已含 MX 的 main
	// ——否则 MY 的第二父就是 MX，merge-base 退化为单点。
	gitEnvOutput(t, repo, dateEnv(t0.Add(6*time.Second)), "checkout", "-q", "side")
	mergeAt(t, repo, a2, "MY", t0.Add(7*time.Second))
	my = headHash(t, repo)
	return repo, mx, my
}

// TestParity_AheadBehind_CrissCross 双 merge-base 下 ahead/behind 必须与
// `git rev-list --left-right --count`（= native getAheadBehind 的判定核心）
// 一致：MX 侧独有 {MX}、MY 侧独有 {MY}，即 (1,1)。
func TestParity_AheadBehind_CrissCross(t *testing.T) {
	ctx := context.Background()
	repo, mx, my := crissCrossFixture(t)

	// oracle 先实测：不要凭空写 (1,1)。
	oracle := gitOutput(t, repo, "rev-list", "--left-right", "--count", mx+"..."+my)
	require.Equal(t, "1\t1", oracle, "criss-cross 夹具的 git oracle 结果与本测试假设不符")

	repo2, err := git.PlainOpen(repo)
	require.NoError(t, err)
	mxH := plumbing.NewHash(mx)
	myH := plumbing.NewHash(my)
	ahead, behind, err := aheadBehindOf(repo2, mxH, myH)
	require.NoError(t, err)
	assert.Equal(t, 1, ahead, "MX 侧独有提交数")
	assert.Equal(t, 1, behind, "MY 侧独有提交数")

	// 对称方向。
	ahead2, behind2, err := aheadBehindOf(repo2, myH, mxH)
	require.NoError(t, err)
	assert.Equal(t, 1, ahead2)
	assert.Equal(t, 1, behind2)

	// GetCommitsBetween 的集合语义：MX..MY 只含 MY 自身（双 base 全部停住）。
	gogit := newTestGoGitBackend(t)
	native := newTestNativeBackend(t)
	gc, err := gogit.GetCommitsBetween(ctx, repo, mx, my)
	require.NoError(t, err)
	nc, err := native.GetCommitsBetween(ctx, repo, mx, my)
	require.NoError(t, err)
	assert.Equal(t, hashesOf(nc), hashesOf(gc), "criss-cross 范围遍历与 native 分裂")
	assert.Equal(t, []string{my}, hashesOf(gc))
}

// shallowFixture 建立带合并历史的 origin（同 mergeHistoryDatedFixture），以
// file:// + --depth 浅克隆（file:// 走传输层，本地路径 --depth 会被 git 忽略），
// 再在克隆里追加 nLocal 个本地提交。返回克隆路径与默认分支名。
func shallowFixture(t *testing.T, depth, nLocal int) (clone, main string) {
	t.Helper()
	origin := t.TempDir()
	gitOutput(t, origin, "init", "--initial-branch=main")
	gitOutput(t, origin, "config", "user.email", "test@test.com")
	gitOutput(t, origin, "config", "user.name", "Test")
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	commitFileAt(t, origin, "base.txt", "base", "B", t0)
	gitOutput(t, origin, "branch", "side")
	commitFileAt(t, origin, "m1.txt", "m1", "M1", t0.Add(2*time.Second))
	gitOutput(t, origin, "checkout", "-q", "side")
	commitFileAt(t, origin, "s1.txt", "s1", "S1", t0.Add(9*time.Second))
	gitOutput(t, origin, "checkout", "-q", "main")
	mergeAt(t, origin, "side", "M", t0.Add(10*time.Second))

	main = currentBranch(t, origin)
	clone = filepath.Join(t.TempDir(), "clone")
	out, err := exec.Command("git", "clone", "-q",
		"--depth", fmt.Sprint(depth), "file://"+origin, clone).CombinedOutput()
	if err != nil {
		t.Fatalf("git clone --depth %d: %v\n%s", depth, err, out)
	}
	gitOutput(t, clone, "config", "user.email", "test@test.com")
	gitOutput(t, clone, "config", "user.name", "Test")
	for i := 0; i < nLocal; i++ {
		commitFile(t, clone, fmt.Sprintf("local%d.txt", i), "local", fmt.Sprintf("X%d", i+1))
	}
	return clone, main
}

// TestParity_ShallowClone_StatusSyncRange_Depth1And3 浅克隆回归（v1.20.1 起）：
// 遍历越过浅边界报 object not found ⇒ gogitAheadBehind 吞错后 GetStatus 静默
// 报 0/0、GetBranchSyncInfo/GetCommitsBetween 直接失败。修好后浅边界上的提交
// 视为无父根，判定与 native 在浅克隆上的 `rev-list --left-right --count`
// 一致：本地领先 nLocal ⇒ (nLocal, 0)。
func TestParity_ShallowClone_StatusSyncRange_Depth1And3(t *testing.T) {
	ctx := context.Background()
	for _, depth := range []int{1, 3} {
		t.Run(fmt.Sprintf("depth%d", depth), func(t *testing.T) {
			nLocal := 1
			if depth == 3 {
				nLocal = 2 // 顺带覆盖浅窗口内的多提交范围遍历
			}
			clone, main := shallowFixture(t, depth, nLocal)

			native := newTestNativeBackend(t)
			gogit := newTestGoGitBackend(t)

			ns, err := native.GetStatus(ctx, clone)
			require.NoError(t, err)
			assert.Equal(t, nLocal, ns.Ahead, "native oracle GetStatus ahead")
			assert.Equal(t, 0, ns.Behind, "native oracle GetStatus behind")

			gs, err := gogit.GetStatus(ctx, clone)
			require.NoError(t, err)
			assert.Equal(t, ns.Ahead, gs.Ahead, "gogit GetStatus ahead 与 native 分裂（浅克隆回归）")
			assert.Equal(t, ns.Behind, gs.Behind, "gogit GetStatus behind 与 native 分裂")

			ga, gb, err := gogit.GetBranchSyncInfo(ctx, clone, main, "origin/"+main)
			require.NoError(t, err, "GetBranchSyncInfo 在浅克隆上必须可用（v1.20.5 报 object not found）")
			assert.Equal(t, nLocal, ga, "GetBranchSyncInfo ahead")
			assert.Equal(t, 0, gb, "GetBranchSyncInfo behind")

			na, _, err := native.GetBranchSyncInfo(ctx, clone, main, "origin/"+main)
			require.NoError(t, err)
			assert.Equal(t, na, ga, "GetBranchSyncInfo 与 native 分裂")

			commits, err := gogit.GetCommitsBetween(ctx, clone, "origin/"+main, "HEAD")
			require.NoError(t, err, "浅窗口内 merge-base 的 GetCommitsBetween 必须成功")
			require.Len(t, commits, nLocal)
			for i := 0; i < nLocal; i++ {
				assert.Equal(t, fmt.Sprintf("X%d", nLocal-i), commits[i].Message,
					"范围遍历 newest-first：第 %d 项", i)
			}
			want, err := native.GetCommitsBetween(ctx, clone, "origin/"+main, "HEAD")
			require.NoError(t, err)
			assert.Equal(t, hashesOf(want), hashesOf(commits), "浅克隆范围遍历与 native 分裂")
		})
	}
}

// countingStorer 包装 storage.Storer 并统计对象加载次数——有界成本断言的
// 计数器（CommitObject 走 EncodedObject(plumbing.CommitObject, ...)）。
type countingStorer struct {
	storage.Storer
	loads int
}

func (s *countingStorer) EncodedObject(t plumbing.ObjectType, h plumbing.Hash) (plumbing.EncodedObject, error) {
	s.loads++
	return s.Storer.EncodedObject(t, h)
}

// TestWalker_BoundedCost 有界成本（#311 裁定）：2000 个提交是**两侧共享
// 底座**、分叉只有两侧各 3 个提交——才是「成本 ∝ 分叉规模」的可证形态。
// ahead/behind 与范围遍历触达的对象数必须远小于全史（<100）。v1.20.5 的
// reachableCommitSet 物化双侧全祖先（共享底座被无差别重走 ~4000 次
// EncodedObject）——本用例在旧实现上必红。
//
// 提交时间显式单调递增（父旧子新）：paint walk 的堆序决定一侧能否在另一侧
// 到达前先行下探共享底座——同秒/时钟回退的墙上时间会让两侧在底座上多走
// 若干步（正确性不受影响，但成本断言的触达数不可复现）。夹具钉死时间，
// 成本断言才是确定性的。
func TestWalker_BoundedCost(t *testing.T) {
	dir := t.TempDir()
	gitOutput(t, dir, "init", "--initial-branch=main")
	gitOutput(t, dir, "config", "user.email", "test@test.com")
	gitOutput(t, dir, "config", "user.name", "Test")
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	// 共享底座：主线 2000 个提交（allow-empty，只为撑长两侧共同祖先链）。
	for i := 0; i < 2000; i++ {
		gitEnvOutput(t, dir, dateEnv(t0.Add(time.Duration(i+1)*time.Second)),
			"commit", "-q", "--allow-empty", "-m", fmt.Sprintf("base %d", i))
	}
	baseTip := headHash(t, dir)
	// 从底座分叉：main 与 fork 各加 3 个有文件内容的提交，时间均晚于底座。
	gitOutput(t, dir, "checkout", "-q", "-b", "fork", baseTip)
	for i := 0; i < 3; i++ {
		commitFileAt(t, dir, fmt.Sprintf("fork%d.txt", i), "fork", fmt.Sprintf("fork %d", i),
			t0.Add(time.Duration(3001+i)*time.Second))
	}
	forkTip := headHash(t, dir)
	gitOutput(t, dir, "checkout", "-q", "main")
	for i := 0; i < 3; i++ {
		commitFileAt(t, dir, fmt.Sprintf("main%d.txt", i), "main", fmt.Sprintf("main %d", i),
			t0.Add(time.Duration(4001+i)*time.Second))
	}
	mainTip := headHash(t, dir)

	// oracle：main...fork 的 left（main 独有）与 right（fork 独有）各 3。
	oracle := gitOutput(t, dir, "rev-list", "--left-right", "--count", "main...fork")
	require.Equal(t, "3\t3", oracle, "夹具的 git oracle 结果与本测试假设不符")

	repo, err := git.PlainOpen(dir)
	require.NoError(t, err)
	cs := &countingStorer{Storer: repo.Storer}
	repo.Storer = cs

	ahead, behind, err := aheadBehindOf(repo, plumbing.NewHash(mainTip), plumbing.NewHash(forkTip))
	require.NoError(t, err)
	assert.Equal(t, 3, ahead, "main 侧独有提交数")
	assert.Equal(t, 3, behind, "fork 侧独有提交数")
	assert.Less(t, cs.loads, 100,
		"分叉计数触达对象数必须与分叉规模同阶（<100），而非全史 2000+（got %d）", cs.loads)

	// 范围遍历同样有界：main..fork = fork 侧 3 条，触达对象数必须与分叉
	// 规模同阶——共享底座的 2000 个提交不得被物化。
	loadsAfterCount := cs.loads
	commits, err := commitsInRange(repo, mainTip, forkTip)
	require.NoError(t, err)
	require.Len(t, commits, 3)
	assert.Equal(t, "3", gitOutput(t, dir, "rev-list", "--count", "main..fork"),
		"范围条数与 git oracle 不符")
	assert.Less(t, cs.loads-loadsAfterCount, 100,
		"小范围遍历触达对象数必须与分叉规模同阶（<100），而非全史（got %d）", cs.loads-loadsAfterCount)
}

// TestWalker_LongMainShortFork_Correctness 长主线 + 短分叉的正确性（独立
// 用例，不设成本断言）：分叉点之上 2000 个提交全是主线独有，任何正确实现
// 都必须触达它们——「成本 ∝ 分叉规模」不适用于「分叉规模 = 全史」的拓扑。
func TestWalker_LongMainShortFork_Correctness(t *testing.T) {
	dir := t.TempDir()
	gitOutput(t, dir, "init", "--initial-branch=main")
	gitOutput(t, dir, "config", "user.email", "test@test.com")
	gitOutput(t, dir, "config", "user.name", "Test")
	commitFile(t, dir, "base.txt", "base", "base")
	gitOutput(t, dir, "branch", "fork")
	// 分叉点之上：主线 2000 个提交（allow-empty，只为撑长独有历史）。
	for i := 0; i < 2000; i++ {
		gitEnvOutput(t, dir, nil, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("main %d", i))
	}
	mainTip := headHash(t, dir)
	gitOutput(t, dir, "checkout", "-q", "fork")
	// fork 侧 3 个提交。
	for i := 0; i < 3; i++ {
		commitFile(t, dir, fmt.Sprintf("fork%d.txt", i), "fork", fmt.Sprintf("fork %d", i))
	}
	forkTip := headHash(t, dir)

	// oracle：main 独有 2000、fork 独有 3。
	oracle := gitOutput(t, dir, "rev-list", "--left-right", "--count", "main...fork")
	require.Equal(t, "2000\t3", oracle, "夹具的 git oracle 结果与本测试假设不符")

	repo, err := git.PlainOpen(dir)
	require.NoError(t, err)

	ahead, behind, err := aheadBehindOf(repo, plumbing.NewHash(mainTip), plumbing.NewHash(forkTip))
	require.NoError(t, err)
	assert.Equal(t, 2000, ahead, "main 侧独有提交数")
	assert.Equal(t, 3, behind, "fork 侧独有提交数")

	// 小范围方向（main..fork）条数。
	small, err := commitsInRange(repo, mainTip, forkTip)
	require.NoError(t, err)
	require.Len(t, small, 3)
	assert.Equal(t, "3", gitOutput(t, dir, "rev-list", "--count", "main..fork"),
		"小范围条数与 git oracle 不符")

	// 大范围方向（fork..main）条数。
	big, err := commitsInRange(repo, forkTip, mainTip)
	require.NoError(t, err)
	require.Len(t, big, 2000)
	assert.Equal(t, "2000", gitOutput(t, dir, "rev-list", "--count", "fork..main"),
		"大范围条数与 git oracle 不符")
}

// TestGoGit_AheadBehind_MergeUpstreamIntoBranch_NewestCommonAncestor #311：
// feature 分支合并主线的常见形态——topic 从更老的公共提交开出、主线前进、
// topic 把主线 merge 进来。merge-base(topic, main) 是**主线 tip**（公共提交
// 的最新极），但 topic 侧的范围路径会经 merge 的第一父（w2→w1）绕过它抵达
// 更老的公共祖先（B1、B0）。paint walk 只给公共提交的直接父标 STALE 时，
// 单侧 paint 继续下沉到 B1/B0，这些公共祖先既不在停住集也不在 STALE 集合，
// 被 ahead/behind 误计为 topic 独有（实测 5/0，git 为 3/0）。
// 修法（对齐 git revision.c 的 paint_down_to_common）：公共提交的标志补
// STALE 后沿父链传播，队列只剩 STALE 条目时（all_stale）早退。
func TestGoGit_AheadBehind_MergeUpstreamIntoBranch_NewestCommonAncestor(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	gitOutput(t, dir, "init", "--initial-branch=main")
	gitOutput(t, dir, "config", "user.email", "test@test.com")
	gitOutput(t, dir, "config", "user.name", "Test")
	t0 := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

	// 更老的共享底：B0 → B1。
	commitFileAt(t, dir, "b0.txt", "b0", "B0", t0)
	commitFileAt(t, dir, "b1.txt", "b1", "B1", t0.Add(time.Second))
	// topic 从 B1 开出：w1 → w2。
	gitOutput(t, dir, "checkout", "-q", "-b", "topic")
	commitFileAt(t, dir, "w1.txt", "w1", "w1", t0.Add(2*time.Second))
	commitFileAt(t, dir, "w2.txt", "w2", "w2", t0.Add(3*time.Second))
	// 主线前进：C1 → C2。
	gitOutput(t, dir, "checkout", "-q", "main")
	commitFileAt(t, dir, "c1.txt", "c1", "C1", t0.Add(4*time.Second))
	mainTip := commitFileAt(t, dir, "c2.txt", "c2", "C2", t0.Add(5*time.Second))
	// topic 把主线 merge 进来 → T。
	gitOutput(t, dir, "checkout", "-q", "topic")
	mergeAt(t, dir, "main", "T", t0.Add(6*time.Second))
	topicTip := headHash(t, dir)

	// oracle：topic 独有 T、w2、w1（3）；main 独有 0。
	require.Equal(t, "3\t0", gitOutput(t, dir, "rev-list", "--left-right", "--count", topicTip+"..."+mainTip),
		"夹具的 git oracle 与本测试假设不符")

	repo, err := git.PlainOpen(dir)
	require.NoError(t, err)
	ahead, behind, err := aheadBehindOf(repo, plumbing.NewHash(topicTip), plumbing.NewHash(mainTip))
	require.NoError(t, err)
	assert.Equal(t, 3, ahead, "topic 侧独有提交数（T, w2, w1）——共享祖先 B1/B0 不得计入")
	assert.Equal(t, 0, behind, "main 侧独有提交数")

	// 对称方向（main...topic 的 left/right 与上面互反）。
	ahead2, behind2, err := aheadBehindOf(repo, plumbing.NewHash(mainTip), plumbing.NewHash(topicTip))
	require.NoError(t, err)
	assert.Equal(t, 0, ahead2)
	assert.Equal(t, 3, behind2)

	// 范围遍历与 native 逐项一致（main..topic = T, w2, w1）。
	native := newTestNativeBackend(t)
	gogit := newTestGoGitBackend(t)
	want, err := native.GetCommitsBetween(ctx, dir, mainTip, topicTip)
	require.NoError(t, err)
	got, err := gogit.GetCommitsBetween(ctx, dir, mainTip, topicTip)
	require.NoError(t, err)
	assert.Equal(t, hashesOf(want), hashesOf(got), "main..topic 与 git log 分裂")
	assert.Len(t, got, 3)
}
