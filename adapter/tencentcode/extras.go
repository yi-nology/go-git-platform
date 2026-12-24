package tencentcode

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/model"

	gongfeng "github.com/yi-nology/go-gongfeng"

	"github.com/yi-nology/go-git-platform/provider"
)

// TencentCodeExtras exposes Tencent 工蜂-specific capabilities that are not
// part of the cross-platform Provider interface (native code reviews, MR review
// workflow, commit-level comments/diff, repository tree/blob and branch
// protection). Obtain it via type assertion:
//
//	p, _ := provider.NewProvider(provider.Config{Platform: model.PlatformTencentCode, Token: t})
//	if tc, ok := p.(provider.TencentCodeExtras); ok {
//	    tc.SubmitCodeReview(ctx, owner, repo, reviewID, opts)
//	}
type TencentCodeExtras interface {
	// --- Native code review (/review) ---
	CreateCodeReview(ctx context.Context, owner, repo string, opts CreateCodeReviewOptions) (*CodeReview, error)
	ListCodeReviews(ctx context.Context, owner, repo string, opts ListCodeReviewsOptions) ([]*CodeReview, error)
	GetCodeReview(ctx context.Context, owner, repo string, reviewID int) (*CodeReview, error)
	UpdateCodeReview(ctx context.Context, owner, repo string, reviewID int, opts UpdateCodeReviewOptions) (*CodeReview, error)
	InviteCodeReviewer(ctx context.Context, owner, repo string, reviewID int, opts InviteReviewerOptions) error
	RemoveCodeReviewer(ctx context.Context, owner, repo string, reviewID int, reviewerID string) error
	SubmitCodeReview(ctx context.Context, owner, repo string, reviewID int, opts SubmitReviewOptions) error
	ReopenCodeReview(ctx context.Context, owner, repo string, reviewID int) error
	GetCodeReviewChangedFiles(ctx context.Context, owner, repo string, reviewID int) ([]*model.ChangedFile, error)

	// --- MR review workflow (/merge_request/{iid}/review*) ---
	GetMRReview(ctx context.Context, owner, repo string, mrNumber int) (*MRReview, error)
	InviteMRReviewer(ctx context.Context, owner, repo string, mrNumber int, opts InviteReviewerOptions) error
	RemoveMRReviewer(ctx context.Context, owner, repo string, mrNumber int, reviewerID int) error
	CancelMRReview(ctx context.Context, owner, repo string, mrNumber int) error
	SubmitMRReview(ctx context.Context, owner, repo string, mrNumber int, opts SubmitReviewOptions) error
	ReopenMRReview(ctx context.Context, owner, repo string, mrNumber int) error

	// --- Commit-level ops (/repository/commits/{sha}) ---
	GetCommitDiff(ctx context.Context, owner, repo, sha string, opts CommitDiffOptions) ([]*model.ChangedFile, error)
	ListCommitComments(ctx context.Context, owner, repo, sha string, page, perPage int) ([]*CommitComment, error)
	CreateCommitComment(ctx context.Context, owner, repo, sha string, opts CreateCommitCommentOptions) (*CommitComment, error)
	GetCommitRefs(ctx context.Context, owner, repo, sha string, refType CommitRefType) (*CommitRefs, error)
	// GetCommitRawFile streams the raw content of one file as of a commit
	// (commit-scoped variant of GetRawFile).
	GetCommitRawFile(ctx context.Context, owner, repo, sha, path string) ([]byte, error)

	// --- Repository tree & blob ---
	GetRepoTree(ctx context.Context, owner, repo, path, ref string, recursive bool) ([]*TreeEntryNode, error)
	GetBlob(ctx context.Context, owner, repo, sha string) ([]byte, error)
	// GetBranch fetches a single branch with its head commit and
	// protection flag (the core BranchManager only lists).
	GetBranch(ctx context.Context, owner, repo, branch string) (*BranchInfo, error)
	// GetRawFile streams the raw (undecoded) file content at a ref —
	// unlike GetFileContent, no base64 round trip and no size decode.
	GetRawFile(ctx context.Context, owner, repo, ref, path string) ([]byte, error)
	// DownloadCompareChangedFiles streams a zip of the changed files
	// between two refs.
	DownloadCompareChangedFiles(ctx context.Context, owner, repo, from, to string, w io.Writer) error

	// --- Branch protection ---
	ProtectBranch(ctx context.Context, owner, repo, branch string, opts ProtectBranchOptions) error
	UnprotectBranch(ctx context.Context, owner, repo, branch string) error
	ListProtectedBranchMembers(ctx context.Context, owner, repo, branch string) ([]*ProtectedBranchMember, error)
	AddProtectedBranchMember(ctx context.Context, owner, repo, branch string, opts ProtectedBranchMemberOptions) error
	UpdateProtectedBranchMember(ctx context.Context, owner, repo, branch string, userID int, opts ProtectedBranchMemberOptions) error
	RemoveProtectedBranchMember(ctx context.Context, owner, repo, branch string, userID int) error

	// --- Subscriptions (issue/MR watch; 工蜂-native, no cross-platform
	// counterpart) ---
	// GetIssueSubscription reports whether the authenticated user watches
	// an issue.
	GetIssueSubscription(ctx context.Context, owner, repo string, issueID int) (bool, error)
	SubscribeIssue(ctx context.Context, owner, repo string, issueID int) error
	UnsubscribeIssue(ctx context.Context, owner, repo string, issueID int) error
	// GetMRSubscription/SubscribeMR/UnsubscribeMR manage MR watch state;
	// the mutations return the resulting subscribed flag. gongfeng v0.5.0
	// 起 PUT 不再回显结果态（只回状态码，gongfeng issue #7）——返回值由已确认
	// 的 PUT 语义推导（成功 ⇒ 请求态生效），GET 侧读裸布尔。
	GetMRSubscription(ctx context.Context, owner, repo string, mrNumber int) (bool, error)
	SubscribeMR(ctx context.Context, owner, repo string, mrNumber int) (bool, error)
	UnsubscribeMR(ctx context.Context, owner, repo string, mrNumber int) (bool, error)

	// --- Cross-project & milestone issue listings ---
	// ListUserIssues lists issues across all projects visible to the
	// authenticated user (工蜂's global /issues endpoint) — the project-
	// scoped provider.IssueManager.ListIssues has no cross-project mode.
	ListUserIssues(ctx context.Context, opts ListUserIssuesOptions) ([]*model.Issue, error)
	// ListMilestoneIssues lists the issues of one milestone (caller-driven
	// single page; page 0 = first page).
	ListMilestoneIssues(ctx context.Context, owner, repo string, milestoneID int, page, perPage int) ([]*model.Issue, error)

	// --- Notes (MR/Issue comments) ---
	// CreateMRNote adds a comment to a merge request; Path/Line/LineType
	// anchor it to a diff line (review comments). The wire path is the
	// PLURAL merge_requests/{iid}/notes — a 工蜂 quirk the SDK already
	// encodes (do not "fix" it).
	CreateMRNote(ctx context.Context, owner, repo string, mrIID int, opts CreateMRNoteOptions) (*MRNote, error)
	// ListMRNotes lists one page of a merge request's comments (page 0 =
	// platform default first page).
	ListMRNotes(ctx context.Context, owner, repo string, mrIID int, page, perPage int) ([]*MRNote, error)
	// GetMRNote fetches a single merge request comment by ID.
	GetMRNote(ctx context.Context, owner, repo string, mrIID, noteID int) (*MRNote, error)
	// UpdateMRNote edits a merge request comment's body (and optionally its
	// reviewer state).
	UpdateMRNote(ctx context.Context, owner, repo string, mrIID, noteID int, opts UpdateMRNoteOptions) (*MRNote, error)
	// CreateIssueNote adds a comment to an issue.
	CreateIssueNote(ctx context.Context, owner, repo string, issueID int, opts CreateIssueNoteOptions) (*IssueNote, error)
	// ListIssueNotes lists one page of an issue's comments.
	ListIssueNotes(ctx context.Context, owner, repo string, issueID int, page, perPage int) ([]*IssueNote, error)
	// GetIssueNote fetches a single issue comment by ID.
	GetIssueNote(ctx context.Context, owner, repo string, issueID, noteID int) (*IssueNote, error)
	// UpdateIssueNote edits an issue comment's body.
	UpdateIssueNote(ctx context.Context, owner, repo string, issueID, noteID int, opts UpdateIssueNoteOptions) (*IssueNote, error)

	// --- Archive downloads (MR / native code review variants of
	// DownloadCompareChangedFiles) ---
	// DownloadMergeRequestChangedFiles streams a zip of one MR's changed
	// files.
	DownloadMergeRequestChangedFiles(ctx context.Context, owner, repo string, mrNumber int, w io.Writer) error
	// DownloadCommitReviewChangedFiles streams a zip of one native code
	// review's changed files.
	DownloadCommitReviewChangedFiles(ctx context.Context, owner, repo string, reviewID int, w io.Writer) error
}

