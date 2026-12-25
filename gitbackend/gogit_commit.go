package gitbackend

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/index"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/utils/merkletrie"
)

// --- Commit operations ---

func (b *GoGitBackend) GetCommitsBetween(ctx context.Context, repoPath, from, to string) ([]CommitInfo, error) {
	repo, err := openRepo("GetCommitsBetween", repoPath)
	if err != nil {
		return nil, err
	}

	// 空 from 与 native 对齐（`git log to`）：to 可达的全量历史，无边界。
	// 旧行为 gogit 侧对空 from 直接 cannot-resolve 报错——同一调用随
	// git.backend 配置而变，属后端分歧（探针实证 2026-11-18）。
	var (
		fromHash plumbing.Hash
		hasFrom  bool
	)
	if from != "" {
		fromHash, err = resolveRev(repo, from)
		if err != nil {
			return nil, newGitError("GetCommitsBetween", repoPath, "", err)
		}
		hasFrom = true
	}
	toHash, err := resolveRev(repo, to)
	if err != nil {
		return nil, newGitError("GetCommitsBetween", repoPath, "", err)
	}

	// 范围语义 = 集合差：`git log from..to` 排除的是 **from 可达的全部提交**，
	// 不是「遍历首次遇到某个 merge-base 就停」。旧实现在首个 merge-base 上
	// 返回 io.EOF 直接中止 go-git 的 preorder 遍历，merge 历史里排在其后的
	// 兄弟分支提交全部丢失（#224）。但 go-git 的迭代器没有 shallow 感知（浅
	// 克隆边界会被越过并撞上缺失父对象）且要物化双侧全史（#311），故改走
	// commitWalk：commonBases 给出共同边界（真 merge-base 的超集），从 to
	// 的遍历在边界停止，代价只随分叉规模增长；结果按 committer 时间
	// newest-first 出队（与 `git log` 日期序一致，相同时间戳保持入队序）。
	walk, err := newCommitWalk(repo)
	if err != nil {
		return nil, newGitError("GetCommitsBetween", repoPath, "", err)
	}
	var stop map[plumbing.Hash]bool
	if hasFrom {
		stop, err = walk.commonBases(fromHash, toHash)
		if err != nil {
			return nil, newGitError("GetCommitsBetween", repoPath, "", err)
		}
	}
	commits, err := walk.reachableCommits(toHash, stop)
	if err != nil {
		return nil, newGitError("GetCommitsBetween", repoPath, "", err)
	}
	var result []CommitInfo
	for _, c := range commits {
		result = append(result, CommitInfo{
			Hash:    c.Hash.String(),
			Message: strings.TrimRight(c.Message, "\n"),
			Author:  c.Author.Name,
			Date:    c.Author.When.Format(time.RFC3339),
		})
	}
	return result, nil
}

// --- Commit walker: shallow-aware, divergence-bounded (#311) ---

// commitWalk traverses a repository's commit graph for one operation. go-git
// v5's commit iterators (NewCommitPreorderIter) have no shallow awareness: a
// shallow boundary commit still carries its omitted parent hashes in the
// commit object, so the iterators descend past the boundary and fail with
// "object not found". They also materialise the full ancestry of both sides.
//
// commitWalk treats the hashes in the repository's shallow file as parentless
// roots and bounds a two-tip walk to the divergence region: commonBases
// paints both tips' histories (newest-first by committer time) and returns
// the common frontier — the commits reachable from both sides — without
// expanding the shared history behind it; the walk from one tip stops at
// those frontier commits. Each commit object is loaded at most once and
// cached for the lifetime of the walk.
type commitWalk struct {
	repo    *git.Repository
	shallow map[plumbing.Hash]bool
	cache   map[plumbing.Hash]*object.Commit
}

// newCommitWalk snapshots the shallow boundary for repo. A repository without
// a shallow file yields an empty boundary; a read error is not swallowed
// (ignoring it would let the walk cross the boundary into missing objects).
func newCommitWalk(repo *git.Repository) (*commitWalk, error) {
	w := &commitWalk{
		repo:    repo,
		shallow: make(map[plumbing.Hash]bool),
		cache:   make(map[plumbing.Hash]*object.Commit),
	}
	shallows, err := repo.Storer.Shallow()
	if err != nil {
		return nil, oekiterrors.Wrap(err, "read shallow boundary")
	}
	for _, h := range shallows {
		w.shallow[h] = true
	}
	return w, nil
}

// commit loads and caches a commit object. Shallow commits themselves are in
// the object store; it is their omitted parents that are missing.
func (w *commitWalk) commit(h plumbing.Hash) (*object.Commit, error) {
	if c, ok := w.cache[h]; ok {
		return c, nil
	}
	c, err := w.repo.CommitObject(h)
	if err != nil {
		return nil, err
	}
	w.cache[h] = c
	return c, nil
}

// parents returns the commit's parent hashes. A shallow boundary commit is a
// root: git cuts its parent links (the commit object still carries them), so
// the walk must not follow them.
func (w *commitWalk) parents(c *object.Commit) []plumbing.Hash {
	if w.shallow[c.Hash] {
		return nil
	}
	return c.ParentHashes
}

const (
	walkLeft  uint8 = 1 << iota // reachable from the first tip
	walkRight                   // reachable from the second tip
	walkStale                   // already reachable from both tips (common frontier)
)

type walkItem struct {
	hash plumbing.Hash
	when time.Time
	seq  int
}

// walkHeap orders commits newest-first by committer time. Equal timestamps are
// ordered by insertion sequence: that mirrors `git log`'s date-ordered walk
// (a parent is only enqueued once its child is popped, so ties keep children
// before parents and first parents before later ones) and is deterministic
// across runs — a plain hash tie-break would break the v1 newest-first
// ordering contract for commits created in the same second.
type walkHeap []walkItem

