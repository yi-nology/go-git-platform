package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yi-nology/go-git-platform/adapter/tencentcode"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// fakeTC embeds the nil TencentCodeExtras interface; only what the tools
// touch is real.
type fakeTC struct {
	tencentcode.TencentCodeExtras
	issueSubscribed     bool
	submitEvent         tencentcode.ReviewerEvent
	created             tencentcode.CreateCodeReviewOptions
	userIssuesOpts      tencentcode.ListUserIssuesOptions
	milestonePerPage    int
	memberAdded         tencentcode.ProtectedBranchMemberOptions
	memberUpdated       tencentcode.ProtectedBranchMemberOptions
	memberRemovedID     int
	mrInvitedNumber     int
	mrInvitedOpts       tencentcode.InviteReviewerOptions
	mrRemovedNumber     int
	mrRemovedReviewer   int
	codeInvitedID       int
	codeInvitedOpts     tencentcode.InviteReviewerOptions
	codeRemovedID       int
	codeRemovedReviewer string
}

func (f *fakeTC) ListCodeReviews(ctx context.Context, owner, repo string, opts tencentcode.ListCodeReviewsOptions) ([]*tencentcode.CodeReview, error) {
	return []*tencentcode.CodeReview{{ID: 7, IID: 7, Title: "review one", State: "approving"}}, nil
}

func (f *fakeTC) CreateCodeReview(ctx context.Context, owner, repo string, opts tencentcode.CreateCodeReviewOptions) (*tencentcode.CodeReview, error) {
	f.created = opts
	return &tencentcode.CodeReview{ID: 8, Title: opts.Title}, nil
}

func (f *fakeTC) SubmitCodeReview(ctx context.Context, owner, repo string, reviewID int, opts tencentcode.SubmitReviewOptions) error {
	f.submitEvent = opts.Event
	return nil
}

func (f *fakeTC) ListUserIssues(ctx context.Context, opts tencentcode.ListUserIssuesOptions) ([]*model.Issue, error) {
	f.userIssuesOpts = opts
	return nil, nil
}

func (f *fakeTC) ListMilestoneIssues(ctx context.Context, owner, repo string, milestoneID, page, perPage int) ([]*model.Issue, error) {
	f.milestonePerPage = perPage
	return nil, nil
}

func (f *fakeTC) GetIssueSubscription(ctx context.Context, owner, repo string, issueID int) (bool, error) {
	return f.issueSubscribed, nil
}

func (f *fakeTC) SubscribeIssue(ctx context.Context, owner, repo string, issueID int) error {
	f.issueSubscribed = true
	return nil
}

func (f *fakeTC) UnsubscribeIssue(ctx context.Context, owner, repo string, issueID int) error {
	f.issueSubscribed = false
	return nil
}

func (f *fakeTC) ListProtectedBranchMembers(ctx context.Context, owner, repo, branch string) ([]*tencentcode.ProtectedBranchMember, error) {
	return []*tencentcode.ProtectedBranchMember{{UserID: 42, Username: "dev", Name: "Dev", AccessLevel: 30}}, nil
}

func (f *fakeTC) AddProtectedBranchMember(ctx context.Context, owner, repo, branch string, opts tencentcode.ProtectedBranchMemberOptions) error {
	f.memberAdded = opts
	return nil
}

func (f *fakeTC) UpdateProtectedBranchMember(ctx context.Context, owner, repo, branch string, userID int, opts tencentcode.ProtectedBranchMemberOptions) error {
	f.memberUpdated = opts
	return nil
}

func (f *fakeTC) RemoveProtectedBranchMember(ctx context.Context, owner, repo, branch string, userID int) error {
	f.memberRemovedID = userID
	return nil
}

func (f *fakeTC) InviteMRReviewer(ctx context.Context, owner, repo string, mrNumber int, opts tencentcode.InviteReviewerOptions) error {
	f.mrInvitedNumber = mrNumber
	f.mrInvitedOpts = opts
	return nil
}

func (f *fakeTC) RemoveMRReviewer(ctx context.Context, owner, repo string, mrNumber int, reviewerID int) error {
	f.mrRemovedNumber = mrNumber
	f.mrRemovedReviewer = reviewerID
	return nil
}

