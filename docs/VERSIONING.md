# 版本策略（Versioning）

> 消费方口径的模块版本策略与版本语义汇总。兼容性承诺正文以
> [CONTRIBUTING.md](../CONTRIBUTING.md)「Versioning & compatibility commitment」
> 节为单一真源——本文引用其结论、不复制正文；兼容矩阵见
> [COMPATIBILITY.md](COMPATIBILITY.md)，迁移指南见 [MIGRATION.md](MIGRATION.md)。

## 1. 主模块 tag 语义

主模块 `github.com/yi-nology/go-git-platform` 按 SemVer 打 `vX.Y.Z` tag；tag
push 触发 Release workflow（完整 CI 门禁 + 沙箱 E2E → tag-on-main 校验 →
`gh release create --generate-notes`；v1.10.0 起不再构建 MCP 二进制，见
`.github/workflows/release.yml`）。版本段含义：

| 版本段 | 内容 | 先例 |
|---|---|---|
| patch（vX.Y.**Z**） | bug 修复，无 API 面变化 | — |
| minor（vX.**Y**.Z） | 新能力（新增可选能力接口 / 字段 / 方法）；0.x 期 **breaking 亦由 minor 承载**（CONTRIBUTING 的 0.x convention），CHANGELOG 条目必须以迁移说明开头 | v0.73.0 删 `provider.ListAllPages`；v0.141.0 文件排布重构（BREAKING，迁移矩阵见 MIGRATION.md） |
| major（**vX**.Y.Z） | v1.0 起：破坏性变更 = major。什么算 breaking / 什么算 minor，以 CONTRIBUTING「What counts as breaking (v1.0 contract)」分类表为准 | — |

- **纯 docs / examples 提交不打 tag，直接 push main**（仓规——Release 只由
  `v*` tag 触发，docs 变更不产生发布物）。
- **就绪 ≠ 官宣**：v1.0 tag 由维护者择时执行；0.x → v1.0 无额外迁移（见
  MIGRATION.md 头部声明）。

## 2. mcp 子模块

- `mcp/` 是**独立 go module**（`github.com/yi-nology/go-git-platform/mcp`），
  独立版本线用 **`mcp/vX.Y.Z` 标签**（首个独立发布 `mcp/v1.4.0`；当前
  `mcp/v1.20.4`）。标签 push 触发 `MCP Release` workflow。
- `mcp/go.mod` 对父模块的 require **人工维护**：MCP 需要新 SDK 能力/修复时
  抬到目标已发布版本并 `GOWORK=off go mod tidy`。MCP 版本线与父仓**不要求
  同号**：MCP Release 校验 require 可解析，并在 Release notes 记录实际 SDK
  依赖。
- **依赖窗口**：mcp require 由维护者显式更新；从源码构建 mcp 时以
  `mcp/go.mod` 为准。发布产物在标签提交上构建，不受窗口影响。
- **MCP 二进制只由 MCP Release 发布**（`mcp/vX.Y.Z` tag：6 目标二进制 +
  CycloneDX SBOM + checksums + build provenance）。父模块 `vX.Y.Z` Release
  只发布 SDK 模块与源码，不再附 MCP 二进制（v1.10.0 起；此前由 release.yml
  的 `mcp-dist` job 附带）。二进制运行时版本串经 Go 构建信息自动解析
  （父模块依赖版本），无额外注入依赖。
- 源码安装：`go install github.com/yi-nology/go-git-platform/mcp/cmd/go-git-platform-mcp@latest`
  ——`@latest` 解析到**最新 `mcp/vX.Y.Z` 标签**（标签对应的模块版本）。
  需要确定性安装时用 `@vX.Y.Z`（对应标签 `mcp/vX.Y.Z`），或直接取 MCP
  Release 的预构建二进制。
- **SDK ↔ MCP 兼容矩阵**：`mcp/vX.Y.Z` 的 SDK 依赖以 `mcp/go.mod` /
  Release notes 为准，不强制同号。当前已知：`mcp/v1.11.0 → SDK v1.11.0`、
  `mcp/v1.12.0 → SDK v1.12.0`、`mcp/v1.12.1 → SDK v1.12.0`（随 SDK v1.12.1
  同步安全地板：Go 地板 1.27.5 + `golang.org/x/net` v0.64.0）、
  `mcp/v1.13.1 → SDK v1.13.1`（同步依赖刷新 + otel/ 删除迁移上游）、
  `mcp/v1.13.2 → SDK v1.13.1`（mcp 自身修复轮，require 不抬）、
  `mcp/v1.13.3 → SDK v1.13.3`（依赖刷新轮，require 随 SDK 抬齐）、
  `mcp/v1.14.0 → SDK v1.13.3`（深收编轮，require 不抬）、
  `mcp/v1.14.2 → SDK v1.14.2`（依赖刷新轮随行，require 随 SDK 抬齐）、
  `mcp/v1.20.2 → SDK v1.19.0`（依赖刷新/收编轮，require 随 SDK 抬齐）、
  `mcp/v1.20.3 → SDK v1.20.0`（oekit 三行 + gitlab v3.70.1 随行）、
  `mcp/v1.20.4 → SDK v1.20.6`（require 抬升轮：继承 v1.20.1–v1.20.6 修复，随行
  mcp 自身修复 #280/#281/#287 与 oekit pkg v0.90.0/concurrency v0.55.0/logx
  v0.19.0）。
  MCP-only 修复可
  保持原 SDK require，只递增
  MCP 标签；矩阵同步更新 [COMPATIBILITY.md](COMPATIBILITY.md) §3。

## 2.1 otel 可选适配模块（已删除）

- `otel/` 模块与 `otel/vX.Y.Z` 版本线**已于 SDK v1.13.1 删除**（终止于
  `otel/v0.1.0`）：上游 [oekit/tracing#253](https://github.com/oekit/tracing/issues/253)
  落地（`hookotel`，tracing v0.6.0），按预案迁移上游。观测适配改经
  `oekit/tracing/hookotel` 消费，迁移指南见 CHANGELOG v1.13.1。
- 根模块与 mcp 的依赖图**零 OTel** 纪律不变；仓内任何模块禁止引入
  `go.opentelemetry.io/otel*`。

## 3. v1 金样纪律（API 面冻结）

- 公共 API 冻结面 = `docs/api-surface-v1.txt` 金样（按 spec §3.1 清单逐包
  抽取；根 `internal/` 与 `mcp/` 不进——`adapter/internal` 两包按 spec
  §3.1 冻结），机器守卫 `internal/apisurface` 挂
  `go test ./...`（即 `make check`）。守卫随第 4 期（v1.0 准备）落地，
  **v1.0 tag 起即为 v1 冻结契约的机器生效边界**。
- **v1 期任何 API 面变化 = 显式动作**：`go run ./internal/tools/gensurface`
  重生成金样 + CHANGELOG 条目（增 / 删 / 改签名同权，按 §1 版本段语义归位）。
- 金样更新**不挂 `go:generate`**——重生成是显式审查动作，不随 generate
  自动重写。

## 4. 下游引用口径

```sh
# 主模块（SDK）
go get github.com/yi-nology/go-git-platform@latest

# MCP 服务器（源码安装；标签语义见 §2）
go install github.com/yi-nology/go-git-platform/mcp/cmd/go-git-platform-mcp@latest

```

平台兼容面（平台 × 能力矩阵、Go 地板、平台实测覆盖面）见
[COMPATIBILITY.md](COMPATIBILITY.md)。
