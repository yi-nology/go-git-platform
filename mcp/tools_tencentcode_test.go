package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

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
	// repo reads + review gap faces
	rawBytes       []byte
	rawRef         string
	rawPath        string
	blobSHA        string
	treePath       string
	treeRef        string
	treeRecursive  bool
	branchQueried  string
	diffOpts       tencentcode.CommitDiffOptions
	commentPage    int
	commentPerPage int
	commitComment  tencentcode.CreateCommitCommentOptions
	refType        tencentcode.CommitRefType
	updatedID      int
	updateOpts     tencentcode.UpdateCodeReviewOptions
	changedFilesID int
	mrReviewNumber int
	mrSubmitNumber int
	mrSubmit       tencentcode.SubmitReviewOptions
	mrReopened     int
	mrCancelled    int
	// notes face
	mrNoteCreatedID     int
	mrNoteCreateOpts    tencentcode.CreateMRNoteOptions
	mrNoteListID        int
	mrNoteListPage      int
	mrNoteListPer       int
	mrNoteGotMR         int
	mrNoteGotNote       int
	mrNoteUpdatedMR     int
	mrNoteUpdatedNote   int
	mrNoteUpdateOpts    tencentcode.UpdateMRNoteOptions
	issueNoteCreatedID  int
	issueNoteCreateOpts tencentcode.CreateIssueNoteOptions
	issueNoteListID     int
	issueNoteListPage   int
	issueNoteListPer    int
}

func (f *fakeTC) GetRepoTree(ctx context.Context, owner, repo, path, ref string, recursive bool) ([]*tencentcode.TreeEntryNode, error) {
	f.treePath, f.treeRef, f.treeRecursive = path, ref, recursive
	return []*tencentcode.TreeEntryNode{{ID: "e1", Name: "main.go", Type: "blob", Mode: "100644", Path: "main.go"}}, nil
}

func (f *fakeTC) GetRawFile(ctx context.Context, owner, repo, ref, path string) ([]byte, error) {
	f.rawRef, f.rawPath = ref, path
	return f.rawBytes, nil
}

func (f *fakeTC) GetBlob(ctx context.Context, owner, repo, sha string) ([]byte, error) {
	f.blobSHA = sha
	return f.rawBytes, nil
}

func (f *fakeTC) GetCommitRawFile(ctx context.Context, owner, repo, sha, path string) ([]byte, error) {
	return f.rawBytes, nil
}

func (f *fakeTC) GetBranch(ctx context.Context, owner, repo, branch string) (*tencentcode.BranchInfo, error) {
	f.branchQueried = branch
	return &tencentcode.BranchInfo{Name: branch, CommitSHA: "abc123", Protected: true}, nil
}

func (f *fakeTC) GetCommitDiff(ctx context.Context, owner, repo, sha string, opts tencentcode.CommitDiffOptions) ([]*model.ChangedFile, error) {
	f.diffOpts = opts
	return []*model.ChangedFile{{NewPath: "a.go", Additions: 3}}, nil
}

func (f *fakeTC) ListCommitComments(ctx context.Context, owner, repo, sha string, page, perPage int) ([]*tencentcode.CommitComment, error) {
	f.commentPage, f.commentPerPage = page, perPage
	return []*tencentcode.CommitComment{{ID: 1, Body: "hi"}}, nil
}

func (f *fakeTC) CreateCommitComment(ctx context.Context, owner, repo, sha string, opts tencentcode.CreateCommitCommentOptions) (*tencentcode.CommitComment, error) {
	f.commitComment = opts
	return &tencentcode.CommitComment{ID: 2, Body: opts.Note}, nil
}

func (f *fakeTC) GetCommitRefs(ctx context.Context, owner, repo, sha string, refType tencentcode.CommitRefType) (*tencentcode.CommitRefs, error) {
	f.refType = refType
	return &tencentcode.CommitRefs{Branches: []string{"main"}, Tags: []string{"v1"}}, nil
}

func (f *fakeTC) UpdateCodeReview(ctx context.Context, owner, repo string, reviewID int, opts tencentcode.UpdateCodeReviewOptions) (*tencentcode.CodeReview, error) {
	f.updatedID = reviewID
	f.updateOpts = opts
	return &tencentcode.CodeReview{ID: reviewID, Title: opts.Title, Description: opts.Description}, nil
}

func (f *fakeTC) GetCodeReviewChangedFiles(ctx context.Context, owner, repo string, reviewID int) ([]*model.ChangedFile, error) {
	f.changedFilesID = reviewID
	return []*model.ChangedFile{{NewPath: "b.go"}}, nil
}

func (f *fakeTC) GetMRReview(ctx context.Context, owner, repo string, mrNumber int) (*tencentcode.MRReview, error) {
	f.mrReviewNumber = mrNumber
	return &tencentcode.MRReview{IID: mrNumber, State: "approving"}, nil
}

func (f *fakeTC) SubmitMRReview(ctx context.Context, owner, repo string, mrNumber int, opts tencentcode.SubmitReviewOptions) error {
	f.mrSubmitNumber = mrNumber
	f.mrSubmit = opts
	return nil
}

func (f *fakeTC) ReopenMRReview(ctx context.Context, owner, repo string, mrNumber int) error {
	f.mrReopened = mrNumber
	return nil
}

func (f *fakeTC) CancelMRReview(ctx context.Context, owner, repo string, mrNumber int) error {
	f.mrCancelled = mrNumber
	return nil
}

