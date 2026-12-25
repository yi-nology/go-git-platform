package gitcode_test

// Wire tests for issue #318's DeleteNote residual (#256): pulls-comment delete
// is tried first; only a genuine 404 falls back to the issues-comment family;
// both-404 returns a classifiable NotFound; a non-404 (401) never falls back.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

type deleteRecorder struct {
	mu   sync.Mutex
	seen []string
}

func (d *deleteRecorder) record(r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seen = append(d.seen, r.Method+" "+r.URL.Path)
}

func (d *deleteRecorder) paths() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.seen...)
}

func TestGitCode_DeleteNote_FallsBackToIssuesFamilyOnPulls404(t *testing.T) {
	rec := &deleteRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/owner/repo/pulls/comments/55":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not found"}`))
		case "/repos/owner/repo/issues/comments/55":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	if err := p.DeleteNote(context.Background(), "owner", "repo", "1", "55"); err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}
	got := rec.paths()
	want := []string{
		"DELETE /repos/owner/repo/pulls/comments/55",
		"DELETE /repos/owner/repo/issues/comments/55",
	}
	if len(got) != len(want) {
		t.Fatalf("requests = %v, want %v (fallback order, exactly two requests)", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("requests = %v, want %v", got, want)
		}
	}
}

func TestGitCode_DeleteNote_FirstHitStopsOnPullsFamily(t *testing.T) {
	rec := &deleteRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	if err := p.DeleteNote(context.Background(), "owner", "repo", "1", "55"); err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}
	got := rec.paths()
	if len(got) != 1 || got[0] != "DELETE /repos/owner/repo/pulls/comments/55" {
		t.Fatalf("requests = %v, want exactly the pulls-comment first hit", got)
	}
}

func TestGitCode_DeleteNote_BothFamilies404_ClassifiableNotFound(t *testing.T) {
	rec := &deleteRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"not found"}`))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	err := p.DeleteNote(context.Background(), "owner", "repo", "1", "55")
	if err == nil {
		t.Fatal("DeleteNote must fail when both comment families 404")
	}
	if !provider.IsNotFound(err) {
		t.Fatalf("both-404 error must be classifiable as NotFound, got %v", err)
	}
	if got := rec.paths(); len(got) != 2 {
		t.Fatalf("requests = %v, want exactly two (pulls then issues fallback)", got)
	}
}

func TestGitCode_DeleteNote_401DoesNotFallBack(t *testing.T) {
	rec := &deleteRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"unauthorized"}`))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	err := p.DeleteNote(context.Background(), "owner", "repo", "1", "55")
	if err == nil {
		t.Fatal("DeleteNote must fail on 401")
	}
	if got := rec.paths(); len(got) != 1 || got[0] != "DELETE /repos/owner/repo/pulls/comments/55" {
		t.Fatalf("requests = %v, want a single pulls-family attempt and no fallback on 401", got)
	}
}
