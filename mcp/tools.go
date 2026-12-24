package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/adapter/tencentcode"
	"github.com/yi-nology/go-git-platform/provider"
)

// toolsetNames are the selectable toolset identifiers (Options.Toolsets).
const (
	toolsetCore     = "core"          // repos, branches, files, CR reads
	toolsetCRs      = "crs"           // CR lifecycle writes (+ note read/edit where supported)
	toolsetIssues   = "issues"        // issue reads/writes
	toolsetStatus   = "status"        // commit status read/write/wait
	toolsetSearch   = "search"        // repo/issue/user search
	toolsetReleases = "releases"      // tags and release reads/writes
	toolsetProtect  = "protection"    // branch protection read/converge/delete
	toolsetCollab   = "collaborators" // repository member management
	toolsetWebhooks = "webhooks"      // webhook CRUD (+ single get/update where supported)
	toolsetTC       = "tencentcode"   // 工蜂-native workflow (code reviews, subscriptions, global listings)
	toolsetTCStats  = "tcstats"       // 工蜂 tloc 代码行统计与分支生命周期，仅工蜂
	toolsetCI       = "ci"            // CI failure diagnostics (failed job log tails)
	toolsetExtras   = "repo-extras"   // deployments / templates / fork sync
)

// defaultPerPage is the page size used when a tool caller leaves per_page
// unset. It stays below the SDK's MaxPerPage (100) ceiling on purpose:
// list payloads are the main context-cost driver for agents.
const defaultPerPage = 30

// Toolset mounting has a single capability gate: the runtime type assertion
// against the provider manager interface the toolset needs. Mounting and the
// register functions consult the same mechanism, so declaration and behavior
// cannot drift (the Capabilities() flags remain a parallel public contract
// for non-MCP consumers, enforced bidirectionally by contracttest).
var toolsets = []toolset{
	{name: toolsetCore, enabled: func(provider.Provider) bool { return true }, registered: registerCore},
	{name: toolsetCRs, enabled: func(provider.Provider) bool { return true }, registered: registerCRs},
	{name: toolsetIssues, enabled: func(p provider.Provider) bool { _, ok := p.(provider.IssueManager); return ok }, registered: registerIssues},
	{name: toolsetStatus, enabled: func(p provider.Provider) bool { _, ok := p.(provider.CommitStatusManager); return ok }, registered: registerStatus},
	{name: toolsetSearch, enabled: func(p provider.Provider) bool { _, ok := p.(provider.SearchManager); return ok }, registered: registerSearch},
	// ReleaseManager is a core Provider interface (every backend implements
	// it), so the toolset mounts unconditionally.
	{name: toolsetReleases, enabled: func(provider.Provider) bool { return true }, registered: registerReleases},
	{name: toolsetProtect, enabled: func(p provider.Provider) bool { _, ok := p.(provider.BranchProtectionManager); return ok }, registered: registerProtection},
	{name: toolsetCollab, enabled: func(p provider.Provider) bool { _, ok := p.(provider.CollaboratorManager); return ok }, registered: registerCollaborators},
	// WebhookManager is core (every backend), so the webhook toolset mounts
	// unconditionally; get_webhook/update_webhook additionally gate on the
	// WebhookConfigManager capability at registration time.
	{name: toolsetWebhooks, enabled: func(p provider.Provider) bool { _, ok := p.(provider.WebhookManager); return ok }, registered: registerWebhooks},
	// 工蜂-native extras: mounts only when the concrete provider implements
	// tencentcode.TencentCodeExtras (every other platform skips it).
	{name: toolsetTC, enabled: func(p provider.Provider) bool {
		_, ok := p.(tencentcode.TencentCodeExtras)
		return ok
	}, registered: registerTencentCode},
	// 工蜂 tloc 代码行统计与分支生命周期: mounts only when the concrete
	// provider implements tencentcode.TencentCodeStatsExtras (every other
	// platform skips it). All tools are read-only.
	{name: toolsetTCStats, enabled: func(p provider.Provider) bool {
		_, ok := p.(tencentcode.TencentCodeStatsExtras)
		return ok
	}, registered: registerTCStats},
	// CI failure diagnostics: mounts when the backend implements
	// CILogManager (GitHub / GitLab / Gitea; absence = not mounted).
	{name: toolsetCI, enabled: func(p provider.Provider) bool {
		_, ok := p.(provider.CILogManager)
		return ok
	}, registered: registerCI},
	// repo extras: three toolsets in one entry, each tool additionally
	// gated on its capability at registration time.
	{name: toolsetExtras, enabled: func(p provider.Provider) bool {
		_, dm := p.(provider.DeploymentManager)
		_, tm := p.(provider.TemplateRepoManager)
		_, fm := p.(provider.ForkSyncManager)
		return dm || tm || fm
	}, registered: registerRepoExtras},
}

