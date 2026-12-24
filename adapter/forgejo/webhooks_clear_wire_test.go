package forgejo_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestForgejo_UpdateWebhook_EmptyEventsRejected 空 Events 清空请求必须被拒绝
// （issue #235）：服务端只在 events 非空时替换事件集，发 events:[] 是 no-op，
// 旧实现报成功而事件原样保留。契约承诺可清空但平台不可表达 ⇒ 请求前返回
// provider.ErrClearNotSupported 且零请求（台账已登记 DivergenceIgnore）。
func TestForgejo_UpdateWebhook_EmptyEventsRejected(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		writeJSON(w, map[string]any{"id": 42})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	_, err := p.UpdateWebhook(context.Background(), "owner", "repo", 42,
		provider.UpdateWebhookOptions{Events: []string{}})
	if err == nil {
		t.Fatal("expected ErrClearNotSupported for empty Events, got nil")
	}
	if !errors.Is(err, provider.ErrClearNotSupported) {
		t.Fatalf("want ErrClearNotSupported, got %v", err)
	}
	if hits != 0 {
		t.Fatalf("empty Events must fail before the wire, got %d request(s)", hits)
	}
}
