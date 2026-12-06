package gitee

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/runtime"

	gitee "github.com/next-bin/go-gitee/gitee"

	"github.com/yi-nology/go-git-platform/provider"
)

// giteeHookEventFlags maps the platform-neutral webhook event names onto
// Gitee's per-event boolean fields.
var giteeHookEventFlags = map[string]string{
	"push":         "push_events",
	"tag_push":     "tag_push_events",
	"issues":       "issues_events",
	"note":         "note_events",
	"comment":      "note_events",
	"pull_request": "merge_requests_events",
}

// CreateWebhook implements provider.WebhookManager.
func (p *Provider) CreateWebhook(ctx context.Context, opts provider.CreateWebhookOptions) (*model.PlatformWebhook, error) {
	events := opts.Events
	if len(events) == 0 {
		events = []string{"push", "pull_request"}
	}
	createOpts := &gitee.CreateWebhookOptions{
		URL:      gitee.String(opts.URL),
		Password: gitee.String(opts.Secret),
	}
	for _, e := range events {
		switch giteeHookEventFlags[e] {
		case "push_events":
			createOpts.PushEvents = gitee.Bool(true)
		case "tag_push_events":
			createOpts.TagPushEvents = gitee.Bool(true)
		case "issues_events":
			createOpts.IssuesEvents = gitee.Bool(true)
		case "note_events":
			createOpts.NoteEvents = gitee.Bool(true)
		case "merge_requests_events":
			createOpts.MergeRequestsEvents = gitee.Bool(true)
		}
	}
	hook, _, err := p.client.Webhooks.Create(ctx, backendutil.Esc(opts.Owner), backendutil.Esc(opts.Repo), createOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "CreateWebhook", err)
	}
	return convertHook(hook), nil
}

// GetWebhook implements provider.WebhookConfigManager.
func (p *Provider) GetWebhook(ctx context.Context, owner, repo string, webhookID int64) (*model.PlatformWebhook, error) {
	hook, _, err := p.client.Webhooks.Get(ctx, backendutil.Esc(owner), backendutil.Esc(repo), webhookID)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "GetWebhook", err)
	}
	return convertHook(hook), nil
}

// UpdateWebhook implements provider.WebhookConfigManager. Gitee's edit
// endpoint is boolean-flag based: omitted flags mean "unchanged", so a
// non-nil Events slice sets every flag of giteeHookEventFlags explicitly
// (true for members, false for the rest) to express removal.
func (p *Provider) UpdateWebhook(ctx context.Context, owner, repo string, webhookID int64, opts provider.UpdateWebhookOptions) (*model.PlatformWebhook, error) {
	em := map[string]bool{}
	for _, e := range opts.Events {
		em[e] = true
	}
	updateOpts := &gitee.UpdateWebhookOptions{}
	if opts.URL != nil {
		updateOpts.URL = opts.URL
	}
	if opts.Secret != nil {
		updateOpts.Password = opts.Secret
	}
	if opts.Events != nil {
		updateOpts.PushEvents = gitee.Bool(em["push"])
		updateOpts.TagPushEvents = gitee.Bool(em["tag_push"])
		updateOpts.IssuesEvents = gitee.Bool(em["issues"])
		updateOpts.NoteEvents = gitee.Bool(em["note"] || em["comment"])
		updateOpts.MergeRequestsEvents = gitee.Bool(em["pull_request"])
	}
	hook, _, err := p.client.Webhooks.Edit(ctx, backendutil.Esc(owner), backendutil.Esc(repo), webhookID, updateOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "UpdateWebhook", err)
	}
	return convertHook(hook), nil
}

// DeleteWebhook implements provider.WebhookManager.
func (p *Provider) DeleteWebhook(ctx context.Context, owner, repo string, webhookID int64) error {
	_, err := p.client.Webhooks.Delete(ctx, backendutil.Esc(owner), backendutil.Esc(repo), webhookID)
	if err != nil {
		return provider.Wrap(model.PlatformGitee, "DeleteWebhook", err)
	}
	return nil
}

