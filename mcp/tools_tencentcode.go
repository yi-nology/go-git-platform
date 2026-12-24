package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/stringx"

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
	registerRepoReadTools(s, st)
	registerCommitReadTools(s, st)
	registerMRReviewTools(s, st)
	registerNoteTools(s, st)
	registerProjectManageTools(s, st)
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

// maxToolBlobBytes caps the raw byte payloads of get_raw_file / get_blob /
// get_commit_raw_file: 64KiB comfortably covers the source files an agent
// needs to read, while an accidentally requested multi-MB binary can no
// longer blow the model's context window.
const maxToolBlobBytes = 64 << 10

// tcBlobOut is the shared output shape of the three raw-content tools. The
// content field carries at most maxToolBlobBytes bytes; anything longer is
// cut and marked by truncateBlob.
type tcBlobOut struct {
	Path    string `json:"path,omitempty"`
	SHA     string `json:"sha,omitempty"`
	Content string `json:"content"`
}

// truncateBlob converts one raw []byte payload into its tool-surface string:
// payloads within the 64KiB budget pass through byte-identical, longer ones
// are cut at or before the budget and suffixed with an explicit truncation
// marker that names both the cap and the original total, so the model can
// tell a capped read from a complete one (and re-fetch in slices if it needs
// the rest).
//
// The cut is rune-aligned: raw byte slicing split a multi-byte CJK/emoji rune
// straddling the cutoff and emitted invalid UTF-8 in the model-facing content
// (issue #281). stringx.TruncBytes is the same rune-aligned primitive
// transport uses for its byte-budget truncation; the cut may land up to
// three bytes below the cap to stay on a RuneStart boundary.
func truncateBlob(b []byte) string {
	if len(b) <= maxToolBlobBytes {
		return string(b)
	}
	prefix, _ := stringx.TruncBytes(string(b), maxToolBlobBytes)
	return prefix +
		fmt.Sprintf("\n\n...[truncated at %d bytes, total %d]", maxToolBlobBytes, len(b))
}

// registerRepoReadTools mounts the repository tree/branch reads and the three
// raw-content tools (raw file at a ref, blob by sha, commit-scoped raw file).
// The raw payloads go through the truncateBlob 64KiB guard — the adapter
// streams them unbounded ([]byte), so the cap must live at this boundary.
// Split out of registerTencentCode to stay within the gocyclo budget.
func registerRepoReadTools(s *mcp.Server, st *state) {
	tc, ok := st.p.(tencentcode.TencentCodeExtras)
	if !ok {
		return
	}

	add(s, st, "get_repo_tree", "Get repo tree", "List one level of the repository tree (path 为空 = 仓库根；ref 为空 = 默认分支；recursive = true 递归展开子目录).", false, func(ctx context.Context, in struct {
		Owner     string `json:"owner"`
		Repo      string `json:"repo"`
		Path      string `json:"path,omitempty" jsonschema:"directory path inside the repository; empty = repository root"`
		Ref       string `json:"ref,omitempty" jsonschema:"branch, tag or sha; empty = default branch"`
		Recursive bool   `json:"recursive,omitempty" jsonschema:"true to list nested directories recursively"`
	}) ([]*tencentcode.TreeEntryNode, error) {
		return tc.GetRepoTree(ctx, in.Owner, in.Repo, in.Path, in.Ref, in.Recursive)
	})

	add(s, st, "get_raw_file", "Get raw file", "Read one file's raw (undecoded) content at a ref — no base64 round trip. Payloads are capped at 64KiB with an explicit truncation marker.", false, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
		Ref   string `json:"ref" jsonschema:"branch, tag or sha"`
		Path  string `json:"path" jsonschema:"file path inside the repository"`
	}) (tcBlobOut, error) {
		b, err := tc.GetRawFile(ctx, in.Owner, in.Repo, in.Ref, in.Path)
		if err != nil {
			return tcBlobOut{}, err
		}
		return tcBlobOut{Path: in.Path, Content: truncateBlob(b)}, nil
	})

	add(s, st, "get_blob", "Get blob", "Read one blob's content by its sha (text output, capped at 64KiB with a truncation marker).", false, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
		SHA   string `json:"sha"`
	}) (tcBlobOut, error) {
		b, err := tc.GetBlob(ctx, in.Owner, in.Repo, in.SHA)
		if err != nil {
			return tcBlobOut{}, err
		}
		return tcBlobOut{SHA: in.SHA, Content: truncateBlob(b)}, nil
	})

	add(s, st, "get_commit_raw_file", "Get file content at a commit", "Read one file's raw content as of a specific commit (commit-scoped get_raw_file, capped at 64KiB with a truncation marker).", false, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
		SHA   string `json:"sha"`
		Path  string `json:"path" jsonschema:"file path inside the repository"`
	}) (tcBlobOut, error) {
		b, err := tc.GetCommitRawFile(ctx, in.Owner, in.Repo, in.SHA, in.Path)
		if err != nil {
			return tcBlobOut{}, err
		}
		return tcBlobOut{Path: in.Path, Content: truncateBlob(b)}, nil
	})

	add(s, st, "get_branch", "Get branch", "Fetch one branch with its head commit sha and protection flag (the core list_branches only lists).", false, func(ctx context.Context, in struct {
		Owner  string `json:"owner"`
		Repo   string `json:"repo"`
		Branch string `json:"branch"`
	}) (*tencentcode.BranchInfo, error) {
		return tc.GetBranch(ctx, in.Owner, in.Repo, in.Branch)
	})
}

