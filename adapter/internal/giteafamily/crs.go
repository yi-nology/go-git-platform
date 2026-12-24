package giteafamily

import (
	"context"
	"strconv"
	"time"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// --- change requests ---

// FamilyPRBranchInfo is the family's PR head/base pointer.
type FamilyPRBranchInfo struct {
	Ref string
	Sha string
}

// FamilyPullRequest is the slice of the family's pull-request object the
// engine consumes. Gitea's fork adds RequestedReviewers and Draft; the
// engine's CRPointersHaveReviewers/PRWireHasDraft dialect parameters decide
// which adapter fields are live.
type FamilyPullRequest struct {
	ID                 int64
	Index              int64
	Title              string
	Body               string
	State              string // the family's issue state vocabulary
	HTMLURL            string
	Poster             *User
	Labels             []*Label
	Assignees          []*User
	RequestedReviewers []*User // gitea only; empty on Forgejo
	Draft              bool    // gitea only; false on Forgejo
	HasMerged          bool
	Merged             *time.Time
	MergeBase          string
	Base               *FamilyPRBranchInfo
	Head               *FamilyPRBranchInfo
	Created            *time.Time
	Updated            *time.Time
	Closed             *time.Time
}

// FamilyCreatePullRequestOption mirrors the family's PR create body.
// Labels carries resolved numeric label IDs (both SDKs model the field as
// []int64; the engine resolves names through ResolveLabelIDs, issue #233).
type FamilyCreatePullRequestOption struct {
	Head   string
	Base   string
	Title  string
	Body   string
	Labels []int64
}

// FamilyListPullRequestsOptions mirrors the family's PR list query (State is
// the family's open/closed list vocabulary).
type FamilyListPullRequestsOptions struct {
	ListOptions ListOptions
	State       string
}

// FamilyEditPullRequestOption mirrors the family's PR edit body.
type FamilyEditPullRequestOption struct {
	Title string
	Body  *string
	Base  string
	State *string
	// Assignees 全量替换 PR 指派人（logins）：nil ⇒ wire null（服务端视为
	// 不变，既有行为）；非空 ⇒ 置值；空切片 ⇒ wire "[]"（2A 三态清空）。
	Assignees []string
}

// FamilyMergePullRequestOption mirrors the family's merge body
// (Style is merge/squash; DeleteBranchAfterMerge toggles source-branch
// cleanup).
type FamilyMergePullRequestOption struct {
	Style                  string
	Title                  string
	DeleteBranchAfterMerge *bool
}

// PRPort is the pull-request endpoint of the family SDK surface. The merge
// and list calls carry the underlying response's HTTP status alongside the
// error so the engine can implement the family's 405 recovery (merge of an
// already-merged PR) and the list total.
type PRPort interface {
	CreatePullRequest(ctx context.Context, owner, repo string, opt FamilyCreatePullRequestOption) (*FamilyPullRequest, error)
	GetPullRequest(ctx context.Context, owner, repo string, index int64) (*FamilyPullRequest, error)
	ListPullRequests(ctx context.Context, owner, repo string, opt FamilyListPullRequestsOptions) (prs []*FamilyPullRequest, total *int, err error)
	MergePullRequest(ctx context.Context, owner, repo string, index int64, opt FamilyMergePullRequestOption) (status int, err error)
	EditPullRequest(ctx context.Context, owner, repo string, index int64, opt FamilyEditPullRequestOption) (*FamilyPullRequest, error)
	ListPullRequestCommits(ctx context.Context, owner, repo string, index int64, opt ListOptions) ([]*Commit, error)
}

// CreateCR opens a change request.
func CreateCR(ctx context.Context, f Family, c PRPort, labels LabelPort, cache *backendutil.IDCache, opts provider.CreateCROptions) (*model.ChangeRequest, error) {
	// #160：gitea.dev/sdk 与 forgejo-sdk 的创建面均无 draft 参数——
	// Draft=true 显式拒绝（台账 Field:"opts.Draft" 登记），绝不静默产出
	// 非 draft CR；false 现行为逐字保留。
	if opts.Draft {
		return nil, provider.Wrap(f.Platform, "CreateCR", provider.ErrDraftNotSupported)
	}
	createOpt := FamilyCreatePullRequestOption{
		Head:  opts.SourceBranch,
		Base:  opts.TargetBranch,
		Title: opts.Title,
		Body:  opts.Description,
	}
	// 标签名 → 数字 ID（issue #233）：两个家族 SDK 的创建体都建模了
	// Labels []int64，旧实现丢弃 opts.Labels ⇒ 新 PR 永远无标签。
	if len(opts.Labels) > 0 {
		ids, err := ResolveLabelIDs(ctx, f, labels, cache, "CreateCR", opts.Owner, opts.Repo, opts.Labels)
		if err != nil {
			return nil, err
		}
		createOpt.Labels = ids
	}
	pr, err := c.CreatePullRequest(ctx, opts.Owner, opts.Repo, createOpt)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "CreateCR", err)
	}
	return ConvertPR(pr, f), nil
}

