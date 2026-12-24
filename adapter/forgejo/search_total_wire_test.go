package forgejo_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestForgejo_SearchSurfacesTotalCountHeader 搜索的 X-Total-Count 必须成为
// 返回的 total（issue #237）：端口旧实现丢弃响应，三个搜索函数恒返回 nil。
func TestForgejo_SearchSurfacesTotalCountHeader(t *testing.T) {
	cases := []struct {
		name      string
		header    string
		wantTotal *int
	}{
		{name: "header present", header: "42", wantTotal: intPtr(42)},
		{name: "header absent", header: "", wantTotal: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if tc.header != "" {
					w.Header().Set("X-Total-Count", tc.header)
				}
				page := r.URL.Query().Get("page")
				empty := page != "" && page != "1"
				switch {
				case strings.Contains(r.URL.Path, "/users/search"):
					if empty {
						_, _ = w.Write([]byte(`{"ok":true,"data":[]}`))
						return
					}
					_, _ = w.Write([]byte(`{"ok":true,"data":[{"id":1,"login":"dev"}]}`))
				case strings.Contains(r.URL.Path, "/issues"):
					if empty {
						_, _ = w.Write([]byte(`[]`))
						return
					}
					_, _ = w.Write([]byte(`[{"id":1,"number":1,"title":"found","state":"open"}]`))
				default:
					if empty {
						_, _ = w.Write([]byte(`{"ok":true,"data":[]}`))
						return
					}
					_, _ = w.Write([]byte(`{"ok":true,"data":[{"id":1,"full_name":"owner/repo","name":"repo","owner":{"login":"owner"}}]}`))
				}
			}))
			defer srv.Close()
			p := newTestProvider(t, srv)
			ctx := context.Background()

			_, total, err := p.SearchRepos(ctx, provider.SearchReposOptions{Query: "x"})
			if err != nil {
				t.Fatalf("SearchRepos: %v", err)
			}
			assertTotal(t, "SearchRepos", total, tc.wantTotal)

			_, total, err = p.SearchIssues(ctx, provider.SearchIssuesOptions{Query: "x"})
			if err != nil {
				t.Fatalf("SearchIssues: %v", err)
			}
			assertTotal(t, "SearchIssues", total, tc.wantTotal)

			_, total, err = p.SearchIssues(ctx, provider.SearchIssuesOptions{Query: "x", Repo: "owner/repo"})
			if err != nil {
				t.Fatalf("SearchIssues(repo-scoped): %v", err)
			}
			assertTotal(t, "SearchIssues(repo-scoped)", total, tc.wantTotal)

			_, total, err = p.SearchUsers(ctx, provider.SearchUsersOptions{Query: "x"})
			if err != nil {
				t.Fatalf("SearchUsers: %v", err)
			}
			assertTotal(t, "SearchUsers", total, tc.wantTotal)
		})
	}
}

func assertTotal(t *testing.T, label string, got, want *int) {
	t.Helper()
	switch {
	case want == nil && got != nil:
		t.Errorf("%s total = %d, want nil (header absent)", label, *got)
	case want != nil && got == nil:
		t.Errorf("%s total = nil, want %d", label, *want)
	case want != nil && *got != *want:
		t.Errorf("%s total = %d, want %d", label, *got, *want)
	}
}

func intPtr(v int) *int { return &v }