func (f *fakeTC) InviteCodeReviewer(ctx context.Context, owner, repo string, reviewID int, opts tencentcode.InviteReviewerOptions) error {
	f.codeInvitedID = reviewID
	f.codeInvitedOpts = opts
	return nil
}

func (f *fakeTC) RemoveCodeReviewer(ctx context.Context, owner, repo string, reviewID int, reviewerID string) error {
	f.codeRemovedID = reviewID
	f.codeRemovedReviewer = reviewerID
	return nil
}

func TestTencentCodeToolsetMounting(t *testing.T) {
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: &fakeTC{}}
	names := listTools(t, connect(t, p, Options{}))

	for _, want := range []string{
		"list_code_reviews", "get_code_review", "create_code_review",
		"submit_code_review", "reopen_code_review",
		"invite_mr_reviewer", "remove_mr_reviewer",
		"invite_code_reviewer", "remove_code_reviewer",
		"list_user_issues", "list_milestone_issues",
		"get_issue_subscription", "set_issue_subscription",
		"get_mr_subscription", "set_mr_subscription",
	} {
		if !names[want] {
			t.Errorf("tool %q not mounted (have %v)", want, names)
		}
	}
}

// TestTencentCodeToolsetSkippedOnOtherPlatforms pins the gate: a provider
// that does not implement TencentCodeExtras mounts none of the tools.
func TestTencentCodeToolsetSkippedOnOtherPlatforms(t *testing.T) {
	names := listTools(t, connect(t, fakeProvider{caps: provider.CapabilitySet{}}, Options{}))
	for _, absent := range []string{"list_code_reviews", "set_issue_subscription", "list_user_issues"} {
		if names[absent] {
			t.Errorf("tool %q mounted without TencentCodeExtras", absent)
		}
	}
}

func TestTencentCodeToolCalls(t *testing.T) {
	ftc := &fakeTC{}
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: ftc}
	sess := connect(t, p, Options{})

	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "list_code_reviews",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "state": "approving", "page": 1, "per_page": 10,
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("list_code_reviews: %v %v", err, res.Content)
	}

	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "submit_code_review",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "review_id": 7, "event": "approve", "summary": "LGTM",
		},
	}); err != nil {
		t.Fatalf("submit_code_review: %v", err)
	}
	if ftc.submitEvent != tencentcode.ReviewEventApprove {
		t.Errorf("submit event = %q, want approve", ftc.submitEvent)
	}

	// Invalid verdict vocabulary fails at the tool boundary with a
	// readable message (IsError outcome, not a protocol error).
	res, err = sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "submit_code_review",
		Arguments: map[string]any{"owner": "o", "repo": "r", "review_id": 7, "event": "lgtm"},
	})
	if err != nil {
		t.Fatalf("protocol error on invalid event: %v", err)
	}
	if !res.IsError {
		t.Fatalf("invalid event must be a tool error, got %v", res.Content)
	}

	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "set_issue_subscription",
		Arguments: map[string]any{"owner": "o", "repo": "r", "issue_id": 9, "subscribed": true},
	}); err != nil {
		t.Fatalf("set_issue_subscription: %v", err)
	}
	if !ftc.issueSubscribed {
		t.Error("SubscribeIssue was not reached")
	}

	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_issue_subscription",
		Arguments: map[string]any{"owner": "o", "repo": "r", "issue_id": 9},
	}); err != nil {
		t.Fatalf("get_issue_subscription: %v", err)
	}
}

func TestTencentCodeReadOnlyDropsMutations(t *testing.T) {
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: &fakeTC{}}
	names := listTools(t, connect(t, p, Options{ReadOnly: true}))
	for _, absent := range []string{"create_code_review", "submit_code_review", "reopen_code_review",
		"set_issue_subscription", "set_mr_subscription"} {
		if names[absent] {
			t.Errorf("mutating tool %q mounted in read-only mode", absent)
		}
	}
	for _, want := range []string{"list_code_reviews", "get_code_review", "list_user_issues",
		"get_issue_subscription", "get_mr_subscription"} {
		if !names[want] {
			t.Errorf("read tool %q missing in read-only mode", want)
		}
	}
}