// knownToolsets is derived from the toolsets registry in init — a
// hand-maintained copy would drift every time a toolset lands (it did).
var knownToolsets = func() map[string]bool {
	m := make(map[string]bool, len(toolsets))
	for _, ts := range toolsets {
		m[ts.name] = true
	}
	return m
}()

// perPage resolves the per_page tool parameter with the default fallback.
func perPage(n int) int {
	if n <= 0 {
		return defaultPerPage
	}
	if n > provider.MaxPerPage {
		return provider.MaxPerPage
	}
	return n
}

// pageNum normalizes an omitted page (0) to the platform's first page.
// Several provider backends treat Page==0 as "walk every page", so a tool
// call without `page` must not accidentally trigger an exhaustive walk
// (context blow-up / page-budget errors). Explicit "all pages" is not
// exposed through the MCP surface.
func pageNum(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

// --- registration helpers ---

// Tool-call outcomes for the per-call operational log (Options.Logger).
const (
	outcomeOK    = "ok"
	outcomeError = "error"
	outcomePanic = "panic"
)

// add mounts one tool. write tools (write=true) are dropped entirely
// under ReadOnly: the model should not see (and cannot call) mutations
// it is not allowed to make — the strongest form of read-only mode.
// High-risk tools are additionally dropped under DenyHighRisk, even when
// writes are otherwise enabled.
func add[In, Out any](s *mcp.Server, st *state, name, title, desc string, write bool, h func(context.Context, In) (Out, error)) {
	// 注册进工具面台账（toolset → 工具名）：README 工具表的对账机检
	// （readme_tools_test.go，issue #122）从这里取注册面真源——手工清单
	// 已经漂过一次（delete_issue_comment 上线两份表都没跟）。只读模式下
	// 写工具被裁剪,但注册面台账记录的是 toolset 的完整工具形态。
	recordTool(st.toolset, name)
	if write && st.readonly {
		return
	}
	if st.denyHighRisk && riskClassOf(name, write) == RiskHigh {
		return
	}
	mcp.AddTool(s, &mcp.Tool{
		Name:        name,
		Description: desc,
		Annotations: annotationsFor(name, title, write),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in In) (res *mcp.CallToolResult, out Out, err error) {
		// Every call closes in one defer: panic recovery, the single
		// "mcp tool call" ops line, and the best-effort protocol-log
		// bridge. outcome/errText are captured before the named returns
		// are rewritten (the body converts failures to IsError results
		// with a nil protocol error, so err is not observable here).
		start := time.Now()
		outcome, errText := outcomeOK, ""
		defer func() {
			// Panic recovery is mandatory here: the MCP SDK (go-sdk v1.9.0,
			// internal/jsonrpc2) dispatches each request on a bare goroutine
			// with no recover, and net/http's per-connection recovery does not
			// cover SDK-internal goroutines. One panicking handler would take
			// down the whole server process (streamable HTTP = every session).
			// House rule "panic becomes a per-item Err, never a dead process"
			// closes at this single choke point: the panic surfaces as an
			// IsError result the model can react to. The panic value itself is
			// not echoed to the model (it may carry internal structure
			// details); the ops log records the printable value only.
			panicStack := ""
			if r := recover(); r != nil {
				outcome, errText = outcomePanic, fmt.Sprint(r)
				// Panic 收编单源（oekit/errors.Recovered）：栈随载体携带，
				// 不再在 defer 里另行 debug.Stack。
				if perr, ok := oekiterrors.Recovered(r).(*oekiterrors.PanicError); ok {
					panicStack = string(perr.Stack)
				}
				var zero Out
				res = &mcp.CallToolResult{
					IsError: true,
					Content: []mcp.Content{&mcp.TextContent{Text: "internal error: tool handler panicked"}},
				}
				out, err = zero, nil
			}
			duration := time.Since(start).Milliseconds()
			switch outcome {
			case outcomeOK:
				st.logger.Info("mcp tool call", "tool", name, "duration_ms", duration, "outcome", outcomeOK)
			case outcomeError:
				st.logger.Info("mcp tool call", "tool", name, "duration_ms", duration, "outcome", outcomeError, "err", errText)
			case outcomePanic:
				st.logger.Info("mcp tool call", "tool", name, "duration_ms", duration, "outcome", outcomePanic, "err", errText)
				// Stack goes on a separate Error line: multi-line dump in a
				// kv pair would bloat the per-call line the dashboards read.
				st.logger.Error("mcp tool panic", "tool", name, "stack", panicStack)
			}
			if outcome != outcomeOK {
				// Protocol notifications are client-facing telemetry:
				// provider failures carry their message, a panic is
				// sanitized to tool+outcome only — the printable panic
				// value stays in the server ops log (issue #287).
				protoText := errText
				if outcome == outcomePanic {
					protoText = ""
				}
				notifyProtocolLog(ctx, req, outcome, name, protoText)
			}
		}()
		out, err = h(ctx, in)
		if err != nil {
			// Provider failures are tool outcomes, not protocol errors:
			// surface them as IsError text the model can read and react
			// to (retry, adjust, report). The structured payload is
			// zeroed so clients never see a success-shaped body paired
			// with an error.
			outcome, errText = outcomeError, err.Error()
			var zero Out
			res = &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
			}
			return res, zero, nil
		}
		return nil, out, nil
	})
}

