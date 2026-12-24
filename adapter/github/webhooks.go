package github

import (
	"io"

	"context"
	"net/http"
	"strings"

	"github.com/google/go-github/v93/github"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
	"github.com/yi-nology/go-git-platform/runtime"
)

// CreateWebhook implements provider.WebhookManager.
func (p *Provider) CreateWebhook(ctx context.Context, opts provider.CreateWebhookOptions) (*model.PlatformWebhook, error) {
	events := opts.Events
	if len(events) == 0 {
		events = []string{"push", "pull_request"}
	}
	hook := &github.Hook{
		Name:   new("web"),
		Events: events,
		Config: &github.HookConfig{
			URL:    new(opts.URL),
			Secret: new(opts.Secret),
		},
		Active: new(true),
	}
	h, _, err := p.client.Repositories.CreateHook(ctx, opts.Owner, opts.Repo, hook)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitHub, "CreateWebhook", err)
	}
	return convertHook(h), nil
}

// GetWebhook implements provider.WebhookConfigManager.
func (p *Provider) GetWebhook(ctx context.Context, owner, repo string, webhookID int64) (*model.PlatformWebhook, error) {
	h, _, err := p.client.Repositories.GetHook(ctx, owner, repo, webhookID)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitHub, "GetWebhook", err)
	}
	return convertHook(h), nil
}

// UpdateWebhook implements provider.WebhookConfigManager. GitHub's PATCH
// semantics keep unprovided settings; the config object is only attached
// when at least one of URL/Secret is being changed so the remaining config
// keys stay server-side.
func (p *Provider) UpdateWebhook(ctx context.Context, owner, repo string, webhookID int64, opts provider.UpdateWebhookOptions) (*model.PlatformWebhook, error) {
	hook := &github.Hook{}
	if opts.Events != nil {
		hook.Events = opts.Events
	}
	if opts.URL != nil || opts.Secret != nil {
		cfg := &github.HookConfig{}
		if opts.URL != nil {
			cfg.URL = opts.URL
		}
		if opts.Secret != nil {
			cfg.Secret = opts.Secret
		}
		hook.Config = cfg
	}
	h, _, err := p.client.Repositories.EditHook(ctx, owner, repo, webhookID, hook)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitHub, "UpdateWebhook", err)
	}
	return convertHook(h), nil
}

// DeleteWebhook implements provider.WebhookManager.
func (p *Provider) DeleteWebhook(ctx context.Context, owner, repo string, webhookID int64) error {
	_, err := p.client.Repositories.DeleteHook(ctx, owner, repo, webhookID)
	if err != nil {
		return provider.Wrap(model.PlatformGitHub, "DeleteWebhook", err)
	}
	return nil
}

// ListWebhooks implements provider.WebhookManager. The provider interface
// exposes no paging parameters, so pagination is exhausted via
// backendutil.AllPages (100 per page until an empty page).
func (p *Provider) ListWebhooks(ctx context.Context, owner, repo string) ([]*model.PlatformWebhook, error) {
	hooks, err := backendutil.AllPages(func(page int) ([]*github.Hook, error) {
		list, _, err := p.client.Repositories.ListHooks(ctx, owner, repo, &github.ListOptions{
			Page: page, PerPage: 100,
		})
		return list, err
	})
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitHub, "ListWebhooks", err)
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
	if err := runtime.ValidateWebhookWithRegistry(model.PlatformGitHub, r, secret); err != nil {
		return provider.Wrap(model.PlatformGitHub, "ValidateWebhookSignature", err)
	}
	return nil
}

// ParseWebhookEvent implements provider.WebhookManager.
// githubEnvelope is GitHub's webhook dialect for the shared envelope steps.
// The event header and payload decoding stay on the go-github library's
// path; GitHub never set an event ID, so the prefix stays empty.
var githubEnvelope = runtime.WebhookEnvelope{
	Platform: model.PlatformGitHub,
	// X-GitHub-Delivery:GitHub 每次投递都带(重投时值不变)⇒ 真正的幂等键。
	// 以前 GitHub 的事件 ID 恒为空串 ⇒ 上层按 event_id 去重/唯一索引时,
	// 第 2 条起的事件被静默丢弃(入站同步从第 2 条起完全失效)。
	IDHeaders: []string{"X-GitHub-Delivery"},
}

