# AGENTS.md — AI Agent 迭代规范

本文件是面向 AI Agent（与人类贡献者）的权威规范。oekit 生态的惯例是每仓根目录一份
AGENTS.md；本仓在其基础上叠加 go-git-platform 自身的契约与发布纪律。
不确定 API 时以源码与测试为准：`go doc github.com/oekit/<mod>[/<pkg>]`、
`go doc github.com/yi-nology/go-git-platform/<pkg>`。

## 规则一：优先引用 oekit（oekit-first，硬规则）

能用 oekit 底层三模块解决的，不得手写等价物。**依赖白名单**（只许这三个，按
oekit 五层架构取最底层，避免拖入传递依赖）：

| 模块 | 用途 | 本仓接入口 |
|---|---|---|
| `github.com/oekit/pkg` | errors（Wrap/BizError）等微工具 | `oekiterrors.Wrap(err, msg, kv...)` |
| `github.com/oekit/concurrency` | async 安全 goroutine、retry、GoSafe | `async.GoSafe` / `async.GoSafeWithErrChannel` |
| `github.com/oekit/logx` | 统一日志门面 | `provider.NewLogxLogger` / `transport.NewLogxLogger` |

**禁止引入** oekit 上层模块（httpx / bootstrap / hertz / kitex / gorm / redis /
registry 等）——本仓是公共 SDK，依赖会传递给全部下游。