func (f *fakeTC) CreateMRNote(ctx context.Context, owner, repo string, mrIID int, opts tencentcode.CreateMRNoteOptions) (*tencentcode.MRNote, error) {
	f.mrNoteCreatedID = mrIID
	f.mrNoteCreateOpts = opts
	return &tencentcode.MRNote{ID: 11, Body: opts.Body}, nil
}

func (f *fakeTC) ListMRNotes(ctx context.Context, owner, repo string, mrIID int, page, perPage int) ([]*tencentcode.MRNote, error) {
	f.mrNoteListID, f.mrNoteListPage, f.mrNoteListPer = mrIID, page, perPage
	return []*tencentcode.MRNote{{ID: 1, Body: "hi"}}, nil
}

func (f *fakeTC) GetMRNote(ctx context.Context, owner, repo string, mrIID, noteID int) (*tencentcode.MRNote, error) {
	f.mrNoteGotMR, f.mrNoteGotNote = mrIID, noteID
	return &tencentcode.MRNote{ID: noteID, Body: "note"}, nil
}

func (f *fakeTC) UpdateMRNote(ctx context.Context, owner, repo string, mrIID, noteID int, opts tencentcode.UpdateMRNoteOptions) (*tencentcode.MRNote, error) {
	f.mrNoteUpdatedMR, f.mrNoteUpdatedNote = mrIID, noteID
	f.mrNoteUpdateOpts = opts
	return &tencentcode.MRNote{ID: noteID, Body: opts.Body}, nil
}

func (f *fakeTC) CreateIssueNote(ctx context.Context, owner, repo string, issueID int, opts tencentcode.CreateIssueNoteOptions) (*tencentcode.IssueNote, error) {
	f.issueNoteCreatedID = issueID
	f.issueNoteCreateOpts = opts
	return &tencentcode.IssueNote{ID: 12, Body: opts.Body}, nil
}

func (f *fakeTC) ListIssueNotes(ctx context.Context, owner, repo string, issueID int, page, perPage int) ([]*tencentcode.IssueNote, error) {
	f.issueNoteListID, f.issueNoteListPage, f.issueNoteListPer = issueID, page, perPage
	return []*tencentcode.IssueNote{{ID: 2, Body: "yo"}}, nil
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
		// repo reads + review gap faces
		"get_repo_tree", "get_raw_file", "get_blob", "get_commit_raw_file",
		"get_branch", "get_commit_diff", "list_commit_comments",
		"create_commit_comment", "get_commit_refs",
		"update_code_review", "get_code_review_changed_files", "get_mr_review",
		"submit_mr_review", "reopen_mr_review", "cancel_mr_review",
		// notes face
		"create_mr_note", "list_mr_notes", "get_mr_note", "update_mr_note",
		"create_issue_note", "list_issue_notes",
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
	for _, absent := range []string{"list_code_reviews", "set_issue_subscription", "list_user_issues", "create_mr_note"} {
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
		"set_issue_subscription", "set_mr_subscription",
		"create_commit_comment", "update_code_review",
		"submit_mr_review", "reopen_mr_review", "cancel_mr_review",
		"create_mr_note", "update_mr_note", "create_issue_note"} {
		if names[absent] {
			t.Errorf("mutating tool %q mounted in read-only mode", absent)
		}
	}
	for _, want := range []string{"list_code_reviews", "get_code_review", "list_user_issues",
		"get_issue_subscription", "get_mr_subscription",
		"get_repo_tree", "get_raw_file", "get_blob", "get_commit_raw_file",
		"get_branch", "get_commit_diff", "list_commit_comments", "get_commit_refs",
		"get_code_review_changed_files", "get_mr_review",
		"list_mr_notes", "get_mr_note", "list_issue_notes"} {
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

// blobResultText decodes a raw-content tool's structured output.
func blobResultText(t *testing.T, res *mcp.CallToolResult) tcBlobOut {
	t.Helper()
	var out tcBlobOut
	if err := json.Unmarshal([]byte(toolErrorText(res)), &out); err != nil {
		t.Fatalf("result is not tcBlobOut JSON: %v (%v)", err, res.Content)
	}
	return out
}

// TestTencentCodeRepoReadTools pins the repo-read face: tree query
// passthrough, branch identity, commit-diff options, the comment pagination
// clamp, and the get_commit_refs vocabulary gate (invalid ref_type is a
// readable tool error, never a wire round trip).
func TestTencentCodeRepoReadTools(t *testing.T) {
	ftc := &fakeTC{}
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: ftc}
	sess := connect(t, p, Options{})
	ctx := context.Background()

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_repo_tree",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "path": "cmd", "ref": "dev", "recursive": true,
		},
	}); err != nil || res.IsError {
		t.Fatalf("get_repo_tree: %v %v", err, res.Content)
	}
	if ftc.treePath != "cmd" || ftc.treeRef != "dev" || !ftc.treeRecursive {
		t.Errorf("GetRepoTree got path=%q ref=%q recursive=%v, want cmd/dev/true",
			ftc.treePath, ftc.treeRef, ftc.treeRecursive)
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_branch",
		Arguments: map[string]any{"owner": "o", "repo": "r", "branch": "main"},
	}); err != nil || res.IsError {
		t.Fatalf("get_branch: %v %v", err, res.Content)
	}
	if ftc.branchQueried != "main" {
		t.Errorf("GetBranch got branch=%q, want main", ftc.branchQueried)
	}

	if _, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_commit_diff",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "sha": "abc", "path": "a.go", "ignore_whitespace": true,
		},
	}); err != nil {
		t.Fatalf("get_commit_diff: %v", err)
	}
	if ftc.diffOpts.Path != "a.go" || !ftc.diffOpts.IgnoreWhiteSpace {
		t.Errorf("GetCommitDiff got opts=%+v, want path=a.go ignore_whitespace=true", ftc.diffOpts)
	}

	if _, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "list_commit_comments",
		Arguments: map[string]any{"owner": "o", "repo": "r", "sha": "abc", "page": 2, "per_page": 1000},
	}); err != nil {
		t.Fatalf("list_commit_comments: %v", err)
	}
	if ftc.commentPage != 2 || ftc.commentPerPage != provider.MaxPerPage {
		t.Errorf("ListCommitComments got page=%d per_page=%d, want page=2 per_page=%d",
			ftc.commentPage, ftc.commentPerPage, provider.MaxPerPage)
	}

	if _, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_commit_refs",
		Arguments: map[string]any{"owner": "o", "repo": "r", "sha": "abc", "ref_type": "tag"},
	}); err != nil {
		t.Fatalf("get_commit_refs: %v", err)
	}
	if ftc.refType != tencentcode.CommitRefTag {
		t.Errorf("GetCommitRefs got ref_type=%q, want tag", ftc.refType)
	}

	res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_commit_refs",
		Arguments: map[string]any{"owner": "o", "repo": "r", "sha": "abc", "ref_type": "zzz"},
	})
	if err != nil {
		t.Fatalf("protocol error on invalid ref_type: %v", err)
	}
	if !res.IsError {
		t.Fatalf("invalid ref_type must be a tool error, got %v", res.Content)
	}
	if text := toolErrorText(res); !strings.Contains(text, "all|branch|tag") {
		t.Errorf("ref_type error text %q does not name the vocabulary", text)
	}
}

