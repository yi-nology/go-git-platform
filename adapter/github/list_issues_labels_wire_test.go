package github_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// issue #289: ListIssuesOptions.Labels is a CSV label filter parsed through
// provider.ParseIssueLabels on every backend — surrounding whitespace trimmed,
// empty items dropped, RFC 4180 quotes honored — so the same option value
// puts the same normalized labels filter on the wire.
func TestListIssues_LabelsCSVNormalizedWire(t *testing.T) {
	cases := []struct {
		name     string
		labels   string
		want     string
		wantSent bool
	}{
		{"trims whitespace", "bug, help wanted", "bug,help wanted", true},
		{"quotes and empty items", `"bug","a,b",,c`, "bug,a,b,c", true},
		{"all empty items means no filter", "  , ,", "", false},
	}
	var gotLabels string
	var gotSent bool
	var gotRequests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRequests++
		q := r.URL.Query()
		gotLabels = q.Get("labels")
		gotSent = q.Has("labels")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotLabels, gotSent, gotRequests = "", false, 0
			if _, _, err := p.ListIssues(context.Background(), provider.ListIssuesOptions{
				Owner: "owner", Repo: "repo", Labels: tc.labels,
			}); err != nil {
				t.Fatalf("ListIssues: %v", err)
			}
			if gotRequests != 1 {
				t.Fatalf("expected 1 request, got %d", gotRequests)
			}
			if tc.wantSent {
				if !gotSent || gotLabels != tc.want {
					t.Fatalf("labels wire = %q (present=%v), want %q", gotLabels, gotSent, tc.want)
				}
				return
			}
			if gotSent {
				t.Fatalf("labels parameter must be absent for empty-only input, got %q", gotLabels)
			}
		})
	}
}
