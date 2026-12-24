package gitee_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/go-git-platform/provider"
)

// issueWithFinishedAt returns a closed Gitee issue payload carrying
// finished_at. A falsy finished_at exercises the nil-ClosedAt path.
func issueWithFinishedAt(finishedAt string) map[string]any {
	payload := map[string]any{
		"number": "I1AB2C", "title": "closed bug", "body": "broke", "state": "closed",
		"html_url":   "https://gitee.com/owner/repo/issues/I1AB2C",
		"created_at": "2026-08-15T10:00:00+08:00",
		"updated_at": "2026-08-16T12:00:00+08:00",
	}
	if finishedAt != "" {
		payload["finished_at"] = finishedAt
	}
	return payload
}

// TestIssue_ClosedAtMappedFromFinishedAt pins issue #246: convertIssue left
// ClosedAt nil even though go-gitee's Issue.FinishedAt carries the close
// timestamp. GetIssue and ListIssues must both project finished_at into
// Issue.ClosedAt, and keep ClosedAt nil when the wire has no timestamp.
func TestIssue_ClosedAtMappedFromFinishedAt(t *testing.T) {
	const finished = "2026-08-16T12:00:00+08:00"
	want, err := time.Parse(time.RFC3339, finished)
	if err != nil {
		t.Fatalf("parse fixture time: %v", err)
	}
	closedPayload := issueWithFinishedAt(finished)
	openPayload := issueWithFinishedAt("")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/issues") {
			// ListIssues: closed issue first, open issue second.
			writeJSON(w, []any{closedPayload, openPayload})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/issues/I1AB2C") {
			writeJSON(w, closedPayload)
			return
		}
		writeJSON(w, openPayload)
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	ctx := context.Background()

	got, err := p.GetIssue(ctx, "owner", "repo", "I1AB2C")
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if got.ClosedAt == nil || !got.ClosedAt.Equal(want) {
		t.Fatalf("GetIssue ClosedAt = %v, want %v", got.ClosedAt, want)
	}

	open, err := p.GetIssue(ctx, "owner", "repo", "I1OPEN")
	if err != nil {
		t.Fatalf("GetIssue (open): %v", err)
	}
	if open.ClosedAt != nil {
		t.Fatalf("GetIssue open ClosedAt = %v, want nil", open.ClosedAt)
	}

	list, _, err := p.ListIssues(ctx, provider.ListIssuesOptions{Owner: "owner", Repo: "repo", Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("ListIssues: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListIssues returned %d issues, want 2", len(list))
	}
	if list[0].ClosedAt == nil || !list[0].ClosedAt.Equal(want) {
		t.Fatalf("ListIssues closed ClosedAt = %v, want %v", list[0].ClosedAt, want)
	}
	if list[1].ClosedAt != nil {
		t.Fatalf("ListIssues open ClosedAt = %v, want nil", list[1].ClosedAt)
	}
}
