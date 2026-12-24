package forgejo_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestForgejo_ListCommits_BranchMapsToSHA commits 列表的 Branch 过滤必须落线
// （issue #231）：旧实现丢弃 opts.Branch，wire 上永远没有 sha 参数，
// "列某个分支的提交"静默退回默认分支。
func TestForgejo_ListCommits_BranchMapsToSHA(t *testing.T) {
	var gotHasSHA bool
	var gotSHA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHasSHA = r.URL.Query().Has("sha")
		gotSHA = r.URL.Query().Get("sha")
		writeJSON(w, []any{})
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	if _, err := p.ListCommits(context.Background(), "owner", "repo", provider.ListCommitsOptions{
		Branch: "release", Page: 1, PerPage: 10,
	}); err != nil {
		t.Fatalf("ListCommits: %v", err)
	}
	if !gotHasSHA || gotSHA != "release" {
		t.Fatalf("want sha=release on wire, got has=%v value=%q", gotHasSHA, gotSHA)
	}
}

// TestForgejo_ListCommits_EmptyBranchOmitsSHA 不指定 Branch 时不得凭空发 sha。
func TestForgejo_ListCommits_EmptyBranchOmitsSHA(t *testing.T) {
	var gotHasSHA bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHasSHA = r.URL.Query().Has("sha")
		writeJSON(w, []any{})
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	if _, err := p.ListCommits(context.Background(), "owner", "repo", provider.ListCommitsOptions{
		Page: 1, PerPage: 10,
	}); err != nil {
		t.Fatalf("ListCommits: %v", err)
	}
	if gotHasSHA {
		t.Fatal("empty Branch must omit sha query param")
	}
}
