package gitlab_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

func ownerProject(id int, owner, name string) map[string]any {
	return map[string]any{
		"id":                  id,
		"name":                name,
		"path_with_namespace": owner + "/" + name,
		"http_url_to_repo":    "https://gitlab.example.com/" + owner + "/" + name + ".git",
		"default_branch":      "main",
		"visibility":          "public",
	}
}

// TestListRepos_OwnerGroup pins the group half of #250: a group owner is
// served by /groups/{owner}/projects and the user fallback never fires.
func TestListRepos_OwnerGroup(t *testing.T) {
	var userCalls atomic.Int32
	var groupQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/groups/team/projects":
			groupQuery = r.URL.Query()
			writeJSON(w, []map[string]any{ownerProject(1, "team", "a"), ownerProject(2, "team", "b")})
		case "/api/v4/users/team/projects":
			userCalls.Add(1)
			writeJSON(w, []map[string]any{})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	repos, err := p.ListRepos(context.Background(), provider.ListRepoOptions{Owner: "team", Page: 2, PerPage: 5})
	if err != nil {
		t.Fatalf("ListRepos: %v", err)
	}
	if len(repos) != 2 || repos[0].Name != "a" || repos[1].Name != "b" {
		t.Fatalf("expected team's two repos, got %+v", repos)
	}
	if got := userCalls.Load(); got != 0 {
		t.Fatalf("group lookup succeeded; user fallback must not run (calls=%d)", got)
	}
	if groupQuery.Get("page") != "2" || groupQuery.Get("per_page") != "5" {
		t.Fatalf("pagination not forwarded to group listing: %v", groupQuery)
	}
}

// TestListRepos_OwnerPersonalFallback pins the user half of #250: a personal
// namespace 404s the group endpoint, so ListRepos must fall back to
// /users/{owner}/projects and return that user's repos.
func TestListRepos_OwnerPersonalFallback(t *testing.T) {
	var groupCalls, userCalls atomic.Int32
	var userQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/groups/alice/projects":
			groupCalls.Add(1)
			w.WriteHeader(http.StatusNotFound)
			writeJSON(w, map[string]string{"message": "404 Group Not Found"})
		case "/api/v4/users/alice/projects":
			userCalls.Add(1)
			userQuery = r.URL.Query()
			writeJSON(w, []map[string]any{ownerProject(3, "alice", "solo")})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	repos, err := p.ListRepos(context.Background(), provider.ListRepoOptions{Owner: "alice", Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("ListRepos with personal owner: %v", err)
	}
	if len(repos) != 1 || repos[0].Name != "solo" || repos[0].Owner != "alice" {
		t.Fatalf("expected alice's repo, got %+v", repos)
	}
	if groupCalls.Load() != 1 || userCalls.Load() != 1 {
		t.Fatalf("want one group probe + one user fallback, got group=%d user=%d", groupCalls.Load(), userCalls.Load())
	}
	if userQuery.Get("page") != "1" || userQuery.Get("per_page") != "10" {
		t.Fatalf("pagination not forwarded to user listing: %v", userQuery)
	}
}

// TestListRepos_OwnerUnknownReturnsNotFound pins that when neither namespace
// kind resolves, the error keeps the ErrNotFound sentinel.
func TestListRepos_OwnerUnknownReturnsNotFound(t *testing.T) {
	var groupCalls, userCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/groups/ghost/projects":
			groupCalls.Add(1)
		case "/api/v4/users/ghost/projects":
			userCalls.Add(1)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
		writeJSON(w, map[string]string{"message": "404 Not Found"})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	repos, err := p.ListRepos(context.Background(), provider.ListRepoOptions{Owner: "ghost"})
	if err == nil {
		t.Fatal("unknown owner must fail")
	}
	if !errors.Is(err, provider.ErrNotFound) {
		t.Fatalf("want errors.Is(ErrNotFound), got %v", err)
	}
	if repos != nil {
		t.Fatalf("want nil repos alongside the error, got %+v", repos)
	}
	if groupCalls.Load() != 1 || userCalls.Load() != 1 {
		t.Fatalf("want both namespace probes, got group=%d user=%d", groupCalls.Load(), userCalls.Load())
	}
}

// TestListRepos_OwnerGroupErrorDoesNotFallBack pins that only a 404 triggers
// the user fallback: a 5xx from the group endpoint must propagate instead of
// being masked by a second listing.
func TestListRepos_OwnerGroupErrorDoesNotFallBack(t *testing.T) {
	var userCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/groups/team/projects":
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]string{"message": "boom"})
		case "/api/v4/users/team/projects":
			userCalls.Add(1)
			writeJSON(w, []map[string]any{})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	repos, err := p.ListRepos(context.Background(), provider.ListRepoOptions{Owner: "team"})
	if err == nil {
		t.Fatal("group 500 must fail the call")
	}
	if !errors.Is(err, provider.ErrServerSide) {
		t.Fatalf("want errors.Is(ErrServerSide), got %v", err)
	}
	if repos != nil {
		t.Fatalf("want nil repos alongside the error, got %+v", repos)
	}
	if got := userCalls.Load(); got != 0 {
		t.Fatalf("non-404 group error must not fall back to the user listing (calls=%d)", got)
	}
}
