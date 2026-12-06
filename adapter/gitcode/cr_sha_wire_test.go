package gitcode_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestGitCode_CRCarriesSHAs pins the CR read mapping: GitCode's pull wire
// exposes head.sha/base.sha, but the converter used to drop both, leaving
// every CR with empty HeadSHA/BaseSHA (diff-positioning and webhook-style
// consumers had to re-fetch). The model contract makes StartSHA the
// target-branch tip too, since GitCode exposes no merge base.
func TestGitCode_CRCarriesSHAs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, []map[string]any{{
			"id": 1, "number": 7, "title": "t", "state": "open",
			"head": map[string]any{"ref": "feature", "sha": "headSHA"},
			"base": map[string]any{"ref": "main", "sha": "baseSHA"},
		}})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	crs, _, err := p.ListCRs(context.Background(), provider.ListCROptions{Owner: "owner", Repo: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(crs) != 1 {
		t.Fatalf("crs = %d, want 1", len(crs))
	}
	cr := crs[0]
	if cr.HeadSHA != "headSHA" {
		t.Errorf("HeadSHA = %q, want headSHA", cr.HeadSHA)
	}
	if cr.BaseSHA != "baseSHA" {
		t.Errorf("BaseSHA = %q, want baseSHA", cr.BaseSHA)
	}
	if cr.StartSHA != "baseSHA" {
		t.Errorf("StartSHA = %q, want baseSHA (no merge base on GitCode)", cr.StartSHA)
	}
}
