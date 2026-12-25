# 兼容矩阵（Compatibility）

> 平台 × 能力、Go 版本地板与平台实测覆盖面的消费方口径。能力矩阵**真源 =
> README 表 + 机器对账测试**，本文快照仅供参考、不构成承诺。版本语义见
> [VERSIONING.md](VERSIONING.md)，破坏分类表见
> [CONTRIBUTING.md](../CONTRIBUTING.md)「What counts as breaking (v1.0 contract)」。

## 1. 平台 × 能力矩阵

**真源**：README「Capability-gated optional APIs」矩阵 ↔
`adapter/all/readme_matrix_test.go` 的
`TestReadmeMatrixMatchesCapabilities`——按七个平台真实构造 provider，逐格
对账 `Capabilities()` 声明（矩阵格非 `—` ⇔ 该平台声明该能力），反向断言
`CapabilitySet` 每个字段都有矩阵行。矩阵漂移会被 `go test ./...` 红灯拦下。

`Provider` 组合 8 个核心子接口（repos / change requests / webhooks /
branches / diffs / commits / files / releases）+ 24 个可选能力接口（经
`Capabilities()` 声明、类型断言消费；缺席 = 不声明，永不以 stub 表达）。

**快照**（快照日期 2026-12-21；对账测试 `adapter/all.TestReadmeMatrixMatchesCapabilities`）：

| Capability | GH | GitLab | Gitea | Forgejo | Gitee | GitCode | Tencent | Interface |
|---|:-:|:-:|:-:|:-:|:-:|:-:|:-:|---|
| Issues | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | `IssueManager` |
| Search | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — | `SearchManager` |
| Labels | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | `LabelManager` |
| Milestones | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | `MilestoneManager` |
| Reviews | ✅ | ✅ | ✅ | ✅ | — | ✅ | ✅ | `ReviewManager` |
| CommitStatuses | ✅ | ✅ | ✅ | ✅ | ✅ | ❌¹ | ✅ | `CommitStatusManager` |
| Notifications | ✅ | ✅ | ✅ | ✅ | ✅ | ⚠️² | — | `NotificationManager` |
| Reactions | ✅ | ✅ | ✅ | ✅ | — | ❌¹ | — | `ReactionManager` |
| BranchProtections | ✅ | ✅ | ✅ | ✅ | ✅ | ❌¹ | ✅ | `BranchProtectionManager` |
| Collaborators | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | `CollaboratorManager` |
| WebhookConfig | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | `WebhookConfigManager` |
| DeployKeys | ✅ | ✅ | ✅ | ✅ | ✅ | ❌¹ | — | `DeploymentKeyManager` |
| RepoStats | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | `RepoStatsManager` |
| Users | — | ✅ | — | — | — | — | ✅ | `UserManager` |
| Gists | ✅ | — | — | — | — | — | — | `GistManager` |
| Starred | ✅ | — | — | — | — | — | — | `StarredManager` |
| Migrations | ✅ | — | — | — | — | — | — | `MigrationManager` |
| ReleaseAssets | ✅ | — | — | — | — | — | — | `ReleaseAssetManager` |
| CILogs | ✅ | ✅ | ✅ | — | — | ✅⁵ | — | `CILogManager` (`Capabilities().CILogs`) |
| Deployments | ✅ | — | — | — | — | — | — | `DeploymentManager` (`Capabilities().Deployments`) |
| RepoTemplates | ✅ | — | ✅ | — | — | — | — | `TemplateRepoManager` (`Capabilities().RepoTemplates`) |
| ForkSync | ✅ | — | — | — | — | — | — | `ForkSyncManager` (`Capabilities().ForkSync`) |
| TeamReviews | ✅ | — | ✅ | ✅ | — | — | — | `TeamReviewManager` (`Capabilities().TeamReviews`) |
| Archive | — | ✅ | — | — | — | — | — | `ArchiveManager` |

