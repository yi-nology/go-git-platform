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
//     STALE 标志、标志变化重新入堆；STALE 沿父链传播成切面，队列只剩 STALE
//     时早退——与 git 的 paint_down_to_common 同构），成本与分叉规模同阶；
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
// 为公共（双侧可达）的每个提交，以及 STALE 切面上的公共祖先。
//
// 算法与 git 的 paint_down_to_common（revision.c）同构（#311 控制器裁定）：
//  1. 队列里只剩 STALE 条目时早退（all_stale）：STALE 已沿祖先传播形成完整
//     切面，不再下沉——这是有界成本的来源。
//  2. 弹出 c，按当前标志合成传播位 prop = flags(c) & (L|R|STALE)。
//  3. 只带单侧标志 → 沿父链传播 prop；父提交缺任一传播位就重新入堆（时钟
//     偏斜/同秒提交下保持正确性的关键）。
//  4. 带双侧标志 = 首次发现的公共提交 → 记入停住集，并给 prop 补上 STALE
//     后沿父链传播（git: flags |= STALE 再走父链）。STALE 切面封住「单侧
//     paint 绕过 merge-base 走到更老祖先」的旁路：topic 从更老公共提交开出、
//     再 merge 主线时 merge-base 是主线 tip，但 topic 侧路径会抵达主线 tip
//     的祖先——只给直接父标 STALE 会让它们被误计为独有（实测 ahead 5≠3）。
//  5. STALE 条目（side == 0）只继续传播 STALE，不记录、不作为 merge-base
//     候选。
//
// 正确性依据：停住集 ⊇ 全部真 merge-base（真 merge-base 双侧可达，其 L/R
// 标志沿双侧传播必然相遇并被记录），STALE 切面覆盖公共区域的边界；「从 tip
// 出发、不访问也不穿过停住集的 DFS」访问的集合恰为 reachable(tip) \
// reachable(other)。末尾把 STALE 标志的提交并入停住集：范围遍历经旁路抵达
// 切面上的公共祖先时同样停住，不会计为独有提交。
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

	// allStale 实现 git paint_down_to_common 的早退：队列里只剩 STALE 条目时，
	// 切面已完整（STALE 沿祖先传播），不再下沉——这是有界成本的来源。
	allStale := func() bool {
		for _, e := range q.entries {
			if flags[e.hash]&walkFlagStale == 0 {
				return false
			}
		}
		return true
	}
	for q.Len() > 0 {
		if allStale() {
			break
		}
		e := q.take()
		f := flags[e.hash]
		c, err := w.commit(e.hash)
		if err != nil {
			return nil, err
		}
		side := f & (walkFlagL | walkFlagR)
		prop := f & (walkFlagL | walkFlagR | walkFlagStale)
		if side == walkFlagL || side == walkFlagR {
			// 规则 3：单侧标志沿父链传播，标志变化即重新入堆。
			for _, p := range w.parentHashes(c) {
				if flags[p]&prop != prop {
					flags[p] |= prop
					pc, err := w.commit(p)
					if err != nil {
						return nil, err
					}
					q.add(p, pc.Committer.When)
				}
			}
			continue
		}
		if side != 0 {
			// 规则 4：双侧标志 = 首次发现的公共提交——记录，并把 STALE 一并
			// 传给父提交（git: flags |= STALE 后再走父链传播），切面封住单侧
			// paint 绕过 merge-base 抵达更老祖先的旁路。
			stop[e.hash] = true
			prop |= walkFlagStale
		}
		// 规则 5：公共提交或 STALE 提交——只传播，不记录。
		for _, p := range w.parentHashes(c) {
			if flags[p]&prop != prop {
				flags[p] |= prop
				pc, err := w.commit(p)
				if err != nil {
					return nil, err
				}
				q.add(p, pc.Committer.When)
			}
		}
	}
	// 停住集必须包含 STALE 切面：STALE 沿祖先传播覆盖公共区域的边界，而范围
	// 遍历可能经旁路抵达切面上的公共祖先（topic 从更老公共提交开出、再 merge
	// 主线：merge-base 是主线 tip 且已记录，但 topic 侧路径绕到其祖先）。若只
	// 停住已记录的公共提交，这些祖先会被误计为独有提交；并入切面即封住该
	// 旁路（切面提交已入过队/已解码，不再新增探测成本）。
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
