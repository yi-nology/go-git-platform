package runtime

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oekit/pkg/cache"
	"github.com/oekit/pkg/container"
	oekiterrors "github.com/oekit/pkg/errors"
)

// ttlCache 是 Manager 背后的 TTL+LRU 缓存：TTL 过期、有界容量（最久未用者先
// 淘汰）、命中/未命中/淘汰计数。它是内部类型（小写）——Manager 仍是唯一对外
// 契约面——存在的意义是让缓存机制是一个可测组件，而不是把五件事揉进 Manager。
//
// 实现全部委托上游原语，本文件只做两件事：
//   - 把 Manager 需要的操作面（getOrBuild / remove / purge / len / cleanup）
//     映射到原语；
//   - 保住「ResetStats 归零」语义：上游计数单调不减，ResetStats 改为记基线、
//     Stats 读差值——对外可见的口径不变（归零后重新从 0 累计）。
//
// 两个上游原语各司其职：
//   - oekit/pkg/cache.LocalCache —— 存储 + TTL/LRU 淘汰 + 观测计数；
//   - oekit/pkg/cache.SingleFlightCache —— 在 LocalCache 之上做回源去重：同一
//     key 的并发未命中只构造一个实例，所有调用方共享它（构造 provider.Provider 会新建
//     http.Client 与连接池，N 份并发持有是真实的资源浪费）。
//
// 计数口径（对外契约）：读命中计 Hits、读未命中计 Misses，二者互斥——**每次
// 查找各计一次**，与本仓历史实现一致。装饰器的前置 Peek 计一次未命中、回源
// 加载路径不再重复计（上游 pkg#90 修正）⇒ 一次查找恰好计入命中或未命中之一。
//
// 装饰器不提供 Clear/Size（这两项只在内层有），因此内层句柄仍留着，
// 由 purge/len 走内层；Sweep 自 pkg v0.56.0 起由装饰器转发，cleanup 走
// 装饰器面（能力探测读则统一走 cache.GetExOrGet 单源）。
//
// 回源函数由**调用点注入**（按 key 收敛见 getOrBuild）：Manager.Get 的回源闭包
// 捕获的是本次调用的 cfg（provider.Provider 按 cfg 构造），构造期固定的 Source 拿不到它。
type ttlCache[V any] struct {
	inner *cache.LocalCache[V]        // 装饰器未透传 Clear/Size/Sweep，走内层
	sf    *cache.SingleFlightCache[V] // 读路径 + 计数 + 回填

	// 按 key 收敛的回源 flight（赢家构造、等待者共享）。容器层互斥
	// 取代手写 flightsMu（oekit 收编；自建 flight 语义不变——#353
	// 存档只禁委托 SingleFlightCache，不禁换容器）。
	flights *container.SafeMap[string, *ttlFlight[V]]
	// 失效世代：remove/purge 推进（issue #135）。原子计数取代与
	// flights 共用的互斥段——捕获/比较语义与锁版逐点等价。
	gen atomic.Uint64

	mu       sync.Mutex
	baseline cache.Stats // ResetStats 时刻的计数基线（对外按差值暴露）
}

// ttlFlight 是一次按 key 收敛的回源：赢家跑 build 并回填缓存，等待者在 done
// 关闭后共享结果（v/err 在 done 关闭后只读——channel close 提供 happens-before）。
type ttlFlight[V any] struct {
	done chan struct{}
	v    V
	err  error
	// gen is the cache generation the flight was created under. A waiter
	// whose generation changed (Remove/Purge ran while it waited) must not
	// consume this result — it predates the invalidation — and retries.
	gen uint64
}

// newTTLCache 构建缓存（ttl <= 0 表示不过期；maxSize <= 0 表示不限容量）。
//
// NoBackgroundSweep 置 true：清理由 Manager 自己的 janitor 驱动（cleanup →
// Sweep），不在库层另起常驻 goroutine——与本仓原有的 janitor 口径一致。
// EvictPolicy 取 EvictLRU：读命中也提升顺序，容量淘汰针对真实使用而非写入时间。
func newTTLCache[V any](ttl time.Duration, maxSize int) *ttlCache[V] {
	inner := cache.NewLocalCache[V](cache.LocalConfig[V]{
		TTL:               ttl,
		MaxSize:           maxSize,
		EvictPolicy:       cache.EvictLRU,
		NoBackgroundSweep: true,
	})
	return &ttlCache[V]{
		inner:   inner,
		sf:      cache.NewSingleFlightCache[V](inner),
		flights: container.NewSafeMap[string, *ttlFlight[V]](),
	}
}

