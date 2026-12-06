package gitlab_test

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

// TestCreateReview_InlineCommentsSeeAllDiffPages pins the diff-hunk walk used
// by the inline-comment path: GitLab's diffs endpoint is offset-paginated
// (server default per_page=20), so reading only the first page silently
// degraded every comment on later files to file-level/skipped. Comments on
// files living on page 1 and page 2 must both become text-level discussions.
func TestCreateReview_InlineCommentsSeeAllDiffPages(t *testing.T) {
	var mu sync.Mutex
	var discussionBodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/merge_requests/7"):
			writeJSON(w, map[string]any{
				"iid":       7,
				"diff_refs": map[string]string{"base_sha": "base", "start_sha": "start", "head_sha": "head"},
			})
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/merge_requests/7/diffs"):
			switch r.URL.Query().Get("page") {
			case "1":
				writeJSON(w, []map[string]any{{"new_path": "a.go", "diff": "@@ -1 +1 @@\n-old\n+new\n"}})
			case "2":
				writeJSON(w, []map[string]any{{"new_path": "b.go", "diff": "@@ -1 +1 @@\n-old\n+new\n"}})
			default:
				writeJSON(w, []map[string]any{})
			}
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/merge_requests/7/discussions"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			discussionBodies = append(discussionBodies, body["body"].(string))
			mu.Unlock()
			writeJSON(w, map[string]any{"id": "d1"})
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/merge_requests/7/notes"):
			writeJSON(w, map[string]any{"id": 1, "body": "summary"})
		default:
			t.Errorf("unexpected wire: %s %s", r.Method, path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	_, err := p.CreateReview(context.Background(), "owner", "repo", "7", provider.CreateReviewOptions{
		Body: "summary",
		Comments: []model.ReviewComment{
			{Path: "a.go", Line: 1, Body: "first page"},
			{Path: "b.go", Line: 1, Body: "second page"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(discussionBodies) != 2 {
		t.Fatalf("inline discussions = %d (%v), want 2 (both diff pages)", len(discussionBodies), discussionBodies)
	}
	if discussionBodies[0] != "first page" || discussionBodies[1] != "second page" {
		t.Fatalf("discussion bodies = %v, want [first page second page]", discussionBodies)
	}
}
