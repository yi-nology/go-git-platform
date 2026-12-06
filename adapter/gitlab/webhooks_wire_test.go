package gitlab_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestWebhooks_UpdateWire pins GitLab's edit shape: the endpoint is
// boolean-flag based (omitted flag = unchanged), so a non-nil Events slice
// must set every derived flag explicitly — including false for the events
// being removed — while nil fields stay off the wire entirely. The note
// family (issue #32) joins the explicit-replacement set: it was previously
// unreachable, silently dropping "note"/"comment" from Events.
func TestWebhooks_UpdateWire(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Errorf("update verb: got %s, want PUT", r.Method)
		}
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		writeJSON(w, map[string]any{"id": 42, "url": "https://example.com/hook", "push_events": true})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	url := "https://example.com/hook"
	if _, err := p.UpdateWebhook(context.Background(), "owner", "repo", 42,
		provider.UpdateWebhookOptions{URL: &url, Events: []string{"push"}}); err != nil {
		t.Fatal(err)
	}
	// Removing push: the flag must go over the wire as an explicit false,
	// not be omitted (omission would mean "unchanged" to GitLab).
	if _, err := p.UpdateWebhook(context.Background(), "owner", "repo", 42,
		provider.UpdateWebhookOptions{Events: []string{"pull_request"}}); err != nil {
		t.Fatal(err)
	}
	// Note family: "note" and its aliases must reach NoteEvents...
	if _, err := p.UpdateWebhook(context.Background(), "owner", "repo", 42,
		provider.UpdateWebhookOptions{Events: []string{"push", "note"}}); err != nil {
		t.Fatal(err)
	}
	// ...and a set without note must turn it off explicitly (removal).
	if _, err := p.UpdateWebhook(context.Background(), "owner", "repo", 42,
		provider.UpdateWebhookOptions{Events: []string{"push"}}); err != nil {
		t.Fatal(err)
	}
	// Nil-everything patch: an empty body, nothing silently reset.
	if _, err := p.UpdateWebhook(context.Background(), "owner", "repo", 42,
		provider.UpdateWebhookOptions{}); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 5 {
		t.Fatalf("expected 5 recorded bodies, got %d", len(bodies))
	}
	if bodies[0]["url"] != url || bodies[0]["push_events"] != true || bodies[0]["merge_requests_events"] != false || bodies[0]["tag_push_events"] != false {
		t.Errorf("URL+events body: got %v", bodies[0])
	}
	if bodies[0]["note_events"] != false {
		t.Errorf("note family must join the explicit-replacement set (false when absent): got %v", bodies[0])
	}
	if bodies[1]["push_events"] != false || bodies[1]["merge_requests_events"] != true {
		t.Errorf("event-removal body must send explicit false: got %v", bodies[1])
	}
	if bodies[2]["note_events"] != true {
		t.Errorf("note family must be expressible: got %v", bodies[2])
	}
	if bodies[3]["note_events"] != false {
		t.Errorf("events without note must turn the family off explicitly: got %v", bodies[3])
	}
	if len(bodies[4]) != 0 {
		t.Errorf("nil patch must send an empty body: got %v", bodies[4])
	}
}

// TestWebhooks_CreateWire_NoteFamily pins the create side of issue #32:
// "note"/"comment" aliases map onto NoteEvents, and a non-nil Events slice
// without note leaves the family explicitly off (the flag set is a full
// replacement of the derived families).
func TestWebhooks_CreateWire_NoteFamily(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("create verb: got %s, want POST", r.Method)
		}
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		writeJSON(w, map[string]any{"id": 42, "url": "https://example.com/hook"})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	// note via alias "comment".
	if _, err := p.CreateWebhook(context.Background(), provider.CreateWebhookOptions{
		Owner: "owner", Repo: "repo", URL: "https://example.com/hook",
		Events: []string{"push", "comment"},
	}); err != nil {
		t.Fatal(err)
	}
	// No note anywhere: explicit false.
	if _, err := p.CreateWebhook(context.Background(), provider.CreateWebhookOptions{
		Owner: "owner", Repo: "repo", URL: "https://example.com/hook",
		Events: []string{"push", "merge_request"},
	}); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("expected 2 recorded bodies, got %d", len(bodies))
	}
	if bodies[0]["note_events"] != true {
		t.Errorf("comment alias must map onto note_events: got %v", bodies[0])
	}
	if bodies[1]["note_events"] != false {
		t.Errorf("create without note must state the family explicitly off: got %v", bodies[1])
	}
}

