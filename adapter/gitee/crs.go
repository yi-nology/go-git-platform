package gitee

import (
	"context"
	"strconv"
	"strings"

	gitee "github.com/next-bin/go-gitee/gitee"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// CreateCR implements provider.ChangeRequestManager.
func (p *Provider) CreateCR(ctx context.Context, opts provider.CreateCROptions) (*model.ChangeRequest, error) {
	createOpts := &gitee.CreatePullRequestOptions{
		Title:             gitee.String(opts.Title),
		Head:              gitee.String(opts.SourceBranch),
		Base:              gitee.String(opts.TargetBranch),
		Body:              gitee.String(opts.Description),
		Labels:            gitee.String(strings.Join(opts.Labels, ",")),
		PruneSourceBranch: gitee.Bool(opts.RemoveSourceBranch),
	}
	// Draft=true 才下发（#160）：false 保持 wire 逐字不变。
	if opts.Draft {
		createOpts.Draft = gitee.Bool(true)
	}
	pr, _, err := p.client.PullRequests.Create(ctx, backendutil.Esc(opts.Owner), backendutil.Esc(opts.Repo), createOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "CreateCR", err)
	}
	return convertPullRequest(pr), nil
}

// GetCR implements provider.ChangeRequestManager.
func (p *Provider) GetCR(ctx context.Context, owner, repo, number string) (*model.ChangeRequest, error) {
	n, err := backendutil.ParsePRNumber(model.PlatformGitee, "GetCR", number)
	if err != nil {
		return nil, err
	}
	pr, _, err := p.client.PullRequests.Get(ctx, backendutil.Esc(owner), backendutil.Esc(repo), n)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "GetCR", err)
	}
	return convertPullRequest(pr), nil
}

// ListCRs implements provider.ChangeRequestManager.
func (p *Provider) ListCRs(ctx context.Context, opts provider.ListCROptions) ([]*model.ChangeRequest, *int, error) {
	page, perPage := provider.NormalizePageOpts(opts.Page, opts.PerPage)
	listOpts := &gitee.PullRequestListOptions{
		Page:    gitee.Int(page),
		PerPage: gitee.Int(perPage),
	}
	// 空 State = 不过滤(全部)：Gitee 对省略的 state 缺省按 open 处理，
	// 省略参数会静默丢掉 closed/merged（issue #295）。零值映射到平台的
	// 显式 all 词表并落线（#240 曾改成省略参数，仍只拿到 open）。
	listOpts.State = gitee.String(mapCRStateForGitee(opts.State))
	if opts.SourceBranch != "" {
		listOpts.Head = gitee.String(opts.SourceBranch)
	}
	if opts.TargetBranch != "" {
		listOpts.Base = gitee.String(opts.TargetBranch)
	}
	prs, resp, err := p.client.PullRequests.List(ctx, backendutil.Esc(opts.Owner), backendutil.Esc(opts.Repo), listOpts)
	if err != nil {
		return nil, nil, provider.Wrap(model.PlatformGitee, "ListCRs", err)
	}
	result := make([]*model.ChangeRequest, 0, len(prs))
	for _, pr := range prs {
		result = append(result, convertPullRequest(pr))
	}
	// X-Total-Count is authoritative when present; without it the count is
	// unknown (nil) rather than the page length. fallback -1 keeps an
	// authoritative 0 distinct from a missing header (issue #248).
	var total *int
	if resp != nil && resp.Response != nil {
		if t := provider.ParseTotalCountHeader(resp.Header, -1); t >= 0 {
			total = &t
		}
	}
	return result, total, nil
}

// MergeCR implements provider.ChangeRequestManager.
func (p *Provider) MergeCR(ctx context.Context, owner, repo, number string, opts provider.MergeCROptions) (*model.ChangeRequest, error) {
	n, err := backendutil.ParsePRNumber(model.PlatformGitee, "MergeCR", number)
	if err != nil {
		return nil, err
	}
	mergeOpts := &gitee.MergePullRequestOptions{
		PruneSourceBranch: gitee.Bool(opts.RemoveSourceBranch),
		Description:       gitee.String(opts.MergeCommitMessage),
	}
	if opts.Squash {
		mergeOpts.MergeMethod = gitee.String("squash")
	}
	_, err = p.client.PullRequests.Merge(ctx, backendutil.Esc(owner), backendutil.Esc(repo), n, mergeOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "MergeCR", err)
	}
	return p.GetCR(ctx, owner, repo, number)
}

// CloseCR implements provider.ChangeRequestManager.
func (p *Provider) CloseCR(ctx context.Context, owner, repo, number string) (*model.ChangeRequest, error) {
	return p.patchCR(ctx, owner, repo, number, &gitee.UpdatePullRequestOptions{
		State: gitee.String("closed"),
	}, "CloseCR")
}

