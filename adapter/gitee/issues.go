package gitee

import (
	"context"
	"math"
	"strconv"
	"strings"

	gitee "github.com/next-bin/go-gitee/gitee"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// ListIssues implements provider.IssueManager via the SDK.
func (p *Provider) ListIssues(ctx context.Context, opts provider.ListIssuesOptions) ([]*model.Issue, int, error) {
	page, perPage := provider.NormalizePageOpts(opts.Page, opts.PerPage)
	listOpts := &gitee.RepoIssueListOptions{
		Page:    gitee.Int(page),
		PerPage: gitee.Int(perPage),
	}
	// 空 State = 不过滤(全部)：Gitee 把省略的 state 缺省当 open，必须显式
	// 下发 state=all，否则 closed issue 静默丢失（issue #295）。
	state := "all"
	if opts.State != "" {
		state = string(opts.State)
	}
	listOpts.State = gitee.String(state)
	if opts.Assignee != "" {
		listOpts.Assignee = gitee.String(opts.Assignee)
	}
	if labels := provider.NormalizeIssueLabels(opts.Labels); labels != "" {
		listOpts.Labels = gitee.String(labels)
	}
	issues, _, err := p.client.Issues.ListByRepo(ctx, backendutil.Esc(opts.Owner), backendutil.Esc(opts.Repo), listOpts)
	if err != nil {
		return nil, 0, provider.Wrap(model.PlatformGitee, "ListIssues", err)
	}
	result := make([]*model.Issue, 0, len(issues))
	for _, i := range issues {
		result = append(result, convertIssue(i))
	}
	return result, len(result), nil
}

// GetIssue implements provider.IssueManager via the SDK.
func (p *Provider) GetIssue(ctx context.Context, owner, repo, number string) (*model.Issue, error) {
	issue, _, err := p.client.Issues.Get(ctx, backendutil.Esc(owner), backendutil.Esc(repo), number)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "GetIssue", err)
	}
	return convertIssue(issue), nil
}

// CreateIssue implements provider.IssueManager.
func (p *Provider) CreateIssue(ctx context.Context, opts provider.CreateIssueOptions) (*model.Issue, error) {
	createOpts := &gitee.CreateIssueOptions{
		Repo:  gitee.String(opts.Repo),
		Title: gitee.String(opts.Title),
	}
	if opts.Body != "" {
		createOpts.Body = gitee.String(opts.Body)
	}
	if len(opts.Labels) > 0 {
		createOpts.Labels = gitee.String(strings.Join(opts.Labels, ","))
	}
	if len(opts.Assignees) > 0 {
		createOpts.Assignee = gitee.String(strings.Join(opts.Assignees, ","))
	}
	if opts.Milestone != "" {
		m, err := strconv.Atoi(opts.Milestone)
		if err != nil {
			return nil, provider.Wrapf(model.PlatformGitee, "CreateIssue", "invalid milestone number %q: %w", opts.Milestone, provider.ErrInvalidInput)
		}
		createOpts.Milestone = gitee.Int(m)
	}
	issue, _, err := p.client.Issues.Create(ctx, backendutil.Esc(opts.Owner), createOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "CreateIssue", err)
	}
	return convertIssue(issue), nil
}

