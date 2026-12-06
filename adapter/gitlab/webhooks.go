package gitlab

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	gitlab "gitlab.com/gitlab-org/api/client-go/v3"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
	"github.com/yi-nology/go-git-platform/runtime"
)

// CreateWebhook implements provider.WebhookManager.
func (p *Provider) CreateWebhook(ctx context.Context, opts provider.CreateWebhookOptions) (*model.PlatformWebhook, error) {
	pid := pidOf(opts.Owner, opts.Repo)
	hookOpts := &gitlab.AddProjectHookOptions{
		URL:   new(opts.URL),
		Token: new(opts.Secret),
	}
	hookOpts.PushEvents = new(true)
	if len(opts.Events) > 0 {
		em := map[string]bool{}
		for _, e := range opts.Events {
			em[e] = true
		}
		if v, ok := em["push"]; ok {
			hookOpts.PushEvents = new(v)
		} else {
			// Events 列表是全集替换语义：未列出的家族必须显式关闭，否则
			// AddProjectHook 的服务端缺省（push 默认开）会让「只订阅 note」
			// 的调用方静默收到 push 事件。
			hookOpts.PushEvents = new(false)
		}
		hookOpts.IssuesEvents = new(em["issues"] || em["issue"])
		hookOpts.MergeRequestsEvents = new(em["merge_request"] || em["merge_requests"] || em["pull_request"] || em["cr"])
		hookOpts.TagPushEvents = new(em["tag_push"] || em["tag"])
		hookOpts.NoteEvents = new(em["note"] || em["comment"] || em["issue_comment"])
	}
	hook, _, err := p.client.Projects.AddProjectHook(pid, hookOpts, gitlab.WithContext(ctx))
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitLab, "CreateWebhook", err)
	}
	return convertHook(hook), nil
}

// GetWebhook implements provider.WebhookConfigManager.
func (p *Provider) GetWebhook(ctx context.Context, owner, repo string, webhookID int64) (*model.PlatformWebhook, error) {
	hook, _, err := p.client.Projects.GetProjectHook(pidOf(owner, repo), webhookID, gitlab.WithContext(ctx))
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitLab, "GetWebhook", err)
	}
	return convertHook(hook), nil
}

// UpdateWebhook implements provider.WebhookConfigManager. GitLab's edit
// endpoint is boolean-flag based: omitted flags mean "unchanged", so a
// non-nil Events slice must set every derived flag explicitly (true for
// members, false for the rest) to express removal — mirroring the create
// mapping's scope (push / merge-request / tag-push / note families).
func (p *Provider) UpdateWebhook(ctx context.Context, owner, repo string, webhookID int64, opts provider.UpdateWebhookOptions) (*model.PlatformWebhook, error) {
	hookOpts := &gitlab.EditProjectHookOptions{}
	if opts.URL != nil {
		hookOpts.URL = opts.URL
	}
	if opts.Secret != nil {
		hookOpts.Token = opts.Secret
	}
	if opts.Events != nil {
		em := map[string]bool{}
		for _, e := range opts.Events {
			em[e] = true
		}
		hookOpts.PushEvents = new(em["push"])
		hookOpts.IssuesEvents = new(em["issues"] || em["issue"])
		hookOpts.MergeRequestsEvents = new(em["merge_request"] || em["merge_requests"] || em["pull_request"] || em["cr"])
		hookOpts.TagPushEvents = new(em["tag_push"] || em["tag"])
		// The note family joins the explicit-replacement set: a non-nil
		// Events slice must state every derived flag (false included), or
		// "removal" is not expressible and stale note subscriptions leak.
		hookOpts.NoteEvents = new(em["note"] || em["comment"] || em["issue_comment"])
	}
	hook, _, err := p.client.Projects.EditProjectHook(pidOf(owner, repo), webhookID, hookOpts, gitlab.WithContext(ctx))
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitLab, "UpdateWebhook", err)
	}
	return convertHook(hook), nil
}

// DeleteWebhook implements provider.WebhookManager.
func (p *Provider) DeleteWebhook(ctx context.Context, owner, repo string, webhookID int64) error {
	_, err := p.client.Projects.DeleteProjectHook(pidOf(owner, repo), webhookID, gitlab.WithContext(ctx))
	if err != nil {
		return provider.Wrap(model.PlatformGitLab, "DeleteWebhook", err)
	}
	return nil
}

