package gitee_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
)

// TestGetIssue_NormalizesState pins the unified two-value enum: Gitee's REST
// vocabulary is wider (progressing/rejected/…), and reads used to leak those
// values verbatim while the webhook parser already normalized them.
func TestGetIssue_NormalizesState(t *testing.T) {
	cases := map[string]model.IssueState{
		"open":        model.IssueStateOpen,
		"progressing": model.IssueStateOpen,
		"reopened":    model.IssueStateOpen,
		"closed":      model.IssueStateClosed,
		"rejected":    model.IssueStateClosed,
	}
	for state, want := range cases {
		t.Run(state, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"number": "1", "title": "t", "state": state,
					"html_url": "https://gitee.com/o/r/issues/1",
				})
			}))
			defer srv.Close()
			p := newTestProvider(t, srv)
			issue, err := p.GetIssue(context.Background(), "owner", "repo", "1")
			if err != nil {
				t.Fatalf("GetIssue: %v", err)
			}
			if issue.State != want {
				t.Fatalf("state %q normalized to %q, want %q", state, issue.State, want)
			}
		})
	}
}