// ListUserIssuesOptions carries the filters of the global issue listing.
type ListUserIssuesOptions struct {
	// State filters by resolve state ("" = all; "opened"/"closed" in 工蜂's
	// vocabulary — the provider's open maps onto "opened").
	State string
	// Labels is a comma-separated label-name filter.
	Labels string
	// Page/PerPage are caller-driven pagination (page 0 = first page).
	Page    int
	PerPage int
}

// BranchInfo is a single branch with its head commit and protection flag.
type BranchInfo struct {
	Name      string `json:"name"`
	CommitSHA string `json:"commit_sha"`
	Protected bool   `json:"protected"`
}

// Compile-time assertion that *Provider satisfies TencentCodeExtras.
var _ TencentCodeExtras = (*Provider)(nil)

// ---------------------------------------------------------------------------
// Shared option / result types
// ---------------------------------------------------------------------------

// ReviewerEvent is the verdict a reviewer submits for a code review or MR review.
type ReviewerEvent string

const (
	ReviewEventComment       ReviewerEvent = "comment"
	ReviewEventApprove       ReviewerEvent = "approve"
	ReviewEventRequireChange ReviewerEvent = "require_change"
	ReviewEventDeny          ReviewerEvent = "deny"
)

// SubmitReviewOptions submits a reviewer verdict with a summary.
type SubmitReviewOptions struct {
	Event   ReviewerEvent
	Summary string
}

// InviteReviewerOptions invites one or more reviewers.
type InviteReviewerOptions struct {
	ReviewerID          string // comma-separated user IDs (code review)
	NecessaryReviewerID string // comma-separated necessary user IDs (code review)
}

// CodeReview represents a Tencent 工蜂 native code review.
type CodeReview struct {
	ID           int           `json:"id"`
	IID          int           `json:"iid"`
	ProjectID    int           `json:"project_id"`
	Title        string        `json:"title"`
	Description  string        `json:"description"`
	State        string        `json:"state"`
	SourceBranch string        `json:"source_branch"`
	TargetBranch string        `json:"target_branch"`
	SourceCommit string        `json:"source_commit"`
	TargetCommit string        `json:"target_commit"`
	Author       *model.CRUser `json:"author"`
	Reviewers    []string      `json:"reviewers"`
	WebURL       string        `json:"web_url"`
	CreatedAt    string        `json:"created_at"`
	UpdatedAt    string        `json:"updated_at"`
}

// CreateCodeReviewOptions creates a native code review.
type CreateCodeReviewOptions struct {
	Title                 string
	SourceBranch          string
	TargetBranch          string
	SourceCommit          string
	TargetCommit          string
	Description           string
	ReviewerIDs           string // comma-separated reviewer user IDs
	NecessaryReviewerIDs  string // comma-separated necessary reviewer user IDs
	ApproverRule          int    // -1 = all approve, 1 = single, 2+ = N approve
	NecessaryApproverRule int
}

// ListCodeReviewsOptions filters the code review list.
type ListCodeReviewsOptions struct {
	State    string // approving, change_required, closed
	AuthorID int
	OrderBy  string // created_at, updated_at
	Sort     string // asc, desc
	Page     int
	PerPage  int
}