脚注（¹ GitCode 部分能力 live 404 已摘除；² 通知仅仓库域可用；⁵ CI 失败
日志走 v8 Actions 面）的完整语义与证据链以 README 对应节与
[divergence-ledger.md](divergence-ledger.md) 为准。对账测试按「非 `—` 即
声明」归一判定脚注格（`❌` 前缀 = 未声明），受限细节由
`contracttest/capabilities.go` 双向断言与分歧台账承载。

## 2. Go 版本地板

主模块与 `mcp/` 两个模块的 `go.mod` 均声明 `go 1.27.5`——消费方
需要 **Go ≥ 1.27.5**。CI 以 `go-version-file: go.mod` 取工具链版本；go.mod
顶行即真源。

> **地板变更（2026-12-11，随 v1.12.1）**：1.27.4 → 1.27.5。Go 1.27.0–1.27.4
> 的标准库带 5 条已披露漏洞（GO-2026-7052 / GO-2026-7051 / GO-2026-7049 /
> GO-2026-7038 / GO-2026-7037），修复版本均为 go1.27.5；本仓 CI 的
> `govulncheck` 面在 1.27.4 下判红。1.27.5 是同 minor 的 patch 版本，不改变
> 语言语义与 API 面，模块间依赖契约不变。

## 3. mcp ↔ 父模块耦合

- mcp 是独立 go module，版本线为 `mcp/vX.Y.Z` 标签；对父模块的 require
  **人工维护**（需要新 SDK 能力/修复时抬版 + `GOWORK=off go mod tidy`）。
  MCP 版本线**不与父仓同号绑定**；MCP Release 校验 require 可解析并在
  Release notes 记录实际 SDK 依赖。发布形态见
  [VERSIONING.md](VERSIONING.md) §2。