// TestTencentCodePaginationClamped pins the tool-boundary clamp: the extras
// list calls bypass the adapter's NormalizePageOpts, so the MCP layer must
// apply the same 1-100 bound every other list tool enforces.
func TestTencentCodePaginationClamped(t *testing.T) {
	ftc := &fakeTC{}
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: ftc}
	sess := connect(t, p, Options{})

	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "list_user_issues",
		Arguments: map[string]any{"per_page": 1_000_000, "page": 2},
	}); err != nil {
		t.Fatalf("list_user_issues: %v", err)
	}
	if ftc.userIssuesOpts.PerPage != provider.MaxPerPage {
		t.Fatalf("list_user_issues per_page = %d, want clamp to %d", ftc.userIssuesOpts.PerPage, provider.MaxPerPage)
	}

	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "list_milestone_issues",
		Arguments: map[string]any{"owner": "o", "repo": "r", "milestone_id": 1, "per_page": 9999},
	}); err != nil {
		t.Fatalf("list_milestone_issues: %v", err)
	}
	if ftc.milestonePerPage != provider.MaxPerPage {
		t.Fatalf("list_milestone_issues per_page = %d, want clamp to %d", ftc.milestonePerPage, provider.MaxPerPage)
	}
}

// toolErrorText joins the IsError result's text content.
func toolErrorText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// TestProtectedBranchMemberTools pins the 工蜂 member-management face inside
// the shared protection toolset: per-tool gating on TencentCodeExtras,
// read-only/DenyHighRisk dropping the three writes, and the tool-boundary
// vocabulary checks (user_id > 0, access_level ∈ {20,30,40}).
func TestProtectedBranchMemberTools(t *testing.T) {
	ftc := &fakeTC{}
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: ftc}

	memberTools := []string{
		"list_protected_branch_members", "add_protected_branch_member",
		"update_protected_branch_member", "remove_protected_branch_member",
	}
	names := listTools(t, connect(t, p, Options{}))
	for _, want := range memberTools {
		if !names[want] {
			t.Errorf("tool %q not mounted (have %v)", want, names)
		}
	}

	// Plain fakeProvider has no TencentCodeExtras: none of the four mount.
	plain := listTools(t, connect(t, fakeProvider{caps: provider.CapabilitySet{}}, Options{}))
	for _, absent := range memberTools {
		if plain[absent] {
			t.Errorf("tool %q mounted without TencentCodeExtras", absent)
		}
	}

	sess := connect(t, p, Options{})
	if res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "list_protected_branch_members",
		Arguments: map[string]any{"owner": "o", "repo": "r", "branch": "main"},
	}); err != nil || res.IsError {
		t.Fatalf("list_protected_branch_members: %v %v", err, res.Content)
	}

	if res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "add_protected_branch_member",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "branch": "main", "user_id": 42, "access_level": 30,
		},
	}); err != nil || res.IsError {
		t.Fatalf("add_protected_branch_member: %v %v", err, res.Content)
	}
	if ftc.memberAdded.UserID != 42 || ftc.memberAdded.AccessLevel != 30 {
		t.Errorf("memberAdded = %+v, want user 42 level 30", ftc.memberAdded)
	}

	if res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "update_protected_branch_member",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "branch": "main", "user_id": 42, "access_level": 40,
		},
	}); err != nil || res.IsError {
		t.Fatalf("update_protected_branch_member: %v %v", err, res.Content)
	}
	if ftc.memberUpdated.UserID != 42 || ftc.memberUpdated.AccessLevel != 40 {
		t.Errorf("memberUpdated = %+v, want user 42 level 40", ftc.memberUpdated)
	}

	if res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "remove_protected_branch_member",
		Arguments: map[string]any{"owner": "o", "repo": "r", "branch": "main", "user_id": 42},
	}); err != nil || res.IsError {
		t.Fatalf("remove_protected_branch_member: %v %v", err, res.Content)
	}
	if ftc.memberRemovedID != 42 {
		t.Errorf("memberRemovedID = %d, want 42", ftc.memberRemovedID)
	}
}