// ListWebhooks implements provider.WebhookManager.
func (p *Provider) ListWebhooks(ctx context.Context, owner, repo string) ([]*model.PlatformWebhook, error) {
	hooks, err := backendutil.AllPages(func(page int) ([]*gitlab.ProjectHook, error) {
		list, _, err := p.client.Projects.ListProjectHooks(pidOf(owner, repo), &gitlab.ListProjectHooksOptions{ListOptions: gitlab.ListOptions{Page: int64(page), PerPage: 100}}, gitlab.WithContext(ctx))
		return list, err
	})
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitLab, "ListWebhooks", err)
	}
	result := make([]*model.PlatformWebhook, 0, len(hooks))
	for _, h := range hooks {
		result = append(result, convertHook(h))
	}
	return result, nil
}

// ValidateWebhookSignature implements provider.WebhookManager. It
// delegates to the platform's registered validator so the signature
// scheme has exactly one implementation (shared with contracttest);
// notably an empty secret is rejected rather than silently accepted.
func (p *Provider) ValidateWebhookSignature(r *http.Request, secret string) error {
	if err := runtime.ValidateWebhookWithRegistry(model.PlatformGitLab, r, secret); err != nil {
		return provider.Wrap(model.PlatformGitLab, "ValidateWebhookSignature", err)
	}
	return nil
}

// ParseWebhookEvent implements provider.WebhookManager.
// gitlabEnvelope is GitLab's webhook dialect for the shared envelope steps
// (dispatch rides the payload's object_kind, not an event header).
var gitlabEnvelope = runtime.WebhookEnvelope{
	Platform: model.PlatformGitLab,
	IDPrefix: "gl",
	// X-Gitlab-Event-UUID:GitLab 每次投递都带(重投时值不变)⇒ 真幂等键。
	IDHeaders: []string{"X-Gitlab-Event-UUID"},
}

