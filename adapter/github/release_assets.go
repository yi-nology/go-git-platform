package github

import (
	"context"
	"io"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// DownloadReleaseAsset implements provider.ReleaseAssetManager.
//
// SDK 内部用 bareDoUntilFound 处理资产端点的 302(GitHub 对
// Accept: application/octet-stream 返回重定向而非直接字节流)。302 目标
// 按每跳 origin 判定(issue #319):与 API base 同源的目标(GHE 私有仓的
// /releases/download/... 落在 GHE 主机自身)带上认证;跨源目标(github.com
// 的签名 objects.githubusercontent.com 或 S3)剥离凭据后走无鉴权的裸
// transport,不能复用 SDK 自己的 http.Client(其 CheckRedirect 被禁用)也
// 不该把 API Bearer 带到跨源宿主。跟随 client 是 SDK client 的副本并清除
// 整体超时,同 SkipTLS 策略与跨 host CheckRedirect 兜底。
// 跟随后的响应体经 CheckResponse 校验,非 2xx 直接报错;rc 即字节流,
// io.Copy 流式写入 w,不整读内存。go-github v93 在本路径恒回非 nil rc
// (followClient 恒非 nil,空体表现为 200 + 0 字节),因此对复制计数做
// 显式空体检查,把「无响应体时返回错误」的契约落到实处(issue #164)。
func (p *Provider) DownloadReleaseAsset(ctx context.Context, owner, repo string, assetID int64, w io.Writer) error {
	rc, redirectURL, err := p.client.Repositories.DownloadReleaseAsset(ctx, owner, repo, assetID, p.releaseAssetFollowClient())
	if err != nil {
		return provider.Wrap(model.PlatformGitHub, "DownloadReleaseAsset", err)
	}
	// followRedirectsClient 非 nil 时 SDK 不会回传 redirectURL;rc 为空即
	// 既无字节流也无重定向(无 body),按契约报错而非静默成功。生产路径下
	// 该分支不可达(见上),保留为防御性 fail-closed。
	if rc == nil {
		return provider.Wrap(model.PlatformGitHub, "DownloadReleaseAsset",
			oekiterrors.Newf("empty asset response: no body (redirect %q): %w", redirectURL, provider.ErrEmptyResponse))
	}
	defer func() { _ = rc.Close() }()
	n, err := io.Copy(w, rc)
	if err != nil {
		return provider.Wrap(model.PlatformGitHub, "DownloadReleaseAsset", err)
	}
	if n == 0 {
		return provider.Wrap(model.PlatformGitHub, "DownloadReleaseAsset", provider.ErrEmptyResponse)
	}
	return nil
}

// compile-time guard
var _ provider.ReleaseAssetManager = (*Provider)(nil)