// TestProtectedBranchMemberValidation pins the tool-boundary vocabulary:
// unknown access levels and non-positive user IDs are readable tool errors
// (IsError), never protocol errors and never wire round trips.
func TestProtectedBranchMemberValidation(t *testing.T) {
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: &fakeTC{}}
	sess := connect(t, p, Options{})

	cases := []struct {
		name      string
		tool      string
		arguments map[string]any
		wantText  string
	}{
		{
			name:      "access_level outside vocabulary",
			tool:      "add_protected_branch_member",
			arguments: map[string]any{"owner": "o", "repo": "r", "branch": "main", "user_id": 42, "access_level": 50},
			wantText:  "20|30|40",
		},
		{
			name:      "zero access_level is not a valid explicit level",
			tool:      "update_protected_branch_member",
			arguments: map[string]any{"owner": "o", "repo": "r", "branch": "main", "user_id": 42, "access_level": 0},
			wantText:  "20|30|40",
		},
		{
			name:      "non-positive user_id",
			tool:      "remove_protected_branch_member",
			arguments: map[string]any{"owner": "o", "repo": "r", "branch": "main", "user_id": 0},
			wantText:  "user_id",
		},
	}
	for _, tc := range cases {
		res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
			Name: tc.tool, Arguments: tc.arguments,
		})
		if err != nil {
			t.Errorf("%s: protocol error: %v", tc.name, err)
			continue
		}
		if !res.IsError {
			t.Errorf("%s: must be a tool error, got %v", tc.name, res.Content)
			continue
		}
		if text := toolErrorText(res); !strings.Contains(text, tc.wantText) {
			t.Errorf("%s: error text %q does not mention %q", tc.name, text, tc.wantText)
		}
	}
}

// TestProtectedBranchMemberModesPinned pins the two registration-time drops:
// ReadOnly removes the three writes (keeps the read); DenyHighRisk removes
// the same three (they are access-control changes) and keeps the read.
func TestProtectedBranchMemberModesPinned(t *testing.T) {
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: &fakeTC{}}
	writes := []string{"add_protected_branch_member", "update_protected_branch_member", "remove_protected_branch_member"}

	for _, tc := range []struct {
		label string
		opts  Options
	}{
		{label: "ReadOnly", opts: Options{ReadOnly: true}},
		{label: "DenyHighRisk", opts: Options{DenyHighRisk: true}},
	} {
		names := listTools(t, connect(t, p, tc.opts))
		for _, absent := range writes {
			if names[absent] {
				t.Errorf("write tool %q mounted under %s", absent, tc.label)
			}
		}
		if !names["list_protected_branch_members"] {
			t.Errorf("read tool list_protected_branch_members missing under %s", tc.label)
		}
	}
}

