package gitcode

import (
	"context"
	"fmt"
	"strconv"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/model"

	gitcode "github.com/yi-nology/go-gitcode"

	"github.com/yi-nology/go-git-platform/provider"
)

// GetCRDiff implements provider.DiffManager.
func (p *Provider) GetCRDiff(ctx context.Context, owner, repo, number string) (*model.MergeDiff, error) {
	n, err := backendutil.ParsePRNumber(model.PlatformGitCode, "GetCRDiff", number)
	if err != nil {
		return nil, err
	}
	files, err := p.client.ListPullRequestFiles(ctx, owner, repo, n)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitCode, "GetCRDiff", err)
	}
	diff := &model.MergeDiff{}
	for _, f := range files {
		cf := convertChangedFile(f)
		diff.Files = append(diff.Files, cf)
		diff.TotalAdd += cf.Additions
		diff.TotalDel += cf.Deletions
	}
	diff.RawDiff = provider.BuildRawDiff(diff.Files)
	return diff, nil
}

// GetCRFiles implements provider.DiffManager. The SDK's
// ListPullRequestFiles endpoint exposes no pagination parameters, so the
// call stays single-shot.
func (p *Provider) GetCRFiles(ctx context.Context, owner, repo, number string) ([]*model.ChangedFile, error) {
	n, err := backendutil.ParsePRNumber(model.PlatformGitCode, "GetCRFiles", number)
	if err != nil {
		return nil, err
	}
	files, err := p.client.ListPullRequestFiles(ctx, owner, repo, n)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitCode, "GetCRFiles", err)
	}
	result := make([]*model.ChangedFile, 0, len(files))
	for _, f := range files {
		result = append(result, convertChangedFile(f))
	}
	return result, nil
}

// CreateNote implements provider.DiffManager.
func (p *Provider) CreateNote(ctx context.Context, owner, repo, number, body string) (string, error) {
	n, err := backendutil.ParsePRNumber(model.PlatformGitCode, "CreateNote", number)
	if err != nil {
		return "", err
	}
	comment, err := p.client.CreatePullRequestComment(ctx, owner, repo, n, body, "", "", "")
	if err != nil {
		return "", provider.Wrap(model.PlatformGitCode, "CreateNote", err)
	}
	return string(comment.ID), nil
}

// DeleteNote implements provider.DiffManager. The note itself is addressed
// by its numeric platform ID; the change-request number is only validated,
// as GitCode's delete-comment endpoints do not take it.
//
// 两族删除(issue #256 回退恢复):CreateNote 写的是 pulls 评论族
// (POST .../pulls/{n}/comments),因此先删同一资源族
// (DELETE .../pulls/comments/{id});但 GitCode 历史上还有独立的 issues
// 评论族(DELETE .../issues/comments/{id}),两族 ID 空间是否分离未实证。
// pulls 族真 404(gitcode.IsNotFound)说明 note 可能属于 issues 族(如
// CreateIssueComment 以 PR 号创建的评论),此时回退 issues 族一次;非 404
// (401/403/5xx 等)不回退,原样归类返回,避免把认证或服务端故障掩盖成
// 第二请求。两族都 404 时返回可分类的 NotFound(provider.IsNotFound)。
func (p *Provider) DeleteNote(ctx context.Context, owner, repo, number, noteID string) error {
	if _, err := backendutil.ParsePRNumber(model.PlatformGitCode, "DeleteNote", number); err != nil {
		return err
	}
	id, err := strconv.ParseInt(noteID, 10, 64)
	if err != nil {
		return provider.Wrap(model.PlatformGitCode, "DeleteNote", err)
	}
	pullErr := p.client.DeletePullRequestComment(ctx, owner, repo, strconv.FormatInt(id, 10))
	if pullErr == nil {
		return nil
	}
	if !gitcode.IsNotFound(pullErr) {
		return provider.Wrap(model.PlatformGitCode, "DeleteNote", pullErr)
	}
	if issueErr := p.client.DeleteIssueComment(ctx, owner, repo, id); issueErr != nil {
		return provider.Wrap(model.PlatformGitCode, "DeleteNote", issueErr)
	}
	return nil
}

// CreateDiscussion implements provider.DiffManager. Anchored discussions
// (FilePath set) ride the SDK's inline-comment endpoint — the same wire
// createInlineComment uses for review comments (issue #86: the anchors used
// to be silently dropped and every discussion landed as a top-level note).
// NewLine anchors the RIGHT side, OldLine the LEFT side; CommitID carries
// HeadSHA. The base/start SHA pair and multi-line ranges have no GitCode
// wire (registered divergence).
func (p *Provider) CreateDiscussion(ctx context.Context, owner, repo, number string, opts provider.DiscussionOptions) (string, error) {
	n, err := backendutil.ParsePRNumber(model.PlatformGitCode, "CreateDiscussion", number)
	if err != nil {
		return "", err
	}
	var comment *gitcode.PullRequestComment
	if opts.FilePath == "" {
		comment, err = p.client.CreatePullRequestComment(ctx, owner, repo, n, opts.Body, "", "", "")
	} else {
		inline := gitcode.CreatePullRequestInlineCommentOptions{
			Body: opts.Body, Path: opts.FilePath, Side: "RIGHT", CommitID: opts.HeadSHA,
		}
		if opts.NewLine > 0 {
			inline.Line = opts.NewLine
		} else if opts.OldLine > 0 {
			inline.Line = opts.OldLine
			inline.Side = "LEFT"
		}
		comment, err = p.client.CreatePullRequestInlineComment(ctx, owner, repo, n, inline)
	}
	if err != nil {
		return "", provider.Wrap(model.PlatformGitCode, "CreateDiscussion", err)
	}
	return string(comment.ID), nil
}

func convertChangedFile(f *gitcode.PullRequestFile) *model.ChangedFile {
	patch := ""
	if f.Patch != nil {
		patch = fmt.Sprint(f.Patch)
	}
	cf := &model.ChangedFile{
		OldPath:   f.PreviousFilename,
		NewPath:   f.Filename,
		Diff:      patch,
		Additions: f.Additions,
		Deletions: f.Deletions,
		IsNew:     f.Status == "added",
		IsDeleted: f.Status == "removed",
		IsRenamed: f.Status == "renamed",
	}
	if cf.OldPath == "" {
		cf.OldPath = cf.NewPath
	}
	return cf
}

var _ provider.DiffManager = (*Provider)(nil)
