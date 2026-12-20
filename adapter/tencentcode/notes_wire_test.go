package tencentcode_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/yi-nology/go-git-platform/adapter/tencentcode"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// notes_wire_test.go — TencentCodeExtras 评论（notes）八个方法的 wire 契约
// 钉子：MR 评论走**复数** merge_requests/{iid}/notes（工蜂命名怪癖，SDK
// 原样编码，勿"修正"——见 go-gongfeng notes.go），issue 评论走
// issues/{id}/notes。动词面：POST=创建、GET=列表/单查、PUT=编辑；GET 参数
// 走 query（page/per_page 仅 >0 才出现，SDK ListOptions omitempty），
// POST/PUT 走 JSON 体（body/path/line/line_type/reviewer_state，可选键经
// omitempty 省略）。pid 变量段按 weird-char 口径钉百分号转义（同
// stats_wire_test.go）。另钉住 body 为空的四个变更方法在本地即拒绝
// （ErrInvalidInput 链，不落 wire）——工蜂对空 body 回 4xx，typed 面
// fail-fast（AddProtectedBranchMember 同口径）。

// tcNoteWireHit records one request's method, escaped path (/api/v3
// stripped) and decoded query values.
type tcNoteWireHit struct {
	Method string
	Path   string
	Query  url.Values
}

// tcNoteFixture is the payload served by every notes endpoint; it carries
// every gongfeng.Note wire field so the field-by-field mapping onto
// MRNote/IssueNote is fully pinned.
var tcNoteFixture = map[string]any{
	"id":         77,
	"body":       "looks good",
	"attachment": "diff.patch",
	"author":     map[string]any{"id": 1, "username": "dev", "name": "Dev", "avatar_url": "https://avatar/dev.png"},
	"created_at": "2026-01-02T15:04:05+08:00",
	"updated_at": "2026-01-03T09:00:00+08:00",
	"system":     false,
	// 同 adapter 类型：wire 字段名（GitLab 族 API 命名），非拼写错误。
	"noteable_id":   12,              //nolint:misspell // wire field name
	"noteable_type": "merge_request", //nolint:misspell // wire field name
}

// tcNoteHitsFor returns the recorded hits to method+path, failing when
// none (list and create share the path, only the verb separates them).
func tcNoteHitsFor(t *testing.T, hits []tcNoteWireHit, method, path string) []tcNoteWireHit {
	t.Helper()
	var out []tcNoteWireHit
	for _, h := range hits {
		if h.Method == method && h.Path == path {
			out = append(out, h)
		}
	}
	if len(out) == 0 {
		t.Fatalf("expected a %s request to %s, got none (hits: %v)", method, path, hits)
	}
	return out
}

// tcNoteBodyFor returns the captured JSON body of one method+path request.
func tcNoteBodyFor(t *testing.T, bodies map[string]map[string]any, method, path string) map[string]any {
	t.Helper()
	body, ok := bodies[method+" "+path]
	if !ok {
		t.Fatalf("expected a captured %s body for %s, got %v", method, path, bodies)
	}
	return body
}

// tcNoteCheckStringFields asserts every want key equals the decoded body
// value.
func tcNoteCheckStringFields(t *testing.T, name string, body map[string]any, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if got, ok := body[k].(string); !ok || got != v {
			t.Errorf("%s: body %s = %v, want %q", name, k, body[k], v)
		}
	}
}

