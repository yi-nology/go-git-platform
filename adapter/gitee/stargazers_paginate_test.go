package gitee_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestGitee_ListStargazersWalksAllPages pins the stargazer pagination: the
// provider interface has no paging parameters, so the backend must exhaust
// the endpoint (per_page=100) — a single default-page request silently
// truncated repositories with more than one page of stargazers.
func TestGitee_ListStargazersWalksAllPages(t *testing.T) {
	var gotPages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		gotPages = append(gotPages, page)
		if r.URL.Query().Get("per_page") != "100" {
			t.Errorf("per_page = %q, want 100", r.URL.Query().Get("per_page"))
		}
		switch page {
		case "1":
			writeJSON(w, []map[string]any{
				{"id": 1, "login": "a"},
				{"id": 2, "login": "b"},
			})
		case "2":
			writeJSON(w, []map[string]any{{"id": 3, "login": "c"}})
		default:
			writeJSON(w, []map[string]any{})
		}
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	users, err := p.ListStargazers(context.Background(), "owner", "repo")
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 3 {
		t.Fatalf("stargazers = %d, want 3 (two pages)", len(users))
	}
	if len(gotPages) != 3 || gotPages[0] != "1" || gotPages[1] != "2" || gotPages[2] != "3" {
		t.Fatalf("page walk = %v, want [1 2 3] (empty terminal page)", gotPages)
	}
}
