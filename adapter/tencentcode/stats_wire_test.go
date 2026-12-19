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
	"github.com/yi-nology/go-git-platform/provider"
)

// stats_wire_test.go — TencentCodeStatsExtras 八个方法的 wire 契约钉子：
// GET 动词 + 变量段转义（weird chars 的 pid 必须百分号编码，同
// diffs_wire_test.go 的口径）+ 查询参数透传/省略（begin_date / end_date
// 必带，空值经 omitempty 丢弃）+ 响应体解码进 adapter 类型；另钉住
// begin_date / end_date 缺失在本地即拒绝（ErrInvalidInput 链，不落 wire）。

// tcStatsWireHit records one request's method, escaped path (/api/v3
// stripped) and decoded query values.
type tcStatsWireHit struct {
	Method string
	Path   string
	Query  url.Values
}

// tcStatsLineDiffFixture is the payload served by all five tloc diff
// endpoints in the wire test; it carries every field so the field-by-field
// mapping onto LineDiffStat is fully pinned.
var tcStatsLineDiffFixture = []map[string]any{{
	"day": "2026-01-02", "username": "dev", "lang": "go",
	"path": "internal/a/b.go", "commit": "abc123", "time": "12:30:00",
	"source_add": 10, "source_mod": 2, "source_del": 3,
	"comment_add": 1, "comment_mod": 0, "comment_del": 0,
	"blank_add": 4, "blank_mod": 0, "blank_del": 1,
	"commit_count": 2, "commit_file_count": 1,
}}

func tcStatsHitsFor(t *testing.T, hits []tcStatsWireHit, path string) []tcStatsWireHit {
	t.Helper()
	var out []tcStatsWireHit
	for _, h := range hits {
		if h.Path == path {
			out = append(out, h)
		}
	}
	if len(out) == 0 {
		t.Fatalf("expected a request to %s, got none (hits: %v)", path, hits)
	}
	return out
}

// tcStatsCheckQuery asserts every want key/value pair is present (decoded
// form) in the recorded query.
func tcStatsCheckQuery(t *testing.T, path string, q url.Values, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if got := q.Get(k); got != v {
			t.Errorf("%s: query %s = %q, want %q", path, k, got, v)
		}
	}
}

// tcStatsCheckLineDiff asserts the decoded entries equal the fixture
// field-for-field (LineDiffStat is all-scalar, so plain equality pins all
// 17 fields at once).
func tcStatsCheckLineDiff(t *testing.T, name string, list []*tencentcode.LineDiffStat) {
	t.Helper()
	if len(list) != 1 {
		t.Fatalf("%s: expected 1 entry, got %d", name, len(list))
	}
	want := tencentcode.LineDiffStat{
		Day: "2026-01-02", Username: "dev", Lang: "go",
		Path: "internal/a/b.go", Commit: "abc123", Time: "12:30:00",
		SourceAdd: 10, SourceMod: 2, SourceDel: 3,
		CommentAdd: 1, CommentMod: 0, CommentDel: 0,
		BlankAdd: 4, BlankMod: 0, BlankDel: 1,
		CommitCount: 2, CommitFileCount: 1,
	}
	if *list[0] != want {
		t.Errorf("%s: entry = %+v, want %+v", name, *list[0], want)
	}
}