// UpdateCodeReviewOptions updates a code review's title/description.
type UpdateCodeReviewOptions struct {
	Title       string
	Description string
}

// MRReview represents the review state of a merge request.
type MRReview struct {
	ID           int           `json:"id"`
	IID          int           `json:"iid"`
	ProjectID    int           `json:"project_id"`
	State        string        `json:"state"`
	Title        string        `json:"title"`
	Description  string        `json:"description"`
	Author       *model.CRUser `json:"author"`
	SourceBranch string        `json:"source_branch"`
	TargetBranch string        `json:"target_branch"`
	WebURL       string        `json:"web_url"`
	CreatedAt    string        `json:"created_at"`
	UpdatedAt    string        `json:"updated_at"`
}

// CommitDiffOptions controls a single-commit diff.
type CommitDiffOptions struct {
	Path             string
	IgnoreWhiteSpace bool
}

// CommitComment represents a comment on a commit.
type CommitComment struct {
	ID        int           `json:"id"`
	Body      string        `json:"body"`
	Author    *model.CRUser `json:"author"`
	Path      string        `json:"path"`
	Line      int           `json:"line"`
	LineType  string        `json:"line_type"`
	CreatedAt string        `json:"created_at"`
}

// CreateCommitCommentOptions creates a comment on a commit.
type CreateCommitCommentOptions struct {
	Note     string
	Path     string
	Line     int
	LineType string // "old" or "new"
}

// MRNote represents a comment on a merge request (工蜂 notes wire shape;
// the resource path is the PLURAL merge_requests/{iid}/notes).
type MRNote struct {
	ID         int           `json:"id"`
	Body       string        `json:"body"`
	Attachment string        `json:"attachment"`
	Author     *model.CRUser `json:"author"`
	CreatedAt  string        `json:"created_at"`
	UpdatedAt  string        `json:"updated_at"`
	System     bool          `json:"system"`
	// NoteableID/NoteableType 镜像 wire 的同名字段（GitLab 族 API 命名），
	// 非拼写错误。
	NoteableID   int    `json:"noteable_id"`   //nolint:misspell // wire field name
	NoteableType string `json:"noteable_type"` //nolint:misspell // wire field name
}

// CreateMRNoteOptions creates a merge request comment. Body is required;
// Path/Line/LineType anchor a review comment to a diff line and
// ReviewerState carries the reviewer verdict — all optional.
type CreateMRNoteOptions struct {
	Body          string
	Path          string
	Line          string
	LineType      string // "old" or "new"
	ReviewerState string
}

// UpdateMRNoteOptions edits a merge request comment: Body is required,
// ReviewerState optional.
type UpdateMRNoteOptions struct {
	Body          string
	ReviewerState string
}

// IssueNote represents a comment on an issue (same 工蜂 notes wire shape
// as MRNote).
type IssueNote struct {
	ID         int           `json:"id"`
	Body       string        `json:"body"`
	Attachment string        `json:"attachment"`
	Author     *model.CRUser `json:"author"`
	CreatedAt  string        `json:"created_at"`
	UpdatedAt  string        `json:"updated_at"`
	System     bool          `json:"system"`
	// 同 MRNote：镜像 wire 的同名字段，非拼写错误。
	NoteableID   int    `json:"noteable_id"`   //nolint:misspell // wire field name
	NoteableType string `json:"noteable_type"` //nolint:misspell // wire field name
}

// CreateIssueNoteOptions creates an issue comment; Body is required.
type CreateIssueNoteOptions struct {
	Body string
}

// UpdateIssueNoteOptions edits an issue comment; Body is required.
type UpdateIssueNoteOptions struct {
	Body string
}

// CommitRefType selects which refs to return for a commit.
type CommitRefType string

const (
	CommitRefAll    CommitRefType = "all"
	CommitRefBranch CommitRefType = "branch"
	CommitRefTag    CommitRefType = "tag"
)

// CommitRefs lists branches and tags containing a commit.
type CommitRefs struct {
	Branches []string `json:"branches"`
	Tags     []string `json:"tags"`
}

// TreeEntryNode represents a single entry in a repository tree listing.
type TreeEntryNode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"` // "tree" or "blob"
	Mode string `json:"mode"`
	Path string `json:"path"`
}

// ProtectBranchOptions configures branch protection rules on Tencent Code (工蜂).
type ProtectBranchOptions struct {
	MergeAccessLevel          int  `json:"merge_access_level,omitempty"`
	PushAccessLevel           int  `json:"push_access_level,omitempty"`
	AllowForcePush            bool `json:"allow_force_push,omitempty"`
	CodeOwnerApprovalRequired bool `json:"code_owner_approval_required,omitempty"`
}

// ProtectedBranchMember represents a member granted access to a protected branch.
type ProtectedBranchMember struct {
	UserID      int    `json:"user_id"`
	Username    string `json:"username"`
	Name        string `json:"name"`
	AccessLevel int    `json:"access_level"`
}

// ProtectedBranchMemberOptions adds/updates a protected branch member.
type ProtectedBranchMemberOptions struct {
	UserID      int
	AccessLevel int
}

// ===========================================================================
// Native code review (/review)
// ===========================================================================

func (t *Provider) CreateCodeReview(ctx context.Context, owner, repo string, opts CreateCodeReviewOptions) (*CodeReview, error) {
	sdkOpts := &gongfeng.CreateCommitReviewOptions{
		Title:        gongfeng.Ptr(opts.Title),
		SourceBranch: gongfeng.Ptr(opts.SourceBranch),
		TargetBranch: gongfeng.Ptr(opts.TargetBranch),
		Description:  gongfeng.Ptr(opts.Description),
	}
	if opts.SourceCommit != "" {
		sdkOpts.SourceCommit = gongfeng.Ptr(opts.SourceCommit)
	}
	if opts.TargetCommit != "" {
		sdkOpts.TargetCommit = gongfeng.Ptr(opts.TargetCommit)
	}
	if opts.ReviewerIDs != "" {
		sdkOpts.ReviewerIDs = gongfeng.Ptr(opts.ReviewerIDs)
	}
	if opts.NecessaryReviewerIDs != "" {
		sdkOpts.NecessaryReviewerIDs = gongfeng.Ptr(opts.NecessaryReviewerIDs)
	}
	if opts.ApproverRule != 0 {
		sdkOpts.ApproverRule = gongfeng.Ptr(opts.ApproverRule)
	}
	if opts.NecessaryApproverRule != 0 {
		sdkOpts.NecessaryApproverRule = gongfeng.Ptr(opts.NecessaryApproverRule)
	}
	review, _, err := t.client.Reviews.CreateCommitReview(ctx, pid(owner, repo), sdkOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "CreateCodeReview", err)
	}
	return reviewToCodeReview(review), nil
}

