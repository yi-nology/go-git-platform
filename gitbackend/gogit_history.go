package gitbackend

import (
	"container/heap"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// 浅感知、成本与分叉规模同阶的提交遍历器（#311）。
//
// go-git v5 的 commit 遍历器（preorder / BSF / CTime）加载父提交时对浅克隆
// 无任何处理——越过 .git/shallow 边界即报 object not found；且旧实现
// reachableCommitSet 物化双侧全祖先，成本 ∝ 全史。本文件的自有遍历器：
//   - 浅边界：repo.Storer.Shallow() 列出的提交视为无父根（不再取父对象），
//     与 git 对 shallow 文件的语义一致（`git rev-list --left-right --count`
//     在浅克隆上同样把边界提交当根）；
//   - 公共前沿：双侧 paint walk 求「停住集」（committer 时间最大堆、L/R/
//     STALE 标志、标志变化重新入堆），成本与分叉规模同阶；
//   - 范围发射：git log 的日期有序队列语义（同秒平局 = 插入序 = 父序），
//     顺序与 `git log`（native 后端）逐项一致。

// paint walk 的提交标志：L = 可达自 aTip，R = 可达自 bTip，STALE = 已被
// 记录的公共提交的父（其下探索无意义）。
const (
	walkFlagL     uint8 = 1 << 0
	walkFlagR     uint8 = 1 << 1
	walkFlagStale uint8 = 1 << 2
)

// commitWalker 封装浅边界集合与提交缓存。缓存把 paint walk 与范围发射对
// 同一提交的重复解码合并为一次 EncodedObject（成本断言按此口径）。
type commitWalker struct {
	repo    *git.Repository
	shallow map[plumbing.Hash]bool
	cache   map[plumbing.Hash]*object.Commit
}

func newCommitWalker(repo *git.Repository) *commitWalker {
	w := &commitWalker{repo: repo, cache: make(map[plumbing.Hash]*object.Commit)}
	// go-git 视「无 shallow 列表」为可选项（repository.go 的 Merge 同样
	// 忽略 Shallow() 的错误）——非浅克隆常见形态，不升级为致命错误。
	if list, err := repo.Storer.Shallow(); err == nil && len(list) > 0 {
		w.shallow = make(map[plumbing.Hash]bool, len(list))
		for _, h := range list {
			w.shallow[h] = true
		}
	}
	return w
}

func (w *commitWalker) commit(h plumbing.Hash) (*object.Commit, error) {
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

// parentHashes 返回 c 的父提交列表。浅边界上的提交视为无父根：其父对象
// 在浅克隆里不存在，取父即 object not found（#311 的回归根源）。
func (w *commitWalker) parentHashes(c *object.Commit) []plumbing.Hash {
	if w.shallow[c.Hash] {
		return nil
	}
	return c.ParentHashes
}

// walkEntry 是 paint walk / 发射队列的堆条目。
type walkEntry struct {
	hash plumbing.Hash
	when time.Time
	seq  int64
}

// dateQueue 是 committer 时间的新→旧最大堆；同秒平局按插入序（seq）先进
// 先出——git 的 commit_list_insert_by_date 对相等日期也是「插到既有同日期
// 条目之后」，父提交按父列表顺序入堆，因此平局次序与 `git log` 一致
// （实测：同秒合并历史上 git log B..M = [M, M1, S1]，父序而非哈希序）。
type dateQueue struct {
	entries []walkEntry
	nextSeq int64
}

func (q *dateQueue) Len() int { return len(q.entries) }
func (q *dateQueue) Less(i, j int) bool {
	if q.entries[i].when.Equal(q.entries[j].when) {
		return q.entries[i].seq < q.entries[j].seq
	}
	return q.entries[i].when.After(q.entries[j].when)
}
func (q *dateQueue) Swap(i, j int) { q.entries[i], q.entries[j] = q.entries[j], q.entries[i] }
func (q *dateQueue) Push(x any)    { q.entries = append(q.entries, x.(walkEntry)) }
func (q *dateQueue) Pop() any {
	old := q.entries
	e := old[len(old)-1]
	q.entries = old[:len(old)-1]
	return e
}
func (q *dateQueue) add(h plumbing.Hash, when time.Time) {
	heap.Push(q, walkEntry{hash: h, when: when, seq: q.nextSeq})
	q.nextSeq++
}
func (q *dateQueue) take() walkEntry { return heap.Pop(q).(walkEntry) }

// commonFrontier 计算 aTip / bTip 双侧的「停住集」：paint walk 期间被发现
// 为公共（双侧可达）的每个提交，以及被标记 STALE 的父提交。
//
// 算法（#311 控制器裁定）：
//  1. 弹出 c；若 STALE(c) → 丢弃，不展开。
//  2. 若 c 同时带 L|R（首次发现为公共提交）→ 记入停住集；c 的每个父提交
//     标记 STALE；不展开 c。
//  3. 否则（只带单侧标志 f）→ 对每个父提交 p：若 flags(p)&f != f → 标志
//     置入并重新入堆（p 即使处理过，标志变化就重入——时钟偏斜/同秒提交
//     下保持正确性的关键）。
//  4. 堆清空为止（剩余条目只可能是 STALE 或 L|R——两者都不再产生新条目，
//     「堆中只剩这两类时停止」等价于 drain）。
//
// 正确性依据：停住集 ⊆ 公共区域（STALE 只标在公共提交的父上，公共提交的
// 父必然双侧可达），且包含全部真 merge-base（真 merge-base 是双侧可达的
// 极大公共祖先——它不会是另一个公共提交的父，故永远不会被 STALE 丢弃，
// 其 L/R 标志沿双侧传播必然相遇并被记入）；冗余停点（真 merge-base 的
// 祖先）都在公共区域内部，对「遇停住集即不访问、不下探」的范围遍历而言
// 只会提前停在公共区域内，不影响结果集恰为 reachable(tip) \ reachable(other)。
// 结果发射侧把 STALE 提交一并停住：STALE 提交属于公共区域，停住它是
// 安全的，且封住「公共提交经旁路交叉边绕过已记录停点被访问」的泄漏
// （见 criss-cross 变体拓扑的差分验证）。
func (w *commitWalker) commonFrontier(aTip, bTip plumbing.Hash) (map[plumbing.Hash]bool, error) {
	aCommit, err := w.commit(aTip)
	if err != nil {
		return nil, err
	}
	bCommit, err := w.commit(bTip)
	if err != nil {
		return nil, err
	}

	flags := make(map[plumbing.Hash]uint8, 16)
	stop := make(map[plumbing.Hash]bool)
	q := &dateQueue{}
	if aTip == bTip {
		flags[aTip] = walkFlagL | walkFlagR
		q.add(aTip, aCommit.Committer.When)
	} else {
		flags[aTip] = walkFlagL
		flags[bTip] = walkFlagR
		q.add(aTip, aCommit.Committer.When)
		q.add(bTip, bCommit.Committer.When)
	}

	for q.Len() > 0 {
		e := q.take()
		f := flags[e.hash]
		if f&walkFlagStale != 0 {
			continue // 规则 1：STALE 条目丢弃，不展开
		}
		c, err := w.commit(e.hash)
		if err != nil {
			return nil, err
		}
		if side := f & (walkFlagL | walkFlagR); side != walkFlagL && side != walkFlagR {
			// 规则 2：双侧标志 = 首次发现的公共提交。
			stop[e.hash] = true
			for _, p := range w.parentHashes(c) {
				flags[p] |= walkFlagStale
			}
			continue
		}
		// 规则 3：单侧标志沿父链传播，标志变化即重新入堆。
		side := f & (walkFlagL | walkFlagR)
		for _, p := range w.parentHashes(c) {
			if flags[p]&side != side {
				flags[p] |= side
				pc, err := w.commit(p)
				if err != nil {
					return nil, err
				}
				q.add(p, pc.Committer.When)
			}
		}
	}
	// 停住集必须包含 STALE 前沿：公共提交的父提交同样在公共区域（祖先
	// 闭包），而范围遍历可能经旁路抵达它们——例如 topic 从更老的公共提交
	// 开出、再 merge 主线：merge-base 是主线 tip（已记录），但 topic 侧
	// 路径会绕到 merge-base 的祖先，若只停住已记录的公共提交，这些祖先会
	// 被误计为独有提交。STALE 只标在已记录公共提交的父上，故并入即封住
	// 该旁路（不展开它们，成本仍与分叉规模同阶）。
	for h, f := range flags {
		if f&walkFlagStale != 0 {
			stop[h] = true
		}
	}
	return stop, nil
}

// countRange 统计从 tip 可达且不穿过 stop 集合的提交数（ahead/behind 计数
// 用；不物化提交对象）。语义 = `rev-list --count tip ^stop…`。
func (w *commitWalker) countRange(tip plumbing.Hash, stop map[plumbing.Hash]bool) (int, error) {
	count := 0
	seen := make(map[plumbing.Hash]bool)
	q := &dateQueue{}
	if !stop[tip] {
		c, err := w.commit(tip)
		if err != nil {
			return 0, err
		}
		seen[tip] = true
		q.add(tip, c.Committer.When)
	}
	for q.Len() > 0 {
		e := q.take()
		count++
		c, err := w.commit(e.hash)
		if err != nil {
			return 0, err
		}
		for _, p := range w.parentHashes(c) {
			if seen[p] || stop[p] {
				continue
			}
			pc, err := w.commit(p)
			if err != nil {
				return 0, err
			}
			seen[p] = true
			q.add(p, pc.Committer.When)
		}
	}
	return count, nil
}

// emitRange 从 tip 出发按 git log 的日期有序队列游走，产出范围内的提交
// （不访问、不下探 stop 集合与浅边界）。顺序契约（iface.go newest-first）：
// 新→旧弹出、同秒按入堆序——与 `git log` 的 commit_list_insert_by_date
// 逐字同构（含同秒合并历史 [M, M1, S1] 的父序平局），双后端逐项一致。
func (w *commitWalker) emitRange(tip plumbing.Hash, stop map[plumbing.Hash]bool) ([]*object.Commit, error) {
	var out []*object.Commit
	seen := make(map[plumbing.Hash]bool)
	q := &dateQueue{}
	if !stop[tip] {
		c, err := w.commit(tip)
		if err != nil {
			return nil, err
		}
		seen[tip] = true
		q.add(tip, c.Committer.When)
	}
	for q.Len() > 0 {
		e := q.take()
		c, err := w.commit(e.hash)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
		for _, p := range w.parentHashes(c) {
			if seen[p] || stop[p] {
				continue
			}
			pc, err := w.commit(p)
			if err != nil {
				return nil, err
			}
			seen[p] = true
			q.add(p, pc.Committer.When)
		}
	}
	return out, nil
}

// commitsInRange 是 GetCommitsBetween 的内部实现（独立成函数以便测试注入
// 计数 storer 做成本断言）。范围语义 = 集合差：`git log from..to` 排除
// from 可达的全部提交；空 from = `git log to`（to 可达全史，无边界）。
func commitsInRange(repo *git.Repository, from, to string) ([]CommitInfo, error) {
	toHash, err := resolveRev(repo, to)
	if err != nil {
		return nil, err
	}
	w := newCommitWalker(repo)
	var stop map[plumbing.Hash]bool
	if from != "" {
		fromHash, err := resolveRev(repo, from)
		if err != nil {
			return nil, err
		}
		stop, err = w.commonFrontier(fromHash, toHash)
		if err != nil {
			return nil, err
		}
	}
	commits, err := w.emitRange(toHash, stop)
	if err != nil {
		return nil, err
	}
	out := make([]CommitInfo, 0, len(commits))
	for _, c := range commits {
		out = append(out, CommitInfo{
			Hash:    c.Hash.String(),
			Message: strings.TrimRight(c.Message, "\n"),
			Author:  c.Author.Name,
			Date:    c.Author.When.Format(time.RFC3339),
		})
	}
	return out, nil
}