// notifyProtocolLog forwards a tool-call failure over the MCP logging
// channel (notifications/message) when the session is reachable. The
// protocol deprecated this channel as of 2026-07-28 (SEP-2577): new-protocol
// sessions only receive the notification when the originating request's
// _meta carries a logLevel (SEP-2575) and old-protocol ones after the
// client sent logging/setLevel — otherwise the SDK silently drops it,
// which is exactly the best-effort shape we want. Send failures are
// swallowed too: the IsError tool response the model reads is
// authoritative, this is client-facing telemetry. Levels: a provider
// failure is a warning (routine, model-visible), a panic is an error
// (internal bug, needs operator attention).
//
// An empty text renders the bare "tool <name> outcome=<outcome>" form: the
// panic path passes "" so the notification never carries the panic value
// (the printable value is recorded only in the server ops log; issue #287).
func notifyProtocolLog(ctx context.Context, req *mcp.CallToolRequest, outcome, name, text string) {
	if req == nil || req.Session == nil {
		return
	}
	level := mcp.LoggingLevel("warning") //nolint:staticcheck // deprecated (SEP-2577) but the only in-protocol log route; best-effort send by design
	if outcome == outcomePanic {
		level = mcp.LoggingLevel("error") //nolint:staticcheck // see above
	}
	data := fmt.Sprintf("tool %s outcome=%s", name, outcome)
	if text != "" {
		data += ": " + text
	}
	_ = req.Session.Log(ctx, &mcp.LoggingMessageParams{ //nolint:staticcheck // see above
		Level: level,
		Data:  data,
	})
}

// ToolsetNames returns the toolset identifiers in registration order —
// the authoritative list for CLI help text, so the flag docs cannot drift
// from the registry.
func ToolsetNames() []string {
	names := make([]string, len(toolsets))
	for i, ts := range toolsets {
		names[i] = ts.name
	}
	return names
}
