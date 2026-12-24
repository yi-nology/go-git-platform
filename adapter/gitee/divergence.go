package gitee

import "github.com/yi-nology/go-git-platform/provider"

// divergences is the Gitee divergence ledger: the registered places where
// this backend's behavior departs from the unified provider semantics.
// See provider.Divergence and docs/divergence-ledger.md.
var divergences = []provider.Divergence{
	{Capability: "BranchProtectionManager", Method: "ListBranchProtections", Kind: provider.DivergenceStub,
		Reason: "Gitee exposes no list endpoint for branch protections."},
	{Capability: "BranchProtectionManager", Method: "GetBranchProtection", Kind: provider.DivergenceStub,
		Reason: "Gitee exposes no per-branch protection GET; only create (POST branches/{branch}/protection) and delete are available."},
	{Capability: "ChangeRequestManager", Method: "UpdateCR", Field: "opts.TargetBranch", Kind: provider.DivergenceIgnore,
		Reason: "Gitee's pull-update endpoint has no base field; retargeting a pull request is not possible."},
	{Capability: "LabelManager", Method: "CreateLabel", Field: "opts.Description", Kind: provider.DivergenceIgnore,
		Reason: "Gitee's label wire has no description field."},
	{Capability: "LabelManager", Method: "UpdateLabel", Field: "opts.Description", Kind: provider.DivergenceIgnore,
		Reason: "Gitee's label wire has no description field."},
	{Capability: "ReleaseManager", Method: "CreateRelease", Field: "opts.Draft", Kind: provider.DivergenceIgnore,
		Reason: "Gitee's release create wire takes no draft flag."},
	{Capability: "CommitStatusManager", Method: "CreateCommitStatus", Field: "", Kind: provider.DivergenceMapping,
		Reason: "Gitee's public API has no commit-status endpoint; statuses are published as check runs (Checks API). Context maps to the check-run name. Terminal verbs map to completed+conclusion (success/failure, unknown verbs to neutral); in-flight verbs (pending/running/unknown-in-flight) map to the in_progress form with no conclusion, so the read side normalizes them back to Pending/Running instead of inverting pending into Success (issue #58)."},
	{Capability: "CommitStatusManager", Method: "ListCommitStatuses", Field: "", Kind: provider.DivergenceMapping,
		Reason: "Reads map to the check runs of the commit (Checks.List). Context is the check-run name; state is concluded from status/conclusion. This surface has no string description, so CommitStatus.Description stays empty."},
	{Capability: "IssueManager", Method: "ListIssues", Field: "opts.Sort, opts.Direction", Kind: provider.DivergenceIgnore,
		Reason: "Gitee's issue-list endpoint takes no sort/direction; the filters are accepted but ignored (incremental backups must fall back themselves)."},
	{Capability: "ChangeRequestManager", Method: "UpdateCR", Field: "opts.Assignees", Kind: provider.DivergenceMapping,
		Reason: "Gitee has no assignee field on the pull-update endpoint; a non-empty opts.Assignees converges via read-modify-write over the pull assignee add/remove endpoints. Concurrent editors can lose updates in the window."},
	{Capability: "IssueManager", Method: "CreateIssue", Field: "opts.Assignees", Kind: provider.DivergenceMapping,
		Reason: "Gitee's issue wire takes a single assignee field; multiple logins are comma-joined into it, which only round-trips if the platform re-splits the joined value (undocumented platform behavior; single-assignee use is the verified shape)."},
	{Capability: "IssueManager", Method: "UpdateIssue", Field: "opts.Assignees", Kind: provider.DivergenceMapping,
		Reason: "See CreateIssue: the issue wire takes a single assignee field; multiple logins are comma-joined into it."},
	{Capability: "DiffManager", Method: "CreateDiscussion", Field: "opts.BaseSHA, opts.StartSHA, opts.StartNewLine, side distinction of opts.NewLine/OldLine", Kind: provider.DivergenceMapping,
		Reason: "Gitee's inline-comment wire takes path + a single position (diff line number) + commit_id: NewLine wins when both line anchors are set (no side channel), HeadSHA rides commit_id, and the base/start SHA pair and multi-line ranges have no fields and are dropped."},
	{Capability: "NotificationManager", Method: "ListNotifications", Field: "", Kind: provider.DivergenceDetour,
		Reason: "Driven over the raw transport (NewRequest/Do) against a private rawNotificationList shape instead of go-gitee's typed SDK: the notifications wire is non-standard (unread is a \"true\"/\"false\" string the typed model cannot parse). The payload shape has no SDK contract backing, so an SDK upgrade brings no regression net for it (issue #62; pre-fix this lived only in file comments). The platform's total_count field is parsed but not surfaced — the list methods return no total. ListRepoNotifications detours the same way."},
	{Capability: "NotificationManager", Method: "ListRepoNotifications", Field: "", Kind: provider.DivergenceDetour,
		Reason: "Same raw-transport detour as ListNotifications, scoped to /repos/{owner}/{repo}/notifications (issue #62)."},
	{Capability: "BranchProtectionManager", Method: "CreateBranchProtection", Field: "opts.Contexts, opts.RequireCodeOwnerReviews, opts.EnforceAdmins", Kind: provider.DivergenceIgnore,
		Reason: "Gitee's SetBranchProtection call carries no protection parameters at all (issue #171): the three extended fields are accepted but dropped."},
	{Capability: "BranchProtectionManager", Method: "UpdateBranchProtection", Field: "opts.Contexts, opts.RequireCodeOwnerReviews, opts.EnforceAdmins", Kind: provider.DivergenceIgnore,
		Reason: "See CreateBranchProtection (issue #171)."},
	// 2026-12-06 扩展批次：Gitee's SetBranchProtection call carries no protection parameters at all, so the extended push/whitelist/contexts/signed-commit/file-pattern fields are accepted but dropped.
	{Capability: "BranchProtectionManager", Method: "CreateBranchProtection", Field: "opts.RuleName, opts.EnablePush, opts.EnablePushWhitelist, opts.PushWhitelistUsernames, opts.PushWhitelistTeams, opts.PushWhitelistDeployKeys, opts.RequireSignedCommits, opts.ProtectedFilePatterns", Kind: provider.DivergenceIgnore,
		Reason: "Gitee's SetBranchProtection call carries no protection parameters at all, so the extended push/whitelist/contexts/signed-commit/file-pattern fields are accepted but dropped."},
	{Capability: "BranchProtectionManager", Method: "UpdateBranchProtection", Field: "opts.RuleName, opts.EnablePush, opts.EnablePushWhitelist, opts.PushWhitelistUsernames, opts.PushWhitelistTeams, opts.PushWhitelistDeployKeys, opts.RequireSignedCommits, opts.ProtectedFilePatterns", Kind: provider.DivergenceIgnore,
		Reason: "See CreateBranchProtection."},
	{Capability: "NotificationManager", Method: "MarkNotificationsRead", Field: "opts.LastReadAt (valid values)", Kind: provider.DivergenceIgnore,
		Reason: "go-gitee's mark-read surface carries only ids — the wire has no last_read_at parameter (API v5 doc and SDK model agree), so valid timestamps are dropped and every call degenerates to mark-ALL (irreversible); malformed values still fail the call with ErrInvalidInput (issue #129, the #52/#75/#97 family contract)."},
	{Capability: "NotificationManager", Method: "MarkRepoNotificationsRead", Field: "opts.LastReadAt (valid values)", Kind: provider.DivergenceIgnore,
		Reason: "Same SDK/wire absence as MarkNotificationsRead; validation semantics identical (issue #129)."},
	// 2026-12-25: go-gitee's DeploymentKeyManager models carry no read-only
	// flag (CreateKeyOptions has Title/Key only; SSHKey has no read_only
	// field), so the platform default (read-write) always applies (issue #245).
	{Capability: "DeploymentKeyManager", Method: "AddDeployKey", Field: "opts.ReadOnly", Kind: provider.DivergenceIgnore,
		Reason: "go-gitee's CreateKeyOptions models Title/Key only and its SSHKey model carries no read_only flag; opts.ReadOnly is dropped and Gitee creates the key with the platform default (read-write) (issue #245)."},
	{Capability: "DeploymentKeyManager", Method: "ListDeployKeys", Field: "DeployKey.ReadOnly", Kind: provider.DivergenceIgnore,
		Reason: "go-gitee's SSHKey model has no read_only field; DeployKey.ReadOnly is always false even for keys created read-only through the Gitee web UI (issue #245)."},
	// 2026-12-25: go-gitee's Project model has no archived flag, so
	// PlatformRepo.Archived stays false on every repo-returning read (issue #247).
	{Capability: "RepoManager", Method: "ListRepos", Field: "PlatformRepo.Archived", Kind: provider.DivergenceMapping,
		Reason: "go-gitee's Project model exposes no archived flag; PlatformRepo.Archived is always false (issue #247)."},
	{Capability: "RepoManager", Method: "GetRepo", Field: "PlatformRepo.Archived", Kind: provider.DivergenceMapping,
		Reason: "See ListRepos: go-gitee's Project model exposes no archived flag, so PlatformRepo.Archived is always false (issue #247)."},
}

// Divergences returns the registered divergence ledger for the Gitee backend.
func Divergences() []provider.Divergence { return divergences }

// Divergences implements provider.Provider.
func (p *Provider) Divergences() []provider.Divergence { return divergences }