// TestTencentCodeBlobTruncationGuard pins the 64KiB cap shared by the three
// raw-content tools: over-budget payloads are cut with the explicit marker
// (bytes past the cap must not leak) and stay at cap+marker length; within-
// budget payloads pass through byte-identical with no marker.
func TestTencentCodeBlobTruncationGuard(t *testing.T) {
	ftc := &fakeTC{}
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: ftc}
	sess := connect(t, p, Options{})
	ctx := context.Background()

	// 70,000 bytes with a sentinel placed right past the 64KiB cutoff.
	ftc.rawBytes = make([]byte, 70000)
	for i := range ftc.rawBytes {
		ftc.rawBytes[i] = byte('A' + i%26)
	}
	copy(ftc.rawBytes[maxToolBlobBytes:], "SENTINEL_BEYOND_CUTOFF")

	marker := fmt.Sprintf("\n\n...[truncated at %d bytes, total %d]", maxToolBlobBytes, len(ftc.rawBytes))
	cases := []struct {
		name string
		args map[string]any
	}{
		{
			name: "get_raw_file",
			args: map[string]any{"owner": "o", "repo": "r", "ref": "dev", "path": "big.bin"},
		},
		{
			name: "get_blob",
			args: map[string]any{"owner": "o", "repo": "r", "sha": "abc"},
		},
		{
			name: "get_commit_raw_file",
			args: map[string]any{"owner": "o", "repo": "r", "sha": "abc", "path": "big.bin"},
		},
	}
	for _, c := range cases {
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{
			Name:      c.name,
			Arguments: c.args,
		})
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %v", c.name, err, res.Content)
		}
		out := blobResultText(t, res)
		if !strings.HasSuffix(out.Content, marker) {
			t.Errorf("%s: content does not end with truncation marker %q", c.name, marker)
		}
		if strings.Contains(out.Content, "SENTINEL_BEYOND_CUTOFF") {
			t.Errorf("%s: bytes past the cap leaked into the output", c.name)
		}
		if len(out.Content) != maxToolBlobBytes+len(marker) {
			t.Errorf("%s: content length = %d, want cap+marker = %d",
				c.name, len(out.Content), maxToolBlobBytes+len(marker))
		}
	}

	// Within budget: byte-identical passthrough, no marker.
	ftc.rawBytes = []byte("hello raw world")
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_raw_file",
		Arguments: map[string]any{"owner": "o", "repo": "r", "ref": "dev", "path": "small.txt"},
	})
	if err != nil || res.IsError {
		t.Fatalf("get_raw_file small: %v %v", err, res.Content)
	}
	out := blobResultText(t, res)
	if out.Content != "hello raw world" {
		t.Errorf("small content = %q, want byte-identical passthrough", out.Content)
	}
	if ftc.rawRef != "dev" || ftc.rawPath != "small.txt" {
		t.Errorf("GetRawFile got ref=%q path=%q, want dev/small.txt", ftc.rawRef, ftc.rawPath)
	}
}

