package github

import (
	"context"
	"io"
	"net/http"

	"github.com/google/go-github/v93/github"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// GetFileContent implements provider.FileManager.
//
// GetContents 是两跳(contents 元数据 + download_url 取字节):小文件内联
// base64,大文件/二进制只给 download_url。第二跳按 origin 分流(issue
// #317):与 API base 同源的 download_url(GitHub Enterprise 私有仓由 GHE
// 主机自身提供 /<owner>/<repo>/raw/...,需要 API token)走带鉴权的 SDK
// client 副本且清除整体超时;跨源目标(raw.githubusercontent.com 或任意
// CDN)仍走无鉴权的 followClient——download_url 是 API 选定的宿主,独立
// 请求若带鉴权,transport 的 CrossHostRedirect 只拦重定向链,仓库令牌会
// 泄漏到下载宿主(issue #270)。scheme 不同的 https→http 降级按跨源处理,
// 永不携带凭据。
//
// 第二跳的非 2xx 错误页不得当归档内容返回(issue #71):错误体只截前 4KB
// 进错误信息,经 provider.New 归类(404→ErrNotFound、429→ErrRateLimited……)。
func (p *Provider) GetFileContent(ctx context.Context, owner, repo, path, ref string) (string, error) {
	file, _, _, err := p.client.Repositories.GetContents(ctx, owner, repo, path, &github.RepositoryContentGetOptions{Ref: ref})
	if err != nil {
		return "", provider.Wrap(model.PlatformGitHub, "GetFileContent", err)
	}
	if file == nil {
		return "", provider.Wrap(model.PlatformGitHub, "GetFileContent", github.ErrContentsDirectory)
	}
	if file.GetType() == "submodule" {
		return "", provider.Wrap(model.PlatformGitHub, "GetFileContent", github.ErrContentsSubmodule)
	}
	if content, contentErr := file.GetContent(); contentErr == nil && content != "" {
		return content, nil
	}
	downloadURL := file.GetDownloadURL()
	if downloadURL == "" {
		return "", provider.Wrap(model.PlatformGitHub, "GetFileContent", github.ErrContentsNoDownloadURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, http.NoBody)
	if err != nil {
		return "", provider.Wrap(model.PlatformGitHub, "GetFileContent", err)
	}
	resp, err := p.downloadClientFor(downloadURL).Do(req)
	if err != nil {
		return "", provider.Wrap(model.PlatformGitHub, "GetFileContent", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		// 错误体只截前 4KB 进错误信息,避免把超大错误页整个吞进内存。
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", provider.New(model.PlatformGitHub, "GetFileContent", resp.StatusCode, string(body))
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", provider.Wrap(model.PlatformGitHub, "GetFileContent", err)
	}
	return string(data), nil
}

// CreateFile implements provider.FileManager.
func (p *Provider) CreateFile(ctx context.Context, owner, repo string, opts provider.FileOptions) (*model.FileResult, error) {
	optsReq := &github.RepositoryContentFileOptions{
		Message: new(opts.Message),
		Content: []byte(opts.Content),
	}
	if opts.Branch != "" {
		optsReq.Branch = new(opts.Branch)
	}
	if opts.Author != "" || opts.Email != "" {
		optsReq.Author = &github.CommitAuthor{Name: new(opts.Author), Email: new(opts.Email)}
	}
	resp, _, err := p.client.Repositories.CreateFile(ctx, owner, repo, opts.Path, optsReq)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitHub, "CreateFile", err)
	}
	return &model.FileResult{CommitSHA: resp.GetSHA()}, nil
}

// UpdateFile implements provider.FileManager.
func (p *Provider) UpdateFile(ctx context.Context, owner, repo string, opts provider.FileOptions) (*model.FileResult, error) {
	optsReq := &github.RepositoryContentFileOptions{
		Message: new(opts.Message),
		Content: []byte(opts.Content),
	}
	if opts.SHA != "" {
		optsReq.SHA = new(opts.SHA)
	}
	if opts.Branch != "" {
		optsReq.Branch = new(opts.Branch)
	}
	if opts.Author != "" || opts.Email != "" {
		optsReq.Author = &github.CommitAuthor{Name: new(opts.Author), Email: new(opts.Email)}
	}
	resp, _, err := p.client.Repositories.UpdateFile(ctx, owner, repo, opts.Path, optsReq)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitHub, "UpdateFile", err)
	}
	return &model.FileResult{CommitSHA: resp.GetSHA()}, nil
}

// DeleteFile implements provider.FileManager.
func (p *Provider) DeleteFile(ctx context.Context, owner, repo string, opts provider.FileDeleteOptions) (*model.FileResult, error) {
	optsReq := &github.RepositoryContentFileOptions{
		Message: new(opts.Message),
	}
	if opts.SHA != "" {
		optsReq.SHA = new(opts.SHA)
	}
	if opts.Branch != "" {
		optsReq.Branch = new(opts.Branch)
	}
	if opts.Author != "" || opts.Email != "" {
		optsReq.Author = &github.CommitAuthor{Name: new(opts.Author), Email: new(opts.Email)}
	}
	resp, _, err := p.client.Repositories.DeleteFile(ctx, owner, repo, opts.Path, optsReq)
	if err != nil {
		return nil, provider.Wrap(model.PlatformGitHub, "DeleteFile", err)
	}
	return &model.FileResult{CommitSHA: resp.GetSHA()}, nil
}

// compile-time guard
var _ provider.FileManager = (*Provider)(nil)