// registerCommitReadTools mounts the commit-level face: single-commit diff,
// comment list/create, and the refs-containing-commit listing. Split out of
// registerTencentCode to stay within the gocyclo budget.
func registerCommitReadTools(s *mcp.Server, st *state) {
	tc, ok := st.p.(tencentcode.TencentCodeExtras)
	if !ok {
		return
	}

	add(s, st, "get_commit_diff", "Get commit diff", "List the files changed by one commit with patch text, optionally restricted to one path or ignoring whitespace changes.", false, func(ctx context.Context, in struct {
		Owner            string `json:"owner"`
		Repo             string `json:"repo"`
		SHA              string `json:"sha"`
		Path             string `json:"path,omitempty" jsonschema:"restrict the diff to one file path"`
		IgnoreWhiteSpace bool   `json:"ignore_whitespace,omitempty" jsonschema:"true to ignore whitespace-only changes"`
	}) ([]*model.ChangedFile, error) {
		return tc.GetCommitDiff(ctx, in.Owner, in.Repo, in.SHA, tencentcode.CommitDiffOptions{
			Path: in.Path, IgnoreWhiteSpace: in.IgnoreWhiteSpace,
		})
	})

	add(s, st, "list_commit_comments", "List commit comments", "List the comments on one commit, one page at a time (per_page 1-100, default 30).", false, func(ctx context.Context, in struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		SHA     string `json:"sha"`
		Page    int    `json:"page,omitempty"`
		PerPage int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
	}) ([]*tencentcode.CommitComment, error) {
		return tc.ListCommitComments(ctx, in.Owner, in.Repo, in.SHA, pageNum(in.Page), perPage(in.PerPage))
	})

	add(s, st, "create_commit_comment", "Create commit comment", "Comment on a commit, optionally anchored to one file line (path + line + line_type).", true, func(ctx context.Context, in struct {
		Owner    string `json:"owner"`
		Repo     string `json:"repo"`
		SHA      string `json:"sha"`
		Note     string `json:"note" jsonschema:"comment text"`
		Path     string `json:"path,omitempty" jsonschema:"file path to anchor the comment to"`
		Line     int    `json:"line,omitempty" jsonschema:"line number (> 0) to anchor the comment to"`
		LineType string `json:"line_type,omitempty" jsonschema:"old|new — which side of the diff the line number refers to"`
	}) (*tencentcode.CommitComment, error) {
		return tc.CreateCommitComment(ctx, in.Owner, in.Repo, in.SHA, tencentcode.CreateCommitCommentOptions{
			Note: in.Note, Path: in.Path, Line: in.Line, LineType: in.LineType,
		})
	})

	// validCommitRefTypes gates the ref_type filter at the tool boundary
	// (same pattern as validTCReviewStates) so a typo surfaces as a readable
	// tool error instead of a platform-side 4xx.
	validCommitRefTypes := map[string]bool{
		"all": true, "branch": true, "tag": true,
	}
	add(s, st, "get_commit_refs", "Get commit refs", "List the branches and tags containing one commit. ref_type 枚举：all|branch|tag（空 = 平台默认）。", false, func(ctx context.Context, in struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		SHA     string `json:"sha"`
		RefType string `json:"ref_type,omitempty" jsonschema:"all|branch|tag; empty = platform default"`
	}) (*tencentcode.CommitRefs, error) {
		if in.RefType != "" && !validCommitRefTypes[in.RefType] {
			return nil, oekiterrors.Newf("invalid ref_type %q (all|branch|tag)", in.RefType)
		}
		return tc.GetCommitRefs(ctx, in.Owner, in.Repo, in.SHA, tencentcode.CommitRefType(in.RefType))
	})
}

