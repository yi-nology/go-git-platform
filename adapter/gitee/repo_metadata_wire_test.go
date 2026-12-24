package gitee_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// TestRepo_MapsImportMetadata pins issue #247: convertProject dropped Fork,
// StargazersCount and Language even though go-gitee's Project exposes them,
// leaving import filters with zero values. Archived has no SDK field and is
// registered as a mapping divergence.
func TestRepo_MapsImportMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload := map[string]any{
			"id": 1, "name": "repo", "full_name": "owner/repo",
			"owner":            map[string]any{"login": "owner"},
			"default_branch":   "main",
			"fork":             true,
			"stargazers_count": 42,
			"language":         "Go",
			"forks_count":      7,
		}
		if strings.HasSuffix(r.URL.Path, "/repos") || strings.HasSuffix(r.URL.Path, "/repos/owner") {
			writeJSON(w, []any{payload})
			return
		}
		writeJSON(w, payload)
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	ctx := context.Background()

	repo, err := p.GetRepo(ctx, "owner", "repo")
	if err != nil {
		t.Fatalf("GetRepo: %v", err)
	}
	assertImportMetadata(t, "GetRepo", repo)

	repos, err := p.ListRepos(ctx, provider.ListRepoOptions{Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("ListRepos: %v", err)
	}
	if len(repos) != 1 {
		t.Fatalf("ListRepos returned %d repos, want 1", len(repos))
	}
	assertImportMetadata(t, "ListRepos", repos[0])

	var archivedRegistered bool
	for _, d := range p.Divergences() {
		if d.Capability == "RepoManager" && d.Method == "GetRepo" &&
			d.Field == "PlatformRepo.Archived" && d.Kind == provider.DivergenceMapping {
			archivedRegistered = true
		}
	}
	if !archivedRegistered {
		t.Errorf("divergence ledger must register mapping RepoManager.GetRepo PlatformRepo.Archived")
	}
}

func assertImportMetadata(t *testing.T, method string, repo *model.PlatformRepo) {
	t.Helper()
	if repo == nil {
		t.Fatalf("%s returned nil repo", method)
	}
	if !repo.Fork {
		t.Errorf("%s Fork = false, want true", method)
	}
	if repo.Stars != 42 {
		t.Errorf("%s Stars = %d, want 42", method, repo.Stars)
	}
	if repo.Language != "Go" {
		t.Errorf("%s Language = %q, want Go", method, repo.Language)
	}
	if repo.Archived {
		t.Errorf("%s Archived = true, want false (no SDK field; registered divergence)", method)
	}
}
