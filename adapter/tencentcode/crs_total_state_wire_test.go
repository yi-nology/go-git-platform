package tencentcode_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestTencentCode_ListCRs_AuthoritativeZeroTotal: 调用方分页（Page > 0）路径
// 读平台 X-Total；X-Total: 0 是权威计数，必须上报 *total == 0；只有响应头
// 缺席时 total 才是 nil（issue #248）。
func TestTencentCode_ListCRs_AuthoritativeZeroTotal(t *testing.T) {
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
					w.Header().Set("X-Total", tc.header)
				}
				writeJSON(w, []any{})
			}))
			defer srv.Close()
			p := newTestProvider(t, srv)

			_, total, err := p.ListCRs(context.Background(), provider.ListCROptions{Owner: "owner", Repo: "repo", Page: 1, PerPage: 10})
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

// TestTencentCode_ListEmptyStateOmitsParam: 工蜂的接口文档明示「不填写返回
// 所有的合并请求」，ListIssues 同口径——空 State 保持省略参数（issue #295
// 逐平台核实的保留项）。
func TestTencentCode_ListEmptyStateOmitsParam(t *testing.T) {
	var (
		mu       sync.Mutex
		hasState []bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hasState = append(hasState, r.URL.Query().Has("state"))
		mu.Unlock()
		writeJSON(w, []any{})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	if _, _, err := p.ListCRs(context.Background(), provider.ListCROptions{Owner: "owner", Repo: "repo", Page: 1, PerPage: 10}); err != nil {
		t.Fatalf("ListCRs: %v", err)
	}
	if _, _, err := p.ListIssues(context.Background(), provider.ListIssuesOptions{Owner: "owner", Repo: "repo"}); err != nil {
		t.Fatalf("ListIssues: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(hasState) != 2 || hasState[0] || hasState[1] {
		t.Fatalf("empty State must omit the state param on 工蜂/tencentcode (omission = all), got hasState=%v", hasState)
	}
}
