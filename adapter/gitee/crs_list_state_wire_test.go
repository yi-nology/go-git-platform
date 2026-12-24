package gitee_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// TestGitee_ListCRs_EmptyStateOmitsQuery 未指定 State 时 wire 上不得出现
// state 参数（issue #240）：go-querystring 只省略 nil 指针，
// gitee.String("") 非 nil ⇒ 旧实现恒发 state=，平台按非法枚举处理。
func TestGitee_ListCRs_EmptyStateOmitsQuery(t *testing.T) {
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
	if gotQuery != "" && containsStateParam(gotQuery) {
		t.Fatalf("empty State must omit state query param, got %q", gotQuery)
	}
}

// TestGitee_ListCRs_StateMapsToQuery 指定 State 时仍映射到平台词表。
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

// containsStateParam reports whether the raw query carries a state key
// (including the empty value form "state=").
func containsStateParam(rawQuery string) bool {
	for _, pair := range splitQuery(rawQuery) {
		if len(pair) >= 6 && pair[:6] == "state=" {
			return true
		}
	}
	return false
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
