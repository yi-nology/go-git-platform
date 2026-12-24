# go-git-platform-mcp

一个 MCP(Model Context Protocol)server,把 [go-git-platform](../) 的七平台统一
API(GitHub / GitLab / Gitea / Forgejo / Gitee / GitCode / 腾讯工蜂)暴露成
AI agent 可直接调用的工具面。

四个平台的官方 MCP server 都只覆盖自家;这个底座一次接入七家,国内三家
(Gitee / GitCode / 工蜂)此前没有任何 MCP 实现。

## 工具面

按 toolset 分组,构造时按 provider 的能力接口断言做门控(`Capabilities()` 声明与接口实现的双向一致性由 contracttest 保证)——
平台不支持的工具根本不会注册,模型永远看不到注定失败的调用:

| Toolset | 工具 |
|---|---|
| `core`(必有) | `get_repo` `list_repos` `get_file` `list_branches` `list_crs` `get_cr` `get_cr_files` `get_commit` `list_commits` |
| `crs`(必有) | `create_cr` `update_cr`(写) `merge_cr` `add_cr_comment`(写) `list_cr_comments`(需 NoteManager) `update_cr_comment`(写,需 NoteManager) |
| `issues`(需 Capability) | `list_issues` `get_issue` `create_issue`(写) `close_issue`(写) `add_issue_comment`(写) `delete_issue_comment`(写) |
| `status`(需 CommitStatuses) | `get_commit_statuses` `set_commit_status`(写) `wait_for_status` |
| `search`(需 Search) | `search_repositories` `search_issues` `search_users` |
| `releases`(必有) | `list_tags` `list_releases` `get_release` `create_release`(写) |
| `protection`(需 BranchProtections) | `list_branch_protections` `get_branch_protection` `ensure_branch_protection`(写,幂等收敛) `delete_branch_protection`(写) `list_protected_branch_members`(需 TencentCodeExtras: 仅工蜂) `add_protected_branch_member`(写,需 TencentCodeExtras: 仅工蜂) `update_protected_branch_member`(写,需 TencentCodeExtras: 仅工蜂) `remove_protected_branch_member`(写,需 TencentCodeExtras: 仅工蜂) |
| `collaborators`(需 Collaborators) | `list_collaborators` `add_collaborator`(写) `remove_collaborator`(写) |
| `webhooks`(必有) | `list_webhooks` `create_webhook`(写) `delete_webhook`(写) `get_webhook`(需 WebhookConfig) `update_webhook`(写,需 WebhookConfig;patch 语义,非 nil 字段才更新,events 为全量替换) |
| `tencentcode`(仅工蜂,需 TencentCodeExtras;末 13 个 watch/star/fork/tag/events 另需 TencentCodeProjectExtras) | `list_code_reviews` `get_code_review` `create_code_review`(写) `submit_code_review`(写,event 词表边界校验) `reopen_code_review`(写) `invite_mr_reviewer`(写,reviewer_id/necessary_reviewer_id 至少其一) `remove_mr_reviewer`(写) `invite_code_reviewer`(写,二者至少其一,reviewer_id 逗号分隔) `remove_code_reviewer`(写) `list_user_issues`(跨项目) `list_milestone_issues` `get_issue_subscription` `set_issue_subscription`(写) `get_mr_subscription` `set_mr_subscription`(写) `get_repo_tree` `get_raw_file`(64KiB 截断护栏) `get_blob`(64KiB 截断护栏) `get_commit_raw_file`(64KiB 截断护栏) `get_branch` `get_commit_diff` `list_commit_comments` `create_commit_comment`(写) `get_commit_refs`(ref_type 词表边界校验) `update_code_review`(写) `get_code_review_changed_files` `get_mr_review` `submit_mr_review`(写,event 词表边界校验) `reopen_mr_review`(写) `cancel_mr_review`(写,可由 reopen_mr_review 对偶恢复) `create_mr_note`(写,body 必填,可锚定 diff 行) `list_mr_notes` `get_mr_note` `update_mr_note`(写,body 必填) `create_issue_note`(写,body 必填) `list_issue_notes` `get_watch_status` `watch_project`(写) `unwatch_project`(写) `get_star_status` `star_project`(写,返回先前状态) `unstar_project`(写) `list_project_stars` `link_fork_relation`(写,forked_from_id>0) `unlink_fork_relation`(写,可由 link_fork_relation 对偶恢复) `create_tag`(写,message 空=轻量标签) `get_tag` `delete_tag`(写,永久删除) `list_project_events` |
| `tcstats`(仅工蜂,需 TencentCodeStatsExtras,全部只读) | `list_daily_commit_stats` `list_daily_line_diff` `list_user_line_diff` `list_lang_line_diff` `list_file_line_diff` `get_user_line_stats` `get_user_lang_stats` `get_branch_lifecycle` |
| `ci`(需 CILogManager: GitHub/GitLab/Gitea/GitCode) | `get_failed_ci_logs`(失败 job 日志尾部,~20KB,面向 LLM 归因) |
| `repo-extras`(按能力挂载) | `create_deployment`(写) `list_deployments` `create_deployment_status`(写,需 DeploymentManager: GitHub) `create_repo_from_template`(写,需 TemplateRepoManager: GitHub/Gitea) `sync_fork`(写,需 ForkSyncManager: GitHub) |

