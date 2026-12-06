package github_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestCreateDiscussion_WireAnchor pins the required review-comment anchor:
// go-github's CreatePullRequestCommentRequest.CommitID has no omitempty, so a
// missing HeadSHA mapping sends "commit_id":"" and GitHub rejects the comment
// (422). Multi-line anchors must also carry start_line/start_side.
func TestCreateDiscussion_WireAnchor(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/pulls/1/comments") {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":77}`))
	}))
	defer srv.Close()

	p := newTestProvider(t, srv.URL)
	id, err := p.CreateDiscussion(context.Background(), "o", "r", "1", provider.DiscussionOptions{
		Body:         "hi",
		FilePath:     "a.go",
		NewLine:      10,
		StartNewLine: 8,
		HeadSHA:      "abc",
	})
	if err != nil {
		t.Fatalf("CreateDiscussion: %v", err)
	}
	if id != "77" {
		t.Fatalf("id = %q, want 77", id)
	}
	if got["commit_id"] != "abc" {
		t.Fatalf("commit_id = %v, want abc (missing HeadSHA mapping sends an empty required field)", got["commit_id"])
	}
	if got["path"] != "a.go" {
		t.Errorf("path = %v", got["path"])
	}
	if line, _ := got["line"].(float64); line != 10 || got["side"] != "RIGHT" {
		t.Errorf("line/side = %v/%v, want 10/RIGHT", got["line"], got["side"])
	}
	if start, _ := got["start_line"].(float64); start != 8 || got["start_side"] != "RIGHT" {
		t.Errorf("start_line/start_side = %v/%v, want 8/RIGHT", got["start_line"], got["start_side"])
	}
}