func (t *Provider) ListCodeReviews(ctx context.Context, owner, repo string, opts ListCodeReviewsOptions) ([]*CodeReview, error) {
	page, perPage := provider.NormalizePageOpts(opts.Page, opts.PerPage)
	sdkOpts := &gongfeng.ListCommitReviewsOptions{
		ListOptions: gongfeng.ListOptions{Page: page, PerPage: perPage},
	}
	if opts.State != "" {
		sdkOpts.State = gongfeng.Ptr(opts.State)
	}
	if opts.AuthorID != 0 {
		sdkOpts.AuthorID = gongfeng.Ptr(opts.AuthorID)
	}
	if opts.OrderBy != "" {
		sdkOpts.OrderBy = gongfeng.Ptr(opts.OrderBy)
	}
	if opts.Sort != "" {
		sdkOpts.Sort = gongfeng.Ptr(opts.Sort)
	}
	reviews, _, err := t.client.Reviews.ListCommitReviews(ctx, pid(owner, repo), sdkOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "ListCodeReviews", err)
	}
	result := make([]*CodeReview, 0, len(reviews))
	for _, r := range reviews {
		result = append(result, reviewToCodeReview(r))
	}
	return result, nil
}

func (t *Provider) GetCodeReview(ctx context.Context, owner, repo string, reviewID int) (*CodeReview, error) {
	review, _, err := t.client.Reviews.GetCommitReview(ctx, pid(owner, repo), reviewID)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "GetCodeReview", err)
	}
	return reviewToCodeReview(review), nil
}

func (t *Provider) UpdateCodeReview(ctx context.Context, owner, repo string, reviewID int, opts UpdateCodeReviewOptions) (*CodeReview, error) {
	sdkOpts := &gongfeng.UpdateCommitReviewOptions{
		Title:       gongfeng.Ptr(opts.Title),
		Description: gongfeng.Ptr(opts.Description),
	}
	review, _, err := t.client.Reviews.UpdateCommitReview(ctx, pid(owner, repo), reviewID, sdkOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "UpdateCodeReview", err)
	}
	return reviewToCodeReview(review), nil
}

func (t *Provider) InviteCodeReviewer(ctx context.Context, owner, repo string, reviewID int, opts InviteReviewerOptions) error {
	sdkOpts := &gongfeng.InviteCommitReviewerOptions{}
	if opts.ReviewerID != "" {
		if id, err := strconv.Atoi(opts.ReviewerID); err == nil {
			sdkOpts.ReviewerID = gongfeng.Ptr(id)
		}
	}
	if opts.NecessaryReviewerID != "" {
		if id, err := strconv.Atoi(opts.NecessaryReviewerID); err == nil {
			sdkOpts.NecessaryReviewerID = gongfeng.Ptr(id)
		}
	}
	_, err := t.client.Reviews.InviteCommitReviewer(ctx, pid(owner, repo), reviewID, sdkOpts)
	if err != nil {
		return provider.Wrap(model.PlatformTencentCode, "InviteCodeReviewer", err)
	}
	return nil
}

func (t *Provider) RemoveCodeReviewer(ctx context.Context, owner, repo string, reviewID int, reviewerID string) error {
	sdkOpts := &gongfeng.RemoveCommitReviewerOptions{}
	if id, err := strconv.Atoi(reviewerID); err == nil {
		sdkOpts.ReviewerID = gongfeng.Ptr(id)
	}
	_, err := t.client.Reviews.RemoveCommitReviewer(ctx, pid(owner, repo), reviewID, sdkOpts)
	if err != nil {
		return provider.Wrap(model.PlatformTencentCode, "RemoveCodeReviewer", err)
	}
	return nil
}

func (t *Provider) SubmitCodeReview(ctx context.Context, owner, repo string, reviewID int, opts SubmitReviewOptions) error {
	sdkOpts := &gongfeng.SubmitCommitReviewSummaryOptions{
		ReviewerEvent: gongfeng.Ptr(string(opts.Event)),
		Summary:       gongfeng.Ptr(opts.Summary),
	}
	_, _, err := t.client.Reviews.SubmitCommitReviewSummary(ctx, pid(owner, repo), reviewID, sdkOpts)
	if err != nil {
		return provider.Wrap(model.PlatformTencentCode, "SubmitCodeReview", err)
	}
	return nil
}

func (t *Provider) ReopenCodeReview(ctx context.Context, owner, repo string, reviewID int) error {
	_, _, err := t.client.Reviews.ReopenCommitReview(ctx, pid(owner, repo), reviewID)
	if err != nil {
		return provider.Wrap(model.PlatformTencentCode, "ReopenCodeReview", err)
	}
	return nil
}

func (t *Provider) GetCodeReviewChangedFiles(ctx context.Context, owner, repo string, reviewID int) ([]*model.ChangedFile, error) {
	// The changed_files route returns a zip stream (application/zip), not
	// JSON — decode it through the SDK's writer-based download and parse the
	// archive entries (issue #241).
	var buf bytes.Buffer
	if _, err := t.client.Reviews.DownloadCommitReviewChangedFiles(ctx, pid(owner, repo), reviewID, &buf); err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "GetCodeReviewChangedFiles", err)
	}
	files, err := parseChangedFilesArchive(buf.Bytes())
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "GetCodeReviewChangedFiles", err)
	}
	return files, nil
}

