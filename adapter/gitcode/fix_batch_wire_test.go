package gitcode_test

// Regression wire tests for the GitCode adapter issue batch
// (#252/#253/#254/#255/#256).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// TestGitCode_CreateReview_FallbackFailureReturnsError (#252): when the
// review endpoint fails and no fallback write succeeds, the call must return
// an error preserving the review endpoint cause instead of an empty success.
func TestGitCode_CreateReview_FallbackFailureReturnsError(t *testing.T) {
	t.Run("inline_comments_all_fail_returns_review_error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/repos/owner/repo/pulls/1/reviews":
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"not found"}`))
			default:
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"message":"inline comment rejected"}`))
			}
		}))
		defer srv.Close()
		p := newTestProvider(t, srv)

		res, err := p.CreateReview(context.Background(), "owner", "repo", "1", provider.CreateReviewOptions{
			Event: "COMMENT",
			Comments: []model.ReviewComment{
				{Path: "a.txt", Line: 1, Body: "nit"},
			},
		})
		if err == nil {
			t.Fatalf("CreateReview returned success with no write created (result=%+v)", res)
		}
		if !provider.IsNotFound(err) {
			t.Fatalf("error must preserve the original review endpoint cause (ErrNotFound), got %v", err)
		}
		if !provider.IsInvalidInput(err) {
			t.Fatalf("error must also carry the failed fallback write, got %v", err)
		}
	})

	t.Run("body_note_failure_returns_error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/repos/owner/repo/pulls/1/reviews":
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"not found"}`))
			default:
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"message":"note rejected"}`))
			}
		}))
		defer srv.Close()
		p := newTestProvider(t, srv)

		res, err := p.CreateReview(context.Background(), "owner", "repo", "1", provider.CreateReviewOptions{
			Event: "COMMENT", Body: "summary",
		})
		if err == nil {
			t.Fatalf("CreateReview returned success although the fallback note failed (result=%+v)", res)
		}
		if !provider.IsNotFound(err) {
			t.Fatalf("error must preserve the original review endpoint cause, got %v", err)
		}
	})

	t.Run("fallback_note_success_is_reported", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/repos/owner/repo/pulls/1/reviews":
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"message":"review rejected"}`))
			default:
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id": 9, "body": "summary"}`))
			}
		}))
		defer srv.Close()
		p := newTestProvider(t, srv)

		res, err := p.CreateReview(context.Background(), "owner", "repo", "1", provider.CreateReviewOptions{
			Event: "COMMENT", Body: "summary",
		})
		if err != nil {
			t.Fatalf("CreateReview fallback note succeeded but returned error: %v", err)
		}
		if res == nil {
			t.Fatal("CreateReview returned nil result on fallback success")
		}
	})

	t.Run("cancelled_ctx_skips_fallback_writes", func(t *testing.T) {
		var (
			mu    sync.Mutex
			paths []string
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.Path)
			mu.Unlock()
		}))
		defer srv.Close()
		p := newTestProvider(t, srv)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := p.CreateReview(ctx, "owner", "repo", "1", provider.CreateReviewOptions{
			Event: "COMMENT", Body: "summary",
			Comments: []model.ReviewComment{{Path: "a.txt", Line: 1, Body: "nit"}},
		})
		if err == nil {
			t.Fatal("CreateReview must fail on a cancelled context")
		}
		mu.Lock()
		defer mu.Unlock()
		if len(paths) != 0 {
			t.Fatalf("cancelled ctx must not trigger fallback writes, recorded %v", paths)
		}
	})
}