// registerMRReviewTools closes the review-gap face: native code review
// title/description update + changed-files read, and the MR review workflow's
// get/submit/reopen/cancel quartet. All four writes are RiskWrite —
// cancel_mr_review stays out of the high-risk prefix table because
// reopen_mr_review is its explicit reversible pair.
func registerMRReviewTools(s *mcp.Server, st *state) {
	tc, ok := st.p.(tencentcode.TencentCodeExtras)
	if !ok {
		return
	}

	add(s, st, "update_code_review", "Update code review", "Update a 工蜂-native code review's title and description (both fields are submitted as given; an omitted field overwrites with empty).", true, func(ctx context.Context, in struct {
		Owner       string `json:"owner"`
		Repo        string `json:"repo"`
		ReviewID    int    `json:"review_id" jsonschema:"native code review ID"`
		Title       string `json:"title,omitempty"`
		Description string `json:"description,omitempty"`
	}) (*tencentcode.CodeReview, error) {
		return tc.UpdateCodeReview(ctx, in.Owner, in.Repo, in.ReviewID, tencentcode.UpdateCodeReviewOptions{
			Title: in.Title, Description: in.Description,
		})
	})

	add(s, st, "get_code_review_changed_files", "Get code review changed files", "List the files changed by a 工蜂-native code review, with patch text per file.", false, func(ctx context.Context, in struct {
		Owner    string `json:"owner"`
		Repo     string `json:"repo"`
		ReviewID int    `json:"review_id" jsonschema:"native code review ID"`
	}) ([]*model.ChangedFile, error) {
		return tc.GetCodeReviewChangedFiles(ctx, in.Owner, in.Repo, in.ReviewID)
	})

	add(s, st, "get_mr_review", "Get MR review", "Fetch the review state of one merge request (工蜂 MR review workflow, distinct from the native /review face).", false, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
		MRID  int    `json:"mr_id" jsonschema:"merge request number"`
	}) (*tencentcode.MRReview, error) {
		return tc.GetMRReview(ctx, in.Owner, in.Repo, in.MRID)
	})

	add(s, st, "submit_mr_review", "Submit MR review verdict", "Submit a reviewer verdict on a merge request's review workflow (工蜂). event 词表边界校验: approve|comment|require_change|deny.", true, func(ctx context.Context, in struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		MRID    int    `json:"mr_id" jsonschema:"merge request number"`
		Event   string `json:"event" jsonschema:"approve|comment|require_change|deny"`
		Summary string `json:"summary,omitempty"`
	}) (map[string]any, error) {
		event, err := parseReviewerEvent(in.Event)
		if err != nil {
			return nil, err
		}
		if err := tc.SubmitMRReview(ctx, in.Owner, in.Repo, in.MRID,
			tencentcode.SubmitReviewOptions{Event: event, Summary: in.Summary}); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	add(s, st, "reopen_mr_review", "Reopen MR review", "Reopen a cancelled merge request review (the reverse of cancel_mr_review).", true, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
		MRID  int    `json:"mr_id" jsonschema:"merge request number"`
	}) (map[string]any, error) {
		if err := tc.ReopenMRReview(ctx, in.Owner, in.Repo, in.MRID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	add(s, st, "cancel_mr_review", "Cancel MR review", "Cancel an in-progress merge request review (工蜂 MR review workflow); the cancellation is reversible — reopen_mr_review restores the review.", true, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
		MRID  int    `json:"mr_id" jsonschema:"merge request number"`
	}) (map[string]any, error) {
		if err := tc.CancelMRReview(ctx, in.Owner, in.Repo, in.MRID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})
}

