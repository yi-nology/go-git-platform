package tencentcode_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

func crNumbers(crs []*model.ChangeRequest) []string {
	out := make([]string, 0, len(crs))
	for _, cr := range crs {
		out = append(out, cr.Number)
	}
	return out
}

// TestListCRs_BranchFiltersWire pins issue #242: the gongfeng MR list has no
// source/target branch filter, so ListCRs applies both unified filters
// client-side over the walked pages. Page==0 walks every page, so the
// filtered result is complete and total is the filtered size.
func TestListCRs_BranchFiltersWire(t *testing.T) {
	mrs := []map[string]any{
		tcMRResponse(1, "opened", "one", "feature", "main"),
		tcMRResponse(2, "opened", "two", "other", "main"),
		tcMRResponse(3, "opened", "three", "feature", "dev"),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/projects/owner/repo/merge_requests" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeListPage(w, r, mrs)
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	cases := []struct {
		name           string
		source, target string
		wantNumbers    []string
		wantTotal      int
	}{
		{name: "source", source: "feature", wantNumbers: []string{"1", "3"}, wantTotal: 2},
		{name: "target", target: "main", wantNumbers: []string{"1", "2"}, wantTotal: 2},
		{name: "both", source: "feature", target: "main", wantNumbers: []string{"1"}, wantTotal: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			crs, total, err := p.ListCRs(context.Background(), provider.ListCROptions{
				Owner: "owner", Repo: "repo",
				SourceBranch: tc.source, TargetBranch: tc.target,
			})
			if err != nil {
				t.Fatalf("ListCRs: %v", err)
			}
			if got := crNumbers(crs); strings.Join(got, ",") != strings.Join(tc.wantNumbers, ",") {
				t.Fatalf("filtered numbers = %v, want %v", got, tc.wantNumbers)
			}
			if total == nil || *total != tc.wantTotal {
				t.Fatalf("total = %v, want %d", total, tc.wantTotal)
			}
		})
	}
}

// TestListCRs_BranchFiltersCallerPage pins the registered short-page
// semantics: a caller-driven page is filtered in place (a matching row may
// disappear while later pages still hold matches) and total keeps the
// platform's unfiltered X-Total upper bound.
func TestListCRs_BranchFiltersCallerPage(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Header().Set("X-Total", "10")
		writeJSON(w, []map[string]any{
			tcMRResponse(1, "opened", "one", "feature", "main"),
			tcMRResponse(2, "opened", "two", "other", "main"),
		})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	crs, total, err := p.ListCRs(context.Background(), provider.ListCROptions{
		Owner: "owner", Repo: "repo", SourceBranch: "feature", Page: 1, PerPage: 2,
	})
	if err != nil {
		t.Fatalf("ListCRs: %v", err)
	}
	if got := crNumbers(crs); len(got) != 1 || got[0] != "1" {
		t.Fatalf("filtered page = %v, want [1]", got)
	}
	if total == nil || *total != 10 {
		t.Fatalf("caller-page total = %v, want the platform X-Total 10", total)
	}
	for _, needle := range []string{"page=1", "per_page=2"} {
		if !strings.Contains(gotQuery, needle) {
			t.Errorf("list query %q misses %q", gotQuery, needle)
		}
	}
}

// TestListCRs_BranchFilterDivergenceRegistered pins the machine-readable
// ledger entry for the client-side branch post-filter (issue #242).
func TestListCRs_BranchFilterDivergenceRegistered(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, []any{})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	for _, d := range p.Divergences() {
		if d.Capability == "ChangeRequestManager" && d.Method == "ListCRs" &&
			d.Kind == provider.DivergenceMapping &&
			strings.Contains(d.Field, "opts.SourceBranch") && strings.Contains(d.Field, "opts.TargetBranch") {
			return
		}
	}
	t.Fatalf("ListCRs client-side SourceBranch/TargetBranch filter must be registered, ledger: %+v", p.Divergences())
}

// TestConvertMR_AssigneeRoundTrip pins issue #244: gongfeng's MR payload
// carries a single assignee object; convertMR maps it into the unified
// Assignees slice so GetCR/ListCRs read back the assignee written by UpdateCR.
func TestConvertMR_AssigneeRoundTrip(t *testing.T) {
	var mu sync.Mutex
	var updateBody map[string]any
	withAssignee := func() map[string]any {
		mr := tcMRResponse(7, "opened", "assigned", "feature", "main")
		mr["assignee"] = map[string]any{
			"id": 9, "username": "dev", "name": "Dev", "avatar_url": "https://t/a/9",
		}
		return mr
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v3/users/dev":
			writeJSON(w, map[string]any{"id": 9, "username": "dev", "name": "Dev"})
		case r.URL.Path == "/api/v3/projects/owner/repo/merge_requests":
			writeListPage(w, r, []map[string]any{withAssignee()})
		case r.URL.Path == "/api/v3/projects/owner/repo/merge_request/7" && r.Method == http.MethodPut:
			body := map[string]any{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode update body: %v", err)
			}
			mu.Lock()
			updateBody = body
			mu.Unlock()
			writeJSON(w, withAssignee())
		case r.URL.Path == "/api/v3/projects/owner/repo/merge_request/7" && r.Method == http.MethodGet:
			writeJSON(w, withAssignee())
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	assertAssignee := func(op string, cr *model.ChangeRequest) {
		t.Helper()
		if cr == nil || len(cr.Assignees) != 1 {
			t.Fatalf("%s assignees = %+v, want one mapped assignee", op, cr)
		}
		a := cr.Assignees[0]
		if a.ID != 9 || a.Username != "dev" || a.Name != "Dev" || a.AvatarURL != "https://t/a/9" {
			t.Fatalf("%s assignee = %+v, want id=9 dev/Dev", op, a)
		}
	}

	cr, err := p.GetCR(context.Background(), "owner", "repo", "7")
	if err != nil {
		t.Fatalf("GetCR: %v", err)
	}
	assertAssignee("GetCR", cr)

	listed, _, err := p.ListCRs(context.Background(), provider.ListCROptions{Owner: "owner", Repo: "repo"})
	if err != nil {
		t.Fatalf("ListCRs: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("ListCRs returned %d CRs, want 1", len(listed))
	}
	assertAssignee("ListCRs", listed[0])

	updated, err := p.UpdateCR(context.Background(), "owner", "repo", "7", provider.UpdateCROptions{
		Assignees: []string{"dev"},
	})
	if err != nil {
		t.Fatalf("UpdateCR: %v", err)
	}
	assertAssignee("UpdateCR", updated)
	mu.Lock()
	defer mu.Unlock()
	if updateBody == nil || updateBody["assignee_id"] != float64(9) {
		t.Fatalf("UpdateCR body must carry assignee_id=9, got %v", updateBody)
	}
}