// ===========================================================================
// MR review workflow (/merge_request/{iid}/review*)
// ===========================================================================

func (t *Provider) GetMRReview(ctx context.Context, owner, repo string, mrNumber int) (*MRReview, error) {
	review, _, err := t.client.Reviews.GetMRReview(ctx, pid(owner, repo), mrNumber)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "GetMRReview", err)
	}
	return reviewToMRReview(review), nil
}

func (t *Provider) InviteMRReviewer(ctx context.Context, owner, repo string, mrNumber int, opts InviteReviewerOptions) error {
	sdkOpts := &gongfeng.InviteMRReviewerOptions{}
	if opts.ReviewerID != "" {
		if id, err := strconv.Atoi(opts.ReviewerID); err == nil {
			sdkOpts.ReviewerID = gongfeng.Ptr(id)
		}
	}
	if opts.NecessaryReviewerID != "" {
		if id, err := strconv.Atoi(opts.NecessaryReviewerID); err == nil {
			sdkOpts.NecessaryReviewerID = gongfeng.Ptr(id)
		}
	}
	_, err := t.client.Reviews.InviteMRReviewer(ctx, pid(owner, repo), mrNumber, sdkOpts)
	if err != nil {
		return provider.Wrap(model.PlatformTencentCode, "InviteMRReviewer", err)
	}
	return nil
}

func (t *Provider) RemoveMRReviewer(ctx context.Context, owner, repo string, mrNumber int, reviewerID int) error {
	sdkOpts := &gongfeng.RemoveMRReviewerOptions{
		ReviewerID: gongfeng.Ptr(reviewerID),
	}
	_, err := t.client.Reviews.RemoveMRReviewer(ctx, pid(owner, repo), mrNumber, sdkOpts)
	if err != nil {
		return provider.Wrap(model.PlatformTencentCode, "RemoveMRReviewer", err)
	}
	return nil
}

func (t *Provider) CancelMRReview(ctx context.Context, owner, repo string, mrNumber int) error {
	_, err := t.client.Reviews.CancelMRReview(ctx, pid(owner, repo), mrNumber)
	if err != nil {
		return provider.Wrap(model.PlatformTencentCode, "CancelMRReview", err)
	}
	return nil
}

func (t *Provider) SubmitMRReview(ctx context.Context, owner, repo string, mrNumber int, opts SubmitReviewOptions) error {
	sdkOpts := &gongfeng.SubmitMRReviewSummaryOptions{
		ReviewerEvent: gongfeng.Ptr(string(opts.Event)),
		Summary:       gongfeng.Ptr(opts.Summary),
	}
	_, _, err := t.client.Reviews.SubmitMRReviewSummary(ctx, pid(owner, repo), mrNumber, sdkOpts)
	if err != nil {
		return provider.Wrap(model.PlatformTencentCode, "SubmitMRReview", err)
	}
	return nil
}

func (t *Provider) ReopenMRReview(ctx context.Context, owner, repo string, mrNumber int) error {
	_, _, err := t.client.Reviews.ReopenMRReview(ctx, pid(owner, repo), mrNumber)
	if err != nil {
		return provider.Wrap(model.PlatformTencentCode, "ReopenMRReview", err)
	}
	return nil
}

// ===========================================================================
// Commit-level operations (/repository/commits/{sha})
// ===========================================================================

func (t *Provider) GetCommitDiff(ctx context.Context, owner, repo, sha string, opts CommitDiffOptions) ([]*model.ChangedFile, error) {
	sdkOpts := &gongfeng.GetCommitDiffOptions{}
	if opts.Path != "" {
		sdkOpts.Path = gongfeng.Ptr(opts.Path)
	}
	if opts.IgnoreWhiteSpace {
		sdkOpts.IgnoreWhiteSpace = gongfeng.Ptr(true)
	}
	diffs, _, err := t.client.Commits.GetCommitDiff(ctx, pid(owner, repo), sha, sdkOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "GetCommitDiff", err)
	}
	result := make([]*model.ChangedFile, 0, len(diffs))
	for _, d := range diffs {
		result = append(result, convertDiff(d))
	}
	return result, nil
}

func (t *Provider) ListCommitComments(ctx context.Context, owner, repo, sha string, page, perPage int) ([]*CommitComment, error) {
	page, perPage = provider.NormalizePageOpts(page, perPage)
	sdkOpts := &gongfeng.ListCommitCommentsOptions{
		ListOptions: gongfeng.ListOptions{Page: page, PerPage: perPage},
	}
	comments, _, err := t.client.Commits.ListCommitComments(ctx, pid(owner, repo), sha, sdkOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "ListCommitComments", err)
	}
	result := make([]*CommitComment, 0, len(comments))
	for _, c := range comments {
		cc := &CommitComment{
			Body:     c.Note,
			Path:     c.Path,
			Line:     c.Line,
			LineType: c.LineType,
		}
		if c.Author != nil {
			cc.Author = convertUser(c.Author)
		}
		result = append(result, cc)
	}
	return result, nil
}

func (t *Provider) CreateCommitComment(ctx context.Context, owner, repo, sha string, opts CreateCommitCommentOptions) (*CommitComment, error) {
	sdkOpts := &gongfeng.CreateCommitCommentOptions{
		Note: gongfeng.Ptr(opts.Note),
	}
	if opts.Path != "" {
		sdkOpts.Path = gongfeng.Ptr(opts.Path)
	}
	if opts.Line > 0 {
		sdkOpts.Line = gongfeng.Ptr(opts.Line)
	}
	if opts.LineType != "" {
		sdkOpts.LineType = gongfeng.Ptr(opts.LineType)
	}
	comment, _, err := t.client.Commits.CreateCommitComment(ctx, pid(owner, repo), sha, sdkOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "CreateCommitComment", err)
	}
	cc := &CommitComment{
		Body:     comment.Note,
		Path:     comment.Path,
		Line:     comment.Line,
		LineType: comment.LineType,
	}
	if comment.Author != nil {
		cc.Author = convertUser(comment.Author)
	}
	return cc, nil
}