// TestTencentCodeBlobTruncationRuneBoundary pins issue #281: the 64KiB cut
// used to slice raw bytes, splitting a multi-byte CJK/emoji rune that
// straddles the cutoff and leaking invalid UTF-8 (U+FFFD after JSON) into the
// model-facing content. The prefix must stay within the byte budget AND be
// valid UTF-8, both at the helper and through the tool surface.
func TestTencentCodeBlobTruncationRuneBoundary(t *testing.T) {
	markerOf := func(total int) string {
		return fmt.Sprintf("\n\n...[truncated at %d bytes, total %d]", maxToolBlobBytes, total)
	}

	// 40000 * "你" (3 bytes) = 120000 bytes; 65536 % 3 = 1, so the raw cutoff
	// lands inside a rune.
	ftc := &fakeTC{rawBytes: bytes.Repeat([]byte("你"), 40000)}
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: ftc}
	sess := connect(t, p, Options{})
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_raw_file",
		Arguments: map[string]any{"owner": "o", "repo": "r", "ref": "dev", "path": "cjk.txt"},
	})
	if err != nil || res.IsError {
		t.Fatalf("get_raw_file CJK: %v %v", err, res.Content)
	}
	out := blobResultText(t, res)
	marker := markerOf(len(ftc.rawBytes))
	if !strings.HasSuffix(out.Content, marker) {
		t.Fatalf("CJK content does not end with truncation marker %q", marker)
	}
	prefix := strings.TrimSuffix(out.Content, marker)
	if len(prefix) > maxToolBlobBytes {
		t.Errorf("CJK prefix length = %d, want <= %d", len(prefix), maxToolBlobBytes)
	}
	if !utf8.ValidString(prefix) {
		t.Error("CJK prefix is not valid UTF-8 (rune split at the 64KiB cutoff)")
	}
	if strings.ContainsRune(prefix, utf8.RuneError) {
		t.Error("CJK prefix contains U+FFFD (corrupted boundary character)")
	}

	// 4-byte emoji with a 1-byte prefix: runes start at 1+4k, so 65536 is a
	// continuation byte and the cut must walk back to the rune start.
	emoji := append([]byte("a"), bytes.Repeat([]byte("😀"), 20000)...)
	got := truncateBlob(emoji)
	emojiMarker := markerOf(len(emoji))
	if !strings.HasSuffix(got, emojiMarker) {
		t.Fatalf("emoji content does not end with truncation marker %q", emojiMarker)
	}
	emojiPrefix := strings.TrimSuffix(got, emojiMarker)
	if len(emojiPrefix) > maxToolBlobBytes || !utf8.ValidString(emojiPrefix) {
		t.Errorf("emoji prefix len=%d valid_utf8=%v, want <= %d and valid UTF-8",
			len(emojiPrefix), utf8.ValidString(emojiPrefix), maxToolBlobBytes)
	}

	// Within-budget multi-byte payloads still pass through byte-identical.
	if got, want := truncateBlob([]byte("你好, 世界")), "你好, 世界"; got != want {
		t.Errorf("within-budget multi-byte payload = %q, want %q", got, want)
	}
}

// TestTencentCodeCommitCommentPassthrough pins the note/path/line/line_type
// mapping onto CreateCommitCommentOptions at the tool boundary.
func TestTencentCodeCommitCommentPassthrough(t *testing.T) {
	ftc := &fakeTC{}
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: ftc}
	sess := connect(t, p, Options{})

	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "create_commit_comment",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "sha": "abc",
			"note": "looks wrong", "path": "a.go", "line": 12, "line_type": "new",
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("create_commit_comment: %v %v", err, res.Content)
	}
	want := tencentcode.CreateCommitCommentOptions{Note: "looks wrong", Path: "a.go", Line: 12, LineType: "new"}
	if ftc.commitComment != want {
		t.Errorf("CreateCommitComment got opts=%+v, want %+v", ftc.commitComment, want)
	}
}

// TestTencentCodeMRReviewGapTools pins the review-gap face: code review
// update passthrough, changed-files read, the MR review get/submit/reopen/
// cancel quartet with recorded identities, and the submit_mr_review event
// vocabulary boundary (same word list as submit_code_review).
func TestTencentCodeMRReviewGapTools(t *testing.T) {
	ftc := &fakeTC{}
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: ftc}
	sess := connect(t, p, Options{})
	ctx := context.Background()

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "update_code_review",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "review_id": 9, "title": "T2", "description": "D2",
		},
	}); err != nil || res.IsError {
		t.Fatalf("update_code_review: %v %v", err, res.Content)
	}
	if ftc.updatedID != 9 || ftc.updateOpts.Title != "T2" || ftc.updateOpts.Description != "D2" {
		t.Errorf("UpdateCodeReview got id=%d opts=%+v, want id=9 title=T2 description=D2",
			ftc.updatedID, ftc.updateOpts)
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_code_review_changed_files",
		Arguments: map[string]any{"owner": "o", "repo": "r", "review_id": 9},
	}); err != nil || res.IsError {
		t.Fatalf("get_code_review_changed_files: %v %v", err, res.Content)
	}
	if ftc.changedFilesID != 9 {
		t.Errorf("GetCodeReviewChangedFiles got review=%d, want 9", ftc.changedFilesID)
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_mr_review",
		Arguments: map[string]any{"owner": "o", "repo": "r", "mr_id": 5},
	}); err != nil || res.IsError {
		t.Fatalf("get_mr_review: %v %v", err, res.Content)
	}
	if ftc.mrReviewNumber != 5 {
		t.Errorf("GetMRReview got mr=%d, want 5", ftc.mrReviewNumber)
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "submit_mr_review",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "mr_id": 5, "event": "require_change", "summary": "fix pls",
		},
	}); err != nil || res.IsError {
		t.Fatalf("submit_mr_review: %v %v", err, res.Content)
	}
	if ftc.mrSubmitNumber != 5 || ftc.mrSubmit.Event != tencentcode.ReviewEventRequireChange || ftc.mrSubmit.Summary != "fix pls" {
		t.Errorf("SubmitMRReview got mr=%d opts=%+v, want mr=5 require_change/fix pls",
			ftc.mrSubmitNumber, ftc.mrSubmit)
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "reopen_mr_review",
		Arguments: map[string]any{"owner": "o", "repo": "r", "mr_id": 6},
	}); err != nil || res.IsError {
		t.Fatalf("reopen_mr_review: %v %v", err, res.Content)
	}
	if ftc.mrReopened != 6 {
		t.Errorf("ReopenMRReview got mr=%d, want 6", ftc.mrReopened)
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "cancel_mr_review",
		Arguments: map[string]any{"owner": "o", "repo": "r", "mr_id": 7},
	}); err != nil || res.IsError {
		t.Fatalf("cancel_mr_review: %v %v", err, res.Content)
	}
	if ftc.mrCancelled != 7 {
		t.Errorf("CancelMRReview got mr=%d, want 7", ftc.mrCancelled)
	}

	// Invalid verdict vocabulary fails at the tool boundary with a readable
	// message (IsError outcome, not a protocol error, no wire round trip).
	before := ftc.mrSubmitNumber
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "submit_mr_review",
		Arguments: map[string]any{"owner": "o", "repo": "r", "mr_id": 5, "event": "lgtm"},
	})
	if err != nil {
		t.Fatalf("protocol error on invalid event: %v", err)
	}
	if !res.IsError {
		t.Fatalf("invalid event must be a tool error, got %v", res.Content)
	}
	if text := toolErrorText(res); !strings.Contains(text, "approve|comment|require_change|deny") {
		t.Errorf("event error text %q does not name the vocabulary", text)
	}
	if ftc.mrSubmitNumber != before {
		t.Errorf("invalid event reached the backend (mr=%d)", ftc.mrSubmitNumber)
	}
}

