package mcpserver

import "github.com/modelcontextprotocol/go-sdk/mcp"

// RiskClass classifies a tool by the effect of calling it. It is the policy
// dimension next to the MCP annotation hints: ReadOnlyHint tells a client
// whether the tool writes, while the high-risk class decides whether the
// tool is mounted at all under Options.DenyHighRisk.
type RiskClass string

const (
	// RiskRead never changes remote state.
	RiskRead RiskClass = "read"
	// RiskWrite changes remote state but is additive or reversible
	// (create/comment/update/close/reopen).
	RiskWrite RiskClass = "write"
	// RiskHigh is destructive or access-control changing: merge, delete,
	// revoke, grant access, force-sync a fork.
	RiskHigh RiskClass = "high"
)

// highRiskTools is the explicit high-risk policy table. Every entry must be
// a registered tool (TestHighRiskTableMatchesRegistry), and every tool whose
// name carries a destructive prefix (delete_/remove_/merge_) must be listed
// here — a new dangerous tool cannot land without a policy decision.
//
// Explicit exemptions (decided at v1.10.0 table design, re-affirmed in the
// 2026-12-11 audit): ensure_branch_protection and update_webhook stay
// RiskWrite even though a hostile call can weaken a protection rule (e.g.
// allow_force_pushes=true) or retarget a webhook to another host. Both are
// reversible by a follow-up call (re-ensure / re-target), unlike the five
// axes above which are irreversible or access-granting. Deny-high-risk
// deployments that must also gate these should deny at a proxy/gateway
// layer or drop the "protection"/"webhooks" toolsets via Options.Toolsets.
var highRiskTools = map[string]bool{
	"add_collaborator":               true, // grants repository access
	"delete_branch_protection":       true, // removes a protection rule
	"delete_issue_comment":           true, // permanent deletion
	"delete_tag":                     true, // permanent deletion of a project tag (工蜂 direct tag write)
	"delete_webhook":                 true, // permanent deletion
	"add_protected_branch_member":    true, // grants protected-branch write access
	"merge_cr":                       true, // irreversible merge on the server
	"remove_code_reviewer":           true, // revokes a code-review reviewer assignment
	"remove_collaborator":            true, // revokes access
	"remove_mr_reviewer":             true, // revokes an MR reviewer assignment (weakens review constraints)
	"remove_protected_branch_member": true, // weakens a protection rule
	"sync_fork":                      true, // merges upstream history into the fork
	"update_protected_branch_member": true, // changes protected-branch access level
}

// destructiveTools is the subset of high-risk tools that performs a
// destructive update; the rest are access-control changes. MCP's
// DestructiveHint maps onto this set (ReadOnlyHint=false for all writes).
var destructiveTools = map[string]bool{
	"delete_branch_protection": true,
	"delete_issue_comment":     true,
	"delete_tag":               true,
	"delete_webhook":           true,
	"merge_cr":                 true,
	"remove_collaborator":      true,
	"sync_fork":                true,
}

// idempotentTools lists writes that are explicitly safe to re-run. Reads are
// always marked idempotent; writes default to false.
var idempotentTools = map[string]bool{
	"ensure_branch_protection": true,
}

// riskClassOf returns the policy class for a tool. A write tool not in the
// high-risk table is a regular RiskWrite; reads are RiskRead.
func riskClassOf(name string, write bool) RiskClass {
	if !write {
		return RiskRead
	}
	if highRiskTools[name] {
		return RiskHigh
	}
	return RiskWrite
}

// annotationsFor builds the MCP tool annotations for a tool. Hints are
// advisory to clients; the mounting decision is enforced in add().
func annotationsFor(name, title string, write bool) *mcp.ToolAnnotations {
	risk := riskClassOf(name, write)
	destructive := destructiveTools[name]
	openWorld := true
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    risk == RiskRead,
		DestructiveHint: &destructive,
		IdempotentHint:  risk == RiskRead || idempotentTools[name],
		OpenWorldHint:   &openWorld,
	}
}
