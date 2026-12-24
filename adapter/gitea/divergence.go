package gitea

import (
	"github.com/yi-nology/go-git-platform/adapter/internal/giteafamily"
	"github.com/yi-nology/go-git-platform/provider"
)

// giteaDivergences extends the family ledger with Gitea-only entries.
// Forgejo shares the family ledger but has no Actions surface at all, so
// CILogManager entries must stay backend-local — a family-level entry would
// register a divergence for a method forgejo does not even implement.
var giteaDivergences = append(giteafamily.Divergences("Gitea"),
	provider.Divergence{
		Capability: "CILogManager", Method: "ListFailedJobLogs", Field: "", Kind: provider.DivergenceMapping,
		Reason: "A commit can fan out to multiple Actions runs (one per workflow file path); failed jobs are collected from the latest run per workflow path (runs return newest-first, first sighting wins) instead of a single pipeline.",
	},
	provider.Divergence{
		Capability: "BranchProtectionManager", Method: "CreateBranchProtection", Field: "opts.AllowForcePushes", Kind: provider.DivergenceMapping,
		Reason: "Maps onto the family wire's enable_force_push (a real gitea wire key, SDK-modelled since gitea.dev/sdk v1.5.1); reads map back from the same field. The pre-#130 mapping rode enable_push instead — a different switch (allow ANY direct push vs allow history-rewriting pushes; issue #130).",
	},
	provider.Divergence{
		Capability: "BranchProtectionManager", Method: "UpdateBranchProtection", Field: "opts.AllowForcePushes", Kind: provider.DivergenceMapping,
		Reason: "See CreateBranchProtection (issue #130).",
	},
	provider.Divergence{
		Capability: "BranchProtectionManager", Method: "CreateBranchProtection", Field: "opts.AllowDeletions", Kind: provider.DivergenceMapping,
		Reason: "Maps onto gitea's enable_deletion (modeled by gitea.dev/sdk v1.6.0): writes carry the toggle, reads map the same field back (issue #236).",
	},
	provider.Divergence{
		Capability: "BranchProtectionManager", Method: "UpdateBranchProtection", Field: "opts.AllowDeletions", Kind: provider.DivergenceMapping,
		Reason: "See CreateBranchProtection (enable_deletion).",
	},
	// 2026-12-06 扩展批次：EnforceAdmins 落到 gitea 的
	// block_admin_merge_override（管理员不可绕过保护规则），读侧回填同一字段。
	provider.Divergence{
		Capability: "BranchProtectionManager", Method: "CreateBranchProtection", Field: "opts.EnforceAdmins", Kind: provider.DivergenceMapping,
		Reason: "Maps onto gitea's block_admin_merge_override (admins cannot merge past the rule) — the closest true equivalent of enforce-admins; reads map back from the same field.",
	},
	provider.Divergence{
		Capability: "BranchProtectionManager", Method: "UpdateBranchProtection", Field: "opts.EnforceAdmins", Kind: provider.DivergenceMapping,
		Reason: "See CreateBranchProtection (block_admin_merge_override).",
	},
	provider.Divergence{
		Capability: "BranchProtectionManager", Method: "GetBranchProtection", Field: "EnforceAdmins", Kind: provider.DivergenceMapping,
		Reason: "Reads back from gitea's block_admin_merge_override.",
	},
	provider.Divergence{
		Capability: "ChangeRequestManager", Method: "CreateCR", Field: "opts.Draft", Kind: provider.DivergenceMapping,
		Reason: "gitea.dev/sdk v1.5.1 的 CreatePullRequestOption 无 draft 参数——Draft=true 返回 provider.ErrDraftNotSupported（绝不静默产出非 draft PR）；Draft=false 现行为不变（issue #160，行为钉在 contracttest Create_DraftWire）。",
	},
	provider.Divergence{
		Capability: "ChangeRequestManager", Method: "ListCRs", Field: "opts.SourceBranch, opts.TargetBranch", Kind: provider.DivergenceMapping,
		Reason: "The family list endpoint has no head-ref filter: both filters are applied client-side to the served page (a filtered page can be short while later pages still match), same shape as GitHub's SourceBranch post-filter (issue #78).",
	},
)

// Divergences returns the registered divergence ledger for the Gitea backend.
func Divergences() []provider.Divergence { return giteaDivergences }

// Divergences implements provider.Provider.
func (p *Provider) Divergences() []provider.Divergence { return giteaDivergences }