// TestTencentCodeNoteTools pins the MR/issue comment face: create_mr_note's
// optional anchor fields pass through onto CreateMRNoteOptions only when
// non-empty, the two list tools clamp pagination at the tool boundary,
// get/update carry the note identity verbatim, create_issue_note maps body
// 1:1, and an empty body fails locally as a readable IsError outcome on all
// three write tools (never a protocol error, never a wire round trip).
func TestTencentCodeNoteTools(t *testing.T) {
	ftc := &fakeTC{}
	p := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: ftc}
	sess := connect(t, p, Options{})
	ctx := context.Background()

	// create_mr_note: full optional-field passthrough.
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "create_mr_note",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "mr_id": 5, "body": "LGTM except line 12",
			"path": "a.go", "line": "12", "line_type": "new", "reviewer_state": "approving",
		},
	}); err != nil || res.IsError {
		t.Fatalf("create_mr_note: %v %v", err, res.Content)
	}
	want := tencentcode.CreateMRNoteOptions{
		Body: "LGTM except line 12", Path: "a.go", Line: "12",
		LineType: "new", ReviewerState: "approving",
	}
	if ftc.mrNoteCreatedID != 5 || ftc.mrNoteCreateOpts != want {
		t.Errorf("CreateMRNote got mr=%d opts=%+v, want mr=5 %+v", ftc.mrNoteCreatedID, ftc.mrNoteCreateOpts, want)
	}

	// Optional fields omitted: they must not leak into the options as
	// non-empty strings (the adapter only forwards non-empty fields).
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "create_mr_note",
		Arguments: map[string]any{"owner": "o", "repo": "r", "mr_id": 5, "body": "general comment"},
	}); err != nil || res.IsError {
		t.Fatalf("create_mr_note plain: %v %v", err, res.Content)
	}
	plain := tencentcode.CreateMRNoteOptions{Body: "general comment"}
	if ftc.mrNoteCreateOpts != plain {
		t.Errorf("CreateMRNote plain got opts=%+v, want %+v", ftc.mrNoteCreateOpts, plain)
	}

	// list_mr_notes: identity + pagination clamp (page 0 → 1, per_page 1000 → MaxPerPage).
	if _, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "list_mr_notes",
		Arguments: map[string]any{"owner": "o", "repo": "r", "mr_id": 5, "page": 3, "per_page": 1000},
	}); err != nil {
		t.Fatalf("list_mr_notes: %v", err)
	}
	if ftc.mrNoteListID != 5 || ftc.mrNoteListPage != 3 || ftc.mrNoteListPer != provider.MaxPerPage {
		t.Errorf("ListMRNotes got mr=%d page=%d per_page=%d, want mr=5 page=3 per_page=%d",
			ftc.mrNoteListID, ftc.mrNoteListPage, ftc.mrNoteListPer, provider.MaxPerPage)
	}

	// get_mr_note: identity verbatim.
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_mr_note",
		Arguments: map[string]any{"owner": "o", "repo": "r", "mr_id": 5, "note_id": 77},
	}); err != nil || res.IsError {
		t.Fatalf("get_mr_note: %v %v", err, res.Content)
	}
	if ftc.mrNoteGotMR != 5 || ftc.mrNoteGotNote != 77 {
		t.Errorf("GetMRNote got mr=%d note=%d, want mr=5 note=77", ftc.mrNoteGotMR, ftc.mrNoteGotNote)
	}

	// update_mr_note: body + identity.
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "update_mr_note",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "mr_id": 5, "note_id": 77, "body": "revised: also line 13",
		},
	}); err != nil || res.IsError {
		t.Fatalf("update_mr_note: %v %v", err, res.Content)
	}
	if ftc.mrNoteUpdatedMR != 5 || ftc.mrNoteUpdatedNote != 77 || ftc.mrNoteUpdateOpts.Body != "revised: also line 13" {
		t.Errorf("UpdateMRNote got mr=%d note=%d opts=%+v, want mr=5 note=77 body=revised",
			ftc.mrNoteUpdatedMR, ftc.mrNoteUpdatedNote, ftc.mrNoteUpdateOpts)
	}

	// create_issue_note: body 1:1.
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "create_issue_note",
		Arguments: map[string]any{"owner": "o", "repo": "r", "issue_id": 9, "body": "reproduced on v2"},
	}); err != nil || res.IsError {
		t.Fatalf("create_issue_note: %v %v", err, res.Content)
	}
	if ftc.issueNoteCreatedID != 9 || ftc.issueNoteCreateOpts.Body != "reproduced on v2" {
		t.Errorf("CreateIssueNote got issue=%d opts=%+v, want issue=9 body set",
			ftc.issueNoteCreatedID, ftc.issueNoteCreateOpts)
	}

	// list_issue_notes: identity + clamp (omitted page → 1, omitted per_page → default 30).
	if _, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "list_issue_notes",
		Arguments: map[string]any{"owner": "o", "repo": "r", "issue_id": 9},
	}); err != nil {
		t.Fatalf("list_issue_notes: %v", err)
	}
	if ftc.issueNoteListID != 9 || ftc.issueNoteListPage != 1 || ftc.issueNoteListPer != 30 {
		t.Errorf("ListIssueNotes got issue=%d page=%d per_page=%d, want issue=9 page=1 per_page=30",
			ftc.issueNoteListID, ftc.issueNoteListPage, ftc.issueNoteListPer)
	}

	// Empty body: readable IsError outcome on all three write tools, with no
	// wire round trip — each failing call carries a fresh identity, so the
	// recorded counters must stay at their earlier successful values.
	for _, tc := range []struct {
		name    string
		tool    string
		untouch int
		touched *int
		args    map[string]any
	}{
		{
			name:    "create_mr_note empty body",
			tool:    "create_mr_note",
			untouch: 5, // from the successful create above
			touched: &ftc.mrNoteCreatedID,
			args:    map[string]any{"owner": "o", "repo": "r", "mr_id": 50, "body": ""},
		},
		{
			name:    "update_mr_note empty body",
			tool:    "update_mr_note",
			untouch: 5,
			touched: &ftc.mrNoteUpdatedMR,
			args:    map[string]any{"owner": "o", "repo": "r", "mr_id": 50, "note_id": 770, "body": ""},
		},
		{
			name:    "create_issue_note empty body",
			tool:    "create_issue_note",
			untouch: 9,
			touched: &ftc.issueNoteCreatedID,
			args:    map[string]any{"owner": "o", "repo": "r", "issue_id": 90, "body": ""},
		},
	} {
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		if err != nil {
			t.Errorf("%s: protocol error: %v", tc.name, err)
			continue
		}
		if !res.IsError {
			t.Errorf("%s: must be a tool error, got %v", tc.name, res.Content)
			continue
		}
		if text := toolErrorText(res); !strings.Contains(text, "body is required") {
			t.Errorf("%s: error text %q does not name the rule", tc.name, text)
		}
		if *tc.touched != tc.untouch {
			t.Errorf("%s: reached the backend (counter = %d, want %d)", tc.name, *tc.touched, tc.untouch)
		}
	}
}

