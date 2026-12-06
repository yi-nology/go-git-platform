package gitee_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestForkRepo_MapsName pins the rename-on-fork mapping: gitee's
// CreateForkOptions carries Name/Path, but the adapter dropped the unified
// Name (same defect class as GitCode, issue #87).
func TestForkRepo_MapsName(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/forks") {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		writeJSON(w, map[string]any{
			"id": 1, "full_name": "owner/renamed", "name": "renamed",
			"owner": map[string]any{"login": "owner"},
		})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	repo, err := p.ForkRepo(context.Background(), "owner", "repo", provider.ForkRepoOptions{Name: "renamed"})
	if err != nil {
		t.Fatalf("ForkRepo: %v", err)
	}
	if body["name"] != "renamed" {
		t.Fatalf("fork body name = %v, want renamed: %v", body["name"], body)
	}
	if repo == nil || repo.Name != "renamed" {
		t.Fatalf("fork result = %+v, want name renamed", repo)
	}
}