// TestTencentCode_StatsAndLifecycle_Wire drives all eight
// TencentCodeStatsExtras methods against one mux server: each request must
// be a GET on the percent-encoded pid path, carry the full query pass-through
// (weird-char branch names included), and decode into the adapter types.
// A final minimal-options call proves empty/zero values stay off the wire
// via omitempty.
func TestTencentCode_StatsAndLifecycle_Wire(t *testing.T) {
	const (
		owner      = "ow#ner"
		repo       = "re?po"
		escapedPID = "ow%23ner%2Fre%3Fpo"
	)
	dailyCount := "/projects/" + escapedPID + "/tloc/daily/count"
	dailyDiff := "/projects/" + escapedPID + "/tloc/daily/diff"
	userDiff := "/projects/" + escapedPID + "/tloc/user/diff"
	langDiff := "/projects/" + escapedPID + "/tloc/lang/diff"
	fileDiff := "/projects/" + escapedPID + "/tloc/file/diff"
	userDailyDiff := "/projects/" + escapedPID + "/tloc/users/42/diff"
	userLangDiff := "/projects/" + escapedPID + "/tloc/users/42/lang"
	lifecycle := "/projects/" + escapedPID + "/tloc/branch/lifecycle"

	var mu sync.Mutex
	var hits []tcStatsWireHit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, tcStatsWireHit{
			Method: r.Method,
			Path:   stripAPIPrefix(r.URL.EscapedPath()),
			Query:  r.URL.Query(),
		})
		mu.Unlock()
		switch stripAPIPrefix(r.URL.EscapedPath()) {
		case dailyCount:
			writeJSON(w, []map[string]any{{"day": "2026-01-01", "commit_user_count": 3, "commit_count": 9}})
		case lifecycle:
			writeJSON(w, []map[string]any{{
				"creator": "dev", "ref_name": "main",
				"create_date": "2026-01-01T08:00:00+08:00",
				"last_pusher": "dev", "last_push_date": "2026-02-01T12:30:00+08:00",
			}})
		default: // the five tloc diff endpoints share the response shape
			writeJSON(w, tcStatsLineDiffFixture)
		}
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)
	ctx := context.Background()

	full := tencentcode.StatsQueryOptions{
		BeginDate:   "2026-01-01T00:00:00+08:00",
		EndDate:     "2026-01-31T23:59:59+08:00",
		BranchName:  "fe#ature",
		Author:      "dev",
		Lang:        "go",
		Timezone:    8,
		CommitLimit: 500,
		WhitePaths:  "cmd,internal",
		BlackPaths:  "vendor",
		Page:        2,
	}

	ccs, err := p.ListDailyCommitStats(ctx, owner, repo, full)
	if err != nil {
		t.Fatalf("ListDailyCommitStats: %v", err)
	}
	lds, err := p.ListDailyLineDiff(ctx, owner, repo, full)
	if err != nil {
		t.Fatalf("ListDailyLineDiff: %v", err)
	}
	ulds, err := p.ListUserLineDiff(ctx, owner, repo, full)
	if err != nil {
		t.Fatalf("ListUserLineDiff: %v", err)
	}
	lgds, err := p.ListLangLineDiff(ctx, owner, repo, full)
	if err != nil {
		t.Fatalf("ListLangLineDiff: %v", err)
	}
	flds, err := p.ListFileLineDiff(ctx, owner, repo, full)
	if err != nil {
		t.Fatalf("ListFileLineDiff: %v", err)
	}
	udds, err := p.ListUserDailyLineDiff(ctx, owner, repo, 42, full)
	if err != nil {
		t.Fatalf("ListUserDailyLineDiff: %v", err)
	}
	ulgs, err := p.ListUserLangLineDiff(ctx, owner, repo, 42, full)
	if err != nil {
		t.Fatalf("ListUserLangLineDiff: %v", err)
	}
	lcs, err := p.GetBranchLifecycle(ctx, owner, repo, tencentcode.BranchLifecycleOptions{BranchName: "main"})
	if err != nil {
		t.Fatalf("GetBranchLifecycle: %v", err)
	}

	// A minimal-options call last: the second daily/diff hit proves the
	// empty/zero values are dropped from the query string entirely.
	if _, err := p.ListDailyLineDiff(ctx, owner, repo, tencentcode.StatsQueryOptions{
		BeginDate: "2026-02-01", EndDate: "2026-02-28",
	}); err != nil {
		t.Fatalf("ListDailyLineDiff(minimal): %v", err)
	}

	mu.Lock()
	defer mu.Unlock()

	// --- GET + escaped path + full query pass-through ----------------------
	wantFull := map[string]string{
		"begin_date":   full.BeginDate,
		"end_date":     full.EndDate,
		"branch_name":  full.BranchName,
		"author":       full.Author,
		"lang":         full.Lang,
		"timezone":     "8",
		"commit_limit": "500",
		"white_paths":  full.WhitePaths,
		"black_paths":  full.BlackPaths,
		"page":         "2",
	}
	for _, path := range []string{dailyCount, dailyDiff, userDiff, langDiff, fileDiff, userDailyDiff, userLangDiff} {
		hit := tcStatsHitsFor(t, hits, path)[0]
		if hit.Method != http.MethodGet {
			t.Errorf("%s: method = %s, want GET", path, hit.Method)
		}
		tcStatsCheckQuery(t, path, hit.Query, wantFull)
	}
	lcHit := tcStatsHitsFor(t, hits, lifecycle)[0]
	if lcHit.Method != http.MethodGet {
		t.Errorf("%s: method = %s, want GET", lifecycle, lcHit.Method)
	}
	if got, want := lcHit.Query.Get("branch_name"), "main"; got != want {
		t.Errorf("%s: query branch_name = %q, want %q", lifecycle, got, want)
	}

	// --- minimal options: only the mandatory window stays on the wire ------
	diffHits := tcStatsHitsFor(t, hits, dailyDiff)
	if len(diffHits) != 2 {
		t.Fatalf("expected exactly 2 %s requests (full + minimal), got %d", dailyDiff, len(diffHits))
	}
	minQ := diffHits[1].Query
	if got, want := minQ.Get("begin_date"), "2026-02-01"; got != want {
		t.Errorf("minimal query begin_date = %q, want %q", got, want)
	}
	if got, want := minQ.Get("end_date"), "2026-02-28"; got != want {
		t.Errorf("minimal query end_date = %q, want %q", got, want)
	}
	for _, k := range []string{"branch_name", "author", "lang", "timezone", "commit_limit", "white_paths", "black_paths", "page"} {
		if minQ.Has(k) {
			t.Errorf("minimal query must omit %s (empty values dropped via omitempty), got %q", k, minQ.Get(k))
		}
	}

	// --- body decode into the adapter types ---------------------------------
	if len(ccs) != 1 || ccs[0].Day != "2026-01-01" || ccs[0].CommitUserCount != 3 || ccs[0].CommitCount != 9 {
		t.Errorf("unexpected daily commit stats: %+v", ccs)
	}
	tcStatsCheckLineDiff(t, "ListDailyLineDiff", lds)
	tcStatsCheckLineDiff(t, "ListUserLineDiff", ulds)
	tcStatsCheckLineDiff(t, "ListLangLineDiff", lgds)
	tcStatsCheckLineDiff(t, "ListFileLineDiff", flds)
	tcStatsCheckLineDiff(t, "ListUserDailyLineDiff", udds)
	tcStatsCheckLineDiff(t, "ListUserLangLineDiff", ulgs)
	if len(lcs) != 1 {
		t.Fatalf("expected 1 lifecycle entry, got %d", len(lcs))
	}
	b := lcs[0]
	// The SDK Time renders in its canonical +08:00 layout; the absent
	// delete_date stays nil → "".
	if b.Creator != "dev" || b.RefName != "main" ||
		b.CreateDate != "2026-01-01T08:00:00+08:00" || b.DeleteDate != "" ||
		b.LastPusher != "dev" || b.LastPushDate != "2026-02-01T12:30:00+08:00" {
		t.Errorf("unexpected lifecycle entry: %+v", b)
	}
}

// TestTencentCode_StatsQuery_RequiresWindow pins the local validation: a
// missing begin_date / end_date is rejected in statsQuery with a wrapped
// provider.ErrInvalidInput before anything reaches the wire.
func TestTencentCode_StatsQuery_RequiresWindow(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		writeJSON(w, []any{})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)
	ctx := context.Background()

	for name, opts := range map[string]tencentcode.StatsQueryOptions{
		"no window":        {},
		"missing begin":    {EndDate: "2026-01-31"},
		"missing end":      {BeginDate: "2026-01-01"},
		"user-scoped path": {EndDate: "2026-01-31"},
	} {
		var err error
		if name == "user-scoped path" {
			_, err = p.ListUserDailyLineDiff(ctx, "owner", "repo", 42, opts)
		} else {
			_, err = p.ListDailyCommitStats(ctx, "owner", "repo", opts)
		}
		if err == nil || !provider.IsInvalidInput(err) {
			t.Errorf("%s: expected wrapped provider.ErrInvalidInput, got %v", name, err)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("validation failures must not reach the wire, got %d requests", n)
	}
}