// fakeProjectExtras embeds the nil TencentCodeProjectExtras interface; only
// what the tools touch is real.
type fakeProjectExtras struct {
	tencentcode.TencentCodeProjectExtras
	watchQueried bool
	watchStatus  bool
	watched      bool
	unwatched    bool
	starQueried  bool
	starStatus   bool
	starPrev     bool
	unstarred    bool
	starsPage    int
	starsPer     int
	forkLinkedID int
	forkUnlinked bool
	tagCreated   tencentcode.CreateTagOptions
	tagQueried   string
	tagDeleted   string
	eventsOpts   tencentcode.ListProjectEventsOptions
}

func (f *fakeProjectExtras) GetWatchStatus(ctx context.Context, owner, repo string) (bool, error) {
	f.watchQueried = true
	return f.watchStatus, nil
}

func (f *fakeProjectExtras) WatchProject(ctx context.Context, owner, repo string) (*tencentcode.WatcherInfo, error) {
	f.watched = true
	return &tencentcode.WatcherInfo{Username: "dev", Name: "Dev"}, nil
}

func (f *fakeProjectExtras) UnwatchProject(ctx context.Context, owner, repo string) error {
	f.unwatched = true
	return nil
}

func (f *fakeProjectExtras) GetStarStatus(ctx context.Context, owner, repo string) (bool, error) {
	f.starQueried = true
	return f.starStatus, nil
}

func (f *fakeProjectExtras) StarProject(ctx context.Context, owner, repo string) (bool, error) {
	return f.starPrev, nil
}

func (f *fakeProjectExtras) UnstarProject(ctx context.Context, owner, repo string) error {
	f.unstarred = true
	return nil
}

func (f *fakeProjectExtras) ListProjectStars(ctx context.Context, owner, repo string, page, perPage int) ([]*tencentcode.StarInfo, error) {
	f.starsPage, f.starsPer = page, perPage
	return []*tencentcode.StarInfo{{Username: "a"}, {Username: "b"}}, nil
}

func (f *fakeProjectExtras) CreateForkRelation(ctx context.Context, owner, repo string, forkedFromID int) error {
	f.forkLinkedID = forkedFromID
	return nil
}

func (f *fakeProjectExtras) DeleteForkRelation(ctx context.Context, owner, repo string) error {
	f.forkUnlinked = true
	return nil
}

func (f *fakeProjectExtras) CreateTag(ctx context.Context, owner, repo string, opts tencentcode.CreateTagOptions) (*tencentcode.TagDetail, error) {
	f.tagCreated = opts
	return &tencentcode.TagDetail{Name: opts.TagName, CommitSHA: "abc123"}, nil
}

func (f *fakeProjectExtras) GetTag(ctx context.Context, owner, repo, tag string) (*tencentcode.TagDetail, error) {
	f.tagQueried = tag
	return &tencentcode.TagDetail{Name: tag, Message: "release v1", CommitSHA: "abc123"}, nil
}