func (h walkHeap) Len() int { return len(h) }

func (h walkHeap) Less(i, j int) bool {
	if !h[i].when.Equal(h[j].when) {
		return h[i].when.After(h[j].when)
	}
	return h[i].seq < h[j].seq
}

func (h walkHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

func (h *walkHeap) Push(x any) { *h = append(*h, x.(walkItem)) }

func (h *walkHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

// commonBases returns the common frontier of tips a and b: every commit that
// ends up reachable from both tips during the paint walk. It is a superset
// of the true merge bases, and it cuts the common region: a walk from a tip
// that stops at these commits visits exactly the commits unique to that side.
//
// Two-sided paint walk (committer-time heap, L/R flags, STALE marking,
// re-queue on flag change): each popped commit hands its flags to its
// parents. A commit carrying both flags is reachable from both tips, joins
// the frontier, and propagates BOTH flags plus STALE to its parents so a
// common commit reached only through the other side's unique commits (e.g.
// the parent of a merge into a shared ancestor) still acquires both flags.
// The walk ends as soon as no queued commit carries a single side flag:
// stale entries below the frontier — and the shared history behind them —
// are never expanded, which keeps the cost proportional to the divergence
// region instead of the repository's total history (#311).
func (w *commitWalk) commonBases(aHash, bHash plumbing.Hash) (map[plumbing.Hash]bool, error) {
	flags := make(map[plumbing.Hash]uint8)
	queued := make(map[plumbing.Hash]bool)
	bases := make(map[plumbing.Hash]bool)
	pq := &walkHeap{}
	heap.Init(pq)
	seq := 0
	pending := 0 // queued commits still carrying a single side flag

	// apply merges mask into h's flags and queues h when its flags changed
	// and it is not already queued (an existing entry reads the updated flags
	// when popped). pending counts queued entries that are not stale.
	apply := func(h plumbing.Hash, mask uint8) error {
		old := flags[h]
		next := old | mask
		if next == old {
			return nil
		}
		flags[h] = next
		if next&(walkLeft|walkRight) == walkLeft|walkRight {
			bases[h] = true
		}
		if queued[h] {
			if old&walkStale == 0 && next&walkStale != 0 {
				pending--
			}
			return nil
		}
		c, err := w.commit(h)
		if err != nil {
			return err
		}
		queued[h] = true
		if next&walkStale == 0 {
			pending++
		}
		seq++
		heap.Push(pq, walkItem{hash: h, when: c.Committer.When, seq: seq})
		return nil
	}
	if err := apply(aHash, walkLeft); err != nil {
		return nil, err
	}
	if err := apply(bHash, walkRight); err != nil {
		return nil, err
	}

	for pq.Len() > 0 {
		if pending == 0 {
			break // only stale entries remain: the frontier is complete
		}
		item := heap.Pop(pq).(walkItem)
		h := item.hash
		if !queued[h] {
			continue
		}
		queued[h] = false
		f := flags[h]
		if f&walkStale == 0 {
			pending--
		}
		c, err := w.commit(h)
		if err != nil {
			return nil, err
		}
		if f&walkLeft != 0 && f&walkRight != 0 {
			// Reachable from both tips: propagate both sides + STALE so the
			// boundary ancestors acquire both flags too (and join bases),
			// while descending no further than pending commits need.
			if pending != 0 {
				for _, p := range w.parents(c) {
					if err := apply(p, walkLeft|walkRight|walkStale); err != nil {
						return nil, err
					}
				}
			}
			continue
		}
		side := f & (walkLeft | walkRight)
		for _, p := range w.parents(c) {
			if err := apply(p, side); err != nil {
				return nil, err
			}
		}
	}
	return bases, nil
}

// reachableCommits returns the commits reachable from tip that are neither in
// stop nor an ancestor of a stop commit, newest-first by committer time with
// insertion order as the tie-break (the `git log` newest-first contract).
// A nil stop walks the whole history reachable from tip, bounded by the
// shallow boundary. Parents are only enqueued after their child is emitted,
// so a commit is never emitted before its descendants even when timestamps are
// equal or skewed — reversing the result yields a valid oldest-first replay
// order.
func (w *commitWalk) reachableCommits(tip plumbing.Hash, stop map[plumbing.Hash]bool) ([]*object.Commit, error) {
	if stop[tip] {
		return nil, nil
	}
	tipCommit, err := w.commit(tip)
	if err != nil {
		return nil, err
	}
	seen := map[plumbing.Hash]bool{tip: true}
	pq := &walkHeap{}
	heap.Init(pq)
	seq := 0
	seq++
	heap.Push(pq, walkItem{hash: tip, when: tipCommit.Committer.When, seq: seq})

	var out []*object.Commit
	for pq.Len() > 0 {
		item := heap.Pop(pq).(walkItem)
		c, cerr := w.commit(item.hash)
		if cerr != nil {
			return nil, cerr
		}
		out = append(out, c)
		for _, p := range w.parents(c) {
			if seen[p] || stop[p] {
				continue
			}
			seen[p] = true
			pc, perr := w.commit(p)
			if perr != nil {
				return nil, perr
			}
			seq++
			heap.Push(pq, walkItem{hash: p, when: pc.Committer.When, seq: seq})
		}
	}
	return out, nil
}

// rebaseReplayCommits 返回 rebase 要回放的提交（oldest-first）。git rebase
// 默认丢弃 merge 提交（只有 --rebase-merges 才保留），并回放范围内其余提交；
// GetCommitsBetween 的范围包含 merge 及其并侧提交，把 merge 当单亲 diff 直接
// 重放会重复应用并侧改动并与已回放提交冲突（#224）。
func (b *GoGitBackend) rebaseReplayCommits(ctx context.Context, repo *git.Repository, repoPath, baseHash, headHash string) ([]CommitInfo, error) {
	commits, err := b.GetCommitsBetween(ctx, repoPath, baseHash, headHash)
	if err != nil {
		return nil, err
	}
	// GetCommitsBetween 按 git log 语义返回 newest-first；rebase 回放必须
	// oldest-first（与 native git 一致）。
	slices.Reverse(commits)
	kept := make([]CommitInfo, 0, len(commits))
	for _, ci := range commits {
		c, cerr := repo.CommitObject(plumbing.NewHash(ci.Hash))
		if cerr != nil {
			return nil, oekiterrors.Wrap(cerr, "load commit for rebase replay", "hash", ci.Hash)
		}
		if len(c.ParentHashes) > 1 {
			continue
		}
		kept = append(kept, ci)
	}
	return kept, nil
}

func (b *GoGitBackend) IsAncestor(ctx context.Context, repoPath, ancestor, descendant string) (bool, error) {
	repo, err := openRepo("IsAncestor", repoPath)
	if err != nil {
		return false, err
	}

	// rev 类参数统一走 resolveRev（issue #128，#108 的镜像方法补迁）：
	// plumbing.NewHash 会把**任意**字符串盲 hex 解码——分支名/短 hash 在
	// 这条路上解出垃圾 hash 再撞 CommitObject 错误，而 native 后端
	// （git merge-base --is-ancestor）接受全 rev 词表。两后端可互换契约下
	// 同一调用必须同结果。
	ancestorHash, err := resolveRev(repo, ancestor)
	if err != nil {
		return false, newGitError("IsAncestor", repoPath, "", err)
	}
	descendantHash, err := resolveRev(repo, descendant)
	if err != nil {
		return false, newGitError("IsAncestor", repoPath, "", err)
	}
	ancestorCommit, err := repo.CommitObject(ancestorHash)
	if err != nil {
		return false, newGitError("IsAncestor", repoPath, "", err)
	}
	descendantCommit, err := repo.CommitObject(descendantHash)
	if err != nil {
		return false, newGitError("IsAncestor", repoPath, "", err)
	}
	return ancestorCommit.IsAncestor(descendantCommit)
}

// errCannotResolveRev marks a revision that resolves to nothing. Callers wrap
// it (with op/path) in a GitError; matching via errors.Is keeps the cause
// recognizable through the wrap.
var errCannotResolveRev = oekiterrors.New("cannot resolve rev")

// resolveRev is the single entry point every gogit operation must use to turn
// a user-provided revision (branch name, tag, HEAD, rev expression, short or
// full hash) into a commit hash.
//
// It first delegates to repo.ResolveRevision, which understands branch/tag
// names, HEAD and rev expressions. Only when that fails does it fall back to
// plumbing.NewHash — which blindly hex-decodes ANY string (branch names
// included) into a zero-valued or partial hash, so the fallback accepts a
// hash only when it is non-zero AND actually names a commit. A revision that
// resolves to nothing is an error, never ZeroHash: callers used to receive a
// zero hash for branch names and silently walked the wrong history.
func resolveRev(repo *git.Repository, rev string) (plumbing.Hash, error) {
	if hash, err := repo.ResolveRevision(plumbing.Revision(rev)); err == nil && hash != nil && !hash.IsZero() {
		return *hash, nil
	}
	if hash := plumbing.NewHash(rev); !hash.IsZero() {
		if _, err := repo.CommitObject(hash); err == nil {
			return hash, nil
		}
	}
	return plumbing.ZeroHash, oekiterrors.Wrap(errCannotResolveRev, "cannot resolve revision", "rev", rev)
}

// applyChangesToWorktree computes the diff between baseTree and sourceTree and
// applies those changes to the working tree, staging each file.
//
// headTree is the current target tip. The apply is per-file (not a hunk-level
// 3-way merge), so any file the target side changed relative to base cannot be
// overwritten safely: it returns ErrMergeConflict instead of silently
// reverting the target's committed content. I/O errors propagate unchanged.
func (b *GoGitBackend) applyChangesToWorktree(repoPath string, baseTree, sourceTree, headTree *object.Tree, wt *git.Worktree) error {
	changes, err := object.DiffTree(baseTree, sourceTree)
	if err != nil {
		return err
	}

	type pendingChange struct {
		change *object.Change
		action merkletrie.Action
	}
	pending := make([]pendingChange, 0, len(changes))
	for _, change := range changes {
		action, aerr := change.Action()
		if aerr != nil {
			// Skipping the entry would apply a partial commit and report
			// success: fail before touching the worktree.
			return oekiterrors.Wrap(aerr, "compute change action", "path", changePath(change))
		}
		pending = append(pending, pendingChange{change: change, action: action})
	}

	// Pre-scan every entry before touching the worktree: the apply is
	// per-file, so a conflict discovered mid-loop would leave the earlier
	// files written and staged with no commit (a half-applied pick/rebase)
	// and no abort path. Conflict detection must be all-or-nothing.
	for _, pc := range pending {
		if changeConflicts(baseTree, headTree, pc.change, pc.action) {
			return ErrMergeConflict
		}
	}

	for _, pc := range pending {
		change := pc.change
		switch pc.action {
		case merkletrie.Insert, merkletrie.Modify:
			file, err := sourceTree.File(change.To.Name)
			if err != nil {
				return oekiterrors.Wrap(err, "resolve file in source tree", "file", change.To.Name)
			}
			// Write with the entry's mode restored and surface copy/close
			// errors: a silently truncated file used to be staged and
			// committed as if it were complete.
			if err := writeWorktreeFile(repoPath, change.To.Name, &file.Blob, file.Mode); err != nil {
				return err
			}
			if _, err := wt.Add(change.To.Name); err != nil {
				return oekiterrors.Wrap(err, "stage file", "file", change.To.Name)
			}

		case merkletrie.Delete:
			if err := ensureSafeWorktreePath(repoPath, change.From.Name); err != nil {
				return err
			}
			// A delete the target already performed is a no-op (mirrors git);
			// target-side modifications were rejected by the pre-scan above.
			if _, ok := treeFileEntry(headTree, change.From.Name); !ok {
				continue
			}
			fullPath := filepath.Join(repoPath, change.From.Name)
			// 与上方 Modify 分支同规：删除的文件系统与索引写错误必须上抛——
			// 索引写失败而静默继续会让已删文件仍留在索引里，随后 wt.Commit
			// 把「还含该文件」的树照常提交（与截断文件被提交同类故障）。
			// 但「已达期望态」不是错误：diff base 是 merge-base/被选提交的父
			// 而非 HEAD，双侧同删时目标已不在磁盘与索引（native git 同样视为
			// no-op），此二者容忍；其余真 I/O 与 SetIndex 错误照常传播。
			if err := os.Remove(fullPath); err != nil && !os.IsNotExist(err) {
				return oekiterrors.Wrap(err, "remove file from worktree", "path", fullPath)
			}
			if _, err := wt.Remove(change.From.Name); err != nil && !errors.Is(err, index.ErrEntryNotFound) {
				return oekiterrors.Wrap(err, "remove file from index", "file", change.From.Name)
			}
		}
	}
	return nil
}

// changeConflicts reports whether applying change over head would overwrite
// target-side content. The apply is per-file, not a hunk-level 3-way merge, so
// any target-side change relative to the base is a conflict.
func changeConflicts(base, head *object.Tree, change *object.Change, action merkletrie.Action) bool {
	switch action {
	case merkletrie.Insert, merkletrie.Modify:
		return worktreeEntryConflicts(base, head, change.To.Name)
	case merkletrie.Delete:
		headFile, headOK := treeFileEntry(head, change.From.Name)
		if !headOK {
			return false // target already deleted it: no-op
		}
		baseFile, baseOK := treeFileEntry(base, change.From.Name)
		return !baseOK || baseFile.Hash != headFile.Hash || baseFile.Mode != headFile.Mode
	}
	return false
}

// treeFileEntry reports whether path exists as a file entry in t.
func treeFileEntry(t *object.Tree, path string) (*object.File, bool) {
	if t == nil {
		return nil, false
	}
	f, err := t.File(path)
	if err != nil {
		return nil, false
	}
	return f, true
}

// worktreeEntryConflicts reports whether applying a base→source change for
// path would overwrite target-side content. The target is untouched when its
// entry equals base; absent on both sides is also untouched. Anything else
// (one-sided add/delete or differing content/mode) is a conflict. This is
// deliberately conservative: a per-file conflict is preferable to silently
// reverting committed changes, which the previous path-overwrite apply did.
func worktreeEntryConflicts(base, head *object.Tree, path string) bool {
	baseFile, baseOK := treeFileEntry(base, path)
	headFile, headOK := treeFileEntry(head, path)
	switch {
	case !baseOK && !headOK:
		return false
	case baseOK && headOK:
		return baseFile.Hash != headFile.Hash || baseFile.Mode != headFile.Mode
	default:
		return true
	}
}

func (b *GoGitBackend) Merge(ctx context.Context, repoPath, branch string, opts MergeOptions) error {
	repo, err := openRepo("Merge", repoPath)
	if err != nil {
		return err
	}

	head, err := repo.Head()
	if err != nil {
		return newGitError("Merge", repoPath, "", err)
	}

	ref, err := repo.Reference(plumbing.ReferenceName("refs/heads/"+branch), true)
	if err != nil {
		return newGitError("Merge", repoPath, "", ErrBranchNotFound)
	}

	if head.Hash() == ref.Hash() {
		return nil
	}

	// commit 对象缺失（对象被 gc/prune、对象库损坏、shallow/partial 克隆中断、
	// 悬空 ref）时返回 error 而不是把 nil 带到后面的 .Tree() 解引用——旧实现
	// 丢弃这两处错误，nil commit 在 Merge 内一路走到 headCommit.Tree() 直接
	// 空指针崩溃打穿宿主进程；native 后端同场景经 git 自身报 error（issue #141，
	// 对齐 fail-fast）。快进块的 nil 守卫保留为防御性写法。
	headCommit, err := repo.CommitObject(head.Hash())
	if err != nil {
		return newGitError("Merge", repoPath, "", err)
	}
	branchCommit, err := repo.CommitObject(ref.Hash())
	if err != nil {
		return newGitError("Merge", repoPath, "", err)
	}

	isAncestor := false
	if headCommit != nil && branchCommit != nil {
		isAncestor, _ = headCommit.IsAncestor(branchCommit)
	}

	// Fast-forward — skipped when Squash is set: git merge --squash stages the
	// merged changes and never moves HEAD, even when the branch could
	// fast-forward (#226). The squashed path below uses merge-base = HEAD, so
	// the changes relative to HEAD are exactly the branch's changes.
	if isAncestor && !opts.Squash {
		// **快进不能只移动 ref**:工作区/索引仍是旧提交的内容 ⇒
		// HEAD 与磁盘不一致(下一次 Add/Commit 会把"删除"当成待提交变更)。
		// native 的 git merge 会同步更新工作区。
		wt, werr := repo.Worktree()
		if werr != nil {
			return newGitError("Merge", repoPath, "", werr)
		}
		// 工作区脏时不硬覆盖(与 git 一致:会覆盖本地改动时拒绝)。
		if st, serr := wt.Status(); serr == nil && !st.IsClean() {
			return newGitError("Merge", repoPath, "", ErrDirtyWorktree)
		}
		newRef := plumbing.NewHashReference(head.Name(), ref.Hash())
		if serr := repo.Storer.SetReference(newRef); serr != nil {
			return newGitError("Merge", repoPath, "", serr)
		}
		if rerr := wt.Reset(&git.ResetOptions{Commit: ref.Hash(), Mode: git.HardReset}); rerr != nil {
			return newGitError("Merge", repoPath, "", rerr)
		}
		return nil
	}

	// Non-fast-forward merge (a squashed fast-forward is not an FF-only error:
	// git itself accepts `merge --squash --ff-only` on a fast-forwardable branch).
	if opts.FFOnly && !isAncestor {
		return newGitError("Merge", repoPath, "", oekiterrors.Newf("not a fast-forward merge"))
	}

	// Find merge-base
	baseHash, err := b.MergeBase(ctx, repoPath, head.Hash().String(), ref.Hash().String())
	if err != nil || baseHash == "" {
		if !opts.AllowUnrelated {
			return newGitError("Merge", repoPath, "", oekiterrors.Newf("no common ancestor"))
		}
	}

	// Get trees
	headTree, err := headCommit.Tree()
	if err != nil {
		return newGitError("Merge", repoPath, "", err)
	}
	branchTree, err := branchCommit.Tree()
	if err != nil {
		return newGitError("Merge", repoPath, "", err)
	}

	var baseTree *object.Tree
	if baseHash != "" {
		baseCommit, err := repo.CommitObject(plumbing.NewHash(baseHash))
		if err != nil {
			return newGitError("Merge", repoPath, "", err)
		}
		baseTree, err = baseCommit.Tree()
		if err != nil {
			return newGitError("Merge", repoPath, "", err)
		}
	} else {
		// No common ancestor — use empty tree
		baseTree = &object.Tree{}
	}

	// Compute changes on both sides from the base
	baseToHead, err := object.DiffTree(baseTree, headTree)
	if err != nil {
		return newGitError("Merge", repoPath, "", err)
	}
	baseToBranch, err := object.DiffTree(baseTree, branchTree)
	if err != nil {
		return newGitError("Merge", repoPath, "", err)
	}

	// Check for conflicts: if both sides modify the same file it is a conflict.
	headChanges := make(map[string]bool)
	for _, change := range baseToHead {
		headChanges[changePath(change)] = true
	}
	for _, change := range baseToBranch {
		if headChanges[changePath(change)] {
			return newGitError("Merge", repoPath, "", ErrMergeConflict)
		}
	}

	// Apply the branch side's changes relative to the merge base. Applying
	// them relative to headTree instead would delete every head-only file
	// (the head→branch diff sees them as deletions) and silently drop the
	// head side from the merge result.
	wt, err := repo.Worktree()
	if err != nil {
		return newGitError("Merge", repoPath, "", err)
	}
	// Dirty worktree refuses the merge: applyChangesToWorktree overwrites
	// paths wholesale, so uncommitted edits would be silently discarded —
	// native `git merge` refuses with "Your local changes ... would be
	// overwritten" instead (same guard as CherryPick/Checkout).
	if st, serr := wt.Status(); serr == nil && !st.IsClean() {
		return newGitError("Merge", repoPath, "", ErrDirtyWorktree)
	}
	if err := b.applyChangesToWorktree(repoPath, baseTree, branchTree, headTree, wt); err != nil {
		return newGitError("Merge", repoPath, "", err)
	}

	if opts.NoCommit {
		return nil
	}
	// git merge --squash semantics: the merged changes stay staged and HEAD
	// does not move; the caller commits the result. Creating a commit here
	// diverged from the native backend (#226).
	if opts.Squash {
		return nil
	}

	// Create merge commit
	message := opts.Message
	if message == "" {
		message = fmt.Sprintf("Merge branch '%s'", branch)
	}

	_, err = wt.Commit(message, &git.CommitOptions{
		Parents: []plumbing.Hash{head.Hash(), ref.Hash()},
	})
	if err != nil {
		return newGitError("Merge", repoPath, "", err)
	}

	return nil
}

func (b *GoGitBackend) CherryPick(ctx context.Context, repoPath, commitHash string) error {
	repo, err := openRepo("CherryPick", repoPath)
	if err != nil {
		return err
	}

	// rev 统一走 resolveRev（#258）：与 native `git cherry-pick -- <rev>`
	// 对齐，HEAD/分支名/短 SHA 均可解析。
	pickHash, err := resolveRev(repo, commitHash)
	if err != nil {
		return newGitError("CherryPick", repoPath, "", err)
	}
	commit, err := repo.CommitObject(pickHash)
	if err != nil {
		return newGitError("CherryPick", repoPath, "", err)
	}

	commitTree, err := commit.Tree()
	if err != nil {
		return newGitError("CherryPick", repoPath, "", err)
	}

	parentCommit, err := commit.Parent(0)
	if err != nil {
		return newGitError("CherryPick", repoPath, "", err)
	}

	parentTree, err := parentCommit.Tree()
	if err != nil {
		return newGitError("CherryPick", repoPath, "", err)
	}

	wt, err := repo.Worktree()
	if err != nil {
		return newGitError("CherryPick", repoPath, "", err)
	}

	headRef, err := repo.Head()
	if err != nil {
		return newGitError("CherryPick", repoPath, "", err)
	}
	headCommit, err := repo.CommitObject(headRef.Hash())
	if err != nil {
		return newGitError("CherryPick", repoPath, "", err)
	}
	headTree, err := headCommit.Tree()
	if err != nil {
		return newGitError("CherryPick", repoPath, "", err)
	}

	// **脏工作区不许 pick**:下面的 applyChangesToWorktree 是"按路径覆盖"式实现 ⇒
	// 调用方未提交的修改会被直接覆盖并**提交成功**(本地工作静默丢失)。
	// native 的 git cherry-pick 会拒绝("Your local changes … would be
	// overwritten")⇒ 这里也必须拒绝(fail-closed)。
	if st, serr := wt.Status(); serr == nil && !st.IsClean() {
		return newGitError("CherryPick", repoPath, "", ErrDirtyWorktree)
	}

	if err := b.applyChangesToWorktree(repoPath, parentTree, commitTree, headTree, wt); err != nil {
		return newGitError("CherryPick", repoPath, "", err)
	}

	_, err = wt.Commit(commit.Message, &git.CommitOptions{
		Author: &object.Signature{
			Name:  commit.Author.Name,
			Email: commit.Author.Email,
			When:  time.Now(),
		},
	})
	if err != nil {
		return newGitError("CherryPick", repoPath, "", err)
	}
	return nil
}

// rebaseStateDir returns the path to the rebase-merge state directory.
func rebaseStateDir(repoPath string) string {
	return filepath.Join(repoPath, ".git", "rebase-merge")
}

// errInvalidRebaseState marks a rebase-merge state whose numeric files are
// unparseable or out of range relative to the commits rebuilt from orig-head.
// RebaseContinue fails loudly on it and leaves the state directory intact
// (#261: the old code silently skipped the commit/replay and reported success).
var errInvalidRebaseState = oekiterrors.New("invalid rebase state")

// rebaseStateFile reads a trimmed string from a rebase state file.
func rebaseStateFile(repoPath, name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(rebaseStateDir(repoPath), name))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// writeRebaseStateFile writes a string to a rebase state file.
func writeRebaseStateFile(repoPath, name, value string) error {
	return os.WriteFile(filepath.Join(rebaseStateDir(repoPath), name), []byte(value), 0o600)
}

// applyRebaseCommit applies a single commit during a rebase (or rebase --continue).
// It returns ErrMergeConflict when the cherry-pick cannot be applied cleanly.
func (b *GoGitBackend) applyRebaseCommit(repoPath string, repo *git.Repository, commitHash string) error {
	commit, err := repo.CommitObject(plumbing.NewHash(commitHash))
	if err != nil {
		return err
	}

	commitTree, err := commit.Tree()
	if err != nil {
		return err
	}

	// Apply the commit's own change (parent→commit). Basing the diff on the
	// current HEAD instead would delete every onto-side file the replayed
	// commit does not carry.
	parentCommit, err := commit.Parent(0)
	if err != nil {
		return err
	}
	parentTree, err := parentCommit.Tree()
	if err != nil {
		return err
	}

	wt, err := repo.Worktree()
	if err != nil {
		return err
	}

	headRef, err := repo.Head()
	if err != nil {
		return err
	}
	headCommit, err := repo.CommitObject(headRef.Hash())
	if err != nil {
		return err
	}
	headTree, err := headCommit.Tree()
	if err != nil {
		return err
	}

	// Conflict-only classification: true overlaps return ErrMergeConflict;
	// I/O and tree errors propagate unchanged (they are not conflicts).
	if err := b.applyChangesToWorktree(repoPath, parentTree, commitTree, headTree, wt); err != nil {
		return err
	}

	_, err = wt.Commit(commit.Message, &git.CommitOptions{
		Author: &object.Signature{
			Name:  commit.Author.Name,
			Email: commit.Author.Email,
			When:  time.Now(),
		},
	})
	return err
}

func (b *GoGitBackend) Rebase(ctx context.Context, repoPath, onto string) error {
	repo, err := openRepo("Rebase", repoPath)
	if err != nil {
		return err
	}

	head, err := repo.Head()
	if err != nil {
		return newGitError("Rebase", repoPath, "", err)
	}

	ontoHash, err := resolveRev(repo, onto)
	if err != nil {
		return newGitError("Rebase", repoPath, "", ErrBranchNotFound)
	}

	if head.Hash() == ontoHash {
		return nil // already up to date
	}

	// Find merge-base
	baseHash, err := b.MergeBase(ctx, repoPath, head.Hash().String(), ontoHash.String())
	if err != nil || baseHash == "" {
		return newGitError("Rebase", repoPath, "", oekiterrors.Newf("no common ancestor"))
	}

	// Commits to replay: (base, HEAD] oldest-first, merge commits dropped
	// (git rebase default; #224). RebaseContinue rebuilds the same list with
	// the same helper, so its msgnum index lines up with this loop.
	commits, err := b.rebaseReplayCommits(ctx, repo, repoPath, baseHash, head.Hash().String())
	if err != nil {
		return newGitError("Rebase", repoPath, "", err)
	}
	if len(commits) == 0 {
		return nil // nothing to rebase
	}

	// Save rebase state
	// Dirty worktree refuses the rebase before any state/ref mutation:
	// Rebase hard-resets the worktree to `onto`, so uncommitted edits would
	// vanish — native `git rebase` refuses the same way.
	wt, err := repo.Worktree()
	if err != nil {
		return newGitError("Rebase", repoPath, "", err)
	}
	if st, serr := wt.Status(); serr == nil && !st.IsClean() {
		return newGitError("Rebase", repoPath, "", ErrDirtyWorktree)
	}

	dir := rebaseStateDir(repoPath)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return oekiterrors.Wrap(err, "mkdir rebase state dir", "path", dir)
	}
	if err := writeRebaseStateFile(repoPath, "orig-head", head.Hash().String()); err != nil {
		return oekiterrors.Wrap(err, "write rebase state", "file", "orig-head")
	}
	if err := writeRebaseStateFile(repoPath, "onto", ontoHash.String()); err != nil {
		return oekiterrors.Wrap(err, "write rebase state", "file", "onto")
	}
	if err := writeRebaseStateFile(repoPath, "head-name", head.Name().String()); err != nil {
		return oekiterrors.Wrap(err, "write rebase state", "file", "head-name")
	}
	if err := writeRebaseStateFile(repoPath, "end", strconv.Itoa(len(commits))); err != nil {
		return oekiterrors.Wrap(err, "write rebase state", "file", "end")
	}

	// Move HEAD to onto and align the worktree and index with it — the
	// replayed commits must apply on top of onto's state, not the old
	// branch checkout (whose index would leak pre-rebase files into every
	// replayed commit).
	if err := repo.Storer.SetReference(plumbing.NewHashReference(head.Name(), ontoHash)); err != nil {
		return newGitError("Rebase", repoPath, "", err)
	}
	if err := wt.Reset(&git.ResetOptions{Commit: ontoHash, Mode: git.HardReset}); err != nil {
		return newGitError("Rebase", repoPath, "", err)
	}

	// Re-play each commit
	for i, ci := range commits {
		if err := writeRebaseStateFile(repoPath, "msgnum", strconv.Itoa(i)); err != nil {
			return oekiterrors.Wrap(err, "write rebase state", "file", "msgnum")
		}

		if err := b.applyRebaseCommit(repoPath, repo, ci.Hash); err != nil {
			if errors.Is(err, ErrMergeConflict) {
				return newGitError("Rebase", repoPath, "", ErrMergeConflict)
			}
			return newGitError("Rebase", repoPath, "", err)
		}
	}

	// Success — clean up state
	// 操作已成功，清理仅为 best-effort：失败只残留状态目录（下次 Rebase
	// 会覆盖写同名状态文件），上抛反而会把已成功的操作报成失败。
	_ = os.RemoveAll(dir)
	return nil
}

func (b *GoGitBackend) RebaseAbort(ctx context.Context, repoPath string) error {
	repo, err := openRepo("RebaseAbort", repoPath)
	if err != nil {
		return err
	}

	dir := rebaseStateDir(repoPath)

	origHead, err := rebaseStateFile(repoPath, "orig-head")
	if err != nil {
		return newGitError("RebaseAbort", repoPath, "", oekiterrors.Newf("no rebase in progress"))
	}

	headName, err := rebaseStateFile(repoPath, "head-name")
	if err != nil {
		return newGitError("RebaseAbort", repoPath, "", err)
	}

	// Restore original HEAD
	ref := plumbing.NewHashReference(plumbing.ReferenceName(headName), plumbing.NewHash(origHead))
	if err := repo.Storer.SetReference(ref); err != nil {
		return newGitError("RebaseAbort", repoPath, "", err)
	}

	// Hard-reset worktree and index back to the original HEAD too. Restoring
	// only the branch ref used to leave the half-rebased (often conflicted)
	// worktree in place, so the next commit polluted the restored branch with
	// leftover rebase state.
	wt, err := repo.Worktree()
	if err != nil {
		return newGitError("RebaseAbort", repoPath, "", err)
	}
	if err := wt.Reset(&git.ResetOptions{Commit: plumbing.NewHash(origHead), Mode: git.HardReset}); err != nil {
		return newGitError("RebaseAbort", repoPath, "", err)
	}

	// 操作已成功，清理仅为 best-effort：失败只残留状态目录（下次 Rebase
	// 会覆盖写同名状态文件），上抛反而会把已成功的操作报成失败。
	_ = os.RemoveAll(dir)
	return nil
}

func (b *GoGitBackend) RebaseContinue(ctx context.Context, repoPath string) error {
	repo, err := openRepo("RebaseContinue", repoPath)
	if err != nil {
		return err
	}

	dir := rebaseStateDir(repoPath)

	origHead, err := rebaseStateFile(repoPath, "orig-head")
	if err != nil {
		return newGitError("RebaseContinue", repoPath, "", oekiterrors.Newf("no rebase in progress"))
	}
	onto, err := rebaseStateFile(repoPath, "onto")
	if err != nil {
		return newGitError("RebaseContinue", repoPath, "", err)
	}
	msgnumStr, err := rebaseStateFile(repoPath, "msgnum")
	if err != nil {
		return newGitError("RebaseContinue", repoPath, "", err)
	}
	endStr, err := rebaseStateFile(repoPath, "end")
	if err != nil {
		return newGitError("RebaseContinue", repoPath, "", err)
	}

	// 解析失败必须显式失败（旧实现丢弃错误 ⇒ 0/0 静默空转成功并清状态，
	// #261）。错误保留 strconv 的 cause，同时命中 errInvalidRebaseState。
	msgnum, err := strconv.Atoi(msgnumStr)
	if err != nil {
		return newGitError("RebaseContinue", repoPath, "", oekiterrors.Newf("%w: msgnum %q: %w", errInvalidRebaseState, msgnumStr, err))
	}
	end, err := strconv.Atoi(endStr)
	if err != nil {
		return newGitError("RebaseContinue", repoPath, "", oekiterrors.Newf("%w: end %q: %w", errInvalidRebaseState, endStr, err))
	}

	// Get the full list of commits to replay: the ORIGINAL branch's commits
	// since it diverged from onto — the same set Rebase planned (its `end`
	// counter refers to them), not the onto side's.
	baseHash, err := b.MergeBase(ctx, repoPath, origHead, onto)
	if err != nil || baseHash == "" {
		return newGitError("RebaseContinue", repoPath, "", oekiterrors.Newf("no common ancestor"))
	}
	// 与 Rebase 同一份列表：oldest-first 且丢弃 merge 提交，msgnum 索引对齐。
	commits, err := b.rebaseReplayCommits(ctx, repo, repoPath, baseHash, origHead)
	if err != nil {
		return newGitError("RebaseContinue", repoPath, "", err)
	}

	// 状态必须与重建的重放列表一致（#261）：msgnum 指向当前待提交/回放的
	// 提交下标（0 <= msgnum < len(commits)），end 是 Rebase 规划的提交总数
	// （== len(commits)）。越界或不一致时 fail-loud 并保留状态目录——旧实现
	// 在 msgnum >= len(commits) 时让提交分支与回放环双双跳过，随后清掉状态
	// 并报成功，剩余提交被静默丢弃。
	if len(commits) == 0 || msgnum < 0 || msgnum >= len(commits) || end != len(commits) {
		return newGitError("RebaseContinue", repoPath, "", oekiterrors.Wrap(errInvalidRebaseState, "rebase state out of range", "msgnum", msgnum, "end", end, "commits", len(commits)))
	}

	// If the working tree is dirty the user has resolved conflicts — commit them.
	wt, err := repo.Worktree()
	if err != nil {
		return newGitError("RebaseContinue", repoPath, "", err)
	}
	status, err := wt.Status()
	if err != nil {
		return newGitError("RebaseContinue", repoPath, "", err)
	}
	if !status.IsClean() {
		// msgnum 已在本函数上方的越界校验里确定落在 [0, len(commits)) 内。
		ci := commits[msgnum]
		commit, err := repo.CommitObject(plumbing.NewHash(ci.Hash))
		if err != nil {
			return newGitError("RebaseContinue", repoPath, "", err)
		}
		_, err = wt.Commit(commit.Message, &git.CommitOptions{
			Author: &object.Signature{
				Name:  commit.Author.Name,
				Email: commit.Author.Email,
				When:  time.Now(),
			},
		})
		if err != nil {
			return newGitError("RebaseContinue", repoPath, "", err)
		}
	}

	// Continue with remaining commits
	for i := msgnum + 1; i < end; i++ {
		if err := writeRebaseStateFile(repoPath, "msgnum", strconv.Itoa(i)); err != nil {
			return oekiterrors.Wrap(err, "write rebase state", "file", "msgnum")
		}

		if err := b.applyRebaseCommit(repoPath, repo, commits[i].Hash); err != nil {
			if errors.Is(err, ErrMergeConflict) {
				return newGitError("RebaseContinue", repoPath, "", ErrMergeConflict)
			}
			return newGitError("RebaseContinue", repoPath, "", err)
		}
	}

	// Success — clean up state
	// 操作已成功，清理仅为 best-effort：失败只残留状态目录（下次 Rebase
	// 会覆盖写同名状态文件），上抛反而会把已成功的操作报成失败。
	_ = os.RemoveAll(dir)
	return nil
}

// --- Commit query and index operations ---

func (b *GoGitBackend) GetCommit(ctx context.Context, repoPath, hashStr string) (*CommitInfo, error) {
	repo, err := openRepo("GetCommit", repoPath)
	if err != nil {
		return nil, err
	}
	// rev 统一走 resolveRev（#258）：plumbing.NewHash 会把 "HEAD"/分支名/
	// 短 SHA 盲解成垃圾 hash，而 native 的 `git log -1 <rev>` 接受任意 rev。
	hash, err := resolveRev(repo, hashStr)
	if err != nil {
		return nil, newGitError("GetCommit", repoPath, "", err)
	}
	commit, err := repo.CommitObject(hash)
	if err != nil {
		return nil, newGitError("GetCommit", repoPath, "", err)
	}
	return &CommitInfo{
		Hash:    commit.Hash.String(),
		Message: strings.TrimRight(commit.Message, "\n"),
		Author:  commit.Author.Name,
		Date:    commit.Author.When.Format(time.RFC3339),
	}, nil
}

func (b *GoGitBackend) Add(ctx context.Context, repoPath string, files []string) error {
	repo, err := openRepo("Add", repoPath)
	if err != nil {
		return err
	}
	wt, err := repo.Worktree()
	if err != nil {
		return newGitError("Add", repoPath, "", err)
	}
	for _, file := range files {
		if _, err := wt.Add(file); err != nil {
			return newGitError("Add", repoPath, "", oekiterrors.Wrap(err, "git add", "file", file))
		}
	}
	return nil
}

func (b *GoGitBackend) CommitWithIdentity(ctx context.Context, repoPath, name, email, message string) error {
	repo, err := openRepo("CommitWithIdentity", repoPath)
	if err != nil {
		return err
	}
	wt, err := repo.Worktree()
	if err != nil {
		return newGitError("CommitWithIdentity", repoPath, "", err)
	}
	_, err = wt.Commit(message, &git.CommitOptions{
		Author: &object.Signature{
			Name:  name,
			Email: email,
			When:  time.Now(),
		},
		AllowEmptyCommits: true,
	})
	if err != nil {
		return newGitError("CommitWithIdentity", repoPath, "", err)
	}
	return nil
}