- **兼容矩阵**：`mcp/vX.Y.Z` 的 SDK 依赖以 `mcp/go.mod` / Release notes 为准。
  当前已知：`mcp/v1.11.0 → SDK v1.11.0`、`mcp/v1.12.0 → SDK v1.12.0`、
  `mcp/v1.12.1 → SDK v1.12.0`（随 SDK v1.12.1 同步安全地板：Go 地板 1.27.5 +
  `golang.org/x/net` v0.64.0；MCP 不消费 SDK v1.12.1 的 gogit 推送报告面 ⇒
  SDK require 按「需要新 SDK 能力/修复时才抬」的规则保持 v1.12.0）、
  `mcp/v1.13.1 → SDK v1.13.1`（同步依赖刷新：oekit 三行 v0.76/v0.45/v0.15.1
  + gitlab client-go v3.63；SDK v1.13.1 即含 otel/ 删除——观测适配走上游
  `oekit/tracing/hookotel`，对 mcp 依赖图零影响）、
  `mcp/v1.13.2 → SDK v1.13.1`（mcp 自身修复轮：工具 handler panic 恢复 +
  tencentcode state 白名单；不消费 SDK v1.13.2 新面，require 维持 v1.13.1）、
  `mcp/v1.13.3 → SDK v1.13.3`（依赖刷新轮：go-sdk v1.9.1[修 JSON 整数参数
  unmarshal 回归] + oekit 三行随 SDK 同步）、
  `mcp/v1.14.0 → SDK v1.13.3`（深收编轮：错误构造面 Newf 迁移；不消费
  SDK v1.14.0 新面，require 维持 v1.13.3）、
  `mcp/v1.14.2 → SDK v1.14.2`（依赖刷新轮随行：gitlab 间接地板随 SDK 抬至
  v3.70.0）、
  `mcp/v1.15.0 → SDK v1.15.0`（12 新工具轮：tcstats 8 只读 + 保护分支成员
  4 工具，require 抬 v1.15.0——该 SDK tag 的 CI MCP 门禁红（单提交引用
  未发布符号的教训，SDK v1.15.1 承接发布），mcp 内容不受影响）、
  `mcp/v1.15.1 → SDK v1.15.0`（go-sdk 协议硬化轮：go-sdk 钉 main 伪版本
  `v1.9.1-0.20261218-508fb68`，33 上游提交——协议版本回退校验 #1606 /
  ServerRequest.ProtocolVersion 会话协商委托 #1607 / Streamable HTTP
  POST/GET 助手清理 #1613 / jsonschema-go v0.4.4；协议版本面不变，
  v1.9.1 已含最新 2025-11-25 revision。**Release 未产出**：该 tag 的 CI
  tidy check 与已提交 go.sum 不一致[goproxy.cn 传输中断后半次 tidy 的
  残局——go.sum 残留 jsonschema-go v0.4.3 与 go-sdk v1.9.1 正式版四行
  旧哈希]，tag 已被代理锁定 append-only 不可重打，v1.16.0 承接重发）、
  `mcp/v1.20.0 → SDK v1.16.0`（缺口 D 收口轮：watch/star/fork-relation/
  tag 写/events 13 工具——delete_tag 入高危+destructive 双表，unlink
  按 link 对偶可逆推理维持 RiskWrite；tencentcode 工具集达 49 个）、
  `mcp/v1.20.2 → SDK v1.19.0`（依赖刷新/收编轮：concurrency v0.53.0
  生态地板 + oekit pkg v0.86/logx v0.17 随行，panic 收编走
  errors.Recovered——无新工具）、
  `mcp/v1.20.3 → SDK v1.20.0`（oekit pkg v0.87.0/concurrency v0.54.0/
  logx v0.18.0 + gitlab v3.70.1 随行；HmacValidator 弱哈希拒绝/sha384
  映射——无新工具）、
  `mcp/v1.20.4 → SDK v1.20.6`（require 抬升轮：继承 SDK v1.20.1–v1.20.6 的
  修复——transport 重试/上下文/脱敏（#282–#285、#314、#315）、GitHub/GitCode
  适配（#252–#256、#270–#279、#316–#319）、runtime/provider（#262–#269）
  与 ListCRs total/State 契约（#248、#295）；随行 mcp 自身修复
  #280/#281/#287 与 oekit pkg v0.90.0/concurrency v0.55.0/logx v0.19.0
  ——无新工具）、
  `mcp/v1.19.0 → SDK v1.16.0`（notes 工具轮：MR/Issue note 6 工具，
  require 抬 v1.16.0——notes 面 SDK 侧载体）、
  `mcp/v1.18.0 → SDK v1.15.2`（读族与评审缺口轮：repo tree/blob/raw
  15 工具——64KiB 截断护栏；commit 评审/差异/评论族；MR review 缺口
  四工具补齐——tencentcode 工具集达 30 个）、
  `mcp/v1.17.0 → SDK v1.15.2`（评审人管理轮：invite/remove × MR/code
  review 4 工具；invite=RiskWrite 可逆、remove=前缀纪律入高危表）、
  `mcp/v1.16.0 → SDK v1.15.0`（logx 深度集成轮：调用级结构化日志/协议内
  桥/--log-level——**Release 未产出**：tag 打在 rebase 前的本地提交上，
  其祖先不在远端 main（并行会话同窗合入 PR #212 同内容 tidy 修复致
  push 被拒），tag 已被代理锁定 append-only，mcp/v1.16.1 承接）。
  MCP-only 修复可保持原 SDK require，只递增 MCP 标签。MCP 二进制只由
  MCP Release 发布；SDK Release 只发布模块与源码。
- 两者独立升级：SDK 消费方 `go get` 主模块不需要同步动 mcp；从源码构建
  mcp 时以 `mcp/go.mod` 的 require 为准。