func (f *fakeProjectExtras) DeleteTag(ctx context.Context, owner, repo, tag string) error {
	f.tagDeleted = tag
	return nil
}

func (f *fakeProjectExtras) ListProjectEvents(ctx context.Context, owner, repo string, opts tencentcode.ListProjectEventsOptions) ([]*tencentcode.ProjectEventInfo, error) {
	f.eventsOpts = opts
	return []*tencentcode.ProjectEventInfo{{ActionName: "pushed", AuthorUsername: "dev"}}, nil
}

// projectManageTools is the 13-tool 工蜂 project-management face mounted by
// registerProjectManageTools behind TencentCodeProjectExtras.
var projectManageTools = []string{
	"get_watch_status", "watch_project", "unwatch_project",
	"get_star_status", "star_project", "unstar_project", "list_project_stars",
	"link_fork_relation", "unlink_fork_relation",
	"create_tag", "get_tag", "delete_tag",
	"list_project_events",
}

// projectManageWrites is the RiskWrite subset; the five reads stay mounted
// in every mode.
var projectManageWrites = []string{
	"watch_project", "unwatch_project",
	"star_project", "unstar_project",
	"link_fork_relation", "unlink_fork_relation",
	"create_tag", "delete_tag",
}

// TestProjectManageToolsMounting pins the gate and the full 13-tool face: a
// provider implementing TencentCodeProjectExtras on top of TencentCodeExtras
// mounts all thirteen; TencentCodeExtras alone (the base face) mounts none of
// them — the two extras interfaces are gated independently.
func TestProjectManageToolsMounting(t *testing.T) {
	p := struct {
		*fakeTC
		*fakeProjectExtras
		fakeProvider
	}{fakeTC: &fakeTC{}, fakeProjectExtras: &fakeProjectExtras{}}
	names := listTools(t, connect(t, p, Options{}))
	for _, want := range projectManageTools {
		if !names[want] {
			t.Errorf("tool %q not mounted (have %v)", want, names)
		}
	}

	baseOnly := struct {
		*fakeTC
		fakeProvider
	}{fakeTC: &fakeTC{}}
	names = listTools(t, connect(t, baseOnly, Options{}))
	if !names["list_code_reviews"] {
		t.Error("base tencentcode face missing (sanity)")
	}
	for _, absent := range projectManageTools {
		if names[absent] {
			t.Errorf("tool %q mounted without TencentCodeProjectExtras", absent)
		}
	}
}