// UpdateIssue implements provider.IssueManager via the SDK.
func (p *Provider) UpdateIssue(ctx context.Context, owner, repo, number string, opts provider.UpdateIssueOptions) (*model.Issue, error) {
	updateOpts := &gitee.UpdateIssueOptions{
		Repo: gitee.String(repo),
	}
	// Title/State 守卫不动（legacy "" = 不变；State 无三态面）。
	if opts.Title != "" {
		updateOpts.Title = gitee.String(opts.Title)
	}
	// 三态收编（2A）：Resolve* 非 specified 不动；specified 空值即清空。
	// go-gitee 的选项字段是 *string+omitempty，omitempty 只省略 nil 指针
	// ——gitee.String("") 非 nil ⇒ 空串照上 wire（issue #88）——csv
	// 字段（body/assignee/labels）清空 ⇒ "":""（真实 API 拒收时空串
	// 422 也是诚实失败）。
	if body, ok := opts.ResolveBody(); ok {
		updateOpts.Body = gitee.String(body)
	}
	if opts.State != "" {
		updateOpts.State = gitee.String(string(opts.State))
	}
	if as, ok := opts.ResolveAssignees(); ok {
		updateOpts.Assignee = gitee.String(strings.Join(as, ",")) // 清空 ⇒ ""
	}
	if ls, ok := opts.ResolveLabels(); ok {
		updateOpts.Labels = gitee.String(strings.Join(ls, ",")) // 清空 ⇒ ""
	}
	if m, ok := opts.ResolveMilestone(); ok {
		if m == "" {
			// 清空 ⇒ wire "milestone":0（字段 *int+omitempty：非 nil 指针
			// 穿过 omitempty，0 照上；null 在本 SDK 不可达）。
			updateOpts.Milestone = gitee.Int(0)
		} else {
			mi, err := strconv.Atoi(m)
			if err != nil {
				return nil, provider.Wrapf(model.PlatformGitee, "UpdateIssue", "invalid milestone number %q: %w", m, provider.ErrInvalidInput)
			}
			updateOpts.Milestone = gitee.Int(mi)
		}
	}
	issue, _, err := p.client.Issues.Edit(ctx, backendutil.Esc(owner), number, updateOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "UpdateIssue", err)
	}
	return convertIssue(issue), nil
}

// CloseIssue implements provider.IssueManager.
func (p *Provider) CloseIssue(ctx context.Context, owner, repo, number string) (*model.Issue, error) {
	return p.patchIssueState(ctx, owner, repo, number, "closed", "CloseIssue")
}

// ReopenIssue implements provider.IssueManager.
func (p *Provider) ReopenIssue(ctx context.Context, owner, repo, number string) (*model.Issue, error) {
	return p.patchIssueState(ctx, owner, repo, number, "open", "ReopenIssue")
}

// patchIssueState flips an issue's state via the SDK's owner-scoped update.
func (p *Provider) patchIssueState(ctx context.Context, owner, repo, number, state, op string) (*model.Issue, error) {
	issue, _, err := p.client.Issues.Edit(ctx, backendutil.Esc(owner), number, &gitee.UpdateIssueOptions{
		Repo:  gitee.String(repo),
		State: gitee.String(state),
	})
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, op, err)
	}
	return convertIssue(issue), nil
}

// ListIssueComments implements provider.IssueManager via the SDK.
func (p *Provider) ListIssueComments(ctx context.Context, owner, repo, number string) ([]*model.IssueComment, error) {
	notes, err := backendutil.AllPages(func(page int) ([]*gitee.Note, error) {
		opts := &gitee.IssueCommentListByIssueOptions{
			Page:    gitee.Int(page),
			PerPage: gitee.Int(backendutil.IssueCommentPageSize),
		}
		batch, _, err := p.client.Issues.ListIssueComments(ctx, backendutil.Esc(owner), backendutil.Esc(repo), number, opts)
		return batch, err
	})
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "ListIssueComments", err)
	}
	result := make([]*model.IssueComment, 0, len(notes))
	for _, n := range notes {
		result = append(result, convertIssueComment(n))
	}
	return result, nil
}

// CreateIssueComment implements provider.IssueManager via the SDK.
func (p *Provider) CreateIssueComment(ctx context.Context, owner, repo, number, body string) (*model.IssueComment, error) {
	opts := &gitee.CreateIssueCommentOptions{
		Body: gitee.String(body),
	}
	note, _, err := p.client.Issues.CreateIssueComment(ctx, backendutil.Esc(owner), backendutil.Esc(repo), number, opts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "CreateIssueComment", err)
	}
	return convertIssueComment(note), nil
}