func (t *Provider) GetCommitRefs(ctx context.Context, owner, repo, sha string, refType CommitRefType) (*CommitRefs, error) {
	sdkOpts := &gongfeng.ListCommitRefsOptions{}
	if refType != "" {
		sdkOpts.Type = gongfeng.Ptr(string(refType))
	}
	refs, _, err := t.client.Commits.ListCommitRefs(ctx, pid(owner, repo), sha, sdkOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "GetCommitRefs", err)
	}
	result := &CommitRefs{}
	for _, ref := range refs {
		switch ref.Type {
		case "branch":
			result.Branches = append(result.Branches, ref.Name)
		case "tag":
			result.Tags = append(result.Tags, ref.Name)
		default:
			result.Branches = append(result.Branches, ref.Name)
		}
	}
	return result, nil
}

// ===========================================================================
// Repository tree & blob
// ===========================================================================

// GetRepoTree lists one directory level at path (or the repository root
// when path is empty), exhausting every page of the tree endpoint. With
// recursive=true it walks subdirectories breadth-first and returns every
// entry with a repo-relative Path (issue #243). gongfeng.ListTreeOptions
// has no recursive switch, so traversal happens client-side.
func (t *Provider) GetRepoTree(ctx context.Context, owner, repo, path, ref string, recursive bool) ([]*TreeEntryNode, error) {
	project := pid(owner, repo)
	listDir := func(dir string) ([]*gongfeng.TreeNode, error) {
		nodes, err := backendutil.AllPages(func(page int) ([]*gongfeng.TreeNode, error) {
			sdkOpts := &gongfeng.ListTreeOptions{
				ListOptions: gongfeng.ListOptions{Page: page, PerPage: provider.MaxPerPage},
			}
			if dir != "" {
				sdkOpts.Path = gongfeng.Ptr(dir)
			}
			if ref != "" {
				sdkOpts.RefName = gongfeng.Ptr(ref)
			}
			pageNodes, _, err := t.client.Repositories.ListTree(ctx, project, sdkOpts)
			return pageNodes, err
		})
		if err != nil {
			return nil, provider.Wrap(model.PlatformTencentCode, "GetRepoTree", err)
		}
		return nodes, nil
	}

	result := make([]*TreeEntryNode, 0)
	queue := []string{path}
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		nodes, err := listDir(dir)
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			entryPath := joinTreePath(dir, n.Name)
			result = append(result, &TreeEntryNode{
				ID:   n.ID,
				Name: n.Name,
				Type: n.Type,
				Mode: n.Mode,
				Path: entryPath,
			})
			if recursive && n.Type == "tree" {
				queue = append(queue, entryPath)
			}
		}
	}
	return result, nil
}

// joinTreePath joins a directory path and entry name with a single slash,
// treating an empty/root directory as the repository root.
func joinTreePath(dir, name string) string {
	dir = strings.Trim(dir, "/")
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func (t *Provider) GetBlob(ctx context.Context, owner, repo, sha string) ([]byte, error) {
	// The SDK does not expose a blob endpoint directly. Use a raw API call.
	var blob struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	err := t.doRequest(ctx, "GetBlob", "GET",
		fmt.Sprintf("projects/%s/repository/blobs/%s", backendutil.Esc(pid(owner, repo)), backendutil.Esc(sha)), nil, &blob)
	if err != nil {
		return nil, err
	}
	if blob.Encoding == "base64" {
		decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(blob.Content, "\n", ""))
		if err != nil {
			return nil, err
		}
		return decoded, nil
	}
	return []byte(blob.Content), nil
}

func (t *Provider) GetBranch(ctx context.Context, owner, repo, branch string) (*BranchInfo, error) {
	b, _, err := t.client.Branches.GetBranch(ctx, pid(owner, repo), branch)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "GetBranch", err)
	}
	info := &BranchInfo{Name: b.Name, Protected: b.Protected}
	if b.Commit != nil {
		info.CommitSHA = b.Commit.ID
	}
	return info, nil
}

func (t *Provider) GetRawFile(ctx context.Context, owner, repo, ref, path string) ([]byte, error) {
	var buf bytes.Buffer
	_, err := t.client.Repositories.GetRawFile(ctx, pid(owner, repo), ref, &buf,
		&gongfeng.GetRawFileOptions{FilePath: gongfeng.Ptr(path)})
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "GetRawFile", err)
	}
	return buf.Bytes(), nil
}

func (t *Provider) GetCommitRawFile(ctx context.Context, owner, repo, sha, path string) ([]byte, error) {
	var buf bytes.Buffer
	_, err := t.client.Repositories.GetCommitRawFile(ctx, pid(owner, repo), sha, &buf,
		&gongfeng.GetRawFileOptions{FilePath: gongfeng.Ptr(path)})
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "GetCommitRawFile", err)
	}
	return buf.Bytes(), nil
}

func (t *Provider) DownloadCompareChangedFiles(ctx context.Context, owner, repo, from, to string, w io.Writer) error {
	_, err := t.client.Repositories.DownloadCompareChangedFiles(ctx, pid(owner, repo), w,
		&gongfeng.CompareOptions{From: gongfeng.Ptr(from), To: gongfeng.Ptr(to)})
	if err != nil {
		return provider.Wrap(model.PlatformTencentCode, "DownloadCompareChangedFiles", err)
	}
	return nil
}

// ===========================================================================
// Branch protection
// ===========================================================================

func (t *Provider) ProtectBranch(ctx context.Context, owner, repo, branch string, opts ProtectBranchOptions) error {
	o := &gongfeng.ProtectBranchOptions{}
	if opts.MergeAccessLevel != 0 {
		o.MergeAccessLevel = gongfeng.Ptr(opts.MergeAccessLevel)
	}
	if opts.PushAccessLevel != 0 {
		o.PushAccessLevel = gongfeng.Ptr(opts.PushAccessLevel)
	}
	if opts.AllowForcePush {
		o.AllowForcePush = gongfeng.Ptr(true)
	}
	if opts.CodeOwnerApprovalRequired {
		o.CodeOwnerApprovalRequired = gongfeng.Ptr(true)
	}
	if _, err := t.client.Branches.ProtectBranch(ctx, pid(owner, repo), branch, o); err != nil {
		return provider.Wrap(model.PlatformTencentCode, "ProtectBranch", err)
	}
	return nil
}