// GetCR fetches one change request.
func GetCR(ctx context.Context, f Family, c PRPort, owner, repo, number string) (*model.ChangeRequest, error) {
	n, err := backendutil.ParsePRNumber64(f.Platform, "GetCR", number)
	if err != nil {
		return nil, err
	}
	pr, err := c.GetPullRequest(ctx, owner, repo, n)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "GetCR", err)
	}
	return ConvertPR(pr, f), nil
}

// ListCRs lists change requests. The family's list endpoint filters by its
// open/closed vocabulary; when the backend's dialect parameter reports the
// narrow vocabulary (Forgejo) the engine maps the provider-uniform state
// onto it, otherwise it passes the provider state through.
func ListCRs(ctx context.Context, f Family, c PRPort, opts provider.ListCROptions) ([]*model.ChangeRequest, *int, error) {
	opts.Page, opts.PerPage = provider.NormalizePageOpts(opts.Page, opts.PerPage)
	// The family's list endpoint filters by its open/closed vocabulary; both
	// forks reject unknown values ("opened") by returning ALL pull requests,
	// so the provider-uniform state is always normalized.
	state := mapListState(opts.State)
	prs, total, err := c.ListPullRequests(ctx, opts.Owner, opts.Repo, FamilyListPullRequestsOptions{
		State:       state,
		ListOptions: ListOptions{Page: opts.Page, PageSize: opts.PerPage},
	})
	if err != nil {
		return nil, nil, provider.Wrap(f.Platform, "ListCRs", err)
	}
	crs := make([]*model.ChangeRequest, 0, len(prs))
	for _, pr := range prs {
		cr := ConvertPR(pr, f)
		if cr == nil {
			continue
		}
		// The family list endpoint has no head-ref filter: apply the unified
		// SourceBranch/TargetBranch filters to the served page (same shape as
		// GitHub's SourceBranch post-filter, issue #78). A filtered page can
		// be short while later pages still match.
		if opts.SourceBranch != "" && cr.SourceBranch != opts.SourceBranch {
			continue
		}
		if opts.TargetBranch != "" && cr.TargetBranch != opts.TargetBranch {
			continue
		}
		crs = append(crs, cr)
	}
	// The family's list endpoints carry the total only in X-Total-Count;
	// without the header the count is unknown and reported as nil rather
	// than guessed from the page length. An authoritative 0 is reported as
	// *0, never folded into nil (issue #248).
	return crs, total, nil
}

// mapListState normalizes the provider-uniform CR state ("opened"/"closed"/
// "merged") to the family's open/closed list filter. "merged" has no list
// filter and is the closest superset ("closed").
//
// **未指定状态(零值)⇒ 平台的显式 "all"**(issue #295):家族的 pull list
// 端点把省略的 state 缺省当 open,省略参数照样只拿到 open ⇒ closed/merged
// 的 **静默丢失**(GitHub / Gitee / GitCode 同病;GitLab / 工蜂 才是省略=全部)。
// 以前落到 "open" 或不加过滤都不是"全部"。
func mapListState(s model.CRState) string {
	switch s {
	case model.CRStateClosed, model.CRStateMerged:
		return "closed"
	case model.CRStateOpened:
		return "open"
	default:
		return "all"
	}
}

// MergeCR merges a change request. The family returns 405 when the PR is
// already merged; the engine recovers by re-fetching the CR when the current
// state is merged.
func MergeCR(ctx context.Context, f Family, c PRPort, owner, repo, number string, opts provider.MergeCROptions) (*model.ChangeRequest, error) {
	n, err := backendutil.ParsePRNumber64(f.Platform, "MergeCR", number)
	if err != nil {
		return nil, err
	}
	style := "merge"
	if opts.Squash {
		style = "squash"
	}
	deleteBranch := opts.RemoveSourceBranch
	status, err := c.MergePullRequest(ctx, owner, repo, n, FamilyMergePullRequestOption{
		Style:                  style,
		Title:                  opts.MergeCommitMessage,
		DeleteBranchAfterMerge: &deleteBranch,
	})
	// go-gitea 等客户端对部分非 2xx（如空 diff PR 的 405 "Please try again later"）
	// 不置 err，仅凭 err 判断会把"未合并"当成功返回，上层状态机谎报 MERGED。
	// 统一兜底：非 2xx 一律转为错误，交给下面的 405 恢复分支/错误路径处理。
	if err == nil && status/100 != 2 {
		err = oekiterrors.Newf("merge pull request: HTTP %d", status)
	}
	if err != nil {
		if status == 405 {
			cr, getErr := GetCR(ctx, f, c, owner, repo, number)
			if getErr == nil && cr.State == model.CRStateMerged {
				return cr, nil
			}
		}
		return nil, familyError(f, "MergeCR", status, err)
	}
	return GetCR(ctx, f, c, owner, repo, number)
}