**可选适配模块例外（已废止，2026-12-11）**：`otel/` 独立子模块已随上游
[oekit/tracing#253](https://github.com/oekit/tracing/issues/253) 落地
（`hookotel`，tracing v0.6.0）按预案整体删除、迁移上游。根模块与 mcp 的
go.mod 依赖白名单不变，**仓内任何模块禁止引入 OTel**；观测适配经
`oekit/tracing/hookotel` 消费（上游模块，不进本仓 go.mod）。

三条具体规则：

1. **错误处理**：需要保留 cause 链的包装一律
   `oekiterrors.Wrap(err, msg, kv...)`（nil-safe；动态上下文进 kv，不要格式化进
   消息文本）。**格式化错误构造一律 `oekiterrors.Newf` / 尾缀包装
   `oekiterrors.Wrapf`**（2026-12-19 深收编轮反转 2026-11-12 的 stdlib 裁定，
   用户授权破坏性深重构；上游 #520 三形态各自复归职责：Newf=fmt.Errorf 直通
   构造收口、Wrapf=格式化文案 + err 恒尾参 `%w`（文本逐字节同形
   `format+": %w"`，nil-safe 返 nil））。中位/多 `%w` 形态（`"%w: %w"`、
   `%w` 居中）走 Newf 直通（fmt.Errorf 语义，`Unwrap() []error` 链保持）。
   历史沿革：2026-11-12 起 `oekiterrors.Errorf` 被上游删除（pkg v0.45.0
   #378）当日 72 处迁 stdlib fmt.Errorf；v0.52.0 #520 Newf/Wrapf 复归后，
   2026-11-18 曾裁定「维持 stdlib 不迁移」；2026-12-19 用户授权破坏性深
   重构，当日 136 处（127 Newf + 9 Wrapf）全量迁回 oekit 单源——**本条为
   现行规则，勿再回迁 stdlib**。禁止 `%v` 包装（丢 cause 链，
   用 `%w`）、禁止 `_` 丢弃错误。
2. **日志**：SDK 包面向 `provider.Logger` / `transport.Logger` 注入（默认
   noop）；需要接 oekit 生态时用 `NewLogxLogger(component)`（基于
   `logx.Delegating` 懒解析，component 标识子系统，service name 属于消费方）。
   可部署的二进制（如 mcp）用 `logx.WithService("name")` 拥有 service name。
   禁止新增 stdlib `log` / `fmt.Println` 调试输出。
3. **并发**：**禁止裸 `go func`**——一律 `async.GoSafe`（自动 panic recover +
   堆栈日志）；需要收集 goroutine 错误用 `GoSafeWithErrChannel`。批量/有界并发
   沿用 `runtime/batch.go` 的 semaphore + `BatchResult` 模式（panic 转 item
   Err，不许崩进程）。

**明确不引入**（写了避免反复重新评估）：

- `BizError` / `mw.Fail`——HTTP 服务层概念，本 SDK 没有这一层；
- `oekit/concurrency/retry` 替换 `transport/retry.go`——后者是 HTTP 特化
  （Retry-After 头、GitHub 403 次级限流判定，判定核心已收编
  `retry/httpx`），通用原语会丢能力；
- `logx` 的 hertz/zap/zerolog 子包——根包只多带 lumberjack 一个依赖，子包会把
  整个 Hertz 栈拖进 go.mod；
- **`oagentkit/*`（姊妹矩阵，2026-10-18 全量评估后不引入）**：tier2+ 的
  llm/mcpkit/rag/agent/tools/skillkit/toolgate/obs/queue 拖 eino 全家（公共
  SDK 依赖面不可接受）；tier0 的 `runtime/procx` 环境白名单会砍
  SSH_AUTH_SOCK/GIT_* 破坏 SSH agent 认证与 hermetic 测试（SDK 的 git 子进程
  操作用户自己的仓库，威胁模型与 agent 跑不可信代码不同）；`guardx/egress`
  SSRF 防护不适用（BaseURL 由消费方控制，self-hosted 必须允许私网）；
  `guardx/permgate` 运行时逐调用判定与本仓 mcp 注册期裁剪（mutating 工具不
  挂载）形态不同；`textx/diffx` 上游明确划界（解析 vs 本仓 diff 生成领域）。
  上游若新增 tier0 原语再评估。
  - **2026-11-06 再评估（结构演进后复核）**：oagentkit 已拆为 13 个独立
    发版仓（`oagentkit/agentkit` 门面废弃）。三点结论更新：① `guardx/egress`
    新增 `PrivateNoLoopback` 具名策略并明确「内网自建服务是合法场景」
    ——本仓 self-hosted 顾虑已被上游消化，2026-10-18 的「不适用」结论
    由「不适用但上游已支持」取代（仍不引入：无消费点）；② `procx.ChildEnv`
    新增 extra 按名/字面透传（白名单顾虑部分缓解），但仍有两缺口已提
    [runtime#25](https://github.com/oagentkit/runtime/issues/25)（硬编码
    尾部追加与 extra 字面注入的重复 environ key 冲突）与
    [runtime#26](https://github.com/oagentkit/runtime/issues/26)（缺
    inherit-all-except 模式——git 包装 SDK 的可信父进程场景）；③
    `guardx/permgate` 新增注册期 `Capability` 自报（与运行时 Check 组合），
    形态与本仓 mcp 注册期裁剪趋近但仍偏运行时。tier2+ 拖 eino 结论不变。
- **pkg v0.20.0 的 `pathx.SanitizeRel` / `urlguard.WithExactHosts`、
  v0.18.0 的 `jsonrepair.ExtractArray`、v0.19.0 的 httpjson 退避修复
  （2026-10-21 评估，均无消费点）**：本仓无用户可控仓库相对路径入口
  （gitbackend 只解析 git 输出），SSRF 面同 `guardx/egress` 结论不适用，
  jsonrepair/httpjson 不在白名单消费路径上；
- **concurrency v0.19.0 的 `syncx.Gate`、v0.18.0 的 `DoValue`（无消费点）**：
  本仓无进程级全局在飞配额需求（batch 是逐调用 semaphore），带返回值的
  重试无调用方。v0.19.0/v0.18.1 修的移位溢出与抖动 0 panic 两类 bug，
  `transport/retry.go` 的 float64 pow + 双侧钳制 + 乘法抖动实现天然免疫，
  已有回归测试钉住（TestRetry_BackoffExtremeAttemptsStayClamped）。
- **pkg v0.28.0 / concurrency v0.22.0 全量子包重评估（2026-11-02，无新增
  引入；先行审计再动工，本条即结论存档）**。当前基线（已接入的上游新原
  语，后续迭代直接沿用、勿手写等价物）：`syncx.FanInLimitCtx`（batch 引
  擎，panic→item Err）、`pkg/cache`（`LocalCache`+`SingleFlightCache`，
  runtime/ttlcache.go 全量委托）、async v0.22 变体（`GoSafeLabeled`=
  runtime/janitor、`GoSafeWithErrChannel`=mcp serve）、
  `concurrency/retry/httpx`（transport 重试判定）。本轮逐包对照后确认无
  手写等价物/不适用：`errors` 新增的 `Append`/`Chain`/`In`（仓内无错误聚
  合、无清理链、无多哨兵 Is 链）；`cache.Checker`（无健康检查回源形态）；
  `pagination`（服务端 PageRequest/PageResponse，与本仓客户端翻页器
  runtime/pageiter.go 不同域）；`convert`（any 强转，本仓 Parse* 是校验
  型拒绝语义）；`timex`（日期算术/格式化，无多 layout 解析原语，
  gitcode/gitee 的 due_on 多格式解析保留为领域助手）；`shellx`（POSIX
  shell 转义，gitbackend 走 argv 直 exec 不经 shell）；`container`
  （**2026-11-04 起采纳 SafeMap + Slice 全量**：用户授权 oekit 全量化的
  breaking 重构后存量裁定更新——provider 注册表/webhook validator 注册表/
  statusExtractors/credential hostKeys/gitbackend 后端注册表五处
  mutex+map 已迁 SafeMap，
  GetOrSet 的原子性顺带把 credential 的 TOFU 双检锁与注册表的查重 panic
  简化为一步；detect.go hostAliases 在 v0.34.1 的 `AppendIfAbsent`
  （原子查重+追加，issue#178）落地后已迁 `container.Slice`——子域
  first-match 的有序性由 Slice 保持，查重+追加的原子性由原语承诺；
  janitor 的 mutex 是状态字段
  非 map，不在容器范畴）；`bloomx`/`pack`/`strmap`/`encoding`/`cli`/
  `contextx`/`bufiox`/`enumx`/`mathx`/`stringx`/`slicex`/`ptrx`（无匹配
  形态：本仓无布隆/迁移资产包/CLI 分发需求，指针助手用外部 SDK 自带的，
  contains 类循环用 stdlib slices）。
- **pkg v0.29–v0.33 / concurrency v0.23.x / logx v0.8.x 增量审计（2026-11-04，
  随「git 相关依赖全量升级」先行审计再动工，无新增引入；本条即结论存档）**。
  本轮依赖线：pkg v0.28→v0.33、concurrency v0.22→v0.23.4、logx v0.7.1→
  v0.8.2，另 go-github v92→v93 / gitlab client-go v3.40→v3.43 / gitea sdk
  v1.4→v1.5.1（go-git/forgejo/gitcode/gongfeng/gitee/x/* 已在最新）。pkg
  侧逐版本对照：v0.29 为大批 bugfix 发版（cache 六连修 + `HashKey` 长度前缀
  无歧义编码——经 runtime/ttlcache.go 全量委托**被动受益**，无引入点）；
  v0.30 `singleflighttest` 契约套件（无自研 singleflight）、`convert` 增
  nil 安全 `Opt*`/`AnyToStrOr`/`AnyToInt32`（mcp 层经 MCP SDK 类型化解码，
  无 any→T 手写解析点）；v0.31 `cli` 子命令别名/Table/Report（SDK 无 CLI
  分发面）；v0.32 `stringx.LastN`、`cache.NXSetter`/`SetNX`（无 NX 语义
  消费点）；v0.33 `stringx.Filter`/`KeepFunc`/`DeleteFunc`、cache 选择性
  stale（无字符串过滤与 stale 兜底消费点）。concurrency v0.23.x 全是
  singleflight（DoChan 收尾）/budget（溢出+`Used`）/gopool（Close 竞态）/
  breaker（重复样本）修复——本仓不消费这四个包（batch 引擎 `syncx.FanInLimitCtx`
  未受影响），被动受益。logx v0.8.0 `Nop()`/`LevelOff`/`ParseLogLevel("OFF")`
  ——SDK 注入面默认 noop 自维护（引 logx.Nop 会让 logx 变硬依赖，违反注入
  纪律）；mcp 二进制无「彻底关日志」需求。v0.7.2 `WithAttrs` 脱敏修复经
  transport `NewLogxLogger` 桥被动受益。全量结论：零新增引入，升级收益为
  被动 bugfix（pkg/cache、async、logx 底座）。
- **pkg v0.34–v0.35 增量审计（2026-11-06，随上游反馈闭环补记）**：v0.34.1
  `container.Slice.AppendIfAbsent`（#178 下游提案落地，detect.go hostAliases
  已迁 Slice——见 container 条款）与 `ErrActionRunNotFound` 配套面；v0.35.0
  新原语 `pathx.MatchSimpleGlob`（单星+次星字面量——`filter/branchfilter` 需
  多星 + filepath.Match 语义（`*` 不跨 `/`、`feature/*/*` 多层），形态
  不匹配不引入，branchfilter 保留 stdlib）；`stringx.MaskJSONFields`
  （JSON 字段级脱敏——暂无消费点，webhook 日志脱敏若长出需求再评估）；
  v0.35.1 全量 bugfix（mathx NaN 防护/stringx FirstN 口径/Union 保序/
  cron 方言/cache Key 契约警示/httpjson 204 空体对偶面）——经 ttlcache
  委托与错误面被动受益。下游反馈回流已全部被上游采纳落地（v0.37.0，当日往返）：#197 timex
  `ParseFirst`（已收编：gitcode/gitee due_on 手写循环删除）、#198
  bufiox `TailLines`（**原存档「已收编」不实，2026-11-12 更正**：v0.118.0
  d657dc2 仅在提交信息/CHANGELOG 声称委托、diff 从未触及 logtail.go，
  c9aa087 才是真实首次落地——详见规则一「仓内扫描收编轮」条目）、
  #199 Slice.RemoveIf（无下游消费点，原语就位待用）、#210 MatchSimpleGlob
  跨 `/` 语义 doc 补全、#211 pagination WalkEach（收编否决：缺伪翻页
  检测——Forgejo 15.0.1 现场实证行为，pageiter 保留）、#212 secretx
  `NewPassphraseBox`（收编否决：PBKDF2 与本仓 v2 密文 argon2id 派生
  不同线，存量 wire 兼容优先）。第二轮新提六连：pkg#269 httpjson 条件
  请求（ETag/304 重放——ETagCache 现场硬化两年为证）、#270 webhook
  签名校验原语族（五验证器形态为证）、#271 `ParseFirstInLocation`
  （无时区 layout 非 UTC 服务端——Gitee CST 实证）；concurrency#198
  retry/httpx `ParseRetryAfter`（秒数+HTTP-date 双形态——transport
  手写解析为证）、#200 跨宿主重定向敏感头剥离（StripSensitiveHeaders
  为证）；pkg#272 SafeMap.Snapshot（Slice.Snapshot 对偶）。
- **pkg v0.36–v0.38 增量审计（2026-11-08，随深读补记；收编两处+定性三包，
  无新增依赖——pkg 已在白名单）**。收编：① `secretx.SecureString`——
  githubapp `InstallationTokenSource` 驻留 token 从明文 string 迁
  SecureString（XOR 混淆驻留+替换零化，内存扫描缓解；上游文档点名
  「git provider token」即此消费形态。混淆性质由上游自测保证、下游不窥
  `obfuscated` 未导出内部，只钉行为面：Get 独立副本往返/过期替换生效/
  导出字段直填零值经 nil 守卫可用；PrivateKeyPEM 是配置传入的公有字段
  不动——改类型即 breaking）；② `encoding.UnmarshalUseNumber`——
  `model/projection` 手写 decoder+UseNumber 删除（防 >2^53 精度丢失语义
  不变；上游「尾残报错」严于手写 Decode，但 raw 来自 json.Marshal 无
  尾残形态，零行为差异）。定性（无消费点，勿再评估）：`pack`（跨宿主
  迁移资产包——本仓无迁移资产导出/导入面）；`encoding` 其余面
  （Fnv1a64/Sha256/Base64 变体——HMAC 验签已下沉 oekit/webhook，仓内
  无独立哈希/编码消费点）；`jsonrepair`（LLM 宽容修复——本仓无 LLM
  输出解析面；#268/#275 修复被动受益）。其余 v0.36–v0.38 原语复核
  （无消费点）：`ctxscope`（仓内零 context.WithValue）、
  `cache.SingleValue`（无单值缓存需求）、`poll.RunCursor`（无 cursor
  长轮询形态）、`async.Spawn/Handle`（无旁路限时收结果形态——驻留
  循环已 loop.Run）、`httpjson.NormalizeBaseURL`（与自有
  DefaultBaseURL 不同域：上游管 scheme/空白规范化，自有管空值回退 +
  `/api/v1` 裁剪，链式引入反而给无 scheme 配置强补 `http://` 改变
  行为面，不收编）。第三轮新提两连（2026-11-08，均在 pagination）：#285
  伪翻页（无进展）检测原语——Forgejo 15.0.1 现场实证（pageiter v0.99.10
  为参考实现，上游长度判定识别不了「忽略 page 参数」形态，空转到预算
  耗尽丢全部数据）、#286 WalkEach fetch 缺 ctx 贯穿（同包 Walk 已是
  ctx 完整形态，包内不一致；pageiter PageFetch 签名为证）。上游落地
  后收编路径：pageiter 保留（ctx+无进展双安全网已自建），仅复核语义
  对齐。第四轮 ETag 域三连（同日）：#288 WithETag 无视
  Cache-Control: no-store（RFC 9111 §5.2.2.5 MUST NOT store 被违反
  ——2xx+ETag 无条件 Put 实证；提案只 gate no-store，no-cache 与条件
  请求天然兼容、private 不约束 private cache）、#289 NewMemETagStore
  无淘汰无上限（条目数+条目体积双无界，长驻轮询内存泄漏面；提案组合
  同模块 cache.LocalCache）、#290 WithETag doc 示例键漏 Authorization/
  Accept 分区（照文档写即跨凭据缓存串味；提案 CanonicalETagKey 构造器
  把纪律变构造期保证）——三条正是 #269 从本仓 ETagCache「逐条搬」时
  漏掉的硬化纪律（no-store/有界/键分区），上游落地后 transport/etag.go
  评估整体委托或只收键构造器；#291 URL path 低基数模板原语（ID 段折叠
  控制 metrics 标签基数——transport/metrics.ClassifyPath 为证，uuid
  盲区与保留清单可配两处诚实披露）。同期存档：oagentkit runtime#25/
  #26 已闭（procx ChildEnv 两缺口上游修复落地，gitbackend 收编评估
  待下一轮随 deps 升级一起做）。
- **pkg v0.39–v0.41 / concurrency v0.30–31 / logx v0.8.12 增量审计与七连
  回流收编（2026-11-10，先行审计再动工）**。提案八连全部闭（gitee#5
  仍 open）：#285/#286 → pkg v0.38.1（WalkEach/Walk 无进展检测 `page>1
  && DeepEqual(prev)` + fetch ctx 贯穿——与 pageiter 逐字同形）；
  #288/#289/#290 → v0.39.0（WithETag no-store 门禁/memETagStore LRU+
  体积双上限/CanonicalETagKey）；#291 → `pathx.ClassifyPath`（数字段 +
  hex≥7 + 词段保留，uuid 缺省不折叠、带符号数字不折叠——哨兵值取舍
  已收进缺省面）；concurrency#208 → `httpx.StripSensitiveQueryParamsWith`
  （raw-query 外科手术，不动无关参数字节免 re-encode 翻转转义）。
  **收编三处**：① `transport/client.go` StripSensitiveQueryParams 委托
  `StripSensitiveQueryParamsWith`（词表保留本仓 11 项——上游缺省 3 项
  的超集，api_key/jwt/session 等平台特化项不可丢）；②
  `transport/etag.go` etagKey 委托 `CanonicalETagKey`（\n 分段无歧义，
  vary 集合按本仓平台面固定：Accept/Authorization/PRIVATE-TOKEN——键
  字节形态变化零行为影响，内存缓存进程内私有）；③
  `transport/metrics.ClassifyPath` 委托 `pathx.ClassifyPath`（本仓手写
  启发式删除；上游「带符号数字不折叠」哨兵值取舍优于本仓 Atoi 形态，
  仓内无测试钉负数段、零行为回归）。**pageiter 保留不迁移**：上游
  WalkEach 现已带无进展+ctx 双安全网（语义逐字对齐复核完毕），但
  pageiter 的 ErrStopIteration 哨兵、budget 错误形态与 ctx PageFetch
  签名是自有公共面，迁移即 breaking——维持「同形不迁移，上游 bugfix
  被动受益」路线。**procx 维持不引入**：runtime#25/#26 修复消解了
  2026-10-18 的环境白名单顾虑，但依赖白名单硬规则（只许 pkg/
  concurrency/logx）未变，且 gitbackend 现行 GIT_CONFIG_COUNT 注入是
  git 原生机制（credhelper 文档明示令牌不进 argv/environ），procx 无
  消费痛感。logx v0.8.12 经 transport/provider NewLogxLogger 桥被动
  受益（bugfix 线）。第五轮建设性需求两连（2026-11-10，提报待回流）：
  #325 webhook 发端签名 helper 族（验签族 #270 的对称面——发端服务/
  测试夹具都在手算 HMAC，下游 contracttest signRequest 五处手写块为证
  ；签名器与验证器共享同一 HMACOption 语义面=单一真源不漂移）；
  #327 stringx rune 安全截断原语（字节切把 CJK 响应体切出非法 UTF-8
  ——transport truncateForLog/truncate 两处现场，httpjson 内部已有
  未导出先例）。上游落地后收编路径：contracttest signRequest 五处
  手写块删成调用；transport 两处截断委托（顺带修字节切缺陷）。
- **pkg v0.41.1 / concurrency v0.31.1–2 / logx v0.9.x 增量审计（2026-11-10
  ，随 patch 线升级，零新增引入；本条即结论存档）**。pkg v0.41.1 七连
  bugfix（#317 mathx 溢出/#318 pagination 伪翻页误判丢页/#319 httpjson
  304 空体当驱逐+#319 204/HEAD 双请求/#320 procx/#321/#323 jsonrepair/
  #322 urlguard）——两条特别复核：**#318 本仓 pageiter 不受影响**
  （`prev = batch` 直接持有 fetch 独立分配切片，无快照拷贝无缓冲复用
  ，与上游内部快照复用坑不同类）；**#319 不走 WithETag 的 Do 路径**
  （本仓只收 CanonicalETagKey 纯函数）。其余被动受益。concurrency
  v0.31.1 四连（#226 poll RunCursor 毒丸紧循环门/#227 budget
  WithClock(nil) panic/#228 httpx HTTPError 显式 0 秒 Retry-After 与
  ParseRetryAfter 口径统一——**本仓 ParseRetryAfter 委托线被动受益**
  /#229 poll doc）。logx v0.9.0 feat `ErrAttrs`（pkg/errors KVCarrier
  →slog.Attr 结构化出口）经 provider/transport NewLogxLogger 桥对
  接 logx 的消费方被动受益；#136/#137 slog 序列化与 Error() panic
  隔离；v0.9.1 floor sync。
- **pkg v0.42–v0.44 / concurrency v0.32–33 / logx v0.9.2 增量审计与两连
  收编（2026-11-11，READ-ONLY 先行审计再动工；本条即结论存档）**。上轮
  第五轮两连已闭并落地：#325 → v0.42.0（SignHMAC/SignTimestampHMAC 与验
  签器同 HMACOption 单源）、#327 TruncRunes/TruncBytes（能力 v0.34.0 起，
  v0.42.0 穷举测试收口）；同窗 #328 发端对偶（HMACSigner/EventEnvelope/
  NewEventID + 五平台发↔收配对表）、#326 tarx、#329 config、#343 httpjson
  parseRetryAfter 上界；v0.43.0 五单收口（#352 Checker inflight ctx 隔离 /
  #353 SingleFlightCache 注入不合并+Refresh 分键 / #354 Ring 32 位回绕 /
  #355 裸 Option 改名 CheckerOption/WriterOption/GuardOption / #356 Checker
  构造期 fail-fast）；v0.44.0 三新面（#358 shellx.Analyze / #359 procx
  cgroup v2 memory.max / #361 resumable 分片上传会话面）；concurrency
  v0.32.0 #231 poll DeadLetter + v0.33.0 七连（#246–#252，Limiter.Reserve
  收敛 (duration,error)+ErrNotReservable 哨兵属 breaking，与本仓无关）；
  logx v0.9.2 纯 floor sync。**收编两处（issue #137/#138 在办）**：①
  `contracttest/contracttest.go` signRequest 四块手算 HMAC 删成
  `webhook.SignHMAC` 调用（sha256= 前缀两形走 `WithSignaturePrefix`、裸
  hex 两形走缺省，与验证器家族同选项单源；空密钥负对照夹具保留最小手算
  分支——上游 SignHMAC 空 secret fail-closed panic 拒签，攻击者空密钥伪
  造形态只能手算，语义即测试意图）；② `transport/errors.go` truncate 与
  `transport/client.go` truncateForLog 委托 `stringx.TruncBytes`——按字节
  预算取 TruncBytes 而非 TruncRunes（契约是 at most n bytes），RuneStart
  回退顺带修字节切出非法 UTF-8 的 CJK 缺陷，ASCII 行为逐字节不变，两处
  后缀字节原样保留。**测试夹具手写 HMAC 保留独立对照（不收编，勿再评
  估）**：runtime/webhook_test.go、webhook_gitee_test.go giteeSign、
  adapter/github signHook、giteafamily signedHookRequest 四处——手算
  stdlib 值是对上游委托链（hmacSum/encodeSignature/选项接线）的跨实现
  真源，全换 SignHMAC 会让 sign 与 verify 共用同一 hmacSum 自我抵消；上
  游 sign 测试自留独立实现先例（sign_hmac_test.go signRaw/giteeSign）；
  空密钥伪造向量上游拒签，手算是唯一形态。contracttest 是 wire 级端到端
  夹具（HMAC 数学由 runtime 单测与上游 golden 向量双钉），域不同故收编。
  **#353 特别复核——ttlcache 自建单飞维持**：上游注入路径
  （GetOrLoadWithSource/TTL）有意不进 singleflight（source 不可比较，合
  并会串味）、Refresh 分键 `\x00refresh:`；本仓回源闭包捕获 per-call cfg
  （key=buildKey(cfg)，同 key 同 cfg 构造结果可互换），同 key 去重安全且
  必要，自建 per-key flight 仍必要、回归委托不可行；ttlcache 只消费
  Peek/Set/Del/Stats 面，语义变化零触达，测试钉住 32 并发 1 构造。
  **#343/#352/#356 无影响面**：#343 是 pkg/httpjson 内部 parseRetryAfter
  （Do/重试路径），本仓只收 CanonicalETagKey 纯函数（transport/etag.go，
  同 #319 结论）；本仓 ParseRetryAfter 走 concurrency retry/httpx 委托
  线（transport/retry.go），乘法溢出拒绝 v0.31.0 已存档；#352/#356 及
  #355 CheckerOption 改名均 Checker 域（无健康检查回源形态，v0.28/22 已
  定性）。**定性不引入（无消费点，勿再评估）**：tarx 三件套（#326，维持
  「gitbackend 零 tar 依赖」既定）；config 静态配置管线（#329，SDK 配置
  面是构造期 cfg 结构体、mcp 是 flag+env 无 yaml 文件形态）；resumable
  分片上传会话面（#361，上传服务端形态，release 资产是单次流式 POST）；
  shellx.Analyze（#358，Quote 消费线已在，仓内无 shell 命令行解析形态
  ——gitbackend argv 直 exec、credhelper 只产出脚本）；webhook 发端其余
  面 SignTimestampHMAC/TimestampHMACSigner/HMACSigner/SignerWith*/
  EventEnvelope/NewEventID（#328，无事件发出面）；container.Ring（#354）；
  poll DeadLetter/HandleRetries（#231，pageiter 自有域）；ratelimit 四连
  （#246/#248/#250/#252，无 client 侧限流器，Reserve breaking 与本仓无
  关）；breaker/shedding/progress（#247/#249/#251，三包维持不消费）。
  **procx 维持不引入**：#359 随之无消费点（勿重复评估）。被动受益：logx
  v0.9.2 纯 floor sync（NewLogxLogger 桥线不动）；concurrency v0.32–33
  既有委托线（async/syncx/loop/retry）零变更。
- **pkg v0.45–v0.46 / concurrency v0.34 / logx v0.10.0 增量审计与三连收编
  （2026-11-12，先行审计再动工；本条即结论存档）**。本轮增量带一 BREAKING
  与一硬耦合：**pkg v0.45.0 删除 `errors.Errorf`（#378，「零引用」判词被
  下游 72 处反证）**——收编轮按上游哲学迁 stdlib `fmt.Errorf("%w")`（主仓
  63 处 + mcp 9 处，59 处纯格式化零落差 + 4 处 `%w` 点核非 nil 逐点替换；
  规则一 Errorf 条款同日反转），并向上游提
  [pkg#405](https://github.com/oekit/pkg/issues/405) 备案「零引用」反证
  与 nil-safe `%w`/空返 nil/非 error `%w` 三差异面，**落地与否均不回迁**；
  **go-gongfeng v0.4.0 同步适配解锁地板**（4 处同迁，MVS 抬升会经依赖链
  中段传递断裂——gongfeng#6 闭环）。**concurrency v0.34.0 go.mod 硬性要
  求 pkg v0.45.0（panic 收编单源）——二者捆绑升级无独立空间**；logx
  v0.9.2→v0.10.0 可独立升（零 pkg 耦合，ErrAttrs 走 duck-type kvCarrier，
  core 仅 deprecated shutdown 子包引用不入本仓 go.mod）。**破坏性核查全
  绿**：logx #171 BaseLogger.Level→AtomicLevel 零触达（桥接面
  Delegating/Enabled(logx.Level)/WithService/SetDefault 逐项核对，本仓零
  BaseLogger 字段访问）；concurrency 自宣零 BREAKING 实证（async.PanicError
  兼容载体保留、FanInLimitCtx/Slot/loop.Config/httpx 三函数签名逐字不变）。
  **收编三处**：① `pkg/errors.Recovered`（#381）——runtime/ttlcache.go 回
  源 winner 的手写 recover 双分支（error `%w`/非 error `%v`，正是 #381 点
  名病灶）收编为 Recovered+Wrap，error 身份（Unwrap）+栈+`%T` 三收益，赢
  家重 panic 路径不动；② 72 处 Errorf→fmt.Errorf 全量迁移（见规则一）；
  ③ transport/retry.go wait 循环 `time.After`→NewTimer+Stop（#272 同形自
  留点顺手清——retry core 既定不迁，此为 HTTP 特化自留地的 stdlib 形态
  修复，非收编）。**定性不引入（无消费点，勿再评估）**：distlock（etcdx#123
  后端中立契约包）；reflectx.DeepCopy*（仓内无手写深拷贝）；config
  SetFromString/DurationType 导出（config 已定性）；urlguard #380 哨兵与
  BlockedCIDRSpecs/IsBlockedIP/ParseCIDRList（SSRF 面维持不适用）；logx
  NewStdLoggerWith/NewHlogLoggerWith/CtxOrBackground（hlog/std 选项面）；
  concurrency singleflight/ratelimit/progress/group/batch-timewheel 内部
  收敛面（#262/#260/#265/#269/#264）。**被动受益**：#261/#267/#268（async
  panic 收编走 Recovered 单源、PanicError 补 Unwrap、GoSafeWithErrChannel
  panic 分支裸 `%v`→*PanicError——batch item Err 与 mcp errCh 的 error 型
  panic errors.Is 可穿透）；#263 FanInLimitCtx runSlot 收敛（batch 契约
  panic→item Err 不变）；cache #373/#374（ttlcache Peek/Set/Del/Stats 面
  与 Stats 五字段逐字不变）；webhook #376（空密钥 fail-closed panic 双侧
  保留，contracttest 负对照安全）；timex #377（ParseFirst 单行委托
  nil loc→UTC 与 time.Parse 逐字等价）；logx #169/#170/#172 经 NewLogxLogger
  桥被动受益。**#353 ttlcache 自建单飞维持**（v0.45 cache 收敛未触注入路
  径）；**测试夹具手写 HMAC 保留独立对照**（不变）。logx #176–#181 仍
  open（不在 v0.10.0），下轮增量再审。升级落点：主模块+mcp 双 go.mod 三行
  同升（mcp 无 replace（go.work 本地协同）、require 版本行随 tag 人工跟随），Go 地板 1.26
  低于本仓 1.27.4 无 toolchain 动作。
- **仓内扫描收编轮（2026-11-12，用户指令「尽可能使用 oekit」；扫描方法 =
  10 模式族仓内全量 × 三模块 go doc API 面 × 存档交叉）**。收编七处：
  ① shellx.Quote——GIT_SSH_COMMAND 七处 `%q` 改单引号化（旧注释对 $/反引号
  的保护声明不实，`sh -c` 下会展开；sshHostKeyArgs 手拼点同收编；元字符
  测试补钉 GIT_SSH_COMMAND 面，sshHostKeyArgs 无专属元字符测试为遗留
  minor）；② container.SafeMap 第六处——mcp toolRegistry 拍平 key
  迁移（Phase 1 手写互斥删除）；③ 敏感 query 词表合并 15 项超集单一真源
  （strip 11 项与 redact 9 项互有出入，合并双向补齐：strip 补
  password/passwd/secret/key、redact 补 auth/authorization/jwt/session/
  signature/sig——行为变更记 CHANGELOG Security）；④ encoding 收编——
  HashToken→Sha256、FingerprintSHA256 两端 Base64（无 raw-sha256 字节原语，
  sha256.Sum256 诚实保留）；⑤ stringx.SplitCSVNonEmpty + slicex.Filter——
  branchfilter 拆分样板与三处收集循环（早退谓词类 slicex 无 Any/FindFunc
  原语，保留并注明）；⑥ bufiox.TailLines——TailOfReader 委托（**#198 条目
  修正**：原存档称已收编系虚假声称——v0.118.0 d657dc2 提交信息与 CHANGELOG
  宣称 TailLines 委托但 diff 从未触及 logtail.go，c9aa087 才是真实首次落地；
  上方 #198 措辞已同步改正，CHANGELOG 未发布段补真实落地行）；⑦
  retry.Poll——WaitForCommitStatus 轮询环收编 + InitialDelay 定时器卫生
  （83098cf + 负 Timeout 无预算语义 e2e 钉子 07d33c2，未回滚）。三评估
  结论：⑧ ttlcache flights 容器迁移——**采纳收编**（400c19a）：getOrBuild
  flight 区迁 container.SafeMap.GetOrSet、世代计数迁 sync/atomic.Uint64，
  手写互斥删除；**自建 per-key flight 保留（#353 不变，勿再评估迁移）**；
  ⑨ cachetest 套件认证 ttlcache——**采纳收编**（4ba114b，初轮否决经审查
  翻案）：测试内适配器 `ttlCacheAside` 覆盖 getOrBuild/remove，挂载
  RunNoBackgroundGoroutine + RunReadPromotion 两变体，其余 10 变体 fail-loud
  逐变体一行原因排除；⑩ SlogLogger 经 logx 重写——**评估否决（勿再评估，
  NO_COMMIT）**：值接收者 API 钉死（逐调用构造 3 allocs/次 + 每事件
  getenv 与 64 帧 caller walk；指针缓存破坏 NewDebugLogger 值返回与导出
  方法集）、NewSlogLogger 强制 service name（消费方各仓约定不同）、组合
  emit 注入 caller attr、朴素 level 门禁丢 debug、DebugEnabled 探针需依赖
  将被删除的 level 映射——transport SlogLogger 维持手写。Tier 3 复核维持：
  retry.go 退避/ratelimit 节流/gitee FixedZone/examples 日志/contracttest
  空密钥 HMAC/ptrx——扫描现场与存档一致（维持不引入）。后续候选（清单外，
  另立单/下轮清理）已全部清偿：GetCommitsBetween newest-first 使多 commit
  gogit Rebase 回放顺序与 native 相反——2026-11-17 修复（两处消费点
  slices.Reverse 成 oldest-first + 多 commit 同文件逐段内容回归钉住，
  RebaseContinue 夹具按 oldest-first 布景重写）；gogit_file.go 两处清理类
  裸 `_ =` 已于 6b1d7ed 清偿（symlink 清理显式报错 + f.Close 意图注释）；
  sshHostKeyArgs 专属元字符测试已补（shellx.Quote 单引号化形态 + 真 sh round-trip）；
  gensurface 二进制已入 .gitignore。
- **pkg v0.49–v0.54 / concurrency v0.35–v0.39 / logx v0.11–v0.12 增量审计与
  三行同升（2026-11-18，先行审计再动工；本条即结论存档）**。升级落点
  pkg v0.48→v0.54、concurrency v0.34→v0.39、logx v0.10→v0.12（双模块三行
  同步）。**BREAKING 核查双绿**：concurrency v0.36.0 删 `syncx.Slot.Panicked`
  兼容字段——本仓 batch 引擎只消费 `s.Val/s.Err`（runtime/batch.go:78-80）
  零触达；logx v0.11.0 删 shutdown 兼容层——本仓零引用（仅
  NewLogxLogger 桥），存档句「core 仅 deprecated shutdown 子包引用」随删除
  自然消解。**规则一 Newf/Wrapf 裁定（pkg v0.52.0 #520 三形态并存）**：
  本仓**维持 stdlib fmt.Errorf 不迁移**——刚 GA（v1.0.1）、fmt.Errorf 语义
  自足、迁移是纯风格变更无能力收益；上游「全矩阵三形态对位替换」是 oekit
  org 内部约定，不约束本仓；下一轮收编轮再评估。**收编点排查（无消费点/
  形态不匹配，勿再评估）**：errors.RecoverTo（ttlcache 已收编 Recovered+
  Wrap，形态迁移非缺陷修复）、stringx.RandomToken/UUIDv4（无令牌/UUID 面）、
  contextx.OrBackground（contextx 已定性）、timex.SleepContext、
  pathx.JoinURL（与自有 DefaultBaseURL 同 v0.36-38 NormalizeBaseURL 裁定：
  上游管拼接归一、自有管空值回退+/api/v1 裁剪，链式引入改变行为面）、
  errors.Degraded、distlock.MaxLifetime（distlock 已定性）、sse/canon 三面
  （无 SSE/指纹面）、shellx.IsSafeWord/QuoteMinimal（本仓用 Quote 全量
  引用化，无省引号需求）、container.VersionedCell、pagination
  ComputePages/ServedPage（服务端分页，pageiter 客户端域已定性）、
  webhook.SignerWithClock（发端面已定性；其 nil-clock 从 panic 改回退默认
  时钟的行为变更对本仓零影响）、scanrotation、breaker 钩子、auditchain/
  webhook Forwarder（licensx/IM 载荷改道 yi-nology/gopkg，本仓不消费）。
  **被动受益**：pkg cache bugfix 线经 ttlcache 委托、concurrency
  async-gopool panic handler 统一面（v0.36.1 #338）经 GoSafe 桥、logx
  v0.12.0 #229 渲染面脱敏组链前缀双匹配（安全修复）+ #230/#231 内部收敛
  经 NewLogxLogger 桥。**logx #176–#181 open 单全闭**（v0.11.0 落地：
  #174/#175/#176/#177/#179/#180/#181；#180 shutdown 删除为本仓零触达
  BREAKING）——上方 v0.45 条目的「下轮增量再审」句就此存档闭环。
- **pkg v0.55–v0.71 / concurrency v0.40–v0.43.2 / logx v0.12.1–v0.15 增量
  审计与三收编（2026-12-06，先行审计再动工；本条即结论存档）**。背景：
  v0.55–v0.67 此前只经 Dependabot 单点 bump、未做收编审计（上次存档基线
  v0.54），本轮红利面一次覆盖到最新：pkg v0.67→v0.71、concurrency
  v0.43.0→v0.43.2、logx v0.14→v0.15（双模块三行同步）。**BREAKING 核查
  全绿**：pkg v0.70.0 删 `slicex.Contains`/`slicex.Index`/
  `contextx.ValueOnlyFrom`、v0.71.0 删 `slicex.Chunk`——仓内 grep 零调用；
  concurrency v0.43.1/2、logx v0.15.0 为修复/生命周期元数据线。**收编
  三处**：① `transport/retry.go` 幂等方法集删本地 map，委托
  `retry.IdempotentMethod`（concurrency v0.43.0 矩阵单源，RFC 9110 幂等集
  + TRACE）——**行为注记**：TRACE 随之进入可重放集（TRACE 幂等，重放
  安全），文档/测试同步；② `runtime/ttlcache.go` 能力探测读改走
  `cache.GetExOrGet`（pkg v0.67 单源：PeekGetter→HitGetter→Get 降级 +
  nil 真值判定）；③ `runtime/detect.go` host:port 剥离改走
  `convert.HostOnly`（pkg v0.64 单源）。**第四处为注释/路径修正**：
  `ttlcache.cleanup` 改走 `SingleFlightCache.Sweep`（pkg v0.56.0 起装饰器
  转发），`inner` 仅保留 Clear/Size 两项未转发能力。**定性不引入（勿再
  评估）**：`besteffort.Do`（v0.68，弃子限时是为「ctx 打不断在途调用」
  设计；githubapp token mint 是 cancelable HTTP，弃子会让 mint 提前返回
  ErrTimeout 而共享 refresh 状态已收尾，语义退化为并发重复取 token，非
  改进）；`pathx.ValidateGlob`（v0.67，filepath.Match 语义；branchfilter
  刻意用 path.Match 保证跨 OS `/` 分隔符契约，issue #134，形态不匹配）；
  `cache.InvalidationGuard` 与 cachetest 场景 11（v0.69：接口面向缓存
  后端暴露 per-key 世代，本仓是消费侧且已自建全局世代 + flight 守卫，
  无接口消费方；场景 11 仅经 `Run` 可达，而 `Run` 需 per-key
  SetWithTTL，ttlCache 无此写路径）；`timex.Clock`/`clocktest`（v0.65：
  无生产时钟注入需求，8 个 ClockFactory 变体还缺 HitGetter/NXSetter/
  SourceInjector/StatsProvider/Sweeper 能力面）；
  `contextx.IsCancellation`/`IsCanceled`/`IsTimeout`（v0.64/v0.69：生产
  代码零 `context.Canceled`/`DeadlineExceeded` 判定点）；`gosafe`
  （Experimental 且与仓规 `async.GoSafe` 单源重复）；`errors/panictest`
  （无自研 PanicError 载体）；`httpjson.ParseRetryAfter`（被动经
  concurrency v0.43.1 薄委托，transport 既有 httpx 委托线零改动）；其余
  （UUIDv4Err/tarx 链接选项/procx/resumable/sse 心跳/urlguard/distlock/
  pagination/shellx/config）沿用既有定性，无新增消费点。**被动受益**：
  pkg/cache LRU 读命中 TryLock 非阻塞（v0.56.1/v0.57.1）经 ttlcache 委托
  生效、v0.56.0 装饰器能力转发补齐、logx v0.12.1 SlogHandler/Delegating
  修复经 NewLogxLogger 桥。**规则一 Newf/Wrapf 裁定延续**：本仓维持
  stdlib `fmt.Errorf`（上轮结论，无变化）。
- **concurrency v0.44.0 / go-git v5.19.4 增量（2026-12-07，随依赖刷新；
  本条即结论存档）**。concurrency v0.43.2→v0.44.0 仅新增
  `ratelimit.KeyedLimiterOf.AllowWithRateWithRetryAfter`（按 key 动态速率 +
  容量护栏 + Retry-After 的单锁组合入口，concurrency#443）——**本仓无
  client 侧限流消费点，零收编**（与既有「无 client 侧限流器」定性一致，
  勿再评估）；go-git v5.19.3→v5.19.4 为安全/构建补丁线（x/net
  v0.60/v0.62、x/crypto v0.59、sha1cd v0.8、移除 goproxy 传递依赖），
  gitbackend 纯 Go 后端被动受益。双模块同步升级，mcp 的 go-git 版本随
  SDK require 抬升继承（v1.7.0 起）。验证 make check/check-mcp/双
  govulncheck 全绿。
- **pkg v0.72–v0.76 / concurrency v0.45 / logx v0.15.1 / tracing v0.6–v0.7
  增量审计与 hookotel 迁移（2026-12-11，先行审计再动工；本条即结论存档）**。
  背景：上游 oekit/tracing#253（hook 型 HTTP SDK 通用 OTel 观测适配）于
  2026-12-08 闭单落地——`hookotel` 子包（tracing v0.6.0；当前 v0.7.0）：
  `Hook()` 返回未命名函数类型直挂 `transport.ResponseHook`、`Recorder` 三指标
  （http.client.requests/duration/failures）+ 恒定五属性、`pathx.ClassifyPath`
  低基数口径、`StatusClass`/`ErrorType` 有界分类——源码级核实非仅 CHANGELOG
  声称（#198 教训纪律）。冻结点条件达成，**`otel/` 模块与 `otel/vX.Y.Z` 版本
  线按预案删除**（目录/go.work/Makefile check-otel/CI otel job/layering 守卫
  例外/README/COMPATIBILITY 全链路，11 单日历日），观测适配迁移上游。迁移
  差异面（CHANGELOG 载迁移指南）：指标名去 `git_platform.` 前缀、属性集从
  「按 instrument 裁剪」收敛为恒定五键、error.type 词表收敛（`error`→`other`、
  `http_4xx`/`http_5xx` 归 4xx/5xx status_class、`network` 语义由 status==0
  保障收窄）、失败判定 `status==0||>=400||err!=nil` → `err!=nil||status>=400`
  （本仓 transport 形态 resp==nil 恒伴 err 非 nil，行为面等价）。收编两处：
  ① `auth/githubapp/installationsource.go` mint 脱钩刷新
  `WithTimeout(WithoutCancel(ctx), 30s)` 两步拼装 →
  `async.DetachedWithTimeout`（conc v0.45 #459；DetachedContext=
  WithoutCancel+可选 trace enricher，values 保留等价、enricher 为增量收益）；
  ② `gitbackend/backend.go` readGitdirTarget 首行提取 → `stringx.FirstLine`
  （pkg v0.76 #724）。三行同升 pkg v0.71→v0.76 / concurrency v0.44→v0.45 /
  logx v0.15→v0.15.1（双模块）；gitlab client-go v3.59→v3.63（additive +
  重复 pagination Link header 修复被动受益）。**BREAKING 核查全绿**：pkg
  v0.72–v0.76 零 BREAKING（v0.71 slicex.Chunk 删除上轮已审）；concurrency
  v0.45 additive（Realert/DetachedWithTimeout，ratelimit 无消费点）；logx
  v0.15.1 纯 docs/CI。**定性不引入（无消费点/形态不匹配，勿再评估）**：
  envx（K=V 清单纪律——gitbackend 子进程 env 是 append-override 语义（exec
  去重后者胜），MergeKVNoOverride 键冲突即拒语义相反；Experimental）；
  convert.MapGet*（webhook 载荷全走强类型 struct 解码，仓内零 map[string]any
  宽松取值点）；encoding.Sha256Tee（零流式 tee 哈希点）；
  stringx.TruncTailBytes（零尾截断点——logtail 走 bufiox.TailLines 行式）；
  slicex.AppendIfAbsent（零消费点，detect.go 已用 container.Slice 形态）；
  contextx.Alive（ctx.Err() 是 stdlib 直调非手写等价物，零能力增益不迁）；
  secretx.KeyRing（v2 密文单主钥 argon2id，无轮换形态）；cache.
  GetOrLoadWithSourceTTLKeyed（#353 自建单飞维持不变）；httpjson RawResponse
  （httpjson 不在白名单消费路径）；procx.WaitOrKill（procx 维持不引入）。
  tracing v0.7.0 BREAKING（OpenTracing 传播器摘除）对 hookotel 消费面零触达。
- **pkg v0.77–v0.83 / concurrency v0.46–v0.51 / logx 不变 / gitlab v3.64.1 /
  go-sdk v1.9.1 增量审计与三行同升（2026-12-18，先行审计再动工；本条即结论
  存档）**。升级落点：pkg v0.76→v0.83、concurrency v0.45→v0.51、logx v0.15.1
  不变（双模块三行同步）；gitlab client-go v3.63→v3.64.1（additive + projects
  上传单值数组化修复）；mcp 的 go-sdk v1.9.0→v1.9.1（修 v1.9.0 的 JSON 整数
  参数 `3.0`/`1e2` unmarshal 回归——mcp int 参数面直接受益）。**BREAKING 核
  查全绿**：concurrency v0.51.0 删 async.PanicError.ErrorLegacy——仓内零引
  用；v0.49.0 起 PanicError.Error() 文本补类型段（`panic: <类型>: <值>`）—
  —仓内零文本断言（grep 实证），v0.48 ValueType()/v0.46 As 互认均 additive
  被动受益。**收编点排查（零消费点/形态不匹配，勿再评估）**：
  pathx.ContentDisposition/RFC5987Encode（无 Content-Disposition 构造面）；
  slicex Contains/IndexOf/Find/Union/Remove/SortedKeys 族与 Order/TopK/
  OrderBy/TopKBy（contains 类循环按仓规 stdlib slices，无优先级排序消费点）；
  convert.MapPath 族与 MapGetFloat64/OptFloat64（webhook 载荷全走强类型
  struct）；envx Bool/Duration/Int + ResolveWhitelistStrict（envx 既定不引
  入）；encoding.HashingReader 族 + Base64URL 字节入口（零流式哈希点）；
  stringx.TruncTailRunes/FirstNonEmpty/CheckLabel（零消费点）；errors 多错
  递归展平与 PanicError.ValueType（被动）；seqgate（agent 编排原语，v0.80.1
  语义修正被动）；procfs（/proc 服务端原语）；sse 客户端对偶 ParseFrame/
  FrameReader/ClientCursor（无 SSE 面）；concurrency drain（优雅排水——无
  在途收敛子系统）、loop.Backoff（janitor 单轮无退避需求）、retry.OnSentinel
  （transport 重试自留地既定不迁）、group.All/async.Runner 实例形态/
  syncx.KeyedGate Len+Delete/fairness 加权公平选择器（均无消费面）。被动
  受益：pkg cache/async bugfix 线经 ttlcache 与 GoSafe 桥、concurrency
  async PanicError 契约套件（#470）经 batch item Err 与 mcp errCh 载体。
  **跨仓对账锚点新例**：concurrency#472 让 retry.Wait ↔ timex.SleepContext
  互加锚点——若上游一侧语义变更须两处同步，下轮审计注意核对。
- **深收编轮：用户授权破坏性深重构（2026-12-19，引用 oekit/oagentkit 两份
  llms.txt 组件目录；本条即结论存档）**。范围裁定：破坏性=**内部实现级**
  （公共契约 v1 冻结不动，2026-11-04 container 全量先例口径）；白名单不盲
  扩——core/oagentkit 逐个按「真实消费点 + 依赖面可接受」评估，宁缺毋滥。
  **收编两处（均为推翻存量的深收编）**：① **136 处 fmt.Errorf 全量迁移
  oekiterrors.Newf/Wrapf**（127 Newf + 9 Wrapf；反转 2026-11-18「维持 stdlib」
  裁定与 2026-11-12 规则一条款——见规则一现行文本）。迁移纪律：尾缀
  `: %w` 单参形态 → Wrapf（文本逐字节同形：上游 Wrapf=fmt.Errorf(format+
  ": %w")，且 nil-safe 返 nil）；中位/多 `%w` → Newf 直通（fmt.Errorf 语义
  逐字不变，Unwrap() []error 链保持）。教训：正则转换器首版打伤多行调用
  （模板丢闭括号 + 尾参序错误 + 尾 `%w` 前缀误吞 `%w; wait: ` 中间段），
  全量回滚后改括号配平解析（字符串感知 + 顶层逗号分裂）零伤落地；②
  **transport/retry 引擎整体委托 retry.DoValue**（concurrency v0.46+ 单源）：
  退避序列/DelayHint 优先（Retry-After 替换退避 + MaxDelay 封顶 + 无抖动，
  与自有 Backoff 契约逐字一致）/比例抖动/Retryable 门/ctx 取消只剩上游一
  份实现，HTTP 特化面（body 重放/幂等与网络错门/URL 脱敏/逐轮日志/
  「收到响应不是传输错误」的耗尽契约）经 retryMarker 适配层保留——公共面
  （RetryConfig 字段/Do/Backoff 签名）不变。**行为注记（CHANGELOG 已载）**：
  抖动分布从对称 [0.75,1.25) 收敛上游单边向上 [d,1.25d)——上界 1.25× 恰
  与旧上界一致（测试钉住面零破坏），下界 0.75→1.0 收窄；导出 Backoff()
  预览与引擎同分布（retryJitterRatio 常量单源）。③
  **gitbackend env 纪律收编 procx.InheritAllExcept**——**procx 已整族下沉
  pkg**（pkg#284，原 oagentkit/runtime/procx 自 2026-11-23 起是兼容壳），
  白名单之争消解（能力就在 pkg 模块内）；上游 env.go 明示 git/ssh 包装属
  「用户主动发起的可信 CLI 替身」场景该走全量继承，InheritAllExcept(nil)
  即为该场景设计（全量继承 + GIT_TERMINAL_PROMPT/CI 纪律项 + 剔除优先 +
  每 key 至多一项）；本仓 except GIT_TERMINAL_PROMPT + 显式追加保强制压
  提示。行为增量（CHANGELOG 已载）：CI=1 注入（父进程未设时）+ 重复键去
  重。**RunDetailed/WaitOrKill 对可信 git 流否决**——上游自己的 env.go
  分工文档点名白名单环境「不要补枚举可信场景」，RunRequest.Env「绝不全
  量继承」与本仓威胁模型（SDK 操作用户自己的仓库，SSH_AUTH_SOCK/
  credential helper 链是活的）正面冲突；WaitOrKill 的宽限收尸对 ctx 取消
  延迟是倒退（git 无状态，即时 SIGKILL 更优）。**重评估维持否决（理由更
  新，勿再评估）**：SlogLogger 经 logx 重写——`SlogLogger` 是 slog.Logger↔
  transport.Logger 的**适配器**（50 行纯透传）而 NewSlogLogger 是日志**实
  现**，角色不同无等价逻辑可归一；迁入反而引入逐事件 caller 注入、级别
  所有权转移（消费方 Handler→logx LOG_LEVEL）与强制 service 字段（旧五条
  否决理由中「值接收者」已被上游修复，但角色错配才是本质）；mcp serve
  生命周期经 core/lifecycle——**无消费点**（http.Server.Shutdown 已承载
  优雅关停 + 10s grace，lifecycle.Manager 会与 stdlib 重复；core 的
  config/chain/transport 上下文与 SDK 形态均不同域），白名单维持三模块；
  procx 其余面（ChildEnv 最小环境/RunDetailed 输出封顶）同上按上游分工文
  档否决；oagentkit tier2+（拖 eino）与 guardx/permgate/textx/diffx 沿用
  既有定性。方法论：procx 下沉事件提示**「不引入」裁定会随上游结构演进
  过期——每轮审计须复查裁定的事实前提（本次：白名单之争因能力入 pkg 自
  动消解）**。
- **平台 SDK 依赖刷新（2026-12-19，随 v1.14.1 之后的第二拍；本条即结论存
  档）**。gitlab client-go v3.64.1→v3.70.0（六版本 additive：v3.68 修两类
  错误 Error() 的 nil-pointer panic，CHANGELOG 零 BREAKING 扫描实证）；
  go-git v5.19.4→v5.19.5（packfile REF-delta 流式修复 + x/net v0.64.0 安
  全线）；gitea sdk v1.5.2→v1.6.0（fork 的 in-module CHANGELOG 是过时的上
  游旧账不可用，bump 由双门禁验证背书）；x/crypto v0.60→v0.61（x/sys/x/text
  MVS 随迁）。oekit 三行与 tracing 不变（pkg v0.83/conc v0.51/logx
  v0.15.1/tracing v0.7.0 已在最新）。验证 make check/check-mcp/双
  govulncheck 全绿。**注意**：mcp 的 gitlab/x/crypto 间接地板随本次 SDK
  v1.14.2 require 抬升继承（v1.14.1 的 require 指向 v3.64.1 时代的 SDK）。
- **pkg v0.86 / concurrency v0.53 / logx v0.17 全量升级与生态地板链
  （2026-12-22，多轮迭代轮；本条即结论存档）**。三模块同升（pkg
  v0.85→v0.86、concurrency v0.52→v0.53、logx v0.16→v0.17），双模块
  三行同步。**BREAKING 触碰与处理**：concurrency v0.53.0 删除
  `retry/httpx.ParseRetryAfter` 兼容薄转发（规范单源 `pkg/httpjson.ParseRetryAfter`）
  ——本仓 transport 与 go-gongfeng 均在调用，直接升级会断 SDK 与
  go-gongfeng 编译；按两阶段生态纪律先迁并发布 **go-gongfeng v0.7.4**
  （errors.go 2 处迁 httpjson + 地板 v0.86/v0.53），再回抬本仓
  `go-gongfeng v0.7.4` 与 `concurrency v0.53.0`。pkg v0.86 的删符号
  （slicex.First / stringx 特化 / sse 旧 API / procfs 别名）与
  concurrency v0.53 的 breaker/gopool/async.PanicError 别名变更本仓零
  触达；logx v0.17 构造器选项化（`NewStdLogger(service, ...StdOption)` +
  `WithStdLevel`）仅测试/示例注释适配。**收编两处**：`RateLimiter`
  可中断等待 → `timex.SleepContext`（同语义单源）；mcp 工具 handler
  panic 收编 → `oekiterrors.Recovered`（栈随 *PanicError 携带，去掉
  debug.Stack 直调；IsError 文本/outcome 日志不变）。**本轮还清**：
  规则一剩余 4 处 `fmt.Errorf`（provider.Wrapf / EnsureBranchProtection /
  sshpin / projection）迁 `Newf`；native push human 格式兼容回退
  （parsePushRefs/parsePushErrors/pushedRefsFromRefSpecs + 回填分支）
  删除——`--porcelain` 恒开（v1.11.0 起）下实测认证/连接失败不产生任何
  ref 报告，无报告时不再合成 PushResult；gensurface 死函数
  ExtractPackage 删除；ETag 存储响应头剥离 hop-by-hop（含 Connection
  点名）与 Set-Cookie 防 304 回放旧 cookie。**定性不引入（无新增）**：
  pkg v0.86 仅 PanicError.Task 字段（本仓不建并发 task 载体）+ 删符号/
  内部清理；concurrency v0.53 仅 breaker 结构化事件（不消费 breaker）+
  batch/gopool 内部修复；logx v0.17 仅 std/hlog 构造器形态（本仓零消费）。
  验证 make check/check-mcp/双 govulncheck/race 全绿；API 金样零漂移。
- **pkg v0.87.0 / gitlab v3.70.1 增量与 webhook 白名单适配（2026-12-22
  跟进轮；本条即结论存档）**。上游 pkg v0.87.0 发布后核对：webhook HMAC
  算法白名单收紧为 SHA-256/384/512（SHA-1/SHA-224 构造期 panic）——本仓
  `runtime.HmacValidator` 原先把 `sha1` 映射到 `crypto.SHA1`，直接升级会在
  自定义验证器路径触发上游 panic；已改为委托前 fail-closed 返回
  `provider.ErrWebhookValidation`（sha1/sha224 拒绝、新增 sha384 映射，未知
  算法仍回落 sha256，七平台内置验证器本就 SHA-256 零触达）。pkg v0.87 其余
  变更：pagination Walk/WalkEach 统一内核（pageiter 维持自有公共面不迁移：
  上游 yield bool/固定 pageSize 短页判定与 PageFetch/ErrStopIteration/budget
  语义不同；伪翻页/快照/ctx 已有）、envx 严格白名单、kv Close 幂等、procx
  RunDetailed Grace 均无消费点；procx.InheritAllExcept 未受终止树改动影响。
  gitlab client-go v3.70.1 为 response 无 Request 保留已发送请求的 bugfix。
  concurrency v0.54.0 仅 ratelimit.KeyedLimiterOf factory 锁外调用修复 +
  nil factory panic（本仓零 client 限流消费点，被动受益）；logx v0.18.0
  仅 WithFilter FilterKey 基座 AttrKeyMasker fail-closed + hlog WithGroup
  前缀修复（本仓仅 Delegating/WithService/ParseLogLevel/NewStdLogger/
  NewSlogLogger，零触达）。mcp 同步 oekit 三行（pkg v0.87.0/concurrency
  v0.54.0/logx v0.18.0）+ SDK require v1.20.0（mcp/v1.20.3）。
- **pkg v0.88–v0.90 / concurrency v0.55 / logx v0.19 增量审计存档（2026-12-25，
  随并行会话三波地板抬升补做的先行审计；本条即结论存档）**。三波提交
  （bd079bb pkg v0.89.0/conc v0.55.0/logx v0.19.0 带 BREAKING 扫描结论，
  cac3a2d pkg v0.89.1、b4236f7 pkg v0.90.0 后两波提交体为空）直接 bump、未按
  「先行审计再动工」归档，本轮补齐；上游当前最新即三行现值，无需再升：
  - **pkg v0.90.0** `cache.MGetExOrMGet`（批量能力探测，对位 GetExOrGet）——
    ttlcache 只做单 key getOrBuild，无批量探测点，不收编。
  - **v0.89.2** 纯 docs（InvalidationGuard 组合层口径）；**v0.89.1** procx
    树终止装配内部收编（armTreeTermination/sweepGroup/armWaitDelay）——
    gitbackend 只用 `procx.InheritAllExcept`，零 API 变化，被动受益。
  - **v0.89.0** envx.Float、httpjson.ReadBounded/DecodeJSON（对已有
    *http.Response 的有界读体解码——本仓响应体以流交给平台 SDK/调用方、
    不自解码 JSON）、sse.WithMaxLineBytes、pii.SurfaceAudit（PII 策略与
    日志面审计——本仓无 PII 策略面，脱敏归 logx 消费侧）：均无消费点。
  - **v0.88.1** procx Kill 返回值显式处理（被动）；**v0.88.0** tarx/kv/
    httpjson（每次重试前 ClearRetryAfter）/procx 修复（被动）+
    **BREAKING(cache)**：SingleFlightCache 转发 InvalidationGuard（不支持
    返回 ErrInvalidationGuardUnsupported——ttlcache 不调用守卫方法，零触达）、
    LocalCache Clear 引入 clearEpoch 世代令牌（ttlcache.cleanup 经
    SFC.Sweep、inner 仅留 Clear/Size；本仓自建全局世代 + flight 守卫不变）+
    **BREAKING(resumable)**（不消费）。
  - **concurrency v0.55.0** BREAKING(gopool) `Go/CtxGo(nil)` 返回 ErrNilTask
    （本仓不消费 gopool，batch 引擎走 syncx.FanInLimitCtx）；fix(batch)
    PeriodicalExecutor（不消费 concurrency/batch）。
  - **logx v0.19.0** BREAKING(filter) AttrKeyMasker 不支持时 fail-loud、嵌套
    WithFilter 不再绕过脱敏；WithGroup("") no-op；SetDefault/WithFilter/
    SlogHandler/NewBridgeCore typed-nil 守卫——本仓仅消费 Delegating/
    WithService/ParseLogLevel/NewStdLogger/NewSlogLogger 桥，零触达，被动
    受益（脱敏 fail-loud 是安全向修复）。
- **pkg v0.91–v0.94.1 / concurrency v0.55.1–v0.55.7 / logx v0.19.1–v0.20.1
  增量审计与三行同升（2026-12-30，先行审计再动工；本条即结论存档）**。
  升级落点 pkg v0.90.0→v0.94.1、concurrency v0.55.0→v0.55.7、logx
  v0.19.0→v0.20.1（双模块三行同步；mcp 的 SDK require 不动）。**BREAKING
  核查全绿**：三模块各 7 个版本零 BREAKING（逐版 CHANGELOG 扫描）。**收编
  一处（本仓自有面）**：`transport/client.go` 的 `redactRawQuery` 凭据键
  归一——剥离面经 `httpx.StripSensitiveQueryParamsWith` 自 concurrency
  v0.55.5（#576）起按键「百分号解码 + 去 `_`/`-` + 大小写折叠」比对，掩码
  面仍是精确键匹配 ⇒ `AccessToken`/`access-token`/`privateToken` 这类写法
  跨 host 重定向会被剥掉、却原样进日志与错误串（两份判定面漂移，本会话
  上游审计 #576 的连带项）；现 `sensitiveQueryParamSet` 改归一键查找
  （ParseQuery 已解码，无需再 unescape），`token_id`/`auth_mode` 这类仅含
  凭据词的键不命中。**被动受益**：pkg#915（cache GetOrLoad/LocalCache.load
  入口 ctx.Err()——已取消调用方不触发回源，ttlcache 经委托生效）、#920
  （pathx NUL 拒绝）、v0.91.0 stringx/container/convert/shellx 边界修复
  （TruncBytes/SplitCSVNonEmpty/FirstLine、SafeMap、HostOnly、Quote 消费面
  测试全绿）；concurrency#559/#563（loop 固定间隔 Backoff O(1) 短路 / Run
  nil fn fail-fast——runtime/janitor 的 loop.Run）、#588（retry/httpx 与
  KeyedLimiterOf 登记入口反射拦 typed-nil——transport/retry.go 的
  RetryableWithHeaders 消费面）、#576（StripSensitiveQueryParams 驼峰/kebab
  归一——本仓 strip 面经委托生效，新增钉子）；logx#351/#352/#359
  （EscapeControl：std/hlog 后端 msg/属性值转义 CR/LF、C1 与 U+2028/U+2029
  ——NewLogxLogger 桥线）、#346/#339–#341/#326–#331/#327/#335（渲染面
  printf/降级/kv 尾键修复）。**定性不引入（无消费点，勿再评估）**：tarx
  Extract 资源上限（#948，gitbackend 零 tar 依赖）；procx RunDetailed/
  WaitOrKill 负值与收尸上界（#917/#929/#937，本仓只用 InheritAllExcept）；
  envx 重复键纪律（#950，envx 既定不引入）；cli Table/Report 控制字符归一
  （#952/#965，无 CLI 分发面）；timex/cron 非正 duration（#954/#933，仓内
  零 cron 消费）；httpjson no-store/Vary/错误脱敏（#946/#951/#953/#964——
  本仓只收 CanonicalETagKey/ParseRetryAfter 纯函数，不走 Do 路径）；
  pagination WalkOptions.OnNoProgress（#916，pageiter 自有域）；pii/
  urlguard/locallock/jsonrepair/resumable/procfs（无消费点）；concurrency
  timewheel/ratelimit/breaker/budget/gopool/batch（#541–#546/#551/#556/
  #557/#560–#563/#569/#574/#584，均不消费——本仓限流器是 timex.SleepContext
  形态）；logx hlog 子模块（hlog/v0.3.1–0.3.2，本仓零 hlog）。**#972/#973
  （本会话新提，当日已由 pkg v0.94.2 修复，见下条）**：FormatRFC5424 MSG 行分隔
  归一、五处 io.Reader
  守卫 typed-nil——本仓不消费 FormatRFC5424 与 sse/resumable 入口，修复
  落地后随下轮被动受益。验证全绿：make check 四步（vet / lint 0 issues /
  race 测试 / 四域覆盖率地板 97.1%·89.3%·83.5%·92.5%——本机高负载下 lint 与
  gitbackend 测试放宽超时重跑）、check-mcp、双 govulncheck、API 金样零漂移。
- **pkg v0.94.2–v0.94.3 增量审计（2026-12-30 傍晚，随上游修复回流的 patch 线；
  先行审计再动工；本条即结论存档）**。升级落点 pkg v0.94.1→v0.94.3（双模块
  require 各一行；concurrency v0.55.7 / logx v0.20.1 不动）。两版零 BREAKING：
  v0.94.2 修上一条存档里「仍 open」的 #972（`webhook.FormatRFC5424` MSG 行分隔
  归一覆盖 Cc 全集与 U+2028/U+2029）/ #973（sse/encoding/resumable 五处
  io.Reader 入口 typed-nil 守卫）——本仓不消费 FormatRFC5424 与 sse/resumable
  入口，无连带面；v0.94.3 修 #978（`shellx.Analyze` 把前导 KEY=VAL 赋值归入新增
  的 `Assigns`/`CommandWords`，`Words`/`Texts()` 与 `Split` 语义不变）——本仓只
  消费 `shellx.Quote`，additive 无消费点。定性：纯被动受益的 patch 线，无收编
  动作。验证：make check 四步 + check-mcp + 双 govulncheck + API 金样零漂移。
- **pkg v0.94.4–v0.95.1 / concurrency v0.55.8–v0.55.9 / logx v0.20.2 增量审计
  （2027-01-02，随上游修复回流的 minor 线；先行审计再动工；本条即结论存档）**。
  升级落点：pkg v0.94.3→v0.95.1（双模块 require 各一行）、concurrency
  v0.55.7→v0.55.9、logx v0.20.1→v0.20.2（三行同升）。三版零 BREAKING（逐版
  CHANGELOG 扫描实证）：v0.94.4 修 #983（timex DST 回拨歧义小时）/ #984
  （`shellx.Analyze` 识别 `NAME+=VALUE` 前导赋值，闭合 deny 前缀绕过）/ #985
  （pagination WalkEach yield 深拷贝快照）——本仓 shellx 只用 `Quote`，pagination
  走自有 pageiter（上游 WalkEach 语义不同域），timex boundary 无消费点；v0.95.0
  新增 `redact` 子包（Experimental：凭证全量打码 `***REDACTED***`，收编 6 个
  服务仓的 sanitizeBody 漂移口径）与 cli `Dispatch` / `ParseFlagsWithHelp`——本仓
  无 CLI 分发面、无 redact 消费点（日志脱敏归 logx 消费侧）；v0.95.1 无独立条目。
  concurrency v0.55.8 修 #595（`retry.Wait` nil ctx 归一 `context.Background()`）
  ——本仓 transport retry 走 `DoValue` 引擎，不直调 `Wait`；v0.55.9 纯 logx 地板
  同步。logx v0.20.2 修 #365（trace_id 纳入 emitf 控制字符转义面）——经
  NewLogxLogger 桥被动受益。定性：纯被动受益的 patch+minor 线，零收编动作。
  验证：make check 四步 + check-mcp + 双 govulncheck + API 金样零漂移。
  上游同日（2026-12-30）关闭第十三波全部 7 单（guardx#396–#399 / tools#369–#371）
  并发版 guardx v0.34.15 / tools v0.22.11，主控 29 条探针全绿复验通过。

## 规则二：公共契约红线

- `provider` 包的哨兵错误（`ErrNotFound` 等）、`ProviderError`、`Wrap`/`Wrapf`/
  `New` 签名一律不动；分类判定只走 `errors.Is` 哨兵——**禁止匹配错误消息文本**
  （v0.87.0 起动态值是 kv 后缀，文本不稳定）。
- 给 `Provider` 或核心子接口加方法 = breaking（major 口径）；新面一律走可选
  能力接口（`iface_*.go` + `CapabilitySet`）。
- **契约测试是 spec**：改 `contracttest/` 断言必须在提交信息里论证旧
  wire shape 为什么是错的。
- 平台偏离必须机器可读登记进后端 `divergence.go`，`go generate ./...` 再生成
  `docs/divergence-ledger.md`——禁止文档-only 的偏离。

## 规则三：迭代与发布套路

- 提交信息：中文 conventional commits，版本号写在标题末尾 `（vX.Y.Z）`，打同名
  git tag，push main+tag 触发 Release（完整 CI 门禁 + 沙箱 E2E →
  tag-on-main 校验 → `gh release create --generate-notes`；SDK Release 只发
  模块与源码，不产二进制）。**纯 docs/examples 提交不打 tag**，直接 push main。
- **`mcp/` 独立发版（`mcp/vX.Y.Z`）**：MCP 版本线**按自身变更发版**，不与父仓
  同号绑定（评审 2026-12-09 P2）。发版时确认 `mcp/go.mod` 的 SDK require 指向
  一个已发布版本（可以是更早的父版本），给 main 上的提交打 `mcp/vX.Y.Z` 标签，
  触发 `MCP Release` workflow（6 二进制 + SBOM + checksums + provenance，
  `--latest=false` 不抢父仓 Latest 徽标；MCP 二进制唯一发布渠道）。workflow
  校验 require 可解析并在 Release notes 记录实际 SDK 依赖，不再要求与标签同号；
  兼容矩阵见 `docs/COMPATIBILITY.md` §3。
- **`otel/` 模块已删除（2026-12-11）**：冻结点上游 tracing#253 已闭单落地
  （`hookotel`，tracing v0.6.0，源码级核实），`otel/` 目录与 `otel/vX.Y.Z`
  版本线按预案删除（终止于 `otel/v0.1.0`），观测适配迁移
  `oekit/tracing/hookotel`；迁移口径见 CHANGELOG v1.13.1。无后续发版动作。
- 性能基线：`make bench`（transport/runtime/gitbackend；mcp 在子模块单独跑）
  + `benchmark.yml` 每周/PR 对比 `docs/benchmarks/baseline-<goos>-<goarch>.txt`；
  严格模式由仓库变量 `BENCH_STRICT` 控制。
- `CHANGELOG.md` 必须同步（Keep a Changelog 格式）；0.x 下 breaking 用 minor
  承载并在 CHANGELOG 写迁移说明。
- 收尾验证顺序：`make check` → **全仓** `golangci-lint run ./...`（含
  examples；本机 lint 版本可能比 CI 新，多报的小项顺手修）→ 覆盖率不低于 45%
  地板 → `GOTOOLCHAIN=<go.mod 版本> govulncheck ./...`。CI 有 ubuntu+macos
  矩阵，本机只跑 darwin 时更要盯 CI 结果。
- **tag 必须打在已通过 `make check` 的提交上，金样/台账重生成进同一提交**：
  v1.6.0 实弹——tag 打在 `0c4dac3`（原子推送新增导出 API），`docs/api-surface-v1.txt`
  的重生成在下一个提交 `9a7fbc1`；Release 的 `TestGoldenSurfaceMatches` 失败、
  零发布资产（tag 已推送不可重打，append-only）。v1.6.1 承接全部内容重发。
  发版前对**待 tag 的 HEAD 树**跑完整门禁，勿以「工作区已跑过」替代。

## 规则四：仓库结构与验证陷阱

- **`mcp/` 是独立 go module**：主模块的 `go test ./...` /
  `golangci-lint run ./...` 不覆盖它，必须在 `mcp/` 里单独 build / test /
  lint / govulncheck。goimports 用 `-local github.com/yi-nology/go-git-platform`。
  根 `go.work` 已入库承接本地协同；CI 与 `make check` 用 `GOWORK=off` 保持
  分模块验证，`make check-mcp` 走 workspace 模式测本地 SDK。
- **`otel/` 模块已删除（2026-12-11）**：观测适配迁移上游
  `oekit/tracing/hookotel`；`go.work`/Makefile check-otel/CI otel job/
  layering 守卫例外已同步摘除。根模块必须保持零 OTel 依赖（白名单未变）。
- **分层依赖（机器强制）**：`model` 是叶子；`provider` 只准向下看 `model`；
  `runtime` 看 `provider+model`；`adapter` 看 `provider+runtime+model` +
  自家 `adapter/internal`；`contracttest` 看 `provider+runtime+model`；反向
  一律禁止。边表见 spec §4.1，机器守卫 `internal/layering/layering_test.go`
  挂在 `go test ./...`，违例即红。
- 测试夹具不得依赖本机 git 全局身份：
  `GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null go test ./gitbackend/`。
- git 行为先实测再钉测试（临时脚本验证语义后再写成集成测试）。
- 可能有其他会话并行开发本仓：动工前 `git status` + 看文件 mtime（几分钟内被
  改过 = 对方活跃）；批量改前重新 Read；提交按明确文件清单 `git add`，提交后在
  临时 worktree 验证暂存树可编译可测再 tag/push。
- go.mod 的 `toolchain` 行升级要配套 CI 工具链（golangci-lint / govulncheck
  版本钉死关系见 git log 的 v0.79.x 教训），vuln 测试要真跑目标 Go 版本。

## 与 oekit 上游的关系

- 本仓消费 oekit，不修改 oekit；oekit 各仓的 CI 规则改动只去 oekit/.github 仓，
  与本仓无关。
- oekit API 以模块源码为准（`go doc` / module cache），不要凭文档记忆写调用。
- 版本策略：`go get github.com/oekit/<mod>@latest`，不 pin 旧路径（ekit 单体 /
  yi-nology 路径均已迁移）。