func (p *Provider) ParseWebhookEvent(r *http.Request, secret string) (*model.NormalizedEvent, error) {
	_, body, err := gitlabEnvelope.Read(r, secret)
	if err != nil {
		return nil, err
	}

	var pl struct {
		ObjectKind string `json:"object_kind"`
		User       struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
			Name     string `json:"name"`
		} `json:"user"`
		Project struct {
			ID         int64  `json:"id"`
			PathWithNS string `json:"path_with_namespace"`
		} `json:"project"`
		ObjectAttributes struct {
			IID            int64  `json:"iid"`
			Title          string `json:"title"`
			Description    string `json:"description"`
			State          string `json:"state"`
			SourceBranch   string `json:"source_branch"`
			TargetBranch   string `json:"target_branch"`
			Action         string `json:"action"`
			MergeStatus    string `json:"merge_status"`
			URL            string `json:"url"`
			MergeCommitSHA string `json:"merge_commit_sha"`
			WorkInProgress bool   `json:"work_in_progress"`
			LastCommit     struct {
				ID string `json:"id"`
			} `json:"last_commit"`
			DiffRefs struct {
				BaseSHA  string `json:"base_sha"`
				StartSHA string `json:"start_sha"`
				HeadSHA  string `json:"head_sha"`
			} `json:"diff_refs"`
			CreatedAt time.Time `json:"created_at"`
			UpdatedAt time.Time `json:"updated_at"`
			SHA       string    `json:"sha"`
			Status    string    `json:"status"`
			// Note hook: object_attributes is the note itself.
			ID           int64  `json:"id"`
			Note         string `json:"note"`
			NoteableType string `json:"noteable_type"` //nolint:misspell // 平台 webhook 原始字段名
		} `json:"object_attributes"`
		MergeRequest struct {
			IID int64 `json:"iid"`
		} `json:"merge_request"`
		Issue struct {
			IID         int64     `json:"iid"`
			Title       string    `json:"title"`
			Description string    `json:"description"`
			State       string    `json:"state"`
			CreatedAt   time.Time `json:"created_at"`
			UpdatedAt   time.Time `json:"updated_at"`
		} `json:"issue"`
		Ref    string `json:"ref"`
		Before string `json:"before"`
		After  string `json:"after"`
	}
	if err := json.Unmarshal(body, &pl); err != nil {
		return nil, provider.Wrap(model.PlatformGitLab, "ParseWebhookEvent", err)
	}

	er := runtime.BuildEventRepo(pl.Project.PathWithNS)
	er.ID = pl.Project.ID
	actor := &model.CRUser{ID: pl.User.ID, Username: pl.User.Username, Name: pl.User.Name}

	event := gitlabEnvelope.NewEventWithID(r, pl.ObjectAttributes.IID, body)
	event.Actor = actor
	event.Repo = er

	switch pl.ObjectKind {
	case "merge_request":
		state := mapGLState(pl.ObjectAttributes.State)
		action := runtime.NormalizeCRAction(pl.ObjectAttributes.Action, state == model.CRStateMerged)
		event.Type = "cr." + action
		event.Action = action
		event.CommitSHA = pl.ObjectAttributes.LastCommit.ID
		headSHA, baseSHA, startSHA := runtime.ResolveMRSHAs(
			pl.ObjectAttributes.DiffRefs.HeadSHA,
			pl.ObjectAttributes.DiffRefs.BaseSHA,
			pl.ObjectAttributes.DiffRefs.StartSHA,
			pl.ObjectAttributes.MergeCommitSHA,
			pl.ObjectAttributes.LastCommit.ID,
		)
		event.CR = &model.ChangeRequest{
			ID:           pl.ObjectAttributes.IID,
			Number:       strconv.FormatInt(pl.ObjectAttributes.IID, 10),
			Title:        pl.ObjectAttributes.Title,
			Description:  pl.ObjectAttributes.Description,
			State:        state,
			Draft:        pl.ObjectAttributes.WorkInProgress,
			SourceBranch: pl.ObjectAttributes.SourceBranch,
			TargetBranch: pl.ObjectAttributes.TargetBranch,
			HeadSHA:      headSHA,
			BaseSHA:      baseSHA,
			StartSHA:     startSHA,
			MergeStatus:  pl.ObjectAttributes.MergeStatus,
			WebURL:       pl.ObjectAttributes.URL,
			Author:       actor,
			CreatedAt:    pl.ObjectAttributes.CreatedAt,
			UpdatedAt:    pl.ObjectAttributes.UpdatedAt,
		}
	case "push":
		// 删除归一（issue #67，同族 #47 的 push 案）：GitLab 家族没有独立
		// delete 事件，分支删除以 push + 全零 after 投递——此前一律归一成
		// push，同一物理动作在 github/gitea/forgejo 产出 branch.deleted，
		// 消费方 switch 静默漏掉全部分支删除。before 非零确认真删除
		// （全零 before+after 的异常形态不硬归）。
		if runtime.IsWebhookDeletionSHA(pl.After) && !runtime.IsWebhookDeletionSHA(pl.Before) {
			event.Type = runtime.EventTypeBranch + "deleted"
			event.Action = "deleted"
			// 全零 after 是删除标记而非提交(github delete 事件与 #47 的
			// tag.deleted 同款不设 commit_sha)。
		} else {
			event.Type = "push"
			event.Action = "push"
			event.CommitSHA = pl.After
		}
		event.Branch = strings.TrimPrefix(pl.Ref, "refs/heads/")
	case "tag_push":
		// 删除归一（issue #47）：GitLab 家族没有独立 delete 事件，tag 删除
		// 以 tag_push + 全零 after 投递——此前一律归一成 tag.created，删除
		// 事件与 GitHub/Gitea 的 tag.deleted 分叉。before 非零确认真删除
		// （全零 before+after 的异常形态不硬归）。
		if runtime.IsWebhookDeletionSHA(pl.After) && !runtime.IsWebhookDeletionSHA(pl.Before) {
			event.Type = "tag.deleted"
			event.Action = "deleted"
		} else {
			event.Type = "tag.created"
			event.Action = "created"
		}
		event.Tag = strings.TrimPrefix(pl.Ref, "refs/tags/")
	case "pipeline":
		// Pipeline Hook（v0.67.0）：只把失败终态送进事件流——成功/运行中对
		// CI 失败归因场景是噪声。pipeline 的 sha 取 object_attributes.sha
		// （merge_request 关联字段仅在 MR hook 出现，pipeline hook 用
		// merge_request.iid 若有则带出，供评论回帖定位）。
		status := pl.ObjectAttributes.Status
		if status != "failed" && status != "canceled" {
			// 噪声过滤显式化（issue #45）：(nil, nil) 是契约陷阱——只判
			// err 的调用方在 ev 上空指针。改返回哨兵错误，调用方
			// errors.Is(err, provider.ErrWebhookFiltered) 显式忽略。
			return nil, provider.Wrapf(model.PlatformGitLab, "ParseWebhookEvent",
				"%w: pipeline status %q is noise", provider.ErrWebhookFiltered, status)
		}
		event.Type = "pipeline." + status
		event.Action = status
		event.CommitSHA = pl.ObjectAttributes.SHA
		if pl.MergeRequest.IID != 0 {
			event.CR = &model.ChangeRequest{
				ID:     pl.MergeRequest.IID,
				Number: strconv.FormatInt(pl.MergeRequest.IID, 10),
			}
		}
	case "note":
		// Note hook: object_attributes is the note; the referenced target
		// rides along as a top-level issue or merge_request object. The
		// canonical type is comment.<created|edited> — consumers branch on
		// which of CR/Issue is populated. GitLab note hooks carry
		// object_attributes.action ("create"/"update") and the note's own
		// id/created_at/updated_at; an absent action is a create (older
		// GitLab versions omit it).
		action := runtime.CommentActionCreated
		if strings.EqualFold(pl.ObjectAttributes.Action, "update") {
			action = runtime.CommentActionEdited
		}
		event.Type = runtime.EventTypeComment + action
		event.Action = action
		event.Comment = &model.IssueComment{
			ID:        pl.ObjectAttributes.ID,
			Body:      pl.ObjectAttributes.Note,
			Author:    actor,
			CreatedAt: pl.ObjectAttributes.CreatedAt,
			UpdatedAt: pl.ObjectAttributes.UpdatedAt,
		}
		if pl.MergeRequest.IID != 0 {
			event.CR = &model.ChangeRequest{
				ID: pl.MergeRequest.IID, Number: strconv.FormatInt(pl.MergeRequest.IID, 10),
			}
		}
		if pl.Issue.IID != 0 {
			event.Issue = &model.Issue{
				ID: pl.Issue.IID, Number: strconv.FormatInt(pl.Issue.IID, 10),
				Title:     pl.Issue.Title,
				State:     mapGLIssueState(pl.Issue.State),
				Author:    actor,
				CreatedAt: pl.Issue.CreatedAt, UpdatedAt: pl.Issue.UpdatedAt,
			}
		}
	case "issue":
		// Issue hook: object_attributes carries the issue (iid, title,
		// description, state) plus the triggering action.
		action := runtime.NormalizeIssueAction(pl.ObjectAttributes.Action)
		event.Type = runtime.EventTypeIssue + action
		event.Action = action
		event.Issue = &model.Issue{
			ID: pl.ObjectAttributes.IID, Number: strconv.FormatInt(pl.ObjectAttributes.IID, 10),
			Title: pl.ObjectAttributes.Title, Body: pl.ObjectAttributes.Description,
			State:     mapGLIssueState(pl.ObjectAttributes.State),
			Author:    actor,
			CreatedAt: pl.ObjectAttributes.CreatedAt, UpdatedAt: pl.ObjectAttributes.UpdatedAt,
		}
	}
	return event, nil
}

// mapGLIssueState maps GitLab issue states ("opened"/"reopened"/"closed")
// onto the unified IssueState vocabulary.
func mapGLIssueState(state string) model.IssueState {
	switch state {
	case "closed":
		return model.IssueStateClosed
	case "opened", "reopened", "":
		return model.IssueStateOpen
	default:
		return model.IssueState(state)
	}
}

var _ provider.WebhookManager = (*Provider)(nil)
var _ provider.WebhookConfigManager = (*Provider)(nil)
