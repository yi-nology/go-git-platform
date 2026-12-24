package gitcode_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// TestGitCode_ListIssues_EmptyStateSendsAll: 空 State = 不过滤(全部)。适配器
// 必须显式发 state=all，不依赖省略参数的平台缺省（issue #295，含 ListIssues）。
func TestGitCode_ListIssues_EmptyStateSendsAll(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Query().Get("state"))
		writeJSON(w, []any{})
	}))
	defer srv.Close()

	p, err := provider.NewProvider(provider.Config{Platform: model.PlatformGitCode, BaseURL: srv.URL, Token: "t"})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	im := p.(provider.IssueManager)
	if _, _, err := im.ListIssues(context.Background(), provider.ListIssuesOptions{Owner: "o", Repo: "r"}); err != nil {
		t.Fatalf("ListIssues(empty): %v", err)
	}
	if _, _, err := im.ListIssues(context.Background(), provider.ListIssuesOptions{Owner: "o", Repo: "r", State: model.IssueStateOpen}); err != nil {
		t.Fatalf("ListIssues(open): %v", err)
	}
	if len(got) != 2 || got[0] != "all" || got[1] != "open" {
		t.Fatalf("state queries = %v, want [all open]", got)
	}
}