- mcp 不进主模块的 v1 金样冻结面（独立模块；冻结面见 VERSIONING.md §3）。
- **OTel 观测走上游**：仓内自维护的 `otel/` 适配模块已于 SDK v1.13.1 删除
  （版本线 `otel/vX.Y.Z` 终止于 `otel/v0.1.0`），迁移到
  [`oekit/tracing/hookotel`](https://pkg.go.dev/github.com/oekit/tracing/hookotel)
  （tracing v0.6.0 起，#253 落地）。迁移口径与差异清单见 CHANGELOG v1.13.1。

## 4. 平台实测覆盖面

| 层 | 形态 | 覆盖面 | 入口 |
|---|---|---|---|
| wire 契约 | `contracttest.Run` 挂在七平台 `adapter/<platform>/contract_test.go`（httptest wire 面） | GitHub / GitLab / Gitea / Forgejo / Gitee / GitCode / TencentCode | `go test ./...` 常跑 |
| 沙箱写路径 E2E | `make e2e`（`-tags=e2e ./e2e/...`）；镜像钉死 Makefile 变量 `GITEA_IMAGE ?= gitea/gitea:28.4`、`FORGEJO_IMAGE ?= codeberg.org/forgejo/forgejo:17.0.1`（可覆盖）；本地一次性起容器（无 Docker 跳过并说明），CI 注入 `E2E_GITEA_URL` / `E2E_FORGEJO_URL` + tokens | Gitea / Forgejo 写往返 + gitbackend push 矩阵（atomic 全拒绝/非原子部分成功/stale lease/dry-run，native 与 gogit 双后端） | `make e2e` / e2e workflow |
| 巡检（只读探针） | smoke workflow：手动 dispatch 7 平台 × 6 家族；每周一自动 patrol（`SMOKE_PATROL_ENABLED=true`，GitHub 单元用内置 `GITHUB_TOKEN` 跑 repo / cr / pagination / errors 四家族）；fail-fast=false，单平台红不串扰 | GitHub 周巡真实执行；webhook / connection 与其余六平台需 `GIT_PLATFORM_SMOKE_TOKEN_<PLATFORM>` secret（缺失时严格模式显式失败，不假绿） | `.github/workflows/smoke.yml` |
| 性能基线 | benchmark workflow：每周一 + PR 路径（transport/runtime/gitbackend/mcp），benchstat 对比 `docs/benchmarks/baseline-<goos>-<goarch>.txt`；report-only，`BENCH_STRICT=true` 开启严格阈值 | transport / runtime / gitbackend / mcp；基线按平台匹配 | `.github/workflows/benchmark.yml` |
| 可选可观测 | 上游 `oekit/tracing/hookotel` 把 `transport` 响应 hook 接到 OTel meter（requests/duration/failures 三指标 + 五属性） | 根模块零 OTel 依赖不变；观测适配单源在上游 | `hookotel` godoc |
| 能力声明对账 | README 矩阵 ↔ `Capabilities()` 逐格机检（见 §1） | 七平台声明面 | `go test ./adapter/all/` |
| 公共面冻结 | 金样 `docs/api-surface-v1.txt` + `internal/apisurface` 守卫 | 按 spec §3.1 清单逐包冻结（见 VERSIONING.md §3） | `go test ./...`（第 4 期落地） |

平台偏离（divergence）登记在各后端 `divergence.go` 并由
`go generate ./...` 再生成 `docs/divergence-ledger.md`，漂移由机器检查
拦——平台差异的细粒度事实以台账为准，禁止文档-only 偏离。

## 5. v1 语义

- 0.x 期：breaking 由 minor 承载，CHANGELOG 条目以迁移说明开头（先例
  v0.73.0 删 `provider.ListAllPages`、v0.141.0 文件排布重构）；
- **v1.0 起：破坏 = major，minor = 新能力，patch = 修复**。什么算
  breaking / 什么算 minor 以
  [CONTRIBUTING.md](../CONTRIBUTING.md)「What counts as breaking (v1.0
  contract)」分类表为准，版本策略见 [VERSIONING.md](VERSIONING.md)；
- 0.x → v1.0 无额外迁移（[MIGRATION.md](MIGRATION.md) 头部声明）；平台
  偏离登记纪律（divergence 台账 + 对账测试）在 v1 期不变。
