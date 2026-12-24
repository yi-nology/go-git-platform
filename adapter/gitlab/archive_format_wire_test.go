package gitlab_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestGitLab_GetArchive_FormatVocabulary 钉 issue #238：canonical zip / tar.gz
// 直通 GitLab 的 archive.<format> 端点（别名折叠）；未知/空格式请求前拒绝。
func TestGitLab_GetArchive_FormatVocabulary(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		_, _ = w.Write([]byte("OK"))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	cases := []struct{ format, wantPart string }{
		{"zip", "archive.zip"},
		{"zipball", "archive.zip"},
		{"tar.gz", "archive.tar.gz"},
		{"tarball", "archive.tar.gz"},
	}
	for _, tc := range cases {
		paths = nil
		if _, err := p.GetArchive(context.Background(), "owner", "repo", "main", tc.format); err != nil {
			t.Fatalf("GetArchive(%q): %v", tc.format, err)
		}
		if len(paths) != 1 || !strings.Contains(paths[0], tc.wantPart) {
			t.Errorf("format %q path = %v, want contains %q", tc.format, paths, tc.wantPart)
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