// TestGitCode_ListIssues_SortDirectionWire (#253): Sort/Direction must reach
// go-gitcode v0.18.0's ListIssuesOptions and land on the query string.
func TestGitCode_ListIssues_SortDirectionWire(t *testing.T) {
	var (
		mu      sync.Mutex
		queries []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	if _, _, err := p.ListIssues(context.Background(), provider.ListIssuesOptions{
		Owner: "owner", Repo: "repo", Sort: "updated", Direction: "asc",
	}); err != nil {
		t.Fatalf("ListIssues: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 1 {
		t.Fatalf("expected 1 request, got %d", len(queries))
	}
	// SDK encodes via url.Values, so values may appear percent-encoded in RawQuery.
	if !strings.Contains(queries[0], "sort=updated") || !strings.Contains(queries[0], "direction=asc") {
		t.Fatalf("sort/direction missing from query: %q", queries[0])
	}
}

// TestGitCode_ListCommits_SinceUntilWire (#254): parsed Since/Until are
// forwarded normalized to UTC RFC3339; malformed input still fails before wire.
func TestGitCode_ListCommits_SinceUntilWire(t *testing.T) {
	var (
		mu       sync.Mutex
		since    string
		until    string
		queries  []string
		requests int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		queries = append(queries, r.URL.RawQuery)
		since = r.URL.Query().Get("since")
		until = r.URL.Query().Get("until")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	if _, err := p.ListCommits(context.Background(), "owner", "repo", provider.ListCommitsOptions{
		Since: "2026-01-01T08:00:00+08:00",
		Until: "2026-01-02T00:00:00Z",
	}); err != nil {
		t.Fatalf("ListCommits: %v", err)
	}
	mu.Lock()
	gotSince, gotUntil := since, until
	mu.Unlock()
	if gotSince != "2026-01-01T00:00:00Z" {
		t.Fatalf("since = %q, want normalized UTC 2026-01-01T00:00:00Z (queries=%v)", gotSince, queries)
	}
	if gotUntil != "2026-01-02T00:00:00Z" {
		t.Fatalf("until = %q, want 2026-01-02T00:00:00Z", gotUntil)
	}

	// Malformed timestamp keeps failing with ErrInvalidInput and touches no wire.
	mu.Lock()
	before := requests
	mu.Unlock()
	_, err := p.ListCommits(context.Background(), "owner", "repo", provider.ListCommitsOptions{Since: "not-a-time"})
	if !provider.IsInvalidInput(err) {
		t.Fatalf("malformed Since must fail with ErrInvalidInput, got %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != before {
		t.Fatalf("malformed timestamp must not reach the wire (requests %d -> %d)", before, requests)
	}
}

// TestGitCode_GetCR_UserFallbackAuthor (#255): GitCode payloads carry the PR
// author under "user"; ChangeRequest.Author must not be nil.
func TestGitCode_GetCR_UserFallbackAuthor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":1,"number":1,"title":"t","state":"open","user":{"id":7,"login":"dev","avatar_url":"https://example.com/a.png"},"head":{"ref":"f","sha":"abc"},"base":{"ref":"main","sha":"def"}}`))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	cr, err := p.GetCR(context.Background(), "owner", "repo", "1")
	if err != nil {
		t.Fatalf("GetCR: %v", err)
	}
	if cr.Author == nil {
		t.Fatal("ChangeRequest.Author is nil although the payload carries user")
	}
	if cr.Author.Username != "dev" || cr.Author.ID != 7 || cr.Author.AvatarURL != "https://example.com/a.png" {
		t.Fatalf("unexpected author: %+v", cr.Author)
	}
}

// TestGitCode_DeleteNote_UsesPullsCommentRoute (#256): CreateNote creates via
// POST .../pulls/{n}/comments, so DeleteNote must address the pulls comment
// resource family (DELETE .../pulls/comments/{id}).
func TestGitCode_DeleteNote_UsesPullsCommentRoute(t *testing.T) {
	var (
		mu   sync.Mutex
		seen []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch r.Method {
		case http.MethodPost:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":55,"body":"note"}`))
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	id, err := p.CreateNote(context.Background(), "owner", "repo", "1", "note")
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if id != "55" {
		t.Fatalf("CreateNote id = %q, want 55", id)
	}
	if err := p.DeleteNote(context.Background(), "owner", "repo", "1", id); err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{
		"POST /repos/owner/repo/pulls/1/comments",
		"DELETE /repos/owner/repo/pulls/comments/55",
	}
	if len(seen) != len(want) {
		t.Fatalf("requests = %v, want %v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("requests = %v, want %v (delete must stay on the pulls comment family)", seen, want)
		}
	}
}
