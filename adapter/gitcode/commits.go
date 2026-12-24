package gitcode

import (
	"context"
	"time"

	gitcode "github.com/yi-nology/go-gitcode"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
	"github.com/yi-nology/go-git-platform/runtime"
)

// GetCommit implements provider.CommitManager.
func (p *Provider) GetCommit(ctx context.Context, owner, repo, sha string) (*model.CommitInfo, error) {
	c, err := p.client.GetCommit(ctx, owner, repo, sha)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitCode, "GetCommit", err)
	}
	return convertCommit(c), nil
}

// ListCommits implements provider.CommitManager.
//
// Dual-mode pagination is handled by backendutil.PageList:
// opts.Page == 0 walks every page (budget-capped, fails loud);
// opts.Page > 0 returns exactly that single caller-driven page.
func (p *Provider) ListCommits(ctx context.Context, owner, repo string, opts provider.ListCommitsOptions) ([]*model.CommitInfo, error) {
	// Since/Until 经共享解析器校验（issue #52）——malformed 报
	// ErrInvalidInput，与其他后端同判。go-gitcode v0.18.0 的 commit-list
	// 选项带 Since/Until 并原样拼进 query（issue #254）；SDK 不做编码，
	// 这里统一归一成 UTC RFC3339（+08:00 等偏移落成 Z），空值不下传。
	since, err := runtime.ParseTimestamp("Since", opts.Since)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitCode, "ListCommits", err)
	}
	until, err := runtime.ParseTimestamp("Until", opts.Until)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitCode, "ListCommits", err)
	}
	sinceStr, untilStr := "", ""
	if !since.IsZero() {
		sinceStr = since.UTC().Format(time.RFC3339)
	}
	if !until.IsZero() {
		untilStr = until.UTC().Format(time.RFC3339)
	}
	fetch := func(page, perPage int) ([]*gitcode.Commit, error) {
		return p.client.ListCommits(ctx, owner, repo, gitcode.ListCommitsOptions{
			ListOptions: gitcode.ListOptions{Page: page, PerPage: perPage},
			Branch:      opts.Branch,
			Since:       sinceStr,
			Until:       untilStr,
		})
	}
	var commits []*gitcode.Commit
	commits, err = backendutil.PageList(opts.Page, opts.PerPage, provider.MaxPerPage,
		func(page, perPage int) ([]*gitcode.Commit, error) {
			return fetch(page, perPage)
		})
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitCode, "ListCommits", err)
	}
	result := make([]*model.CommitInfo, 0, len(commits))
	for _, c := range commits {
		result = append(result, convertCommit(c))
	}
	return result, nil
}

// CompareCommits implements provider.CommitManager.
func (p *Provider) CompareCommits(ctx context.Context, owner, repo, base, head string) (*model.CompareResult, error) {
	cmp, err := p.client.CompareCommits(ctx, owner, repo, base, head)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitCode, "CompareCommits", err)
	}
	result := &model.CompareResult{
		TotalCommits: cmp.TotalCommits,
		AheadBy:      cmp.AheadBy,
		BehindBy:     cmp.BehindBy,
	}
	for _, c := range cmp.Commits {
		result.Commits = append(result.Commits, convertCommit(c))
	}
	for _, f := range cmp.Files {
		result.Files = append(result.Files, &model.ChangedFile{
			OldPath:   f.PreviousFilename,
			NewPath:   f.Filename,
			Additions: f.Additions,
			Deletions: f.Deletions,
			IsNew:     f.Status == "added",
			IsDeleted: f.Status == "removed",
			IsRenamed: f.Status == "renamed",
		})
	}
	return result, nil
}

var _ provider.CommitManager = (*Provider)(nil)
