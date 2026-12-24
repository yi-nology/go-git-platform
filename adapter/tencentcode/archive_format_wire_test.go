package tencentcode_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestTencentCode_GetArchive_FormatVocabulary 钉 issue #238：工蜂 archive
// 端点只回 zip 流——zip/zipball 放行；tar.gz/tarball 与未知格式请求前以
// ErrInvalidInput 拒绝（旧实现静默返回 zip 而标称 tar.gz），零请求。
func TestTencentCode_GetArchive_FormatVocabulary(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte("PKZIP"))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	for _, ok := range []string{"zip", "zipball"} {
		hits = 0
		data, err := p.GetArchive(context.Background(), "owner", "repo", "main", ok)
		if err != nil {
			t.Fatalf("GetArchive(%q): %v", ok, err)
		}
		if string(data) != "PKZIP" || hits != 1 {
			t.Errorf("format %q: data=%q hits=%d", ok, data, hits)
		}
	}
	for _, bad := range []string{"tar.gz", "tarball", "rar", ""} {
		hits = 0
		_, err := p.GetArchive(context.Background(), "owner", "repo", "main", bad)
		if !errors.Is(err, provider.ErrInvalidInput) {
			t.Errorf("format %q: want ErrInvalidInput, got %v", bad, err)
		}
		if hits != 0 {
			t.Errorf("format %q must fail before the wire, got %d request(s)", bad, hits)
		}
	}
}