// TestProjectManageModesPinned pins the risk split of the face: ReadOnly
// drops all eight writes and keeps the five reads; DenyHighRisk drops only
// delete_tag (the face's one permanent deletion, a highRiskTools entry) and
// keeps every other write — unlink_fork_relation stays mounted because the
// link is reversible by link_fork_relation.
func TestProjectManageModesPinned(t *testing.T) {
	p := struct {
		*fakeTC
		*fakeProjectExtras
		fakeProvider
	}{fakeTC: &fakeTC{}, fakeProjectExtras: &fakeProjectExtras{}}
	reads := []string{"get_watch_status", "get_star_status", "list_project_stars", "get_tag", "list_project_events"}

	for _, tc := range []struct {
		label   string
		opts    Options
		absent  []string
		present []string
	}{
		{label: "ReadOnly", opts: Options{ReadOnly: true}, absent: projectManageWrites, present: reads},
		{label: "DenyHighRisk", opts: Options{DenyHighRisk: true}, absent: []string{"delete_tag"},
			present: append(append([]string{}, reads...),
				"watch_project", "unwatch_project", "star_project", "unstar_project",
				"link_fork_relation", "unlink_fork_relation", "create_tag")},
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

// TestProjectManageToolCalls pins the option passthrough and the
// tool-boundary validation of the project-management face: watch/star status
// reads and writes, the star previous-state passthrough, the pagination
// clamp on both list tools, the forked_from_id > 0 rule (malformed calls are
// readable IsError outcomes with no wire round trip), the create_tag option
// mapping and the tag identity carried by get/delete.
func TestProjectManageToolCalls(t *testing.T) {
	fpx := &fakeProjectExtras{starPrev: true}
	p := struct {
		*fakeTC
		*fakeProjectExtras
		fakeProvider
	}{fakeTC: &fakeTC{}, fakeProjectExtras: fpx}
	sess := connect(t, p, Options{})
	ctx := context.Background()

	// Watch face: status read reached, watch/unwrite writes reached.
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_watch_status",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	}); err != nil || res.IsError {
		t.Fatalf("get_watch_status: %v %v", err, res.Content)
	}
	if !fpx.watchQueried {
		t.Error("GetWatchStatus was not reached")
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "watch_project",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	}); err != nil || res.IsError {
		t.Fatalf("watch_project: %v %v", err, res.Content)
	}
	if !fpx.watched {
		t.Error("WatchProject was not reached")
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "unwatch_project",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	}); err != nil || res.IsError {
		t.Fatalf("unwatch_project: %v %v", err, res.Content)
	}
	if !fpx.unwatched {
		t.Error("UnwatchProject was not reached")
	}

	// Star face: status read, star write reporting the previous state,
	// unstar write.
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_star_status",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	}); err != nil || res.IsError {
		t.Fatalf("get_star_status: %v %v", err, res.Content)
	}
	if !fpx.starQueried {
		t.Error("GetStarStatus was not reached")
	}

	res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "star_project",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	})
	if err != nil || res.IsError {
		t.Fatalf("star_project: %v %v", err, res.Content)
	}
	var starOut map[string]any
	if err := json.Unmarshal([]byte(toolErrorText(res)), &starOut); err != nil {
		t.Fatalf("star_project output is not JSON: %v (%v)", err, res.Content)
	}
	if starOut["previously_starred"] != true {
		t.Errorf("star_project previously_starred = %v, want true (fake starPrev)", starOut["previously_starred"])
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "unstar_project",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	}); err != nil || res.IsError {
		t.Fatalf("unstar_project: %v %v", err, res.Content)
	}
	if !fpx.unstarred {
		t.Error("UnstarProject was not reached")
	}

	// Both list tools clamp pagination at the tool boundary: explicit
	// per_page 1000 → MaxPerPage, omitted page → 1, omitted per_page → 30.
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "list_project_stars",
		Arguments: map[string]any{"owner": "o", "repo": "r", "page": 2, "per_page": 1000},
	}); err != nil || res.IsError {
		t.Fatalf("list_project_stars: %v %v", err, res.Content)
	}
	if fpx.starsPage != 2 || fpx.starsPer != provider.MaxPerPage {
		t.Errorf("ListProjectStars got page=%d per_page=%d, want page=2 per_page=%d",
			fpx.starsPage, fpx.starsPer, provider.MaxPerPage)
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "list_project_events",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	}); err != nil || res.IsError {
		t.Fatalf("list_project_events: %v %v", err, res.Content)
	}
	if fpx.eventsOpts.Page != 1 || fpx.eventsOpts.PerPage != 30 {
		t.Errorf("ListProjectEvents got opts=%+v, want page=1 per_page=30", fpx.eventsOpts)
	}

	// Fork relation: link records the upstream ID, malformed forked_from_id
	// is a readable IsError outcome with no wire round trip, unlink reached.
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "link_fork_relation",
		Arguments: map[string]any{"owner": "o", "repo": "r", "forked_from_id": 123},
	}); err != nil || res.IsError {
		t.Fatalf("link_fork_relation: %v %v", err, res.Content)
	}
	if fpx.forkLinkedID != 123 {
		t.Errorf("CreateForkRelation got forked_from_id=%d, want 123", fpx.forkLinkedID)
	}

	res, err = sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "link_fork_relation",
		Arguments: map[string]any{"owner": "o", "repo": "r", "forked_from_id": 0},
	})
	if err != nil {
		t.Fatalf("protocol error on zero forked_from_id: %v", err)
	}
	if !res.IsError {
		t.Fatalf("zero forked_from_id must be a tool error, got %v", res.Content)
	}
	if text := toolErrorText(res); !strings.Contains(text, "forked_from_id") {
		t.Errorf("forked_from_id error text %q does not name the parameter", text)
	}
	if fpx.forkLinkedID != 123 {
		t.Errorf("malformed link reached the backend (forked_from_id=%d)", fpx.forkLinkedID)
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "unlink_fork_relation",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	}); err != nil || res.IsError {
		t.Fatalf("unlink_fork_relation: %v %v", err, res.Content)
	}
	if !fpx.forkUnlinked {
		t.Error("DeleteForkRelation was not reached")
	}

	// create_tag: full option passthrough, then the lightweight form (message
	// omitted must not leak a non-empty Message), then the two required-field
	// guards as readable IsError outcomes.
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "create_tag",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "tag_name": "v1.0", "ref": "main", "message": "release v1",
		},
	}); err != nil || res.IsError {
		t.Fatalf("create_tag: %v %v", err, res.Content)
	}
	wantTag := tencentcode.CreateTagOptions{TagName: "v1.0", Ref: "main", Message: "release v1"}
	if fpx.tagCreated != wantTag {
		t.Errorf("CreateTag got opts=%+v, want %+v", fpx.tagCreated, wantTag)
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "create_tag",
		Arguments: map[string]any{"owner": "o", "repo": "r", "tag_name": "v1.1", "ref": "main"},
	}); err != nil || res.IsError {
		t.Fatalf("create_tag lightweight: %v %v", err, res.Content)
	}
	lightTag := tencentcode.CreateTagOptions{TagName: "v1.1", Ref: "main"}
	if fpx.tagCreated != lightTag {
		t.Errorf("CreateTag lightweight got opts=%+v, want %+v (empty message = lightweight)", fpx.tagCreated, lightTag)
	}

	for _, tc := range []struct {
		name     string
		tool     string
		args     map[string]any
		wantText string
	}{
		{
			name:     "create_tag without tag_name",
			tool:     "create_tag",
			args:     map[string]any{"owner": "o", "repo": "r", "ref": "main"},
			wantText: "tag_name",
		},
		{
			name:     "create_tag without ref",
			tool:     "create_tag",
			args:     map[string]any{"owner": "o", "repo": "r", "tag_name": "v2.0"},
			wantText: "ref",
		},
	} {
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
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

	// get_tag / delete_tag carry the tag identity verbatim.
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_tag",
		Arguments: map[string]any{"owner": "o", "repo": "r", "tag": "v1.0"},
	}); err != nil || res.IsError {
		t.Fatalf("get_tag: %v %v", err, res.Content)
	}
	if fpx.tagQueried != "v1.0" {
		t.Errorf("GetTag got tag=%q, want v1.0", fpx.tagQueried)
	}

	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "delete_tag",
		Arguments: map[string]any{"owner": "o", "repo": "r", "tag": "v1.0"},
	}); err != nil || res.IsError {
		t.Fatalf("delete_tag: %v %v", err, res.Content)
	}
	if fpx.tagDeleted != "v1.0" {
		t.Errorf("DeleteTag got tag=%q, want v1.0", fpx.tagDeleted)
	}
}
