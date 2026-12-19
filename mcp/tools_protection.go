package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/adapter/tencentcode"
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

	// --- 工蜂 protected-branch member management ---
	//
	// 工蜂 models protected-branch access as an explicit member list
	// (TencentCodeExtras), a shape no other platform's BranchProtectionManager
	// exposes. Gated per provider inside the shared toolset: providers
	// without the extras interface never see these four.
	registerProtectedBranchMembers(s, st)
}

// registerProtectedBranchMembers mounts the four 工蜂 protected-branch
// member tools, all gated on tencentcode.TencentCodeExtras (every other
// platform returns early).
func registerProtectedBranchMembers(s *mcp.Server, st *state) {
	tx, ok := st.p.(tencentcode.TencentCodeExtras)
	if !ok {
		return
	}

	add(s, st, "list_protected_branch_members", "List protected branch members", "List the members (with access levels) granted access to one protected branch (工蜂).", false, func(ctx context.Context, in branchNameIn) ([]*tencentcode.ProtectedBranchMember, error) {
		return tx.ListProtectedBranchMembers(ctx, in.Owner, in.Repo, in.Branch)
	})

	add(s, st, "add_protected_branch_member", "Add protected branch member", "Grant one member access to a protected branch (工蜂). user_id is the platform-global numeric ID.", true, func(ctx context.Context, in protectedBranchMemberIn) (map[string]any, error) {
		if err := checkProtectedBranchUserID(in.UserID); err != nil {
			return nil, err
		}
		if err := checkProtectedBranchAccessLevel(in.AccessLevel); err != nil {
			return nil, err
		}
		if err := tx.AddProtectedBranchMember(ctx, in.Owner, in.Repo, in.Branch,
			tencentcode.ProtectedBranchMemberOptions{UserID: in.UserID, AccessLevel: in.AccessLevel}); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	add(s, st, "update_protected_branch_member", "Update protected branch member", "Change one member's access level on a protected branch (工蜂). user_id is the platform-global numeric ID.", true, func(ctx context.Context, in protectedBranchMemberIn) (map[string]any, error) {
		if err := checkProtectedBranchUserID(in.UserID); err != nil {
			return nil, err
		}
		if err := checkProtectedBranchAccessLevel(in.AccessLevel); err != nil {
			return nil, err
		}
		if err := tx.UpdateProtectedBranchMember(ctx, in.Owner, in.Repo, in.Branch, in.UserID,
			tencentcode.ProtectedBranchMemberOptions{UserID: in.UserID, AccessLevel: in.AccessLevel}); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	add(s, st, "remove_protected_branch_member", "Remove protected branch member", "Revoke one member's access to a protected branch (工蜂). user_id is the platform-global numeric ID.", true, func(ctx context.Context, in protectedBranchMemberRemoveIn) (map[string]any, error) {
		if err := checkProtectedBranchUserID(in.UserID); err != nil {
			return nil, err
		}
		if err := tx.RemoveProtectedBranchMember(ctx, in.Owner, in.Repo, in.Branch, in.UserID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})
}

// protectedBranchMemberIn is the input of add/update_protected_branch_member.
type protectedBranchMemberIn struct {
	Owner       string `json:"owner"`
	Repo        string `json:"repo"`
	Branch      string `json:"branch"`
	UserID      int    `json:"user_id" jsonschema:"platform-global numeric user ID (> 0)"`
	AccessLevel int    `json:"access_level" jsonschema:"20 = reporter, 30 = developer, 40 = master"`
}

// protectedBranchMemberRemoveIn is the input of remove_protected_branch_member.
type protectedBranchMemberRemoveIn struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	UserID int    `json:"user_id" jsonschema:"platform-global numeric user ID (> 0)"`
}

// checkProtectedBranchUserID pins the member identity at the tool boundary:
// a non-positive user_id is meaningless and fails locally instead of as a
// platform 4xx.
func checkProtectedBranchUserID(userID int) error {
	if userID <= 0 {
		return oekiterrors.Newf("user_id is required and must be > 0")
	}
	return nil
}

// checkProtectedBranchAccessLevel pins 工蜂's documented protected-branch
// access levels (GitLab-inherited: 20 = reporter, 30 = developer, 40 =
// master) at the tool boundary — the adapter would pass unknown values to
// the wire, here they fail with a readable local error instead.
func checkProtectedBranchAccessLevel(level int) error {
	switch level {
	case 20, 30, 40:
		return nil
	default:
		return oekiterrors.Newf("invalid access_level %d (allowed: 20|30|40)", level)
	}
}