// CloseCR closes a change request.
func CloseCR(ctx context.Context, f Family, c PRPort, owner, repo, number string) (*model.ChangeRequest, error) {
	n, err := backendutil.ParsePRNumber64(f.Platform, "CloseCR", number)
	if err != nil {
		return nil, err
	}
	state := "closed"
	if _, err := c.EditPullRequest(ctx, owner, repo, n, FamilyEditPullRequestOption{State: &state}); err != nil {
		return nil, provider.Wrap(f.Platform, "CloseCR", err)
	}
	return GetCR(ctx, f, c, owner, repo, number)
}

// ReopenCR reopens a change request.
func ReopenCR(ctx context.Context, f Family, c PRPort, owner, repo, number string) (*model.ChangeRequest, error) {
	n, err := backendutil.ParsePRNumber64(f.Platform, "ReopenCR", number)
	if err != nil {
		return nil, err
	}
	state := "open"
	pr, err := c.EditPullRequest(ctx, owner, repo, n, FamilyEditPullRequestOption{State: &state})
	if err != nil {
		return nil, provider.Wrap(f.Platform, "ReopenCR", err)
	}
	return ConvertPR(pr, f), nil
}

// UpdateCR edits a change request; empty fields leave the value unchanged.
func UpdateCR(ctx context.Context, f Family, c PRPort, owner, repo, number string, opts provider.UpdateCROptions) (*model.ChangeRequest, error) {
	n, err := backendutil.ParsePRNumber64(f.Platform, "UpdateCR", number)
	if err != nil {
		return nil, err
	}
	// 全零短路（T2 放行条件①）：family SDK 的 EditPullRequestOption 全字段
	// 无 omitempty——全零 PATCH 会携带 title:""/body:null/assignees:null/
	// milestone:0，违反「全零 options 不得携带字段」断言。legacy 与 patch
	// 字段全空才短路到 GetCR（读当前 CR，零写入），镜像 issues 侧。
	if opts.Title == "" && opts.Description == "" && opts.TargetBranch == "" &&
		len(opts.Assignees) == 0 && opts.DescriptionPatch == nil && opts.AssigneesPatch == nil {
		return GetCR(ctx, f, c, owner, repo, number)
	}
	editOpts := FamilyEditPullRequestOption{}
	if opts.Title != "" {
		editOpts.Title = opts.Title
	}
	// 三态收编（2A）：ResolveDescription 非 specified 不动；specified
	// 空值即清空（new("") ⇒ wire "body":""）。
	if desc, ok := opts.ResolveDescription(); ok {
		editOpts.Body = new(desc)
	}
	if opts.TargetBranch != "" {
		editOpts.Base = opts.TargetBranch
	}
	// 三态收编（2A）：ResolveAssignees 非 specified 不动（nil ⇒ wire
	// null）；清空时 []string{} ⇒ wire "assignees":[]。
	if as, ok := opts.ResolveAssignees(); ok {
		editOpts.Assignees = as
	}
	pr, err := c.EditPullRequest(ctx, owner, repo, n, editOpts)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "UpdateCR", err)
	}
	return ConvertPR(pr, f), nil
}

// ConvertPR maps a family PullRequest to the provider shape. The engine reads
// the dialect parameters: CRPointersHaveReviewers (gitea) uses the wire's
// RequestedReviewers; PRWireHasDraft (gitea) uses the wire's Draft; Forgejo
// folds reviewers into Assignees and always reports Draft=false.
func ConvertPR(pr *FamilyPullRequest, f Family) *model.ChangeRequest {
	if pr == nil {
		return nil
	}
	var author *model.CRUser
	if pr.Poster != nil {
		author = &model.CRUser{ID: pr.Poster.ID, Username: pr.Poster.UserName, AvatarURL: pr.Poster.AvatarURL}
	}
	var labels []string
	for _, l := range pr.Labels {
		if l != nil {
			labels = append(labels, l.Name)
		}
	}
	var assignees []*model.CRUser
	for _, a := range pr.Assignees {
		if a != nil {
			assignees = append(assignees, &model.CRUser{ID: a.ID, Username: a.UserName, AvatarURL: a.AvatarURL})
		}
	}
	var reviewers []*model.CRUser
	if f.CRPointersHaveReviewers {
		for _, r := range pr.RequestedReviewers {
			if r != nil {
				reviewers = append(reviewers, &model.CRUser{ID: r.ID, Username: r.UserName, AvatarURL: r.AvatarURL})
			}
		}
	} else {
		// Forgejo has no separate RequestedReviewers; the wire folds them
		// into Assignees, so the reviewers surface mirrors assignees.
		reviewers = assignees
	}
	cr := &model.ChangeRequest{
		ID:          pr.ID,
		Number:      strconv.FormatInt(pr.Index, 10),
		Title:       pr.Title,
		Description: pr.Body,
		State:       provider.MapBoolStateToCR(pr.State, pr.HasMerged),
		Author:      author,
		Assignees:   assignees,
		Reviewers:   reviewers,
		Labels:      labels,
		WebURL:      pr.HTMLURL,
	}
	if f.PRWireHasDraft {
		cr.Draft = pr.Draft
	}
	if pr.Head != nil {
		cr.SourceBranch = pr.Head.Ref
		cr.HeadSHA = pr.Head.Sha
	}
	if pr.Base != nil {
		cr.TargetBranch = pr.Base.Ref
		cr.BaseSHA = pr.Base.Sha
		cr.StartSHA = pr.Base.Sha // family exposes no distinct merge-base
	}
	if pr.Created != nil {
		cr.CreatedAt = *pr.Created
	}
	if pr.Updated != nil {
		cr.UpdatedAt = *pr.Updated
	}
	return cr
}

