package gitlab_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

func TestArchiveAndUnarchiveRepo(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		writeJSON(w, map[string]any{"id": 1, "path_with_namespace": "owner/repo"})
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	var prov provider.Provider = p
	am, ok := prov.(provider.ArchiveManager)
	if !ok {
		t.Fatal("gitlab provider must implement provider.ArchiveManager")
	}
	if err := am.ArchiveRepo(context.Background(), "owner", "repo"); err != nil {
		t.Fatalf("ArchiveRepo: %v", err)
	}
	if err := am.UnarchiveRepo(context.Background(), "owner", "repo"); err != nil {
		t.Fatalf("UnarchiveRepo: %v", err)
	}
	want := []string{
		"POST /api/v4/projects/owner/repo/archive",
		"POST /api/v4/projects/owner/repo/unarchive",
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Errorf("call[%d] = %q, want %q", i, calls[i], want[i])
		}
	}
	if !p.Capabilities().Archive {
		t.Error("Capabilities().Archive must be true for gitlab provider")
	}
}

func TestArchiveRepo_WrapsPlatformError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		writeJSON(w, map[string]any{"message": "403 Forbidden"})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)
	am := provider.Provider(p).(provider.ArchiveManager)
	err := am.ArchiveRepo(context.Background(), "owner", "repo")
	if err == nil {
		t.Fatal("expected error for 403")
	}
	pe, ok := err.(*provider.ProviderError)
	if !ok || pe.Platform != model.PlatformGitLab {
		t.Fatalf("error = %T %v, want *provider.ProviderError with gitlab platform", err, err)
	}
}