// registerNoteTools mounts the MR/issue comment face (工蜂 notes). MR notes
// get the full CRUD-minus-delete quartet (create/list/get/update — a review
// comment is drafted, re-read and revised in one agent session), while the
// issue face keeps list+create: get/update single-issue notes stay in the
// CLI domain. Empty body fails locally at this boundary (readable tool
// error) instead of a wire round trip. Split out of registerTencentCode to
// stay within the gocyclo budget.
func registerNoteTools(s *mcp.Server, st *state) {
	tc, ok := st.p.(tencentcode.TencentCodeExtras)
	if !ok {
		return
	}

	type createMRNoteIn struct {
		Owner         string `json:"owner"`
		Repo          string `json:"repo"`
		MRID          int    `json:"mr_id" jsonschema:"merge request number"`
		Body          string `json:"body" jsonschema:"comment text (required, non-empty)"`
		Path          string `json:"path,omitempty" jsonschema:"file path anchoring a review comment to one diff line"`
		Line          string `json:"line,omitempty" jsonschema:"line anchor for a review comment; 平台 wire 收字符串,原样透传"`
		LineType      string `json:"line_type,omitempty" jsonschema:"diff side the line anchor refers to; 官方文档未列可选值(commit 评论同位字段用 old|new)"`
		ReviewerState string `json:"reviewer_state,omitempty" jsonschema:"reviewer verdict carried on the comment; 官方文档未列可选值,原样透传"`
	}
	add(s, st, "create_mr_note", "Create MR note", "Comment on a merge request, optionally anchoring the comment to one diff line (path + line + line_type) as a review comment.", true, func(ctx context.Context, in createMRNoteIn) (*tencentcode.MRNote, error) {
		if in.Body == "" {
			return nil, oekiterrors.Newf("body is required")
		}
		return tc.CreateMRNote(ctx, in.Owner, in.Repo, in.MRID, tencentcode.CreateMRNoteOptions{
			Body:          in.Body,
			Path:          in.Path,
			Line:          in.Line,
			LineType:      in.LineType,
			ReviewerState: in.ReviewerState,
		})
	})

	add(s, st, "list_mr_notes", "List MR notes", "List one page of a merge request's comments (per_page 1-100, default 30).", false, func(ctx context.Context, in struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		MRID    int    `json:"mr_id" jsonschema:"merge request number"`
		Page    int    `json:"page,omitempty"`
		PerPage int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
	}) ([]*tencentcode.MRNote, error) {
		return tc.ListMRNotes(ctx, in.Owner, in.Repo, in.MRID, pageNum(in.Page), perPage(in.PerPage))
	})

	add(s, st, "get_mr_note", "Get MR note", "Fetch one merge request comment by ID.", false, func(ctx context.Context, in struct {
		Owner  string `json:"owner"`
		Repo   string `json:"repo"`
		MRID   int    `json:"mr_id" jsonschema:"merge request number"`
		NoteID int    `json:"note_id" jsonschema:"comment ID (from list_mr_notes)"`
	}) (*tencentcode.MRNote, error) {
		return tc.GetMRNote(ctx, in.Owner, in.Repo, in.MRID, in.NoteID)
	})

	add(s, st, "update_mr_note", "Update MR note", "Edit a merge request comment's body.", true, func(ctx context.Context, in struct {
		Owner  string `json:"owner"`
		Repo   string `json:"repo"`
		MRID   int    `json:"mr_id" jsonschema:"merge request number"`
		NoteID int    `json:"note_id" jsonschema:"comment ID (from list_mr_notes)"`
		Body   string `json:"body" jsonschema:"replacement comment text (required, non-empty)"`
	}) (*tencentcode.MRNote, error) {
		if in.Body == "" {
			return nil, oekiterrors.Newf("body is required")
		}
		return tc.UpdateMRNote(ctx, in.Owner, in.Repo, in.MRID, in.NoteID,
			tencentcode.UpdateMRNoteOptions{Body: in.Body})
	})

	add(s, st, "create_issue_note", "Create issue note", "Comment on an issue.", true, func(ctx context.Context, in struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		IssueID int    `json:"issue_id" jsonschema:"platform-global issue ID"`
		Body    string `json:"body" jsonschema:"comment text (required, non-empty)"`
	}) (*tencentcode.IssueNote, error) {
		if in.Body == "" {
			return nil, oekiterrors.Newf("body is required")
		}
		return tc.CreateIssueNote(ctx, in.Owner, in.Repo, in.IssueID,
			tencentcode.CreateIssueNoteOptions{Body: in.Body})
	})

	add(s, st, "list_issue_notes", "List issue notes", "List one page of an issue's comments (per_page 1-100, default 30).", false, func(ctx context.Context, in struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		IssueID int    `json:"issue_id" jsonschema:"platform-global issue ID"`
		Page    int    `json:"page,omitempty"`
		PerPage int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
	}) ([]*tencentcode.IssueNote, error) {
		return tc.ListIssueNotes(ctx, in.Owner, in.Repo, in.IssueID, pageNum(in.Page), perPage(in.PerPage))
	})
}

