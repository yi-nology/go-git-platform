package gitee_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/adapter/gitee"
	"github.com/yi-nology/go-git-platform/provider"
)

// TestGitee_GetArchive_HTTPErrorCarriesStatus 非 2xx 必须带状态码与分类哨兵
// （issue #239）：旧实现把 "HTTP %d" 写进纯文本 cause，ProviderError
// StatusCode 恒 0、errors.Is 全丢——调用方无法按 404/429/5xx 分类处理。
func TestGitee_GetArchive_HTTPErrorCarriesStatus(t *testing.T) {
	cases := []struct {
		status int
		want   error
	}{
		{http.StatusNotFound, provider.ErrNotFound},
		{http.StatusTooManyRequests, provider.ErrRateLimited},
		{http.StatusInternalServerError, provider.ErrServerSide},
	}
	for _, tc := range cases {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "upstream detail", tc.status)
			}))
			defer srv.Close()

			p, err := gitee.New(provider.Config{BaseURL: srv.URL, Token: "t"})
			if err != nil {
				t.Fatalf("gitee.New: %v", err)
			}
			_, err = p.GetArchive(context.Background(), "o", "r", "main", "zip")
			if err == nil {
				t.Fatalf("expected error for HTTP %d", tc.status)
			}
			if !errors.Is(err, tc.want) {
				t.Errorf("errors.Is(err, %v) = false; err = %v", tc.want, err)
			}
			var pe *provider.ProviderError
			if !errors.As(err, &pe) {
				t.Fatalf("expected *provider.ProviderError, got %T: %v", err, err)
			}
			if pe.StatusCode != tc.status {
				t.Errorf("StatusCode = %d, want %d", pe.StatusCode, tc.status)
			}
		})
	}
}