// TestParseWebhookEvent_PipelineNoiseIsSentinel（issue #45）：噪声过滤
// 不得返回 (nil, nil)——只判 err 的调用方会空指针。success/running 态
// 返回 (nil, ErrWebhookFiltered)，failed 态仍正常产出事件。
func TestParseWebhookEvent_PipelineNoiseIsSentinel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	mk := func(status string) *http.Request {
		body := fmt.Sprintf(`{"object_kind":"pipeline","object_attributes":{"status":%q,"sha":"abc123"},"merge_request":{"iid":3}}`, status)
		r, _ := http.NewRequest(http.MethodPost, "/hook", strings.NewReader(body))
		r.Header.Set("X-Gitlab-Token", "corpus-secret")
		r.Header.Set("X-Gitlab-Event", "pipeline")
		r.Header.Set("Content-Type", "application/json")
		return r
	}

	// 噪声态：nil 事件 + 可判的过滤哨兵
	ne, err := p.ParseWebhookEvent(mk("success"), "corpus-secret")
	if err == nil {
		t.Fatal("噪声态必须带错误返回，不得 (nil, nil)")
	}
	if !errors.Is(err, provider.ErrWebhookFiltered) {
		t.Fatalf("噪声态错误必须可经 ErrWebhookFiltered 判定, got %v", err)
	}
	if ne != nil {
		t.Fatalf("噪声态事件必须为 nil, got %+v", ne)
	}

	// 关注态：failed 正常产出
	ne, err = p.ParseWebhookEvent(mk("failed"), "corpus-secret")
	if err != nil {
		t.Fatalf("failed 态不得被过滤: %v", err)
	}
	if ne == nil || ne.Type != "pipeline.failed" {
		t.Fatalf("failed 态事件异常: %+v", ne)
	}
}

// TestParseWebhookEvent_TagDeletionNormalized（issue #47）：GitLab 家族
// 无独立 delete 事件，tag 删除以 tag_push + 全零 after 投递——必须归一成
// tag.deleted 而非 tag.created（此前与 GitHub/Gitea 的删除事件分叉）。
func TestParseWebhookEvent_TagDeletionNormalized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	const zero = "0000000000000000000000000000000000000000"
	mk := func(before, after string) *http.Request {
		body := fmt.Sprintf(`{"object_kind":"tag_push","ref":"refs/tags/v1.0","before":%q,"after":%q,"project":{"path_with_namespace":"o/r"},"user":{"id":1,"username":"d","name":"D"}}`, before, after)
		r, _ := http.NewRequest(http.MethodPost, "/hook", strings.NewReader(body))
		r.Header.Set("X-Gitlab-Token", "corpus-secret")
		r.Header.Set("X-Gitlab-Event", "tag_push")
		r.Header.Set("Content-Type", "application/json")
		return r
	}

	ne, err := p.ParseWebhookEvent(mk("abc123", zero), "corpus-secret")
	if err != nil {
		t.Fatal(err)
	}
	if ne.Type != "tag.deleted" || ne.Action != "deleted" || ne.Tag != "v1.0" {
		t.Fatalf("删除投递必须归一 tag.deleted, got type=%q action=%q tag=%q", ne.Type, ne.Action, ne.Tag)
	}
	if ne.CommitSHA != "" {
		t.Fatalf("删除投递不得携带删除前的 SHA 作为 commit_sha, got %q", ne.CommitSHA)
	}

	// 创建投递不受影响
	ne, err = p.ParseWebhookEvent(mk(zero, "def456"), "corpus-secret")
	if err != nil {
		t.Fatal(err)
	}
	if ne.Type != "tag.created" || ne.Action != "created" {
		t.Fatalf("创建投递不得误判为删除, got type=%q action=%q", ne.Type, ne.Action)
	}
}

// TestParseWebhookEvent_BranchDeletionNormalized 分支删除归一（issue #67，
// #47 的 push 案同族）：GitLab 家族没有独立 delete 事件，分支删除以
// push + 全零 after 投递——此前一律归一成 push，消费方 switch
// branch.deleted 静默漏掉全部分支删除。
func TestParseWebhookEvent_BranchDeletionNormalized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	mk := func(before, after string) *http.Request {
		body := fmt.Sprintf(`{"object_kind":"push","ref":"refs/heads/feature","before":%q,"after":%q,"project":{"path_with_namespace":"o/r"},"user":{"id":1,"username":"d","name":"D"}}`, before, after)
		r, _ := http.NewRequest(http.MethodPost, "/hook", strings.NewReader(body))
		r.Header.Set("X-Gitlab-Token", "corpus-secret")
		r.Header.Set("X-Gitlab-Event", "push")
		r.Header.Set("Content-Type", "application/json")
		return r
	}

	ne, err := p.ParseWebhookEvent(mk("def4567890abcdef4567890abcdef4567890abcd", "0000000000000000000000000000000000000000"), "corpus-secret")
	if err != nil {
		t.Fatal(err)
	}
	if ne.Type != "branch.deleted" || ne.Action != "deleted" || ne.Branch != "feature" {
		t.Fatalf("删除投递必须归一 branch.deleted, got type=%q action=%q branch=%q", ne.Type, ne.Action, ne.Branch)
	}
	if ne.CommitSHA != "" {
		t.Fatalf("删除投递不得携带全零标记作为 commit_sha, got %q", ne.CommitSHA)
	}

	// 正常 push 不受影响
	ne, err = p.ParseWebhookEvent(mk("def4567890abcdef4567890abcdef4567890abcd", "abc123"), "corpus-secret")
	if err != nil {
		t.Fatal(err)
	}
	if ne.Type != "push" || ne.Action != "push" || ne.CommitSHA != "abc123" {
		t.Fatalf("正常 push 不得误判为删除, got type=%q action=%q sha=%q", ne.Type, ne.Action, ne.CommitSHA)
	}

	// 全零 before+after 的异常形态不硬归（同 #47 口径）
	ne, err = p.ParseWebhookEvent(mk("0000000000000000000000000000000000000000", "0000000000000000000000000000000000000000"), "corpus-secret")
	if err != nil {
		t.Fatal(err)
	}
	if ne.Type != "push" {
		t.Fatalf("全零 before+after 不得硬归为删除, got type=%q", ne.Type)
	}
}