func (t *Provider) UnprotectBranch(ctx context.Context, owner, repo, branch string) error {
	if _, err := t.client.Branches.UnprotectBranch(ctx, pid(owner, repo), branch); err != nil {
		return provider.Wrap(model.PlatformTencentCode, "UnprotectBranch", err)
	}
	return nil
}

func (t *Provider) ListProtectedBranchMembers(ctx context.Context, owner, repo, branch string) ([]*ProtectedBranchMember, error) {
	list, _, err := t.client.Branches.ListProtectedBranchMembers(ctx, pid(owner, repo), branch, nil)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "ListProtectedBranchMembers", err)
	}
	out := make([]*ProtectedBranchMember, 0, len(list))
	for _, m := range list {
		out = append(out, &ProtectedBranchMember{
			UserID:      m.UserID,
			Username:    m.Username,
			Name:        m.Name,
			AccessLevel: m.AccessLevel,
		})
	}
	return out, nil
}

func (t *Provider) AddProtectedBranchMember(ctx context.Context, owner, repo, branch string, opts ProtectedBranchMemberOptions) error {
	// 官方文档：成员添加 user_id + access_level 均必填（20/30/40）。旧 raw
	// 形态在 AccessLevel==0 时静默省略（wire 猜测形态），typed 迁移改为
	// 本地校验 fail-fast——零值到达服务端只会得到 422。
	if opts.AccessLevel == 0 {
		return provider.Wrapf(model.PlatformTencentCode, "AddProtectedBranchMember", "%w: access_level is required (20/30/40)", provider.ErrInvalidInput)
	}
	if _, err := t.client.Branches.AddProtectedBranchMember(ctx, pid(owner, repo), branch, &gongfeng.AddProtectedBranchMemberOptions{
		UserID:      gongfeng.Ptr(opts.UserID),
		AccessLevel: gongfeng.Ptr(opts.AccessLevel),
	}); err != nil {
		return provider.Wrap(model.PlatformTencentCode, "AddProtectedBranchMember", err)
	}
	return nil
}

func (t *Provider) UpdateProtectedBranchMember(ctx context.Context, owner, repo, branch string, userID int, opts ProtectedBranchMemberOptions) error {
	// 同 Add：access_level 必填（本地校验取代旧 raw 形态的零值省略）。
	if opts.AccessLevel == 0 {
		return provider.Wrapf(model.PlatformTencentCode, "UpdateProtectedBranchMember", "%w: access_level is required (20/30/40)", provider.ErrInvalidInput)
	}
	if _, err := t.client.Branches.EditProtectedBranchMember(ctx, pid(owner, repo), branch, userID, &gongfeng.EditProtectedBranchMemberOptions{
		AccessLevel: gongfeng.Ptr(opts.AccessLevel),
	}); err != nil {
		return provider.Wrap(model.PlatformTencentCode, "UpdateProtectedBranchMember", err)
	}
	return nil
}

func (t *Provider) RemoveProtectedBranchMember(ctx context.Context, owner, repo, branch string, userID int) error {
	if _, err := t.client.Branches.DeleteProtectedBranchMember(ctx, pid(owner, repo), branch, userID); err != nil {
		return provider.Wrap(model.PlatformTencentCode, "RemoveProtectedBranchMember", err)
	}
	return nil
}

// ===========================================================================
// Notes (MR/Issue comments)
// ===========================================================================

// CreateMRNote implements TencentCodeExtras. The wire path is the PLURAL
// merge_requests/{iid}/notes（工蜂命名怪癖，SDK 原样编码，勿"修正"）；
// body 必填，本地 fail-fast（同 AddProtectedBranchMember 的 typed 校验
// 口径——零值落 wire 只会得到 4xx）。
func (t *Provider) CreateMRNote(ctx context.Context, owner, repo string, mrIID int, opts CreateMRNoteOptions) (*MRNote, error) {
	if opts.Body == "" {
		return nil, provider.Wrapf(model.PlatformTencentCode, "CreateMRNote", "%w: body is required", provider.ErrInvalidInput)
	}
	sdkOpts := &gongfeng.CreateMergeRequestNoteOptions{
		Body: gongfeng.Ptr(opts.Body),
	}
	if opts.Path != "" {
		sdkOpts.Path = gongfeng.Ptr(opts.Path)
	}
	if opts.Line != "" {
		sdkOpts.Line = gongfeng.Ptr(opts.Line)
	}
	if opts.LineType != "" {
		sdkOpts.LineType = gongfeng.Ptr(opts.LineType)
	}
	if opts.ReviewerState != "" {
		sdkOpts.ReviewerState = gongfeng.Ptr(opts.ReviewerState)
	}
	note, _, err := t.client.Notes.CreateMergeRequestNote(ctx, pid(owner, repo), mrIID, sdkOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "CreateMRNote", err)
	}
	return noteToMRNote(note), nil
}

// ListMRNotes implements TencentCodeExtras. page<=0 → 平台默认首页，
// perPage<=0 → 平台默认页大小（listOptions 经 omitempty 两者皆可省略）。
func (t *Provider) ListMRNotes(ctx context.Context, owner, repo string, mrIID int, page, perPage int) ([]*MRNote, error) {
	sdkOpts := &gongfeng.ListMergeRequestNotesOptions{
		ListOptions: listOptions(page, perPage),
	}
	notes, _, err := t.client.Notes.ListMergeRequestNotes(ctx, pid(owner, repo), mrIID, sdkOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "ListMRNotes", err)
	}
	result := make([]*MRNote, 0, len(notes))
	for _, n := range notes {
		result = append(result, noteToMRNote(n))
	}
	return result, nil
}

// GetMRNote implements TencentCodeExtras.
func (t *Provider) GetMRNote(ctx context.Context, owner, repo string, mrIID, noteID int) (*MRNote, error) {
	note, _, err := t.client.Notes.GetMergeRequestNote(ctx, pid(owner, repo), mrIID, noteID)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "GetMRNote", err)
	}
	return noteToMRNote(note), nil
}

