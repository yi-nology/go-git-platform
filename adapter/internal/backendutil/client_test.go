package backendutil

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// TestSDKHTTPClientRedirectLoopBounded 锁定 CheckRedirect 的 10 跳上限。
// 安装非 nil 的 CheckRedirect 会把 stdlib 缺省策略（含其 10 连跳上限）整体
// 替换——没有这一条，重定向环每跳都是真实请求、只受 30s 单请求超时兜底
// （对环目标放大流量）；外部消费方把 NewRetryingRoundTripper 接进无 Timeout
// 的自有 client 时则完全无界。本钉子自环重定向：第 11 次访问时必须报
// "stopped after 10 redirects" 而不是转死循环。
func TestSDKHTTPClientRedirectLoopBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/", http.StatusFound)
	}))
	defer srv.Close()

	cfg := provider.Config{Platform: model.PlatformGitHub, BaseURL: srv.URL, Token: "test"}
	client := SDKHTTPClient(NewTransportClient(cfg, srv.URL, ""), false)
	_, err := client.Get(srv.URL)
	if err == nil || !strings.Contains(err.Error(), "stopped after 10 redirects") {
		t.Fatalf("expected redirect loop bounded at 10 hops, got err=%v", err)
	}
}
