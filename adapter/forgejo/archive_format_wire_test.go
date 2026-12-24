package forgejo_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestForgejo_GetArchive_FormatVocabulary 钉 issue #238：canonical zip / tar.gz
// （别名折叠）落到家族 SDK 的 .zip / .tar.gz 归档端点；未知/空格式请求前
// 以 ErrInvalidInput 拒绝，零请求。
func TestForgejo_GetArchive_FormatVocabulary(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		_, _ = w.Write([]byte("OK"))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	cases := []struct{ format, wantSuffix string }{
		{"zip", ".zip"},
		{"zipball", ".zip"},
		{"tar.gz", ".tar.gz"},
		{"tarball", ".tar.gz"},
	}
	for _, tc := range cases {
		paths = nil
		if _, err := p.GetArchive(context.Background(), "owner", "repo", "main", tc.format); err != nil {
			t.Fatalf("GetArchive(%q): %v", tc.format, err)
		}
		if len(paths) != 1 || !strings.HasSuffix(paths[0], tc.wantSuffix) {
			t.Errorf("format %q path = %v, want suffix %q", tc.format, paths, tc.wantSuffix)
		}
	}
	for _, bad := range []string{"rar", ""} {
		paths = nil
		_, err := p.GetArchive(context.Background(), "owner", "repo", "main", bad)
		if !errors.Is(err, provider.ErrInvalidInput) {
			t.Errorf("format %q: want ErrInvalidInput, got %v", bad, err)
		}
		if len(paths) != 0 {
			t.Errorf("format %q must fail before the wire, got paths %v", bad, paths)
		}
	}
}