// ReopenCR implements provider.ChangeRequestManager.
func (p *Provider) ReopenCR(ctx context.Context, owner, repo, number string) (*model.ChangeRequest, error) {
	return p.patchCR(ctx, owner, repo, number, &gitee.UpdatePullRequestOptions{
		State: gitee.String("open"),
	}, "ReopenCR")
}

// UpdateCR implements provider.ChangeRequestManager.
func (p *Provider) UpdateCR(ctx context.Context, owner, repo, number string, opts provider.UpdateCROptions) (*model.ChangeRequest, error) {
	n, err := backendutil.ParsePRNumber(model.PlatformGitee, "UpdateCR", number)
	if err != nil {
		return nil, err
	}
	// Gitee 的 assignee 线路是独立的 add/remove 端点（PATCH pull 不带
	// assignee 字段）——全量替换走读改写收敛差集。三态（2A）：
	// ResolveAssignees 非 specified 不动；specified 空集 = 删光当前
	// ——setCRAssignees 无内部 len 门，assigneeDiff 对空目标产出全量
	// toRemove 逐个 remove。并发编辑下有丢更新窗口（mapping 分歧已
	// 登记）。
	// 「"" = 不变」逐字段兑现（issue #88）：go-gitee 的选项字段是
	// *string+omitempty，omitempty 只省略 nil 指针——gitee.String("") 非
	// nil ⇒ 空串照上 wire，单字段更新会清空对侧字段（或 422）。与同文件
	// UpdateIssue 的条件落线对齐。
	patchOpts := &gitee.UpdatePullRequestOptions{}
	if opts.Title != "" {
		patchOpts.Title = gitee.String(opts.Title)
	}
	if desc, ok := opts.ResolveDescription(); ok {
		patchOpts.Body = gitee.String(desc) // 清空 ⇒ "body":""
	}
	var rmw *model.ChangeRequest
	if as, ok := opts.ResolveAssignees(); ok {
		if rmw, err = p.setCRAssignees(ctx, owner, repo, n, as); err != nil {
			return nil, err
		}
	}
	// 编辑面无变更、指派走 patch 线：RMW 即完整更新，跳过尾随空 PATCH
	// ——giteafamily T4「labels 侧端点后跳过尾随 EditIssue」同形（契约
	// 断言以侧端点为最后一条请求）。AssigneesPatch 非 nil ⇒
	// ResolveAssignees 必 specified ⇒ setCRAssignees 必已调用且成功路径
	// 恒返回非 nil。legacy Assignees 线保留既有「RMW 后必落 PATCH」
	// wire（TestUpdateCRAssignees_RMWDiff 钉住），故本门只 gate patch 线。
	if patchOpts.Title == nil && patchOpts.Body == nil && opts.AssigneesPatch != nil {
		return rmw, nil
	}
	return p.patchCR(ctx, owner, repo, number, patchOpts, "UpdateCR")
}

// setCRAssignees converges the CR's assignee set to target via the platform's
// add/remove endpoints (each call comma-joins its batch). An empty target
// removes every current assignee: there is no internal len(target)>0 gate —
// assigneeDiff yields the full toRemove set. Returns the CR as of the last
// write (or the read snapshot when the diff is empty) so callers that skip a
// trailing no-op PATCH can still return a value.
func (p *Provider) setCRAssignees(ctx context.Context, owner, repo string, n int, target []string) (*model.ChangeRequest, error) {
	cr, err := p.GetCR(ctx, owner, repo, strconv.Itoa(n))
	if err != nil {
		return nil, err
	}
	toAdd, toRemove := assigneeDiff(cr.Assignees, target)
	if len(toAdd) > 0 {
		pr, _, err := p.client.PullRequests.AddAssignees(ctx, backendutil.Esc(owner), backendutil.Esc(repo), n, toAdd)
		if err != nil {
			return nil, provider.Wrap(model.PlatformGitee, "UpdateCR", err)
		}
		cr = convertPullRequest(pr)
	}
	if len(toRemove) > 0 {
		pr, _, err := p.client.PullRequests.RemoveAssignees(ctx, backendutil.Esc(owner), backendutil.Esc(repo), n, toRemove)
		if err != nil {
			return nil, provider.Wrap(model.PlatformGitee, "UpdateCR", err)
		}
		cr = convertPullRequest(pr)
	}
	return cr, nil
}

