package github

import "github.com/yi-nology/go-git-platform/provider"

// divergences is the GitHub divergence ledger: the registered places where
// this backend's behavior departs from the unified provider semantics.
// See provider.Divergence and docs/divergence-ledger.md.
var divergences = []provider.Divergence{
	{Capability: "BranchProtectionManager", Method: "ListBranchProtections", Kind: provider.DivergenceStub,
		Reason: "GitHub exposes no list-all-protections endpoint; per-branch protection reads are served by GetBranchProtection."},
	// 2026-12-06 扩展批次：GitHub's protection API models none of these faces: rule patterns, direct-push toggles/whitelists and protected-file-pattern options are accepted but dropped (contexts/enforce-admins map through the existing fields; signed commits map through the separate required_signatures sub-resource).
	{Capability: "BranchProtectionManager", Method: "CreateBranchProtection", Field: "opts.RuleName, opts.EnablePush, opts.EnablePushWhitelist, opts.PushWhitelistUsernames, opts.PushWhitelistTeams, opts.PushWhitelistDeployKeys, opts.ProtectedFilePatterns", Kind: provider.DivergenceIgnore,
		Reason: "GitHub's protection API models none of these faces: rule patterns, direct-push toggles/whitelists and protected-file-pattern options are accepted but dropped (contexts/enforce-admins map through the existing fields; signed commits map through the separate required_signatures sub-resource)."},
	{Capability: "BranchProtectionManager", Method: "UpdateBranchProtection", Field: "opts.RuleName, opts.EnablePush, opts.EnablePushWhitelist, opts.PushWhitelistUsernames, opts.PushWhitelistTeams, opts.PushWhitelistDeployKeys, opts.ProtectedFilePatterns", Kind: provider.DivergenceIgnore,
		Reason: "See CreateBranchProtection."},
	{Capability: "ChangeRequestManager", Method: "GetCR", Field: "BaseSHA", Kind: provider.DivergenceMapping,
		Reason: "GitHub payloads expose no merge base; BaseSHA carries the target-branch tip instead (StartSHA equals BaseSHA), as does every other method returning a change request."},
	{Capability: "ChangeRequestManager", Method: "ListCRs", Field: "opts.SourceBranch (pure branch name)", Kind: provider.DivergenceMapping,
		Reason: "GitHub's head filter is namespace-pinned (owner:branch), so a pure branch-name filter is applied client-side on the unified SourceBranch (head.ref) instead - fork-sourced PRs match like on GitLab. Pagination semantics differ from GitLab's server-side filter: totals stay the pre-filter upper bound and a page can return fewer rows than PerPage while more pages remain (issue #78)."},
	{Capability: "ChangeRequestManager", Method: "ListCRs", Field: "BaseSHA", Kind: provider.DivergenceMapping,
		Reason: "See GetCR."},
	{Capability: "ChangeRequestManager", Method: "ListCRs", Field: "total", Kind: provider.DivergenceMapping,
		Reason: "GitHub exposes no exact total on the PR list; total is derived from the Link header as LastPage*PerPage — an upper bound for the served page, not an exact count (headers are authoritative when present, never the page length; issue #60)."},
	{Capability: "ChangeRequestManager", Method: "ListCRs", Field: "State (merged)", Kind: provider.DivergenceMapping,
		Reason: "GitHub's PR list filter has no merged vocabulary: State=merged fetches the closed superset (closed+merged mixed) and no post-filter narrows it — consumers disambiguate via the returned CR's State (ConvertPR maps the merged flag). GetCR stays exact. Registered here instead of living in a code comment only (issue #59); GitCode post-filters the superset into the precise merged set instead."},
	{Capability: "ReleaseManager", Method: "GetArchive", Kind: provider.DivergenceDetour,
		Reason: "Archive downloads two-hop: the go-github link endpoint resolves the archive URL, the byte download streams through a same-origin authenticated SDK-client copy with the overall timeout cleared (GitHub Enterprise private repos require the API token on the GHE host) or the token-less followClient for cross-origin targets such as codeload (no auth wrapper, no per-request timeout - large archives must not be truncated; issues #72/#317/#319), behind a status gate so error pages never return as archive bytes."},
	{Capability: "WebhookConfigManager", Method: "UpdateWebhook", Field: "opts.Events (empty)", Kind: provider.DivergenceIgnore,
		Reason: "go-github marshals Hook.Events with omitempty, so an empty slice is indistinguishable from \"unchanged\" on the wire — clearing every event is not expressible here (other platforms send explicit empty event sets)."},
	{Capability: "CILogManager", Method: "ListFailedJobLogs", Field: "", Kind: provider.DivergenceMapping,
		Reason: "A commit can fan out to multiple workflow runs (one per workflow file); failed jobs are collected from the latest run per workflow (runs return newest-first, first sighting wins) instead of a single pipeline."},
	{Capability: "RepoManager", Method: "ListRepos", Field: "opts.Owner", Kind: provider.DivergenceMapping,
		Reason: "GitHub serves org repos from /orgs/{owner}/repos and user repos from /users/{owner}/repos with no unified endpoint: an Owner listing tries the org endpoint first and falls back to the user endpoint on 404, so both namespace kinds list without the caller knowing which one the login is (same org-first/user-fallback shape the gitea family registers — issue #92 retired its old search-based form)."},
	{Capability: "IssueManager", Method: "UpdateIssue", Field: "opts.MilestonePatch", Kind: provider.DivergenceStub,
		Reason: "go-github Milestone *int+omitempty 发不出 null 且无 detach 端点——patch 清空返回 provider.ErrClearNotSupported（非静默丢弃）。"},
	{Capability: "DiffManager", Method: "CreateDiscussion", Field: "opts.BaseSHA, opts.StartSHA", Kind: provider.DivergenceMapping,
		Reason: "GitHub review comments anchor via commit_id (opts.HeadSHA) + path/line/side; base_sha/start_sha are not part of this endpoint (GitLab-only positional addressing). Multi-line anchors use opts.StartNewLine as start_line."},
}

// Divergences returns the registered divergence ledger for the GitHub backend.
func Divergences() []provider.Divergence { return divergences }

// Divergences implements provider.Provider.
func (p *Provider) Divergences() []provider.Divergence { return divergences }