上下文经济设计(承接 [github/github-mcp-server] 的 toolset 实践):

- `--read-only` 在**注册期**直接丢弃全部写工具,模型看不见也就调不了;
- `--high-risk-tools=deny` 在注册期丢弃高风险工具(merge / delete /
  revoke / access-grant / sync);**任何 HTTP 监听默认 deny**(要暴露需显式
  `--high-risk-tools=allow`),stdio 默认 allow 保持既有行为。每个工具同时
  带 MCP annotations(`readOnlyHint` / `destructiveHint` / `idempotentHint` /
  `openWorldHint`),客户端可据此做二次策略;
- `list_crs` / `list_issues` 支持 `fields` 投影参数(复用
  [model/projection](../model/projection)),大列表只取
  `["number","title","head.ref"]` 这类字段,不再为 50 个 PR 烧掉整段上下文;
- `list_crs` 的 `state` 接受 `open` / `opened` 两种写法,边界统一归一化为
  统一词表的 `opened`(issue #280);`closed` / `merged` / `all` 原样下传;
- 列表工具开放 `per_page` 参数(1–100,默认 30),与 `page` 配合翻页;
  省略 `page` 一律按第 1 页处理(不允许隐式全量行走);
- `list_issues` 的 `count` 是**本页条数**(provider 契约不是平台总数);
  翻页直到短页为止;
- `wait_for_status` 内置轮询原语(runtime.WaitForCommitStatus),
  agent 提交状态后一条工具调用即可等待 CI 终态;默认/最大超时均为
  600 秒(不提供无界等待)。

## 使用

### 安装（独立版本线）

MCP 模块有自己的版本线（GitHub 标签 `mcp/vX.Y.Z`），可确定性安装/回滚：

> MCP 版本线与 SDK 版本线**独立**：`mcp/vX.Y.Z` 的 SDK 依赖以 Release notes
> 与 `mcp/go.mod` 为准（可以是更早的 SDK 版本；MCP-only 修复不强制抬 SDK）。

```bash
go install github.com/yi-nology/go-git-platform/mcp/cmd/go-git-platform-mcp@v1.4.0
# 或跟随最新：@latest
```

每个 `mcp/vX.Y.Z` 都有独立 Release（6 平台二进制 + CycloneDX SBOM +
checksums + build provenance）；仓库的 Latest 徽标始终留给 SDK 主线。

> 刚发布后首次安装若报 `module ... found, but does not contain package ...`，
> 通常是模块代理对新标签的传播延迟（不是包缺失）——等待数十秒重试即可；
> MCP Release 流水线内置同样的重试校验。

### 本地构建

```bash
go build ./cmd/go-git-platform-mcp

# Gitea 自托管实例,token 从环境变量读
GIT_PLATFORM_TOKEN=xxx ./go-git-platform-mcp \
  --platform gitea --base-url https://gitea.example.com --read-only
```

客户端配置(stdio):

```json
{
  "mcpServers": {
    "git-platform": {
      "command": "go-git-platform-mcp",
      "args": ["--platform", "gitlab", "--token-env", "GITLAB_TOKEN", "--read-only"]
    }
  }
}
```

Flags:`--platform`(必填)`--base-url` `--token` / `--token-env`
`--skip-tls` `--read-only` `--high-risk-tools=allow|deny`
`--toolsets core,status,releases`(逗号分隔子集)
`--http :8080`(改为 streamable HTTP,端点在 `/mcp`)
`--http-token <bearer>` / `--http-token-env MCP_HTTP_TOKEN`(HTTP 模式的
Bearer 门禁;非 loopback 绑定必须提供,且优先用环境变量——flag 值会
出现在进程 argv 里;任何 HTTP 监听默认只读且默认拒绝高风险工具,含
loopback 反代形态;`create_repo_from_template` 省略 `private` 时默认
创建私有仓库)。

### 日志

`--log-level debug|info|warn|error|off` 控制进程日志档位,flag 优先于
`LOG_LEVEL` 环境变量(未配置时默认 info);非法值拒绝启动,不做静默降级。
`off` 是彻底静默档(error 不是最严档,别拿它当静默用)。门控覆盖二进制
自身的生命周期日志(`server starting` / HTTP 监听告警等)与 SDK 注入的
provider/transport 事件桥(component 归因 `mcp-provider`);stdio 模式下
日志走 stderr,不污染 JSON-RPC stdout。每次工具调用都会落一行结构化运维
日志(`mcp tool call`:tool / duration_ms / outcome=ok|error|panic,
失败附 err 文本;panic 另起一行 Error 附堆栈),outcome≠ok 时还会尽力
向客户端的 MCP 日志通道(notifications/message)转发一条(panic 的转发
只含 `tool <name> outcome=panic`,不回显 panic 值——可打印值仅进服务端
运维日志;issue #287)——该通道自
协议 2026-07-28 起已废弃:新协议会话需请求 `_meta` 带 logLevel、旧协议
会话需先发 logging/setLevel,未订阅时服务端静默不发送,工具响应不受影响。

HTTP 远程部署(对齐 GitHub 官方 MCP 的 remote server 形态):

```bash
# 令牌经环境变量/Secret 注入,不出现在进程命令行:
export MCP_HTTP_TOKEN="$(cat /run/secrets/mcp_bearer)"
./go-git-platform-mcp --platform github --token-env GITHUB_TOKEN \
  --http :8080 --http-token-env MCP_HTTP_TOKEN
# MCP endpoint: http://host:8080/mcp (监听为明文 HTTP,公网请前置 TLS 反代)
# HTTP 监听默认只读且默认拒绝高风险工具(含 loopback 反代形态);
# 需要写工具时显式追加 --read-only=false,需要 merge/delete 等再显式
# 追加 --high-risk-tools=allow
# 配置 Bearer 后 SDK 的 localhost Host 校验会让位给恒定时间认证,
# 同机反代可保留公网 Host;否则反代应连接 127.0.0.1:8080。
```

### HTTP 模式安全默认

`--http ":port"` 只绑定 `127.0.0.1`;绑到 `0.0.0.0` 或任何非 loopback
地址必须提供 HTTP Bearer 令牌(`--http-token` 或 `--http-token-env`),
否则进程拒绝启动;**任何 HTTP 监听(含 loopback 反代形态)默认只读且
默认拒绝高风险工具**——要暴露写工具必须显式传 `--read-only=false`,
要再暴露 merge/delete/revoke/access-grant/sync 必须显式传
`--high-risk-tools=allow`(stdio 默认行为不变:写工具与高风险工具均
按 `--read-only` / `--high-risk-tools` 显式配置)。对外部署时请在前面
再套 TLS 终结(监听器是明文 HTTP),`--skip-tls` 只应在自签内网实例调试
时使用。

## 测试

```bash
go test ./
```

测试通过官方 SDK 的 InMemoryTransport 做端到端验证:toolset 挂载、
能力门控、只读模式丢写工具、真实工具调用往返。