// UpdateIssueComment implements provider.IssueManager.
func (p *Provider) UpdateIssueComment(ctx context.Context, owner, repo, number string, commentID int64, body string) (*model.IssueComment, error) {
	if commentID < 0 || commentID > math.MaxInt32 {
		return nil, provider.Wrapf(model.PlatformGitee, "UpdateIssueComment", "comment id %d out of gitee's int32 range", commentID)
	}
	opts := &gitee.UpdateIssueCommentOptions{
		Body: gitee.String(body),
	}
	note, _, err := p.client.Issues.EditComment(ctx, backendutil.Esc(owner), backendutil.Esc(repo), commentID, opts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "UpdateIssueComment", err)
	}
	return convertIssueComment(note), nil
}

// DeleteIssueComment implements provider.IssueManager. The delete endpoint
// addresses the comment directly, so number is unused; gitee's comment IDs
// are int32 on the wire, so the same range guard as the edit path applies.
// Deletion is permanent; the platform only lets the comment's author
// perform it.
func (p *Provider) DeleteIssueComment(ctx context.Context, owner, repo, number string, commentID int64) error {
	if commentID < 0 || commentID > math.MaxInt32 {
		return provider.Wrapf(model.PlatformGitee, "DeleteIssueComment", "comment id %d out of gitee's int32 range", commentID)
	}
	if _, err := p.client.Issues.DeleteComment(ctx, backendutil.Esc(owner), backendutil.Esc(repo), commentID); err != nil {
		return provider.Wrap(model.PlatformGitee, "DeleteIssueComment", err)
	}
	return nil
}

// AddIssueLabels implements provider.IssueManager via the SDK.
func (p *Provider) AddIssueLabels(ctx context.Context, owner, repo, number string, labels []string) error {
	_, _, err := p.client.Issues.AddLabels(ctx, backendutil.Esc(owner), backendutil.Esc(repo), number, labels)
	if err != nil {
		return provider.Wrap(model.PlatformGitee, "AddIssueLabels", err)
	}
	return nil
}

// RemoveIssueLabel implements provider.IssueManager via the SDK. The label
// name is a path segment on the delete endpoint (issues #84: a name like
// "C#" truncated the URL at the fragment and deleted the wrong label).
func (p *Provider) RemoveIssueLabel(ctx context.Context, owner, repo, number, name string) error {
	_, err := p.client.Issues.RemoveLabel(ctx, backendutil.Esc(owner), backendutil.Esc(repo), number, backendutil.Esc(name))
	if err != nil {
		return provider.Wrap(model.PlatformGitee, "RemoveIssueLabel", err)
	}
	return nil
}

// RemoveIssueLabels implements provider.IssueManager（#163）。Gitee 无
// bulk-remove-some 端点，内部循环保序收口、首错即停（逐名走 singular，
// 保 #84 的路径段转义语义）。
func (p *Provider) RemoveIssueLabels(ctx context.Context, owner, repo, number string, labels []string) error {
	for _, name := range labels {
		if err := p.RemoveIssueLabel(ctx, owner, repo, number, name); err != nil {
			return err
		}
	}
	return nil
}

// ListIssueLabels implements provider.IssueManager: repository-level labels.
// The SDK's LabelsService.List takes ListOptions with Page/PerPage, so the
// list is paginated via backendutil.AllPages until an empty page.
func (p *Provider) ListIssueLabels(ctx context.Context, owner, repo string) ([]*model.IssueLabel, error) {
	labels, err := backendutil.AllPages(func(page int) ([]*gitee.Label, error) {
		batch, _, err := p.client.Labels.List(ctx, backendutil.Esc(owner), backendutil.Esc(repo), &gitee.ListOptions{
			Page:    page,
			PerPage: backendutil.LabelPageSize,
		})
		return batch, err
	})
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "ListIssueLabels", err)
	}
	result := make([]*model.IssueLabel, 0, len(labels))
	for _, l := range labels {
		result = append(result, &model.IssueLabel{
			ID:    int64(deref(l.ID)),
			Name:  deref(l.Name),
			Color: strings.TrimPrefix(deref(l.Color), "#"),
		})
	}
	return result, nil
}

var _ provider.IssueManager = (*Provider)(nil)