// ListWebhooks implements provider.WebhookManager.
func (p *Provider) ListWebhooks(ctx context.Context, owner, repo string) ([]*model.PlatformWebhook, error) {
	// Webhook lists are exhaustive: walk every page (the SDK forwards
	// page/per_page; a single default-page request silently truncated
	// repositories with more hooks than the platform's page size).
	hooks, err := backendutil.AllPages(func(page int) ([]*gitee.Hook, error) {
		list, _, lerr := p.client.Webhooks.List(ctx, backendutil.Esc(owner), backendutil.Esc(repo),
			&gitee.ListOptions{Page: page, PerPage: provider.MaxPerPage})
		return list, lerr
	})
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "ListWebhooks", err)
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
	if err := runtime.ValidateWebhookWithRegistry(model.PlatformGitee, r, secret); err != nil {
		return provider.Wrap(model.PlatformGitee, "ValidateWebhookSignature", err)
	}
	return nil
}

// ParseWebhookEvent implements provider.WebhookManager.
// giteeEnvelope is Gitee's webhook dialect for the shared envelope steps.
var giteeEnvelope = runtime.WebhookEnvelope{
	Platform:     model.PlatformGitee,
	EventHeaders: []string{"X-Gitee-Event"},
	IDPrefix:     "ge",
	// 投递 ID(重投时值不变)⇒ 真幂等键;没有该头时回落到本地合成的 ID。
	IDHeaders: []string{"X-Gitee-Delivery"},
}

// normalizeGiteeEventType 把 X-Gitee-Event 的真实 wire 值归一到分发键
// （issue #41：Gitee 投递头是 "Push Hook" 形态——带空格、首字母大写；
// 此前 switch 只认小写无空格的键，push/PR/tag/note 四族真实投递全部
// 落空返回 Type="" + nil err，事件静默丢进无路由黑洞）。大小写不敏感
// + trim 兜底变体；历史小写键原样透传（真实平台从不下发，兼容既有
// 语料与直接喂入的调用方）。
func normalizeGiteeEventType(raw string) string {
	t := strings.TrimSpace(raw)
	switch {
	case strings.EqualFold(t, "Push Hook"):
		return "push"
	case strings.EqualFold(t, "Pull Request Hook"):
		return "pull_request"
	case strings.EqualFold(t, "Tag Push Hook"):
		return "tag_push"
	case strings.EqualFold(t, "Note Hook"):
		return "note"
	case strings.EqualFold(t, "Issue Hook"):
		return "issue"
	default:
		return t
	}
}

