package github_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestGetArchive_FormatVocabulary 钉 issue #238 的统一词表：canonical zip /
// tar.gz（别名 zipball / tarball）必须映射到 GitHub 的 zipball/tarball 端点；
// 旧实现把 format 字面量拼进 URL，传 "zip" 直接 404。未知格式请求前拒绝。
func TestGetArchive_FormatVocabulary(t *testing.T) {
	var base string
	var mu sync.Mutex
	var hits []string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/repos/owner/repo/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.URL.Path)
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/zipball/main"):
			http.Redirect(w, r, base+"/codeload/zip", http.StatusFound)
		case strings.HasSuffix(r.URL.Path, "/tarball/main"):
			http.Redirect(w, r, base+"/codeload/tar", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("/codeload/zip", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ZIP"))
	})
	mux.HandleFunc("/codeload/tar", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("TAR"))
	})
	srv := httptest.NewServer(mux)
	base = srv.URL
	defer srv.Close()
	p := newTestProvider(t, base)

	cases := []struct {
		format     string
		wantBody   string
		wantSuffix string
	}{
		{"zip", "ZIP", "/zipball/main"},
		{"zipball", "ZIP", "/zipball/main"},
		{"tar.gz", "TAR", "/tarball/main"},
		{"tarball", "TAR", "/tarball/main"},
	}
	for _, tc := range cases {
		t.Run(tc.format, func(t *testing.T) {
			mu.Lock()
			hits = nil
			mu.Unlock()
			data, err := p.GetArchive(context.Background(), "owner", "repo", "main", tc.format)
			if err != nil {
				t.Fatalf("GetArchive(%q): %v", tc.format, err)
			}
			if string(data) != tc.wantBody {
				t.Errorf("body = %q, want %q", data, tc.wantBody)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(hits) == 0 || !strings.HasSuffix(hits[0], tc.wantSuffix) {
				t.Errorf("first hop = %v, want suffix %q (canonical format must map to the GitHub literal)", hits, tc.wantSuffix)
			}
		})
	}

	for _, bad := range []string{"rar", ""} {
		t.Run("reject_"+bad, func(t *testing.T) {
			mu.Lock()
			before := len(hits)
			mu.Unlock()
			_, err := p.GetArchive(context.Background(), "owner", "repo", "main", bad)
			if err == nil {
				t.Fatal("expected ErrInvalidInput for unsupported format, got nil")
			}
			if !errors.Is(err, provider.ErrInvalidInput) {
				t.Fatalf("want ErrInvalidInput, got %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(hits) != before {
				t.Errorf("unsupported format must fail before the wire, got %d new request(s)", len(hits)-before)
			}
		})
	}
}