// ListCRComments lists the comments on a change request (the provider
// surface carries no pagination parameters; the engine walks the family
// issue-comment endpoint).
func ListCRComments(ctx context.Context, f Family, c IssuePort, owner, repo, number string) ([]*model.CRComment, error) {
	n, err := backendutil.ParsePRNumber64(f.Platform, "ListCRComments", number)
	if err != nil {
		return nil, err
	}
	comments, err := backendutil.AllPages(func(page int) ([]*FamilyComment, error) {
		return c.ListIssueComments(ctx, owner, repo, n, ListIssueCommentsOptions{
			ListOptions: ListOptions{Page: page, PageSize: backendutil.IssueCommentPageSize},
		})
	})
	if err != nil {
		return nil, provider.Wrap(f.Platform, "ListCRComments", err)
	}
	result := make([]*model.CRComment, 0, len(comments))
	for _, c := range comments {
		cc := &model.CRComment{ID: c.ID, Body: c.Body, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}
		if c.Poster != nil {
			cc.Author = &model.CRUser{ID: c.Poster.ID, Username: c.Poster.UserName, AvatarURL: c.Poster.AvatarURL}
		}
		result = append(result, cc)
	}
	return result, nil
}

// ListCRCommits lists the commits on a change request (the provider surface
// carries no pagination parameters; the engine walks the family endpoint).
func ListCRCommits(ctx context.Context, f Family, c PRPort, owner, repo, number string) ([]*model.CRCommit, error) {
	n, err := backendutil.ParsePRNumber64(f.Platform, "ListCRCommits", number)
	if err != nil {
		return nil, err
	}
	commits, err := backendutil.AllPages(func(page int) ([]*Commit, error) {
		return c.ListPullRequestCommits(ctx, owner, repo, n, ListOptions{Page: page, PageSize: f.PageSize})
	})
	if err != nil {
		return nil, provider.Wrap(f.Platform, "ListCRCommits", err)
	}
	result := make([]*model.CRCommit, 0, len(commits))
	for _, c := range commits {
		if c == nil {
			continue
		}
		cc := &model.CRCommit{SHA: c.SHA, CreatedAt: c.Created}
		cc.Message = c.Message
		if c.AuthorName != "" {
			cc.Author = &model.CRUser{Name: c.AuthorName}
		}
		result = append(result, cc)
	}
	return result, nil
}

// UpdateCRLabels adds labels to a change request by name-or-ID: numeric
// strings pass through as IDs (the family's label endpoint takes IDs);
// everything else is resolved to an ID through the shared cached resolver.
func UpdateCRLabels(ctx context.Context, f Family, c IssuePort, labelCache LabelPort, cache *backendutil.IDCache, owner, repo, number string, names []string) error {
	n, err := backendutil.ParsePRNumber64(f.Platform, "UpdateCRLabels", number)
	if err != nil {
		return err
	}
	labelIDs := make([]int64, 0, len(names))
	for _, l := range names {
		if id, err := strconv.ParseInt(l, 10, 64); err == nil {
			labelIDs = append(labelIDs, id)
			continue
		}
		id, err := ResolveLabelID(ctx, f, labelCache, cache, "UpdateCRLabels", owner, repo, l)
		if err != nil {
			return err
		}
		labelIDs = append(labelIDs, id)
	}
	if err := c.AddIssueLabels(ctx, owner, repo, n, IssueLabelsOption{Labels: labelIDs}); err != nil {
		return provider.Wrap(f.Platform, "UpdateCRLabels", err)
	}
	return nil
}
