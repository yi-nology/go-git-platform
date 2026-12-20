package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/adapter/tencentcode"
	"github.com/yi-nology/go-git-platform/model"
)

// --- tencentcode (toolset "tencentcode") ---
//
// 工蜂-native workflow surface behind TencentCodeExtras: native code
// reviews, reviewer management (invite/remove on both the MR review
// workflow and the native code review), the cross-project issue listing,
// milestone issue listings and issue/MR subscriptions. The toolset mounts
// only when the concrete provider implements the extras interface — every
// other platform never sees these tools.

func registerTencentCode(s *mcp.Server, st *state) {
	tc, ok := st.p.(tencentcode.TencentCodeExtras)
	if !ok {
		return
	}

	// validTCReviewStates gates the 工蜂-native review state filter at the
	// tool boundary (same pattern as validCRStates) so a typo surfaces as
	// a readable tool error instead of a platform-side 4xx.
	validTCReviewStates := map[string]bool{
		"approving": true, "change_required": true, "closed": true,
	}

	type listReviewsIn struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		State   string `json:"state,omitempty" jsonschema:"approving|change_required|closed; empty = all"`
		Page    int    `json:"page,omitempty"`
		PerPage int    `json:"per_page,omitempty"`
	}
	add(s, st, "list_code_reviews", "List native code reviews", "List the repository's 工蜂-native code reviews (the /review workflow, distinct from merge requests).", false, func(ctx context.Context, in listReviewsIn) ([]*tencentcode.CodeReview, error) {
		if in.State != "" && !validTCReviewStates[in.State] {
			return nil, oekiterrors.Newf("invalid state %q (approving|change_required|closed)", in.State)
		}
		return tc.ListCodeReviews(ctx, in.Owner, in.Repo, tencentcode.ListCodeReviewsOptions{
			State: in.State, Page: pageNum(in.Page), PerPage: perPage(in.PerPage),
		})
	})

	add(s, st, "get_code_review", "Get code review", "Fetch one 工蜂-native code review by ID.", false, func(ctx context.Context, in struct {
		Owner    string `json:"owner"`
		Repo     string `json:"repo"`
		ReviewID int    `json:"review_id"`
	}) (*tencentcode.CodeReview, error) {
		return tc.GetCodeReview(ctx, in.Owner, in.Repo, in.ReviewID)
	})

	type createReviewIn struct {
		Owner        string `json:"owner"`
		Repo         string `json:"repo"`
		Title        string `json:"title"`
		SourceBranch string `json:"source_branch"`
		TargetBranch string `json:"target_branch"`
		Description  string `json:"description,omitempty"`
		ReviewerIDs  string `json:"reviewer_ids,omitempty" jsonschema:"comma-separated numeric user IDs"`
		ApproverRule int    `json:"approver_rule,omitempty" jsonschema:"-1 = all must approve, 1 = single, N = N approvers; 0 = platform default"`
	}
	add(s, st, "create_code_review", "Create code review", "Create a 工蜂-native code review between two branches.", true, func(ctx context.Context, in createReviewIn) (*tencentcode.CodeReview, error) {
		return tc.CreateCodeReview(ctx, in.Owner, in.Repo, tencentcode.CreateCodeReviewOptions{
			Title:        in.Title,
			SourceBranch: in.SourceBranch,
			TargetBranch: in.TargetBranch,
			Description:  in.Description,
			ReviewerIDs:  in.ReviewerIDs,
			ApproverRule: in.ApproverRule,
		})
	})

	type submitReviewIn struct {
		Owner    string `json:"owner"`
		Repo     string `json:"repo"`
		ReviewID int    `json:"review_id"`
		Event    string `json:"event" jsonschema:"approve|comment|require_change|deny"`
		Summary  string `json:"summary,omitempty"`
	}
	add(s, st, "submit_code_review", "Submit code review verdict", "Submit a reviewer verdict on a 工蜂-native code review.", true, func(ctx context.Context, in submitReviewIn) (map[string]any, error) {
		event, err := parseReviewerEvent(in.Event)
		if err != nil {
			return nil, err
		}
		if err := tc.SubmitCodeReview(ctx, in.Owner, in.Repo, in.ReviewID,
			tencentcode.SubmitReviewOptions{Event: event, Summary: in.Summary}); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	add(s, st, "reopen_code_review", "Reopen code review", "Reopen a closed 工蜂-native code review.", true, func(ctx context.Context, in struct {
		Owner    string `json:"owner"`
		Repo     string `json:"repo"`
		ReviewID int    `json:"review_id"`
	}) (map[string]any, error) {
		if err := tc.ReopenCodeReview(ctx, in.Owner, in.Repo, in.ReviewID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	type listUserIssuesIn struct {
		State   string `json:"state,omitempty" jsonschema:"open|closed; empty = all"`
		Page    int    `json:"page,omitempty"`
		PerPage int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
	}
	add(s, st, "list_user_issues", "List issues across projects", "List issues across all projects visible to the authenticated user (工蜂's global issue listing).", false, func(ctx context.Context, in listUserIssuesIn) ([]*model.Issue, error) {
		return tc.ListUserIssues(ctx, tencentcode.ListUserIssuesOptions{
			State: normalizeTCIssueState(in.State), Page: pageNum(in.Page), PerPage: perPage(in.PerPage),
		})
	})

	add(s, st, "list_milestone_issues", "List milestone issues", "List the issues belonging to one milestone.", false, func(ctx context.Context, in struct {
		Owner       string `json:"owner"`
		Repo        string `json:"repo"`
		MilestoneID int    `json:"milestone_id"`
		Page        int    `json:"page,omitempty"`
		PerPage     int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
	}) ([]*model.Issue, error) {
		return tc.ListMilestoneIssues(ctx, in.Owner, in.Repo, in.MilestoneID, pageNum(in.Page), perPage(in.PerPage))
	})

	add(s, st, "get_issue_subscription", "Get issue subscription", "Report whether the authenticated user watches an issue.", false, func(ctx context.Context, in struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		IssueID int    `json:"issue_id" jsonschema:"platform-global issue ID"`
	}) (map[string]any, error) {
		subscribed, err := tc.GetIssueSubscription(ctx, in.Owner, in.Repo, in.IssueID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"subscribed": subscribed}, nil
	})

	type setSubscriptionIn struct {
		Owner      string `json:"owner"`
		Repo       string `json:"repo"`
		IssueID    int    `json:"issue_id" jsonschema:"platform-global issue ID"`
		Subscribed bool   `json:"subscribed" jsonschema:"true to watch, false to stop watching"`
	}
	add(s, st, "set_issue_subscription", "Set issue subscription", "Watch or stop watching an issue.", true, func(ctx context.Context, in setSubscriptionIn) (map[string]any, error) {
		var err error
		if in.Subscribed {
			err = tc.SubscribeIssue(ctx, in.Owner, in.Repo, in.IssueID)
		} else {
			err = tc.UnsubscribeIssue(ctx, in.Owner, in.Repo, in.IssueID)
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "subscribed": in.Subscribed}, nil
	})

	add(s, st, "get_mr_subscription", "Get MR subscription", "Report whether the authenticated user watches a merge request.", false, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
		MRID  int    `json:"mr_id" jsonschema:"merge request number"`
	}) (map[string]any, error) {
		subscribed, err := tc.GetMRSubscription(ctx, in.Owner, in.Repo, in.MRID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"subscribed": subscribed}, nil
	})

	type setMRSubscriptionIn struct {
		Owner      string `json:"owner"`
		Repo       string `json:"repo"`
		MRID       int    `json:"mr_id" jsonschema:"merge request number"`
		Subscribed bool   `json:"subscribed" jsonschema:"true to watch, false to stop watching"`
	}
	add(s, st, "set_mr_subscription", "Set MR subscription", "Watch or stop watching a merge request.", true, func(ctx context.Context, in setMRSubscriptionIn) (map[string]any, error) {
		var subscribed bool
		var err error
		if in.Subscribed {
			subscribed, err = tc.SubscribeMR(ctx, in.Owner, in.Repo, in.MRID)
		} else {
			subscribed, err = tc.UnsubscribeMR(ctx, in.Owner, in.Repo, in.MRID)
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "subscribed": subscribed}, nil
	})

	registerReviewReviewerTools(s, st)
}

// registerReviewReviewerTools mounts the reviewer invite/remove pairs for
// both faces (MR review workflow + native code review); split out of
// registerTencentCode to stay within the gocyclo budget.
func registerReviewReviewerTools(s *mcp.Server, st *state) {
	tc, ok := st.p.(tencentcode.TencentCodeExtras)
	if !ok {
		return
	}

	// --- Reviewer management (MR review workflow + native code review) ---
	//
	// 邀请/移除评审人，两个面（MR review workflow 与 /review 原生代码评审）
	// 各一对。官方文档规则：reviewer_id 与 necessary_reviewer_id 至少其一
	// 必填（两者皆空的邀请在 wire 上是无操作），在工具边界 fail-fast。
	// 风险分级对齐 ensure_branch_protection 豁免推理：invite_* 有 remove_*
	// 对偶、可逆 → RiskWrite 不入高危表；remove_* 撤销评审指派/削弱评审
	// 约束，按 remove_ 前缀纪律入 highRiskTools。
	type inviteMRReviewerIn struct {
		Owner               string `json:"owner"`
		Repo                string `json:"repo"`
		MRID                int    `json:"mr_id" jsonschema:"merge request number"`
		ReviewerID          string `json:"reviewer_id,omitempty" jsonschema:"numeric user ID; single value (the adapter Atoi-converts the MR face)"`
		NecessaryReviewerID string `json:"necessary_reviewer_id,omitempty" jsonschema:"numeric user ID; necessary reviewers can block the merge until they approve"`
	}
	add(s, st, "invite_mr_reviewer", "Invite MR reviewer", "Invite a reviewer onto a merge request's review workflow (工蜂). reviewer_id 与 necessary_reviewer_id 至少其一必填；necessary reviewer 可阻断合并。", true, func(ctx context.Context, in inviteMRReviewerIn) (map[string]any, error) {
		if err := checkInviteReviewerPair(in.ReviewerID, in.NecessaryReviewerID); err != nil {
			return nil, err
		}
		if err := tc.InviteMRReviewer(ctx, in.Owner, in.Repo, in.MRID, tencentcode.InviteReviewerOptions{
			ReviewerID:          in.ReviewerID,
			NecessaryReviewerID: in.NecessaryReviewerID,
		}); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	add(s, st, "remove_mr_reviewer", "Remove MR reviewer", "Remove a reviewer from a merge request's review workflow (工蜂), revoking the review assignment.", true, func(ctx context.Context, in struct {
		Owner      string `json:"owner"`
		Repo       string `json:"repo"`
		MRID       int    `json:"mr_id" jsonschema:"merge request number"`
		ReviewerID int    `json:"reviewer_id" jsonschema:"platform-global numeric user ID (> 0)"`
	}) (map[string]any, error) {
		if in.ReviewerID <= 0 {
			return nil, oekiterrors.Newf("reviewer_id is required and must be > 0")
		}
		if err := tc.RemoveMRReviewer(ctx, in.Owner, in.Repo, in.MRID, in.ReviewerID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	type inviteCodeReviewerIn struct {
		Owner               string `json:"owner"`
		Repo                string `json:"repo"`
		ReviewID            int    `json:"review_id" jsonschema:"native code review ID"`
		ReviewerID          string `json:"reviewer_id,omitempty" jsonschema:"comma-separated numeric user IDs (official docs semantics)"`
		NecessaryReviewerID string `json:"necessary_reviewer_id,omitempty" jsonschema:"comma-separated numeric user IDs; necessary reviewers can block the merge until they approve"`
	}
	add(s, st, "invite_code_reviewer", "Invite code reviewer", "Invite a reviewer onto a 工蜂-native code review. reviewer_id 为逗号分隔的用户 ID（官方文档语义）；reviewer_id 与 necessary_reviewer_id 至少其一必填；necessary reviewer 可阻断合并。", true, func(ctx context.Context, in inviteCodeReviewerIn) (map[string]any, error) {
		if err := checkInviteReviewerPair(in.ReviewerID, in.NecessaryReviewerID); err != nil {
			return nil, err
		}
		if err := tc.InviteCodeReviewer(ctx, in.Owner, in.Repo, in.ReviewID, tencentcode.InviteReviewerOptions{
			ReviewerID:          in.ReviewerID,
			NecessaryReviewerID: in.NecessaryReviewerID,
		}); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	add(s, st, "remove_code_reviewer", "Remove code reviewer", "Remove a reviewer from a 工蜂-native code review, revoking the review assignment.", true, func(ctx context.Context, in struct {
		Owner      string `json:"owner"`
		Repo       string `json:"repo"`
		ReviewID   int    `json:"review_id" jsonschema:"native code review ID"`
		ReviewerID string `json:"reviewer_id" jsonschema:"numeric user ID"`
	}) (map[string]any, error) {
		if in.ReviewerID == "" {
			return nil, oekiterrors.Newf("reviewer_id is required (numeric user ID)")
		}
		if err := tc.RemoveCodeReviewer(ctx, in.Owner, in.Repo, in.ReviewID, in.ReviewerID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})
}

// checkInviteReviewerPair pins the official-docs rule at the tool boundary:
// an invite with neither reviewer_id nor necessary_reviewer_id would be a
// silent no-op on the wire — fail locally with both parameter names instead.
func checkInviteReviewerPair(reviewerID, necessaryReviewerID string) error {
	if reviewerID == "" && necessaryReviewerID == "" {
		return oekiterrors.Newf("reviewer_id 与 necessary_reviewer_id 至少其一必填")
	}
	return nil
}

// parseReviewerEvent validates the verdict vocabulary at the tool boundary
// so invalid values fail with a readable message instead of a wire error.
func parseReviewerEvent(event string) (tencentcode.ReviewerEvent, error) {
	switch tencentcode.ReviewerEvent(event) {
	case tencentcode.ReviewEventApprove, tencentcode.ReviewEventComment,
		tencentcode.ReviewEventRequireChange, tencentcode.ReviewEventDeny:
		return tencentcode.ReviewerEvent(event), nil
	case "":
		return "", oekiterrors.Newf("event is required (approve|comment|require_change|deny)")
	default:
		return "", oekiterrors.Newf("invalid event %q (approve|comment|require_change|deny)", event)
	}
}

// normalizeTCIssueState maps the tool's open/closed vocabulary onto 工蜂's
// wire words (empty passes through as "all").
func normalizeTCIssueState(state string) string {
	if state == "open" {
		return "opened"
	}
	return state
}
