package gitee_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// TestGitee_ListCRs_EmptyStateSendsAll: 空 State = 不过滤(全部). Gitee 对省略
// 的 state 缺省按 open 处理，所以必须显式发平台的 state=all（issue #295）。
// #240 的“省略 state 参数”只避免了 state=，结果仍只拿到 open。
func TestGitee_ListCRs_EmptyStateSendsAll(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		writeJSON(w, []any{})
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	if _, _, err := p.ListCRs(context.Background(), provider.ListCROptions{
		Owner: "owner", Repo: "repo",
	}); err != nil {
		t.Fatalf("ListCRs: %v", err)
	}
	if got := queryValue(gotQuery, "state"); got != "all" {
		t.Fatalf("empty State must send state=all, got state=%q (query=%q)", got, gotQuery)
	}
}

// TestGitee_ListCRs_StateMapsToQuery 指定 State 时仍映射到平台词表.
func TestGitee_ListCRs_StateMapsToQuery(t *testing.T) {
	var gotState string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotState = r.URL.Query().Get("state")
		writeJSON(w, []any{})
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	if _, _, err := p.ListCRs(context.Background(), provider.ListCROptions{
		Owner: "owner", Repo: "repo", State: model.CRStateOpened,
	}); err != nil {
		t.Fatalf("ListCRs: %v", err)
	}
	if gotState != "open" {
		t.Fatalf("state query = %q, want %q", gotState, "open")
	}
}

// TestGitee_ListIssues_EmptyStateSendsAll: 空 State 的 issue 列表同样必须显式
// 发 state=all —— Gitee 的 /issues 省略 state 缺省 open，closed issue 会静默
// 丢失（issue #295，含 ListIssues）。
func TestGitee_ListIssues_EmptyStateSendsAll(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Query().Get("state"))
		writeJSON(w, []any{})
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	if _, _, err := p.ListIssues(context.Background(), provider.ListIssuesOptions{
		Owner: "owner", Repo: "repo",
	}); err != nil {
		t.Fatalf("ListIssues(empty): %v", err)
	}
	if _, _, err := p.ListIssues(context.Background(), provider.ListIssuesOptions{
		Owner: "owner", Repo: "repo", State: model.IssueStateClosed,
	}); err != nil {
		t.Fatalf("ListIssues(closed): %v", err)
	}
	if len(got) != 2 || got[0] != "all" || got[1] != "closed" {
		t.Fatalf("state queries = %v, want [all closed]", got)
	}
}

func queryValue(rawQuery, key string) string {
	for _, pair := range splitQuery(rawQuery) {
		if len(pair) > len(key) && pair[:len(key)+1] == key+"=" {
			return pair[len(key)+1:]
		}
	}
	return ""
}

func splitQuery(q string) []string {
	var out []string
	start := 0
	for i := 0; i < len(q); i++ {
		if q[i] == '&' {
			out = append(out, q[start:i])
			start = i + 1
		}
	}
	out = append(out, q[start:])
	return out
}