// getOrBuild 返回缓存值；未命中则用 build 构造并写入。
//
// 未命中时的构造按 key 单飞去重：同一 key 的并发调用只真正构造一次，所有
// 调用方拿到同一个实例——与本仓历史实现的「双检收敛到同一个赢家」语义
// 一致，且省掉 N-1 次重复构造。
//
// 为什么在本地自建 flight 而不用上游装饰器的 GetOrLoadWithSource：回源闭包
// 捕获本次调用的 cfg，构造期固定的 Source 拿不到它；而上游 pkg v0.44.0 起
// （pkg#353）按调用注入的 source **有意不进 singleflight**——source 不可比较，
// 泛化 API 按 key 合并会让等待者共享先到者的回源结果（同 key 不同凭据时
// 串扰），这是上游正确的保守。本缓存的用法下同 key 必然同 cfg（key 由
// buildKey(cfg) 派生）、构造结果可互换，去重安全且必要（构造 provider.Provider 新建
// http.Client 与连接池，N 份并发持有是真实的资源浪费），故按 key 自建。
func (c *ttlCache[V]) getOrBuild(key string, build func() (V, error)) (V, error) {
	ctx := context.Background()

	for {
		// 快路径：命中即返（含值为 nil 的真值命中，照上游 #203 口径早退）。
		// 能力探测读委托 cache.GetExOrGet（pkg v0.67 单源：PeekGetter →
		// HitGetter → Get 方向降级 + nil 真值判定）；未命中恰好计一次 miss；
		// 加载/等待路径不再触碰内层计数——一次查找恰好计入命中或未命中之一
		// （对外计数契约不变）。已知豁免：waiter 在 flight 等待期间遭遇
		// remove/purge（世代失配）重试时会再计一次 miss（GetExOrGet 的
		// Peek 每次调用必计），即一次逻辑查找可能计两次 miss——方向保守
		// （命中率被低估）、窗口窄（remove 恰落在等待期），按「重试 =
		// 新一次查找」口径豁免，不改内层计数行为。
		value, hit, err := cache.GetExOrGet(ctx, c.sf, key)
		if err == nil && hit {
			if value == nil {
				var zero V
				return zero, nil
			}
			return *value, nil
		}

		// 捕获起飞世代（issue #135）：build 执行期间 remove/purge 会推进世代。
		// 同一个值既盖在 flight 上（等待者判断结果是否已过期），也用于回填前
		// 复查——remove 之后的新查找不会消费旧世代的在途结果。
		gen := c.gen.Load()

		// 按 key 单飞：GetOrSet 原子收敛——不存在则写入新 flight 并当赢家，
		// 已存在则取既有 flight 等 done（与旧「查+存持锁一步」逐点等价）。
		f, loaded := c.flights.GetOrSet(key, &ttlFlight[V]{done: make(chan struct{}), gen: gen})
		if loaded {
			<-f.done
			if c.gen.Load() != f.gen {
				// The entry was removed/purged while we waited: the shared
				// result belongs to the invalidated generation. Retry from
				// the fast path instead of handing back a stale provider
				// (issue #135 race window).
				continue
			}
			if f.err != nil {
				var zero V
				return zero, f.err
			}
			return f.v, nil
		}

		return c.runFlight(ctx, key, gen, f, build)
	}
}