// --- 工蜂 project management (watch / star / fork relation / tag writes / events) ---
//
// 工蜂 project-level management face behind TencentCodeProjectExtras — a
// different interface from TencentCodeExtras, so unlike the family helpers
// above (each re-asserting TencentCodeExtras) the assertion happens once in
// registerProjectManageTools and the family helpers below receive the typed
// receiver. Tag naming: the releases toolset occupies only list_tags (it
// never had create/get/delete tag tools), so this face takes the plain
// create_tag/get_tag/delete_tag names.

// registerProjectManageTools mounts the 工蜂 project-management face: watch
// status, stars, fork-relation management, direct tag writes (ReleaseManager
// only lists tags) and the activity feed. Returns silently when the provider
// does not implement TencentCodeProjectExtras — every other platform never
// sees these tools.
func registerProjectManageTools(s *mcp.Server, st *state) {
	px, ok := st.p.(tencentcode.TencentCodeProjectExtras)
	if !ok {
		return
	}
	registerWatchStarTools(s, st, px)
	registerForkTagEventTools(s, st, px)
}

// registerWatchStarTools mounts the 关注/Star face: the two status reads, the
// watch/unwatch and star/unstar writes and the stargazer list. All four
// writes are RiskWrite: watch/star are personal-preference toggles fully
// reversible by their counterparts (star_project even reports the previous
// state), and neither weakens a constraint nor grants access.
func registerWatchStarTools(s *mcp.Server, st *state, px tencentcode.TencentCodeProjectExtras) {
	add(s, st, "get_watch_status", "Get watch status", "Report whether the authenticated user watches the project (工蜂).", false, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
	}) (map[string]any, error) {
		watching, err := px.GetWatchStatus(ctx, in.Owner, in.Repo)
		if err != nil {
			return nil, err
		}
		return map[string]any{"watching": watching}, nil
	})

	add(s, st, "watch_project", "Watch project", "Make the authenticated user watch the project (工蜂).", true, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
	}) (*tencentcode.WatcherInfo, error) {
		return px.WatchProject(ctx, in.Owner, in.Repo)
	})

	add(s, st, "unwatch_project", "Unwatch project", "Remove the authenticated user's watch on the project (工蜂).", true, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
	}) (map[string]any, error) {
		if err := px.UnwatchProject(ctx, in.Owner, in.Repo); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	add(s, st, "get_star_status", "Get star status", "Report whether the authenticated user starred the project (工蜂).", false, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
	}) (map[string]any, error) {
		starred, err := px.GetStarStatus(ctx, in.Owner, in.Repo)
		if err != nil {
			return nil, err
		}
		return map[string]any{"starred": starred}, nil
	})

	add(s, st, "star_project", "Star project", "Star the project (工蜂); the result reports the previously starred state.", true, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
	}) (map[string]any, error) {
		prev, err := px.StarProject(ctx, in.Owner, in.Repo)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "previously_starred": prev}, nil
	})

	add(s, st, "unstar_project", "Unstar project", "Remove the authenticated user's star from the project (工蜂).", true, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
	}) (map[string]any, error) {
		if err := px.UnstarProject(ctx, in.Owner, in.Repo); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	add(s, st, "list_project_stars", "List project stars", "List the project's stargazers, one page at a time (per_page 1-100, default 30).", false, func(ctx context.Context, in struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		Page    int    `json:"page,omitempty"`
		PerPage int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
	}) ([]*tencentcode.StarInfo, error) {
		return px.ListProjectStars(ctx, in.Owner, in.Repo, pageNum(in.Page), perPage(in.PerPage))
	})
}