// TestReviewerManagementTools pins the invite/remove reviewer pair on both
// the MR review workflow and the native code review: option passthrough
// (comma-separated ids travel verbatim on the code face), the official-docs
// "at least one of reviewer_id / necessary_reviewer_id" rule surfacing as a
// readable tool error that names both parameters, and the remove-side
// reviewer identity checks.
func TestReviewerManagementTools(t *testing.T) {
	ftc := &fakeTC{}
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: ftc}
	sess := connect(t, p, Options{})

	if res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "invite_mr_reviewer",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "mr_id": 5,
			"reviewer_id": "42", "necessary_reviewer_id": "7",
		},
	}); err != nil || res.IsError {
		t.Fatalf("invite_mr_reviewer: %v %v", err, res.Content)
	}
	if ftc.mrInvitedNumber != 5 || ftc.mrInvitedOpts.ReviewerID != "42" || ftc.mrInvitedOpts.NecessaryReviewerID != "7" {
		t.Errorf("InviteMRReviewer got mr=%d opts=%+v, want mr=5 reviewer=42 necessary=7",
			ftc.mrInvitedNumber, ftc.mrInvitedOpts)
	}

	if res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "invite_code_reviewer",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "review_id": 8, "reviewer_id": "42,43",
		},
	}); err != nil || res.IsError {
		t.Fatalf("invite_code_reviewer: %v %v", err, res.Content)
	}
	if ftc.codeInvitedID != 8 || ftc.codeInvitedOpts.ReviewerID != "42,43" {
		t.Errorf("InviteCodeReviewer got review=%d opts=%+v, want review=8 reviewer=42,43",
			ftc.codeInvitedID, ftc.codeInvitedOpts)
	}

	if res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "remove_mr_reviewer",
		Arguments: map[string]any{"owner": "o", "repo": "r", "mr_id": 5, "reviewer_id": 42},
	}); err != nil || res.IsError {
		t.Fatalf("remove_mr_reviewer: %v %v", err, res.Content)
	}
	if ftc.mrRemovedNumber != 5 || ftc.mrRemovedReviewer != 42 {
		t.Errorf("RemoveMRReviewer got mr=%d reviewer=%d, want mr=5 reviewer=42",
			ftc.mrRemovedNumber, ftc.mrRemovedReviewer)
	}

	if res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "remove_code_reviewer",
		Arguments: map[string]any{"owner": "o", "repo": "r", "review_id": 8, "reviewer_id": "42"},
	}); err != nil || res.IsError {
		t.Fatalf("remove_code_reviewer: %v %v", err, res.Content)
	}
	if ftc.codeRemovedID != 8 || ftc.codeRemovedReviewer != "42" {
		t.Errorf("RemoveCodeReviewer got review=%d reviewer=%q, want review=8 reviewer=42",
			ftc.codeRemovedID, ftc.codeRemovedReviewer)
	}

	// Tool-boundary validation: every malformed call is a readable IsError
	// outcome (never a protocol error, never a wire round trip).
	for _, tc := range []struct {
		name     string
		tool     string
		argument map[string]any
		wantText string
	}{
		{
			name:     "mr invite with neither id",
			tool:     "invite_mr_reviewer",
			argument: map[string]any{"owner": "o", "repo": "r", "mr_id": 5},
			wantText: "necessary_reviewer_id",
		},
		{
			name:     "code invite with neither id",
			tool:     "invite_code_reviewer",
			argument: map[string]any{"owner": "o", "repo": "r", "review_id": 8},
			wantText: "necessary_reviewer_id",
		},
		{
			name:     "mr remove with zero reviewer_id",
			tool:     "remove_mr_reviewer",
			argument: map[string]any{"owner": "o", "repo": "r", "mr_id": 5, "reviewer_id": 0},
			wantText: "reviewer_id",
		},
		{
			name:     "code remove with empty reviewer_id",
			tool:     "remove_code_reviewer",
			argument: map[string]any{"owner": "o", "repo": "r", "review_id": 8, "reviewer_id": ""},
			wantText: "reviewer_id",
		},
	} {
		res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
			Name: tc.tool, Arguments: tc.argument,
		})
		if err != nil {
			t.Errorf("%s: protocol error: %v", tc.name, err)
			continue
		}
		if !res.IsError {
			t.Errorf("%s: must be a tool error, got %v", tc.name, res.Content)
			continue
		}
		if text := toolErrorText(res); !strings.Contains(text, tc.wantText) {
			t.Errorf("%s: error text %q does not mention %q", tc.name, text, tc.wantText)
		}
	}
}

// TestReviewerManagementModesPinned pins the risk split: ReadOnly removes
// all four writes; DenyHighRisk removes only the two remove_* tools (they
// revoke review assignments) and keeps the reversible invite_* pair.
func TestReviewerManagementModesPinned(t *testing.T) {
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: &fakeTC{}}

	for _, tc := range []struct {
		label   string
		opts    Options
		absent  []string
		present []string
	}{
		{
			label:  "ReadOnly",
			opts:   Options{ReadOnly: true},
			absent: []string{"invite_mr_reviewer", "remove_mr_reviewer", "invite_code_reviewer", "remove_code_reviewer"},
		},
		{
			label:   "DenyHighRisk",
			opts:    Options{DenyHighRisk: true},
			absent:  []string{"remove_mr_reviewer", "remove_code_reviewer"},
			present: []string{"invite_mr_reviewer", "invite_code_reviewer"},
		},
	} {
		names := listTools(t, connect(t, p, tc.opts))
		for _, absent := range tc.absent {
			if names[absent] {
				t.Errorf("tool %q mounted under %s", absent, tc.label)
			}
		}
		for _, want := range tc.present {
			if !names[want] {
				t.Errorf("tool %q missing under %s", want, tc.label)
			}
		}
	}
}