// runFlight is the winner path: build under a per-flight defer that shares
// panics/errors with waiters. Kept out of getOrBuild's loop so the defer is
// not registered in a loop.
func (c *ttlCache[V]) runFlight(ctx context.Context, key string, gen uint64, f *ttlFlight[V], build func() (V, error)) (V, error) {
	// build panic 时：等待者共享为错误、赢家自身照旧向上抛（recover 后重
	// panic，panic 值原样传递）。
	defer func() {
		r := recover()
		if r != nil {
			// panic 收编单源（pkg/errors.Recovered，#381 收编）：error 型
			// panic 身份（Unwrap）不丢、非 error 带 %T 类型与 goroutine 栈
			// ——手写双分支删除。
			f.err = oekiterrors.Wrap(oekiterrors.Recovered(r), "provider: 回源构造 panic（同 key 等待者共享同一失败）")
		}
		// Delete before close: a Get that misses after Remove/Purge must
		// create a new flight, not join this (already finished) one. The
		// generation check above still protects waiters that joined earlier.
		c.flights.Delete(key)
		close(f.done)
		if r != nil {
			panic(r)
		}
	}()

	f.v, f.err = build()
	if f.err != nil {
		// 回源失败不写缓存（含 null marker）：失败必须能被下一次查找重试。
		var zero V
		return zero, f.err
	}
	// 回填前复查世代（issue #135，对齐上游 LocalCache 加载路径的 #200 防线）：
	// build 执行期间该 key 被 remove/purge（Manager.Remove/Purge 删旧实例）
	// ⇒ 本次回填放弃，旧实例不得复活——「Remove 后必须重建」在并发窗口内
	// 也成立。返回值仍给调用方（与上游口径一致：在途构造的结果不丢）。
	// 检查与 Set 必须在同一临界区（remove/purge 也持 c.mu）：分两步执行时，
	// remove 的 gen.Add+Del 可以插在 Load 与 Set 之间，随后 Set 把旧世代的
	// 值写回缓存——Remove 返回后仍会被下一次 Get 命中。
	c.mu.Lock()
	stale := c.gen.Load() != gen
	if !stale {
		// 回填 TTL 由内层按构造期 TTL 落（cfg.TTL；ttl <= 0 = 永不过期）。
		// best-effort 回填：值已构造并返回调用方，写失败只损失下次命中率。
		_ = c.sf.Set(ctx, key, &f.v)
	}
	c.mu.Unlock()
	return f.v, nil
}

// remove 丢弃一个条目。
func (c *ttlCache[V]) remove(key string) {
	// gen 推进与删除同临界区：与 runFlight 的「复查世代 + 回填」互斥，
	// 否则回填可以穿过删除把旧值复活。
	c.mu.Lock()
	c.gen.Add(1)
	// best-effort 删除：remove 无错误通道（Manager.Remove 契约为 void），
	// 失败仅条目残留至 TTL 过期或清扫回收，世代已推进不会被在途回填复活。
	_ = c.sf.Del(context.Background(), key)
	c.mu.Unlock()
}

// purge 丢弃全部条目。
func (c *ttlCache[V]) purge() {
	c.mu.Lock()
	c.gen.Add(1)
	c.inner.Clear()
	c.mu.Unlock()
}

// len 报告缓存条目数（含已过期但尚未回收的）。
func (c *ttlCache[V]) len() int {
	return c.inner.Size()
}

// cleanup 回收过期条目。
func (c *ttlCache[V]) cleanup() {
	if c.inner == nil {
		return
	}
	c.sf.Sweep(context.Background())
}

// stats 返回本轮（自上次 ResetStats 起）的计数快照。
//
// Evictions 口径与本仓历史实现保持一致：**容量淘汰 + TTL 过期回收都计入**
// （上游把两者分列为 Evictions / Expirations，这里按历史口径合并）。
func (c *ttlCache[V]) stats() cache.Stats {
	// Snapshot inside the same critical section as ResetStats: reading the
	// counters before taking c.mu lets a concurrent reset store a newer
	// baseline than cur, returning negative deltas.
	c.mu.Lock()
	defer c.mu.Unlock()
	cur := c.sf.Stats()
	return cache.Stats{
		Hits:        cur.Hits - c.baseline.Hits,
		Misses:      cur.Misses - c.baseline.Misses,
		Evictions:   cur.Evictions - c.baseline.Evictions,
		Expirations: cur.Expirations - c.baseline.Expirations,
		Size:        cur.Size,
	}
}

// resetStats 把计数归零（上游计数单调不减，归零以「记基线」实现）。
func (c *ttlCache[V]) resetStats() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.baseline = c.sf.Stats()
}