// TestTencentCode_NotesWire drives all eight TencentCodeExtras notes
// methods against one mux server: MR notes on the PLURAL
// merge_requests/{iid}/notes path, issue notes on issues/{id}/notes, list
// pagination only when >0, create/update bodies carry exactly the set
// options, and responses decode field-by-field into the adapter types.
func TestTencentCode_NotesWire(t *testing.T) {
	const (
		owner      = "ow#ner"
		repo       = "re?po"
		escapedPID = "ow%23ner%2Fre%3Fpo"
	)
	mrNotes := "/projects/" + escapedPID + "/merge_requests/12/notes"
	mrNote := mrNotes + "/77"
	issueNotes := "/projects/" + escapedPID + "/issues/9/notes"
	issueNote := issueNotes + "/77"

	var mu sync.Mutex
	var hits []tcNoteWireHit
	bodies := make(map[string]map[string]any) // "METHOD path" -> decoded JSON body
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + stripAPIPrefix(r.URL.EscapedPath())
		mu.Lock()
		hits = append(hits, tcNoteWireHit{
			Method: r.Method,
			Path:   stripAPIPrefix(r.URL.EscapedPath()),
			Query:  r.URL.Query(),
		})
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			body := make(map[string]any)
			if err := readRequestBody(r, &body); err != nil {
				t.Errorf("decode %s body: %v", key, err)
			}
			bodies[key] = body
		}
		mu.Unlock()
		switch {
		case r.Method == http.MethodGet && stripAPIPrefix(r.URL.EscapedPath()) == mrNotes,
			r.Method == http.MethodGet && stripAPIPrefix(r.URL.EscapedPath()) == issueNotes:
			writeJSON(w, []map[string]any{tcNoteFixture})
		default: // create/update/get endpoints share the single-object shape
			writeJSON(w, tcNoteFixture)
		}
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)
	ctx := context.Background()

	// --- MR notes -----------------------------------------------------------
	created, err := p.CreateMRNote(ctx, owner, repo, 12, tencentcode.CreateMRNoteOptions{
		Body:          "note body text",
		Path:          "internal/a/b.go",
		Line:          "12",
		LineType:      "new",
		ReviewerState: "comment",
	})
	if err != nil {
		t.Fatalf("CreateMRNote: %v", err)
	}
	if _, err := p.ListMRNotes(ctx, owner, repo, 12, 2, 50); err != nil {
		t.Fatalf("ListMRNotes: %v", err)
	}
	if _, err := p.ListMRNotes(ctx, owner, repo, 12, 0, 0); err != nil {
		t.Fatalf("ListMRNotes(default page): %v", err)
	}
	got, err := p.GetMRNote(ctx, owner, repo, 12, 77)
	if err != nil {
		t.Fatalf("GetMRNote: %v", err)
	}
	updated, err := p.UpdateMRNote(ctx, owner, repo, 12, 77, tencentcode.UpdateMRNoteOptions{
		Body:          "edited body",
		ReviewerState: "approve",
	})
	if err != nil {
		t.Fatalf("UpdateMRNote: %v", err)
	}

	// --- Issue notes --------------------------------------------------------
	issueCreated, err := p.CreateIssueNote(ctx, owner, repo, 9, tencentcode.CreateIssueNoteOptions{
		Body: "issue note body",
	})
	if err != nil {
		t.Fatalf("CreateIssueNote: %v", err)
	}
	if _, err := p.ListIssueNotes(ctx, owner, repo, 9, 3, 20); err != nil {
		t.Fatalf("ListIssueNotes: %v", err)
	}
	issueGot, err := p.GetIssueNote(ctx, owner, repo, 9, 77)
	if err != nil {
		t.Fatalf("GetIssueNote: %v", err)
	}
	issueUpdated, err := p.UpdateIssueNote(ctx, owner, repo, 9, 77, tencentcode.UpdateIssueNoteOptions{
		Body: "edited issue body",
	})
	if err != nil {
		t.Fatalf("UpdateIssueNote: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()

	// --- method + escaped path pins (MR notes path is PLURAL; /api/v3
	// stripped by the recorder) ---------------------------------------------
	assertCalls(t, hits2calls(hits), []string{
		http.MethodPost + " " + mrNotes,
		http.MethodGet + " " + mrNotes, // page 2
		http.MethodGet + " " + mrNotes, // default page
		http.MethodGet + " " + mrNote,
		http.MethodPut + " " + mrNote,
		http.MethodPost + " " + issueNotes,
		http.MethodGet + " " + issueNotes,
		http.MethodGet + " " + issueNote,
		http.MethodPut + " " + issueNote,
	})

	// --- list query encoding: page/per_page only when >0 --------------------
	listHits := tcNoteHitsFor(t, hits, http.MethodGet, mrNotes)
	if got, want := listHits[0].Query.Get("page"), "2"; got != want {
		t.Errorf("ListMRNotes query page = %q, want %q", got, want)
	}
	if got, want := listHits[0].Query.Get("per_page"), "50"; got != want {
		t.Errorf("ListMRNotes query per_page = %q, want %q", got, want)
	}
	for _, k := range []string{"page", "per_page"} {
		if listHits[1].Query.Has(k) {
			t.Errorf("default-page query must omit %s, got %q", k, listHits[1].Query.Get(k))
		}
	}
	issueListHits := tcNoteHitsFor(t, hits, http.MethodGet, issueNotes)
	if got, want := issueListHits[0].Query.Get("page"), "3"; got != want {
		t.Errorf("ListIssueNotes query page = %q, want %q", got, want)
	}
	if got, want := issueListHits[0].Query.Get("per_page"), "20"; got != want {
		t.Errorf("ListIssueNotes query per_page = %q, want %q", got, want)
	}

	// --- create/update JSON bodies ------------------------------------------
	tcNoteCheckStringFields(t, "CreateMRNote", tcNoteBodyFor(t, bodies, http.MethodPost, mrNotes), map[string]string{
		"body": "note body text", "path": "internal/a/b.go", "line": "12",
		"line_type": "new", "reviewer_state": "comment",
	})
	updateBody := tcNoteBodyFor(t, bodies, http.MethodPut, mrNote)
	tcNoteCheckStringFields(t, "UpdateMRNote", updateBody, map[string]string{
		"body": "edited body", "reviewer_state": "approve",
	})
	for _, k := range []string{"path", "line", "line_type"} {
		if _, ok := updateBody[k]; ok {
			t.Errorf("UpdateMRNote body must omit %s (not an update field), got %v", k, updateBody[k])
		}
	}
	tcNoteCheckStringFields(t, "CreateIssueNote", tcNoteBodyFor(t, bodies, http.MethodPost, issueNotes), map[string]string{
		"body": "issue note body",
	})
	tcNoteCheckStringFields(t, "UpdateIssueNote", tcNoteBodyFor(t, bodies, http.MethodPut, issueNote), map[string]string{
		"body": "edited issue body",
	})

	// --- response decode into the adapter types ------------------------------
	// Author is a fresh pointer per decode, so it is compared by value;
	// the scalar remainder pins in one struct compare (Author zeroed).
	wantAuthor := model.CRUser{ID: 1, Username: "dev", Name: "Dev", AvatarURL: "https://avatar/dev.png"}
	wantMR := tencentcode.MRNote{
		ID: 77, Body: "looks good", Attachment: "diff.patch",
		CreatedAt: "2026-01-02T15:04:05+08:00", UpdatedAt: "2026-01-03T09:00:00+08:00",
		System: false, NoteableID: 12, NoteableType: "merge_request",
	}
	for name, n := range map[string]*tencentcode.MRNote{"created": created, "get": got, "update": updated} {
		scalar := *n
		scalar.Author = nil
		if scalar != wantMR {
			t.Errorf("MR note %s decode mismatch:\n got:  %+v\n want: %+v", name, scalar, wantMR)
		}
		if n.Author == nil || *n.Author != wantAuthor {
			t.Errorf("MR note %s author = %+v, want %+v", name, n.Author, wantAuthor)
		}
	}
	wantIssue := tencentcode.IssueNote(wantMR)
	for name, n := range map[string]*tencentcode.IssueNote{
		"created": issueCreated, "get": issueGot, "update": issueUpdated,
	} {
		scalar := *n
		scalar.Author = nil
		if scalar != wantIssue {
			t.Errorf("issue note %s decode mismatch:\n got:  %+v\n want: %+v", name, scalar, wantIssue)
		}
		if n.Author == nil || *n.Author != wantAuthor {
			t.Errorf("issue note %s author = %+v, want %+v", name, n.Author, wantAuthor)
		}
	}
}

// TestTencentCode_CreateNote_RequiresBody pins the local validation: an
// empty body on the four note mutations is rejected with a wrapped
// provider.ErrInvalidInput before anything reaches the wire (the platform
// answers 4xx to a bodyless note).
func TestTencentCode_CreateNote_RequiresBody(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		writeJSON(w, tcNoteFixture)
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)
	ctx := context.Background()

	if _, err := p.CreateMRNote(ctx, "owner", "repo", 12, tencentcode.CreateMRNoteOptions{Path: "a.go"}); err == nil || !provider.IsInvalidInput(err) {
		t.Errorf("CreateMRNote: expected wrapped provider.ErrInvalidInput, got %v", err)
	}
	if _, err := p.UpdateMRNote(ctx, "owner", "repo", 12, 77, tencentcode.UpdateMRNoteOptions{ReviewerState: "approve"}); err == nil || !provider.IsInvalidInput(err) {
		t.Errorf("UpdateMRNote: expected wrapped provider.ErrInvalidInput, got %v", err)
	}
	if _, err := p.CreateIssueNote(ctx, "owner", "repo", 9, tencentcode.CreateIssueNoteOptions{}); err == nil || !provider.IsInvalidInput(err) {
		t.Errorf("CreateIssueNote: expected wrapped provider.ErrInvalidInput, got %v", err)
	}
	if _, err := p.UpdateIssueNote(ctx, "owner", "repo", 9, 77, tencentcode.UpdateIssueNoteOptions{}); err == nil || !provider.IsInvalidInput(err) {
		t.Errorf("UpdateIssueNote: expected wrapped provider.ErrInvalidInput, got %v", err)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("validation failures must not reach the wire, got %d requests", n)
	}
}

// hits2calls renders recorded hits as the "METHOD /path" strings
// assertCalls compares.
func hits2calls(hits []tcNoteWireHit) []string {
	calls := make([]string, 0, len(hits))
	for _, h := range hits {
		calls = append(calls, h.Method+" "+h.Path)
	}
	return calls
}