// registerForkTagEventTools mounts the fork-relation pair, the direct tag
// write face and the activity feed. Risk split: unlink_fork_relation stays
// RiskWrite — unlink_ is not one of the destructive prefixes, the link is
// bookkeeping metadata (no code/history/tags destroyed, no constraint
// weakened) and link_fork_relation restores the exact prior state with the
// same forked_from_id (same exemption reasoning as cancel_mr_review /
// ensure_branch_protection); delete_tag is a permanent deletion and
// therefore sits in highRiskTools.
func registerForkTagEventTools(s *mcp.Server, st *state, px tencentcode.TencentCodeProjectExtras) {
	add(s, st, "link_fork_relation", "Link fork relation", "Link the project to the platform-global ID of the upstream project it was forked from (工蜂 fork relation). 可由 unlink_fork_relation 对偶撤销.", true, func(ctx context.Context, in struct {
		Owner        string `json:"owner"`
		Repo         string `json:"repo"`
		ForkedFromID int    `json:"forked_from_id" jsonschema:"platform-global numeric ID of the upstream project (> 0)"`
	}) (map[string]any, error) {
		if in.ForkedFromID <= 0 {
			return nil, oekiterrors.Newf("forked_from_id is required and must be > 0")
		}
		if err := px.CreateForkRelation(ctx, in.Owner, in.Repo, in.ForkedFromID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	add(s, st, "unlink_fork_relation", "Unlink fork relation", "Remove the project's fork relation to its upstream (工蜂); reversible — link_fork_relation restores the link with the same forked_from_id.", true, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
	}) (map[string]any, error) {
		if err := px.DeleteForkRelation(ctx, in.Owner, in.Repo); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	add(s, st, "create_tag", "Create project tag", "Create a tag pointing at ref (工蜂 direct tag write, distinct from the releases toolset's release publishing); message 空 = 轻量标签.", true, func(ctx context.Context, in struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		TagName string `json:"tag_name" jsonschema:"tag name to create"`
		Ref     string `json:"ref" jsonschema:"commit sha or branch the tag points at"`
		Message string `json:"message,omitempty" jsonschema:"tag message; empty = lightweight tag"`
	}) (*tencentcode.TagDetail, error) {
		if in.TagName == "" {
			return nil, oekiterrors.Newf("tag_name is required")
		}
		if in.Ref == "" {
			return nil, oekiterrors.Newf("ref is required")
		}
		return px.CreateTag(ctx, in.Owner, in.Repo, tencentcode.CreateTagOptions{
			TagName: in.TagName, Ref: in.Ref, Message: in.Message,
		})
	})

	add(s, st, "get_tag", "Get project tag", "Fetch one tag with its message and target commit (工蜂; the releases toolset's list_tags only lists names).", false, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
		Tag   string `json:"tag" jsonschema:"tag name"`
	}) (*tencentcode.TagDetail, error) {
		return px.GetTag(ctx, in.Owner, in.Repo, in.Tag)
	})

	add(s, st, "delete_tag", "Delete project tag", "Permanently delete a tag from the project (工蜂); irreversible — re-create with create_tag if needed.", true, func(ctx context.Context, in struct {
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
		Tag   string `json:"tag" jsonschema:"tag name"`
	}) (map[string]any, error) {
		if err := px.DeleteTag(ctx, in.Owner, in.Repo, in.Tag); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	add(s, st, "list_project_events", "List project events", "List the project's activity feed, one page at a time (per_page 1-100, default 30).", false, func(ctx context.Context, in struct {
		Owner   string `json:"owner"`
		Repo    string `json:"repo"`
		Page    int    `json:"page,omitempty"`
		PerPage int    `json:"per_page,omitempty" jsonschema:"items per page (1-100); default 30"`
	}) ([]*tencentcode.ProjectEventInfo, error) {
		return px.ListProjectEvents(ctx, in.Owner, in.Repo, tencentcode.ListProjectEventsOptions{
			Page: pageNum(in.Page), PerPage: perPage(in.PerPage),
		})
	})
}