// assigneeDiff computes the add/remove batches that converge the current
// assignee list to target (login matching is case-insensitive).
func assigneeDiff(current []*model.CRUser, target []string) (toAdd, toRemove []string) {
	currentSet := make(map[string]struct{}, len(current))
	for _, a := range current {
		if a != nil && a.Username != "" {
			currentSet[strings.ToLower(a.Username)] = struct{}{}
		}
	}
	targetSet := make(map[string]struct{}, len(target))
	for _, t := range target {
		targetSet[strings.ToLower(t)] = struct{}{}
	}
	for _, t := range target {
		if _, ok := currentSet[strings.ToLower(t)]; !ok {
			toAdd = append(toAdd, t)
		}
	}
	for _, a := range current {
		if a != nil && a.Username != "" {
			if _, ok := targetSet[strings.ToLower(a.Username)]; !ok {
				toRemove = append(toRemove, a.Username)
			}
		}
	}
	return toAdd, toRemove
}

// patchCR applies a PATCH /pulls/{number} update via the SDK.
func (p *Provider) patchCR(ctx context.Context, owner, repo, number string, opts *gitee.UpdatePullRequestOptions, op string) (*model.ChangeRequest, error) {
	n, err := backendutil.ParsePRNumber(model.PlatformGitee, op, number)
	if err != nil {
		return nil, err
	}
	pr, _, err := p.client.PullRequests.Edit(ctx, backendutil.Esc(owner), backendutil.Esc(repo), n, opts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, op, err)
	}
	return convertPullRequest(pr), nil
}

// UpdateCRLabels implements provider.ChangeRequestManager.
func (p *Provider) UpdateCRLabels(ctx context.Context, owner, repo, number string, labels []string) error {
	n, err := backendutil.ParsePRNumber(model.PlatformGitee, "UpdateCRLabels", number)
	if err != nil {
		return err
	}
	_, _, err = p.client.PullRequests.ReplaceLabels(ctx, backendutil.Esc(owner), backendutil.Esc(repo), n, labels)
	if err != nil {
		return provider.Wrap(model.PlatformGitee, "UpdateCRLabels", err)
	}
	return nil
}

// ListCRComments implements provider.ChangeRequestManager. The provider
// interface exposes no paging parameters, so pagination is exhausted via
// backendutil.AllPages (Gitee's per_page caps at 100; fetch until an empty
// page).
func (p *Provider) ListCRComments(ctx context.Context, owner, repo, number string) ([]*model.CRComment, error) {
	n, err := backendutil.ParsePRNumber(model.PlatformGitee, "ListCRComments", number)
	if err != nil {
		return nil, err
	}
	comments, err := backendutil.AllPages(func(page int) ([]*gitee.PullRequestComments, error) {
		list, _, err := p.client.PullRequests.ListComments(ctx, backendutil.Esc(owner), backendutil.Esc(repo), n, &gitee.PullRequestCommentListOptions{
			Page:    gitee.Int(page),
			PerPage: gitee.Int(100),
		})
		return list, err
	})
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "ListCRComments", err)
	}
	result := make([]*model.CRComment, 0, len(comments))
	for _, c := range comments {
		result = append(result, convertPRComment(c))
	}
	return result, nil
}

// ListCRCommits implements provider.ChangeRequestManager. The go-gitee
// SDK's PullRequests.ListCommits takes no options at all, so there is no
// pagination parameter to exhaust — the platform returns what it returns
// in a single response.
func (p *Provider) ListCRCommits(ctx context.Context, owner, repo, number string) ([]*model.CRCommit, error) {
	n, err := backendutil.ParsePRNumber(model.PlatformGitee, "ListCRCommits", number)
	if err != nil {
		return nil, err
	}
	commits, _, err := p.client.PullRequests.ListCommits(ctx, backendutil.Esc(owner), backendutil.Esc(repo), n)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "ListCRCommits", err)
	}
	result := make([]*model.CRCommit, 0, len(commits))
	for _, c := range commits {
		result = append(result, convertPRCommit(c))
	}
	return result, nil
}

var _ provider.ChangeRequestManager = (*Provider)(nil)

// mapCRStateForGitee maps the SDK CRState to gitee's pull-list vocabulary.
//
// **未指定状态(零值)⇒ 平台的显式 "all"**(issue #295)：Gitee 把省略的
// state 缺省当 open，省略参数照样只拿到 open ⇒ closed/merged 的 CR
// **静默丢失**；以前落到 "open" 亦同。必须发 state=all 才是不过滤。
func mapCRStateForGitee(s model.CRState) string {
	switch s {
	case model.CRStateClosed:
		return "closed"
	case model.CRStateMerged:
		return "merged"
	case model.CRStateOpened:
		return "open"
	default:
		return "all"
	}
}