func (p *Provider) ParseWebhookEvent(r *http.Request, secret string) (*model.NormalizedEvent, error) {
	eventType, body, err := giteeEnvelope.Read(r, secret)
	if err != nil {
		return nil, err
	}
	eventType = normalizeGiteeEventType(eventType)

	var pl struct {
		Action       string `json:"action"`
		ActionDesc   string `json:"action_desc"`
		Number       int    `json:"number"`
		Title        string `json:"title"`
		Body         string `json:"body"`
		State        string `json:"state"`
		SourceBranch string `json:"source_branch"`
		TargetBranch string `json:"target_branch"`
		HTMLURL      string `json:"html_url"`
		User         struct {
			ID    int    `json:"id"`
			Login string `json:"login"`
			Name  string `json:"name"`
		} `json:"user"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		Ref       string    `json:"ref"`
		Before    string    `json:"before"`
		After     string    `json:"after"`
		CreatedAt time.Time `json:"created_at"`
		UpdatedAt time.Time `json:"updated_at"`
		// note hooks: the comment body and its target kind.
		Note         string `json:"note"`
		NoteableType string `json:"noteable_type"` //nolint:misspell // 平台 webhook 原始字段名
		// issue hooks: the issue object (Gitee numbers are alphanumeric).
		Issue *struct {
			Number  string `json:"number"`
			Title   string `json:"title"`
			Body    string `json:"body"`
			State   string `json:"state"`
			HTMLURL string `json:"html_url"`
			User    struct {
				ID    int    `json:"id"`
				Login string `json:"login"`
			} `json:"user"`
			CreatedAt time.Time `json:"created_at"`
			UpdatedAt time.Time `json:"updated_at"`
		} `json:"issue"`
	}
	if err := json.Unmarshal(body, &pl); err != nil {
		return nil, provider.Wrap(model.PlatformGitee, "ParseWebhookEvent", err)
	}

	er := runtime.BuildEventRepo(pl.Repository.FullName)
	actor := &model.CRUser{ID: int64(pl.User.ID), Username: pl.User.Login, Name: pl.User.Name}

	event := giteeEnvelope.NewEventWithID(r, int64(pl.Number), body)
	event.Actor = actor
	event.Repo = er

	switch eventType {
	case "pull_request":
		action := runtime.NormalizeCRAction(pl.Action, pl.State == "merged")
		event.Type = runtime.EventTypeCR + action
		event.Action = action
		event.CR = &model.ChangeRequest{
			Number:       strconv.Itoa(pl.Number),
			Title:        pl.Title,
			Description:  pl.Body,
			State:        provider.MapBoolStateToCR(pl.State, pl.State == "merged"),
			SourceBranch: pl.SourceBranch,
			TargetBranch: pl.TargetBranch,
			WebURL:       pl.HTMLURL,
			Author:       actor,
			CreatedAt:    pl.CreatedAt,
			UpdatedAt:    pl.UpdatedAt,
		}
	case "push":
		// 删除归一（issue #67，同族 #47 的 push 案）：Gitee 家族没有独立
		// delete 事件，分支删除以 push + 全零 after 投递——此前一律归一成
		// push，消费方 switch branch.deleted 静默漏掉。before 非零确认真删除。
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
		// 删除归一（issue #47，同 GitLab——Gitee 家族以全零 after 投递删除）
		if runtime.IsWebhookDeletionSHA(pl.After) && !runtime.IsWebhookDeletionSHA(pl.Before) {
			event.Type = runtime.EventTypeTag + "deleted"
			event.Action = "deleted"
		} else {
			event.Type = runtime.EventTypeTag + "created"
			event.Action = "created"
		}
		event.Tag = strings.TrimPrefix(pl.Ref, "refs/tags/")
		if !runtime.IsWebhookDeletionSHA(pl.After) {
			event.CommitSHA = pl.After
		}
	case "note", "comment":
		event.Type = runtime.EventTypeComment + runtime.CommentActionCreated
		event.Action = runtime.CommentActionCreated
		event.Comment = &model.IssueComment{Body: pl.Note, Author: actor}
		if pl.NoteableType == "PullRequest" && pl.Number != 0 {
			event.CR = &model.ChangeRequest{Number: strconv.Itoa(pl.Number)}
		}
		if pl.Issue != nil {
			event.Issue = &model.Issue{
				Number: pl.Issue.Number, Title: pl.Issue.Title, Body: pl.Issue.Body,
				Author: &model.CRUser{ID: int64(pl.Issue.User.ID), Username: pl.Issue.User.Login},
				WebURL: pl.Issue.HTMLURL, CreatedAt: pl.Issue.CreatedAt, UpdatedAt: pl.Issue.UpdatedAt,
			}
		}
	case "issue":
		action := runtime.NormalizeIssueAction(pl.Action)
		event.Type = runtime.EventTypeIssue + action
		event.Action = action
		if pl.Issue != nil {
			state := normalizeIssueState(pl.Issue.State)
			event.Issue = &model.Issue{
				Number: pl.Issue.Number, Title: pl.Issue.Title, Body: pl.Issue.Body,
				State:  state,
				Author: &model.CRUser{ID: int64(pl.Issue.User.ID), Username: pl.Issue.User.Login},
				WebURL: pl.Issue.HTMLURL, CreatedAt: pl.Issue.CreatedAt, UpdatedAt: pl.Issue.UpdatedAt,
			}
		}
	}
	return event, nil
}

var _ provider.WebhookManager = (*Provider)(nil)
var _ provider.WebhookConfigManager = (*Provider)(nil)
