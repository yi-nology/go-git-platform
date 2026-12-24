package gitlab

import "github.com/yi-nology/go-git-platform/provider"

// divergences is the GitLab divergence ledger: the registered places where
// this backend's behavior departs from the unified provider semantics.
// See provider.Divergence and docs/divergence-ledger.md.
var divergences = []provider.Divergence{
	{Capability: "RepoManager", Method: "ListRepos", Field: "opts.Owner", Kind: provider.DivergenceMapping,
		Reason: "GitLab serves group repos from /groups/{owner}/projects and user repos from /users/{owner}/projects with no unified owner endpoint: an Owner listing tries the group endpoint first and falls back to the user endpoint on 404, so both namespace kinds list without the caller knowing which one the owner is (issue #250; same org-first/user-fallback shape GitHub and the gitea family register)."},
	{Capability: "RepoStatsManager", Method: "ListStargazers", Kind: provider.DivergenceStub,
		Reason: "GitLab exposes no stargazers list endpoint; the stub carries ErrNotImplemented (issue #56)."},
	{Capability: "ReactionManager", Method: "ListIssueCommentReactions", Kind: provider.DivergenceStub,
		Reason: "GitLab's note award-emoji API needs the parent issue IID alongside the note ID; the provider interface addresses comments by ID alone, so the method fails with ErrNotImplemented (issue #57 — the (nil, nil) silent-empty form was indistinguishable from \"no reactions\")."},
	{Capability: "ReactionManager", Method: "AddIssueCommentReaction", Kind: provider.DivergenceStub,
		Reason: "See ListIssueCommentReactions (issue #57); fails with ErrNotImplemented."},
	{Capability: "ReactionManager", Method: "RemoveIssueCommentReaction", Kind: provider.DivergenceStub,
		Reason: "See ListIssueCommentReactions (issue #57); fails with ErrNotImplemented."},
	{Capability: "ReactionManager", Method: "ListCRCommentReactions", Kind: provider.DivergenceStub,
		Reason: "GitLab's note award-emoji API needs the parent MR IID alongside the note ID; the provider interface addresses comments by ID alone, so the method fails with ErrNotImplemented (issue #57)."},
	{Capability: "ReactionManager", Method: "AddCRCommentReaction", Kind: provider.DivergenceStub,
		Reason: "See ListCRCommentReactions (issue #57); fails with ErrNotImplemented."},
	{Capability: "ReactionManager", Method: "RemoveCRCommentReaction", Kind: provider.DivergenceStub,
		Reason: "See ListCRCommentReactions (issue #57); fails with ErrNotImplemented."},
	{Capability: "CollaboratorManager", Method: "AddCollaborator", Field: "opts.Permission", Kind: provider.DivergenceMapping,
		Reason: "The read/write/admin vocabulary maps onto GitLab access levels (read→reporter, write→developer, admin→maintainer); GitLab's add-member endpoint has no platform default and rejects a missing access_level, so empty maps to developer."},
	{Capability: "ReviewManager", Method: "ListReviews", Kind: provider.DivergenceMapping,
		Reason: "GitLab has no per-review objects: approvals are summarized into one review per approver, each keyed by the MR IID because no per-approval IDs exist."},
	{Capability: "ReviewManager", Method: "GetReview", Kind: provider.DivergenceMapping,
		Reason: "Backed by the approval state; returns the first approver's synthesized review and reports NotFound when nobody has approved yet."},
	{Capability: "ReviewManager", Method: "CreateReview", Field: "opts.Event, opts.CommitID, opts.Comments", Kind: provider.DivergenceMapping,
		Reason: "A review is created as a merge-request note; verdicts and inline comments have no GitLab mapping, so every created review is in the commented state."},
	{Capability: "ReviewManager", Method: "DismissReview", Field: "reviewID, message", Kind: provider.DivergenceMapping,
		Reason: "Maps to UnapproveMergeRequest: approvals hang off the merge request as a whole, so per-review IDs are not addressable and the message has no equivalent."},
	{Capability: "ReleaseManager", Method: "UpdateRelease", Field: "opts.Draft, opts.Prerelease", Kind: provider.DivergenceIgnore,
		Reason: "GitLab releases expose no draft or prerelease flags."},
	{Capability: "SearchManager", Method: "SearchRepos", Field: "sort, order, state", Kind: provider.DivergenceIgnore,
		Reason: "GitLab's search endpoints take no sort, order, or state; the filters are accepted but ignored."},
	{Capability: "SearchManager", Method: "SearchIssues", Field: "sort, order, state", Kind: provider.DivergenceIgnore,
		Reason: "GitLab's search endpoints take no sort, order, or state; the filters are accepted but ignored."},
	{Capability: "SearchManager", Method: "SearchUsers", Field: "sort, order, state", Kind: provider.DivergenceIgnore,
		Reason: "GitLab's search endpoints take no sort, order, or state; the filters are accepted but ignored."},
	{Capability: "MilestoneManager", Method: "CreateMilestone", Field: "opts.DueOn (time of day)", Kind: provider.DivergenceMapping,
		Reason: "GitLab exchanges a date-only ISO8601 string (the SDK's ISOTime) for milestone due dates, so DueOn's time-of-day is truncated on write and reads come back at 00:00:00 — the date component round-trips, the clock does not (issue #62; pre-fix this lived only in a file comment). UpdateMilestone truncates the same way."},
	{Capability: "NotificationManager", Method: "ListNotifications", Field: "", Kind: provider.DivergenceMapping,
		Reason: "GitLab has no GitHub-style notification inbox; the method maps onto the Todos API — Notification.ID/threadID is the todo ID (mark-read is todo done), Reason is the todo action name, and opts.All/opts.Since have no todos equivalent: valid values are dropped (issue #62; pre-fix this lived only in file comments) while unparsable timestamps still fail the call with ErrInvalidInput (issue #52 keeps the rejection surface uniform). ListRepoNotifications maps the same way with a project filter."},
	{Capability: "NotificationManager", Method: "ListRepoNotifications", Field: "", Kind: provider.DivergenceMapping,
		Reason: "Maps onto the Todos API filtered by project ID; see ListNotifications for the data-source semantics (issue #62)."},
	{Capability: "NotificationManager", Method: "MarkRepoNotificationsRead", Kind: provider.DivergenceStub,
		Reason: "The Todos API (this backend's notification source, see the mapping note on ListNotifications) has no per-project mark-all-as-done; the method fails with ErrNotImplemented and callers fall back to MarkNotificationsRead (global) or MarkNotificationRead per thread."},
	{Capability: "NotificationManager", Method: "MarkNotificationsRead", Field: "opts.LastReadAt (valid values)", Kind: provider.DivergenceIgnore,
		Reason: "Mark-all-todos has no last_read_at face — valid timestamps are dropped and the call degenerates to marking every todo done (irreversible); malformed values still fail the call with ErrInvalidInput (issue #129, the #52/#75/#97 family contract)."},
	{Capability: "BranchProtectionManager", Method: "CreateBranchProtection", Field: "opts.Contexts, opts.EnforceAdmins", Kind: provider.DivergenceIgnore,
		Reason: "Code-owner approval is mapped through code_owner_approval_required; the remained extended fields (issue #171 Contexts/EnforceAdmins) have no protect-branch face and are accepted but dropped."},
	{Capability: "BranchProtectionManager", Method: "UpdateBranchProtection", Field: "opts.Contexts, opts.EnforceAdmins", Kind: provider.DivergenceIgnore,
		Reason: "See CreateBranchProtection (issue #171)."},
	{Capability: "BranchProtectionManager", Method: "GetBranchProtection", Field: "Contexts, EnforceAdmins", Kind: provider.DivergenceIgnore,
		Reason: "GitLab's protected-branch payload exposes no such faces; RequireCodeOwnerReviews is mapped from code_owner_approval_required (issue #171)."},
	// 2026-12-06 扩展批次：GitLab's protect-branch options carry only access levels and force-push; direct-push/whitelist/contexts/signed-commit/file-pattern fields are accepted but dropped.
	{Capability: "BranchProtectionManager", Method: "CreateBranchProtection", Field: "opts.RuleName, opts.EnablePush, opts.EnablePushWhitelist, opts.PushWhitelistUsernames, opts.PushWhitelistTeams, opts.PushWhitelistDeployKeys, opts.RequireSignedCommits, opts.ProtectedFilePatterns", Kind: provider.DivergenceIgnore,
		Reason: "GitLab's protect-branch options carry only access levels and force-push; direct-push/whitelist/contexts/signed-commit/file-pattern fields are accepted but dropped."},
	{Capability: "BranchProtectionManager", Method: "UpdateBranchProtection", Field: "opts.RuleName, opts.EnablePush, opts.EnablePushWhitelist, opts.PushWhitelistUsernames, opts.PushWhitelistTeams, opts.PushWhitelistDeployKeys, opts.RequireSignedCommits, opts.ProtectedFilePatterns", Kind: provider.DivergenceIgnore,
		Reason: "See CreateBranchProtection."},
	// #251: GitLab's protect-branch API has no approval-count, required-status-check or allow-deletion face
	// (approval rules and merge checks live on separate GitLab APIs; a protected branch is not deletable while
	// protected). Non-zero/true requests fail loud with ErrNotImplemented instead of silently creating a weaker
	// rule, and reads always report the zero values.
	{Capability: "BranchProtectionManager", Method: "CreateBranchProtection", Field: "opts.RequiredApprovingReviews, opts.RequiredStatusChecks, opts.AllowDeletions", Kind: provider.DivergenceIgnore,
		Reason: "GitLab's protected-branch API cannot enforce approval counts, required status checks or allow-deletions: non-zero/true requests fail loud with ErrNotImplemented (never silently dropped) while zero/false values already match GitLab's protected-branch defaults (issue #251)."},
	{Capability: "BranchProtectionManager", Method: "UpdateBranchProtection", Field: "opts.RequiredApprovingReviews, opts.RequiredStatusChecks, opts.AllowDeletions", Kind: provider.DivergenceIgnore,
		Reason: "See CreateBranchProtection: explicit non-zero/true requests fail loud with ErrNotImplemented; nil/zero/false keeps the platform value (issue #251)."},
	{Capability: "BranchProtectionManager", Method: "GetBranchProtection", Field: "RequiredApprovingReviews, RequiredStatusChecks, AllowDeletions", Kind: provider.DivergenceIgnore,
		Reason: "GitLab's protected-branch payload exposes no approval count, required-status-check or allow-deletions face; reads always report 0/false (AllowDeletions=false matches GitLab's rule that a protected branch cannot be deleted while protected) — issue #251."},
	{Capability: "ChangeRequestManager", Method: "CreateCR", Field: "opts.Draft", Kind: provider.DivergenceMapping,
		Reason: "GitLab 创建面无 draft 参数（go-gitlab CreateMergeRequestOptions 无该字段，与官方 API 文档一致）——draft 语义在 GitLab 是标题 Draft: 前缀。Draft=true 返回 provider.ErrDraftNotSupported（绝不静默产出非 draft MR）；Draft=false 现行为不变（issue #160，行为钉在 contracttest Create_DraftWire；标题前缀映射若要做另立单）。"},
}

// Divergences returns the registered divergence ledger for the GitLab backend.
func Divergences() []provider.Divergence { return divergences }

// Divergences implements provider.Provider.
func (p *Provider) Divergences() []provider.Divergence { return divergences }