// UpdateMRNote implements TencentCodeExtras. body 必填（CreateMRNote 同
// 口径）；reviewer_state 可选。
func (t *Provider) UpdateMRNote(ctx context.Context, owner, repo string, mrIID, noteID int, opts UpdateMRNoteOptions) (*MRNote, error) {
	if opts.Body == "" {
		return nil, provider.Wrapf(model.PlatformTencentCode, "UpdateMRNote", "%w: body is required", provider.ErrInvalidInput)
	}
	sdkOpts := &gongfeng.UpdateMergeRequestNoteOptions{
		Body: gongfeng.Ptr(opts.Body),
	}
	if opts.ReviewerState != "" {
		sdkOpts.ReviewerState = gongfeng.Ptr(opts.ReviewerState)
	}
	note, _, err := t.client.Notes.UpdateMergeRequestNote(ctx, pid(owner, repo), mrIID, noteID, sdkOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "UpdateMRNote", err)
	}
	return noteToMRNote(note), nil
}

// CreateIssueNote implements TencentCodeExtras. body 必填（本地 fail-fast
// 同 CreateMRNote）。
func (t *Provider) CreateIssueNote(ctx context.Context, owner, repo string, issueID int, opts CreateIssueNoteOptions) (*IssueNote, error) {
	if opts.Body == "" {
		return nil, provider.Wrapf(model.PlatformTencentCode, "CreateIssueNote", "%w: body is required", provider.ErrInvalidInput)
	}
	note, _, err := t.client.Notes.CreateIssueNote(ctx, pid(owner, repo), issueID,
		&gongfeng.CreateIssueNoteOptions{Body: gongfeng.Ptr(opts.Body)})
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "CreateIssueNote", err)
	}
	return noteToIssueNote(note), nil
}

// ListIssueNotes implements TencentCodeExtras.
func (t *Provider) ListIssueNotes(ctx context.Context, owner, repo string, issueID int, page, perPage int) ([]*IssueNote, error) {
	sdkOpts := &gongfeng.ListIssueNotesOptions{
		ListOptions: listOptions(page, perPage),
	}
	notes, _, err := t.client.Notes.ListIssueNotes(ctx, pid(owner, repo), issueID, sdkOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "ListIssueNotes", err)
	}
	result := make([]*IssueNote, 0, len(notes))
	for _, n := range notes {
		result = append(result, noteToIssueNote(n))
	}
	return result, nil
}

// GetIssueNote implements TencentCodeExtras.
func (t *Provider) GetIssueNote(ctx context.Context, owner, repo string, issueID, noteID int) (*IssueNote, error) {
	note, _, err := t.client.Notes.GetIssueNote(ctx, pid(owner, repo), issueID, noteID)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "GetIssueNote", err)
	}
	return noteToIssueNote(note), nil
}

// UpdateIssueNote implements TencentCodeExtras. body 必填（唯一字段，本地
// fail-fast 同 CreateIssueNote）。
func (t *Provider) UpdateIssueNote(ctx context.Context, owner, repo string, issueID, noteID int, opts UpdateIssueNoteOptions) (*IssueNote, error) {
	if opts.Body == "" {
		return nil, provider.Wrapf(model.PlatformTencentCode, "UpdateIssueNote", "%w: body is required", provider.ErrInvalidInput)
	}
	note, _, err := t.client.Notes.UpdateIssueNote(ctx, pid(owner, repo), issueID, noteID,
		&gongfeng.UpdateIssueNoteOptions{Body: gongfeng.Ptr(opts.Body)})
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "UpdateIssueNote", err)
	}
	return noteToIssueNote(note), nil
}

// ===========================================================================
// Helpers to convert SDK types to extras types
// ===========================================================================

func reviewToCodeReview(r *gongfeng.Review) *CodeReview {
	cr := &CodeReview{
		ID:          r.ID,
		ProjectID:   r.ProjectID,
		Title:       r.Title,
		Description: r.Description,
		State:       r.State,
		CreatedAt:   r.CreatedAt.String(),
		UpdatedAt:   r.UpdatedAt.String(),
	}
	if r.Author != nil {
		cr.Author = convertUser(r.Author)
	}
	return cr
}

func reviewToMRReview(r *gongfeng.Review) *MRReview {
	mr := &MRReview{
		ID:          r.ID,
		ProjectID:   r.ProjectID,
		State:       r.State,
		Title:       r.Title,
		Description: r.Description,
		CreatedAt:   r.CreatedAt.String(),
		UpdatedAt:   r.UpdatedAt.String(),
	}
	if r.Author != nil {
		mr.Author = convertUser(r.Author)
	}
	return mr
}

// noteToMRNote maps a gongfeng.Note (shared MR/Issue wire shape) onto the
// adapter's MRNote; timestamps render in the SDK's canonical +08:00 layout.
func noteToMRNote(n *gongfeng.Note) *MRNote {
	mn := &MRNote{
		ID:           n.ID,
		Body:         n.Body,
		Attachment:   n.Attachment,
		CreatedAt:    n.CreatedAt.String(),
		UpdatedAt:    n.UpdatedAt.String(),
		System:       n.System,
		NoteableID:   n.NoteableID,
		NoteableType: n.NoteableType,
	}
	if n.Author != nil {
		mn.Author = convertUser(n.Author)
	}
	return mn
}

// noteToIssueNote maps a gongfeng.Note onto the adapter's IssueNote.
func noteToIssueNote(n *gongfeng.Note) *IssueNote {
	in := &IssueNote{
		ID:           n.ID,
		Body:         n.Body,
		Attachment:   n.Attachment,
		CreatedAt:    n.CreatedAt.String(),
		UpdatedAt:    n.UpdatedAt.String(),
		System:       n.System,
		NoteableID:   n.NoteableID,
		NoteableType: n.NoteableType,
	}
	if n.Author != nil {
		in.Author = convertUser(n.Author)
	}
	return in
}
