package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
	"github.com/yi-nology/go-git-platform/runtime"
)

// --- branch protection (toolset "protection") ---

type branchNameIn struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
}

type ensureProtectionIn struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	// Omitted knobs keep the existing rule's value; on create they default
	// to zero. Value fields cannot express "omitted", so pointers are used —
	// otherwise a call naming only owner/repo/branch silently stripped
	// required reviews/status checks from an existing rule.
	// RequiredApprovingReviews: platform note — on TencentCode this maps
	// from/to the platform's approver_rule and cannot be written via the
	// protect PUT (desired states must mirror the platform-reported value
	// to converge; see the divergence ledger).
	RequiredApprovingReviews *int  `json:"required_approving_reviews,omitempty" jsonschema:"omit to keep the current value (0 on create)"`
	RequiredStatusChecks     *bool `json:"required_status_checks,omitempty" jsonschema:"omit to keep the current value (false on create)"`
	AllowForcePushes         *bool `json:"allow_force_pushes,omitempty" jsonschema:"omit to keep the current value (false on create)"`
	AllowDeletions           *bool `json:"allow_deletions,omitempty" jsonschema:"omit to keep the current value (false on create)"`
}

func registerProtection(s *mcp.Server, st *state) {
	bpm, ok := st.p.(provider.BranchProtectionManager)
	if !ok {
		return
	}

	add(s, st, "list_branch_protections", "List branch protections", "List the branch protection rules of a repository.", false, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
	}) ([]*model.BranchProtection, error) {
		return bpm.ListBranchProtections(ctx, in.Owner, in.Repo)
	})

	add(s, st, "get_branch_protection", "Get branch protection", "Fetch the protection rule of one branch (missing rule = empty result, not an error).", false, func(ctx context.Context, in branchNameIn) (*model.BranchProtection, error) {
		bp, err := bpm.GetBranchProtection(ctx, in.Owner, in.Repo, in.Branch)
		if err != nil && provider.IsNotFound(err) {
			return nil, nil
		}
		return bp, err
	})

	add(s, st, "ensure_branch_protection", "Ensure branch protection", "Converge a branch's protection to the desired rule: create it when missing, update when diverging, leave untouched when equal. Omitted knobs keep the current rule's values (zero on create). Idempotent — safe to re-run.", true, func(ctx context.Context, in ensureProtectionIn) (map[string]any, error) {
		opts := provider.CreateBranchProtectionOptions{BranchName: in.Branch}
		// Resolve omitted knobs against the current rule: an under-specified
		// call must not strip existing reviews/status checks (previously the
		// zero values always flowed through).
		cur, err := bpm.GetBranchProtection(ctx, in.Owner, in.Repo, in.Branch)
		if err != nil && !provider.IsNotFound(err) {
			return nil, err
		}
		if cur != nil {
			opts.RequiredApprovingReviews = cur.RequiredApprovingReviews
			opts.RequiredStatusChecks = cur.RequiredStatusChecks
			opts.AllowForcePushes = cur.AllowForcePushes
			opts.AllowDeletions = cur.AllowDeletions
		}
		if in.RequiredApprovingReviews != nil {
			opts.RequiredApprovingReviews = *in.RequiredApprovingReviews
		}
		if in.RequiredStatusChecks != nil {
			opts.RequiredStatusChecks = *in.RequiredStatusChecks
		}
		if in.AllowForcePushes != nil {
			opts.AllowForcePushes = *in.AllowForcePushes
		}
		if in.AllowDeletions != nil {
			opts.AllowDeletions = *in.AllowDeletions
		}
		action, bp, err := runtime.EnsureBranchProtection(ctx, bpm, in.Owner, in.Repo, opts)
		if err != nil {
			return nil, err
		}
		return map[string]any{"action": string(action), "rule": bp}, nil
	})

	add(s, st, "delete_branch_protection", "Delete branch protection", "Remove the protection rule from a branch.", true, func(ctx context.Context, in branchNameIn) (map[string]any, error) {
		if err := bpm.DeleteBranchProtection(ctx, in.Owner, in.Repo, in.Branch); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})
}
