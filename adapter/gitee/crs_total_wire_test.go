package gitee_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestGitee_ListCRs_AuthoritativeZeroTotal: 平台给了计数就上报——响应头
// X-Total-Count: 0 必须折成 *total == 0，而不是 nil（未知）；只有响应头
// 缺席时 total 才是 nil（issue #248）。
func TestGitee_ListCRs_AuthoritativeZeroTotal(t *testing.T) {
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
