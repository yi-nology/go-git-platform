package forgejo_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestForgejo_UpdateMilestone_TitleOnlyOmitsDueOn 只改标题时 wire 上不得出现
// due_on/description/state（issue #230）：SDK 编辑体无 omitempty，发
// "due_on":null 会让 Gitea ≥1.23 清空既有截止日——数据丢失。
func TestForgejo_UpdateMilestone_TitleOnlyOmitsDueOn(t *testing.T) {
	var body map[string]any
	var gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			gotMethod = r.Method
			gotPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&body)
			writeJSON(w, map[string]any{"id": 1, "title": "v2", "state": "open"})
			return
		}
		writeJSON(w, map[string]any{})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	title := "v2"
	if _, err := p.UpdateMilestone(context.Background(), "owner", "repo", "1", provider.UpdateMilestoneOptions{Title: &title}); err != nil {
		t.Fatalf("UpdateMilestone: %v", err)
	}
	if gotMethod != http.MethodPatch || !strings.HasSuffix(gotPath, "/milestones/1") {
		t.Fatalf("expected PATCH .../milestones/1, got %s %s", gotMethod, gotPath)
	}
	if body["title"] != "v2" {
		t.Errorf("title = %v, want v2", body["title"])
	}
	for _, key := range []string{"due_on", "description", "state"} {
		if _, ok := body[key]; ok {
			t.Errorf("%s must be absent on a title-only update (null wipes due date, issue #230), body=%v", key, body)
		}
	}
}

// TestForgejo_UpdateMilestone_DueOnSetIsSent 指定 DueOn 时该字段必须落线。
func TestForgejo_UpdateMilestone_DueOnSetIsSent(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			_ = json.NewDecoder(r.Body).Decode(&body)
			writeJSON(w, map[string]any{"id": 1, "title": "v2", "state": "open"})
			return
		}
		writeJSON(w, map[string]any{})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	due := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	if _, err := p.UpdateMilestone(context.Background(), "owner", "repo", "1", provider.UpdateMilestoneOptions{DueOn: &due}); err != nil {
		t.Fatalf("UpdateMilestone: %v", err)
	}
	if body["due_on"] == nil {
		t.Fatalf("due_on must be present when DueOn is set, body=%v", body)
	}
	if _, ok := body["title"]; ok {
		t.Errorf("unspecified title must be absent, body=%v", body)
	}
}