// TestWebhooks_CreateWire_IssueFamily pins the issues family and the
// non-push default leak: a non-empty Events list is a full replacement, so
// an unlisted push subscriber must be sent push_events=false (GitLab's
// AddProjectHook defaults push on), and the "issues"/"issue" aliases must
// reach issues_events.
func TestWebhooks_CreateWire_IssueFamily(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		writeJSON(w, map[string]any{"id": 42, "url": "https://example.com/hook"})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	if _, err := p.CreateWebhook(context.Background(), provider.CreateWebhookOptions{
		Owner: "owner", Repo: "repo", URL: "https://example.com/hook",
		Events: []string{"note"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.CreateWebhook(context.Background(), provider.CreateWebhookOptions{
		Owner: "owner", Repo: "repo", URL: "https://example.com/hook",
		Events: []string{"issue"},
	}); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("expected 2 recorded bodies, got %d", len(bodies))
	}
	if bodies[0]["push_events"] != false {
		t.Errorf("events without push must turn push_events off explicitly: got %v", bodies[0])
	}
	if bodies[0]["note_events"] != true || bodies[0]["issues_events"] != false {
		t.Errorf("note-only subscription leaked families: got %v", bodies[0])
	}
	if bodies[1]["issues_events"] != true || bodies[1]["push_events"] != false {
		t.Errorf("issue alias must map onto issues_events: got %v", bodies[1])
	}
}

// TestParseWebhookEvent_NoteCarriesIDTimestampsAndUpdateAction pins the note
// hook's own fields: object_attributes.id/created_at/updated_at belong to
// the comment (previously dropped) and action=update must normalize to
// comment.edited rather than always comment.created.
func TestParseWebhookEvent_NoteCarriesIDTimestampsAndUpdateAction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	mk := func(action string) *http.Request {
		body := `{"object_kind":"note","user":{"id":1,"username":"dev","name":"Dev"},"project":{"id":99,"path_with_namespace":"owner/repo"},"merge_request":{"iid":7},"object_attributes":{"id":555,"note":"edited body","noteable_type":"MergeRequest","created_at":"2024-01-01T00:00:00Z","updated_at":"2024-01-02T00:00:00Z"` //nolint:misspell // GitLab 原始字段名
		if action != "" {
			body += `,"action":"` + action + `"`
		}
		body += `}}`
		r, _ := http.NewRequest(http.MethodPost, "/hook", strings.NewReader(body))
		r.Header.Set("X-Gitlab-Token", "corpus-secret")
		r.Header.Set("Content-Type", "application/json")
		return r
	}

	ne, err := p.ParseWebhookEvent(mk("update"), "corpus-secret")
	if err != nil {
		t.Fatal(err)
	}
	if ne.Type != "comment.edited" || ne.Action != "edited" {
		t.Fatalf("action=update must normalize to comment.edited, got type=%q action=%q", ne.Type, ne.Action)
	}
	if ne.Comment == nil || ne.Comment.ID != 555 {
		t.Fatalf("note id must land on the comment: %+v", ne.Comment)
	}
	if ne.Comment.CreatedAt.IsZero() || ne.Comment.UpdatedAt.IsZero() {
		t.Fatalf("note timestamps must land on the comment: %+v", ne.Comment)
	}
	if ne.CR == nil || ne.CR.Number != "7" {
		t.Fatalf("note target must still resolve to the MR: %+v", ne.CR)
	}

	// Older GitLab versions omit action: default to created, never edited.
	ne, err = p.ParseWebhookEvent(mk(""), "corpus-secret")
	if err != nil {
		t.Fatal(err)
	}
	if ne.Type != "comment.created" || ne.Action != "created" {
		t.Fatalf("absent action must default to comment.created, got type=%q action=%q", ne.Type, ne.Action)
	}
}
