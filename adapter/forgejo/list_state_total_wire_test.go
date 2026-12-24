package forgejo_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// TestForgejo_ListStateEmptySendsAll: 契约「空 State = 不过滤(全部)」的
// 兑现机制是显式下发平台的 state=all——Forgejo 对省略的 state 缺省按 open
// 处理，省略参数会静默丢掉 closed/merged CR 与 closed issue（issue #295，
// 含 ListCRs 与 ListIssues）。
func TestForgejo_ListStateEmptySendsAll(t *testing.T) {
	var (
		mu  sync.Mutex
		got []string // "path state=..." records
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.URL.Path+" state="+r.URL.Query().Get("state"))
		mu.Unlock()
		writeJSON(w, []any{})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	if _, _, err := p.ListCRs(context.Background(), provider.ListCROptions{Owner: "owner", Repo: "repo"}); err != nil {
		t.Fatalf("ListCRs(empty): %v", err)
	}
	if _, _, err := p.ListCRs(context.Background(), provider.ListCROptions{Owner: "owner", Repo: "repo", State: model.CRStateOpened}); err != nil {
		t.Fatalf("ListCRs(opened): %v", err)
	}
	if _, _, err := p.ListIssues(context.Background(), provider.ListIssuesOptions{Owner: "owner", Repo: "repo"}); err != nil {
		t.Fatalf("ListIssues(empty): %v", err)
	}
	if _, _, err := p.ListIssues(context.Background(), provider.ListIssuesOptions{Owner: "owner", Repo: "repo", State: model.IssueStateClosed}); err != nil {
		t.Fatalf("ListIssues(closed): %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{
		"/api/v1/repos/owner/repo/pulls state=all",
		"/api/v1/repos/owner/repo/pulls state=open",
		"/api/v1/repos/owner/repo/issues state=all",
		"/api/v1/repos/owner/repo/issues state=closed",
	}
	if len(got) != len(want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("request[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestForgejo_ListCRs_AuthoritativeZeroTotal: 平台给出权威计数就上报——
// X-Total-Count: 0 折成 *total == 0；响应头缺席时才是 nil（issue #248）。
func TestForgejo_ListCRs_AuthoritativeZeroTotal(t *testing.T) {
	cases := []struct {
		name      string
		header    string
		wantNil   bool
		wantTotal int
	}{
		{name: "header_zero", header: "0", wantTotal: 0},
		{name: "header_absent", header: "", wantNil: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.header != "" {
					w.Header().Set("X-Total-Count", tc.header)
				}
				writeJSON(w, []any{})
			}))
			defer srv.Close()
			p := newTestProvider(t, srv)

			_, total, err := p.ListCRs(context.Background(), provider.ListCROptions{Owner: "owner", Repo: "repo"})
			if err != nil {
				t.Fatalf("ListCRs: %v", err)
			}
			if tc.wantNil {
				if total != nil {
					t.Fatalf("absent header: total = %d, want nil", *total)
				}
				return
			}
			if total == nil {
				t.Fatalf("present header: total = nil, want %d", tc.wantTotal)
			}
			if *total != tc.wantTotal {
				t.Fatalf("total = %d, want %d", *total, tc.wantTotal)
			}
		})
	}
}