func (p *Provider) ParseWebhookEvent(r *http.Request, secret string) (*model.NormalizedEvent, error) {
	// 签名校验走平台注册表单源（issue #43）：go-github 的 ValidatePayload
	// 对空 secret 不设防——HMAC(key="") 可被攻击者自行计算，fail-open 于
	// 可预测载荷；且它还会在缺 X-Hub-Signature-256 时回落接受 SHA-1
	// X-Hub-Signature（注册表从不接受）。本 SDK 的注册表验证器明确拒绝
	// 空 secret（可伪造），ValidateWebhookSignature 已经走它——同平台的
	// parse 路径此前却保留内联 go-github 调用，一个 SDK 对一个平台暴露
	// 两种空 secret 策略。先经注册表校验（读体并回填），再解码载荷。
	if err := runtime.ValidateWebhookWithRegistry(model.PlatformGitHub, r, secret); err != nil {
		return nil, provider.Wrap(model.PlatformGitHub, "ParseWebhookEvent", err)
	}
	payload, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitHub, "ParseWebhookEvent", err)
	}
	eventType := github.WebHookType(r)
	event, err := github.ParseWebHook(eventType, payload)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitHub, "ParseWebhookEvent", err)
	}

	ne := githubEnvelope.NewEventWithID(r, 0, payload)

	switch e := event.(type) {
	case *github.PullRequestEvent:
		action := runtime.NormalizeCRAction(e.GetAction(), e.GetPullRequest().GetMerged())
		ne.Type = runtime.EventTypeCR + action
		ne.Action = action
		ne.Actor = convertUser(e.GetSender())
		if e.GetRepo() != nil {
			ne.Repo = runtime.BuildEventRepo(e.GetRepo().GetFullName())
			ne.Repo.ID = e.GetRepo().GetID()
		}
		if e.GetPullRequest() != nil {
			ne.CR = convertPR(e.GetPullRequest())
			ne.CommitSHA = e.GetPullRequest().GetHead().GetSHA()
		}
	case *github.PushEvent:
		// tag push 归一（issue #76，同族 #47/#67）：ref 带 refs/tags/ 前缀时
		// 归 tag.created 并填 Tag——对齐 gitee 的 tag_push 形态（forgejo/
		// gitcode golden 同钉 tag.created）。旧实现一律产出 "push" 且
		// TrimPrefix("refs/heads/") 不命中 ⇒ Branch 被污染成 "refs/tags/v1.0"
		// 伪分支名、Tag 不填——按 tag.created 驱动的下游漏掉 GitHub 标签事件，
		// 按分支过滤的下游被伪分支名污染。同文件 CreateEvent/DeleteEvent 的
		// ref_type=tag 早已归 tag.created/tag.deleted，此处补齐一致。
		// 删除归一（issue #275，同族 #47/#67/#98）：全零 after + 非零 before
		// 是删除标记（runtime.IsWebhookDeletionSHA）。此前任何 refs/tags/ 都
		// 归 tag.created，删标签被下游当成建标签触发、tag.deleted 处理器永不
		// 命中；分支删除也同理归 branch.deleted 且不带全零 commit_sha。
		ref := e.GetRef()
		deleted := runtime.IsWebhookDeletionSHA(e.GetAfter()) && !runtime.IsWebhookDeletionSHA(e.GetBefore())
		if strings.HasPrefix(ref, "refs/tags/") {
			if deleted {
				ne.Type = runtime.EventTypeTag + "deleted"
				ne.Action = "deleted"
			} else {
				ne.Type = runtime.EventTypeTag + "created"
				ne.Action = "created"
			}
			ne.Tag = strings.TrimPrefix(ref, "refs/tags/")
			// commit_sha 不带（与 create_tag、gitee tag_push 的 tag.created
			// 形态一致——tag 事件的定位键是 Tag，不是 SHA）。
		} else {
			ne.Branch = strings.TrimPrefix(ref, "refs/heads/")
			if deleted {
				ne.Type = runtime.EventTypeBranch + "deleted"
				ne.Action = "deleted"
			} else {
				ne.Type = "push"
				ne.CommitSHA = e.GetAfter()
			}
		}
		ne.Actor = convertUser(e.GetSender())
		if e.GetRepo() != nil {
			ne.Repo = runtime.BuildEventRepo(e.GetRepo().GetFullName())
			ne.Repo.ID = e.GetRepo().GetID()
		}
	case *github.IssuesEvent:
		action := runtime.NormalizeIssueAction(e.GetAction())
		ne.Type = runtime.EventTypeIssue + action
		ne.Action = action
		ne.Actor = convertUser(e.GetSender())
		if e.GetRepo() != nil {
			ne.Repo = runtime.BuildEventRepo(e.GetRepo().GetFullName())
			ne.Repo.ID = e.GetRepo().GetID()
		}
		if e.GetIssue() != nil {
			ne.Issue = convertIssue(e.GetIssue())
		}
	case *github.IssueCommentEvent:
		// Comments on both plain issues and PRs arrive here; a PR comment
		// also carries the pull request, so CR is populated alongside Issue.
		// GitHub sends action created|edited|deleted — derived, not assumed.
		action := normalizeCommentAction(e.GetAction())
		ne.Type = runtime.EventTypeComment + action
		ne.Action = action
		ne.Actor = convertUser(e.GetSender())
		if e.GetRepo() != nil {
			ne.Repo = runtime.BuildEventRepo(e.GetRepo().GetFullName())
			ne.Repo.ID = e.GetRepo().GetID()
		}
		if e.GetIssue() != nil {
			ne.Issue = convertIssue(e.GetIssue())
		}
		if pr := e.GetIssue().GetPullRequestLinks(); pr != nil {
			ne.CR = &model.ChangeRequest{Number: ne.Issue.Number}
		}
	case *github.PullRequestReviewCommentEvent:
		action := normalizeCommentAction(e.GetAction())
		ne.Type = runtime.EventTypeComment + action
		ne.Action = action
		ne.Actor = convertUser(e.GetSender())
		if e.GetRepo() != nil {
			ne.Repo = runtime.BuildEventRepo(e.GetRepo().GetFullName())
			ne.Repo.ID = e.GetRepo().GetID()
		}
		if e.GetPullRequest() != nil {
			ne.CR = convertPR(e.GetPullRequest())
		}
		if c := e.GetComment(); c != nil {
			// PullRequestComment is a different SDK type from IssueComment
			// but carries the same normalized fields.
			ne.Comment = &model.IssueComment{
				ID:     c.GetID(),
				Body:   c.GetBody(),
				Author: convertUser(c.GetUser()),
			}
		}
	case *github.CreateEvent:
		// ref_type distinguishes tags from branches.
		ne.Actor = convertUser(e.GetSender())
		if e.GetRepo() != nil {
			ne.Repo = runtime.BuildEventRepo(e.GetRepo().GetFullName())
			ne.Repo.ID = e.GetRepo().GetID()
		}
		if e.GetRefType() == "tag" {
			ne.Type = runtime.EventTypeTag + "created"
			ne.Action = "created"
			ne.Tag = e.GetRef()
		} else {
			ne.Type = runtime.EventTypeBranch + "created"
			ne.Action = "created"
			ne.Branch = e.GetRef()
		}
	case *github.DeleteEvent:
		ne.Actor = convertUser(e.GetSender())
		if e.GetRepo() != nil {
			ne.Repo = runtime.BuildEventRepo(e.GetRepo().GetFullName())
			ne.Repo.ID = e.GetRepo().GetID()
		}
		if e.GetRefType() == "tag" {
			ne.Type = runtime.EventTypeTag + "deleted"
			ne.Action = "deleted"
			ne.Tag = e.GetRef()
		} else {
			ne.Type = runtime.EventTypeBranch + "deleted"
			ne.Action = "deleted"
			ne.Branch = e.GetRef()
		}
	default:
		ne.Type = eventType
	}
	return ne, nil
}

// normalizeCommentAction maps a GitHub comment action onto the canonical
// vocabulary; unknown values pass through so new GitHub actions surface
// verbatim instead of masquerading as creations.
func normalizeCommentAction(action string) string {
	switch action {
	case "created", "edited", "deleted":
		return action
	case "":
		return runtime.CommentActionCreated
	default:
		return action
	}
}

// compile-time guard
var _ provider.WebhookManager = (*Provider)(nil)
var _ provider.WebhookConfigManager = (*Provider)(nil)
