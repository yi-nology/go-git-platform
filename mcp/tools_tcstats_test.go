package mcpserver

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yi-nology/go-git-platform/adapter/tencentcode"
	"github.com/yi-nology/go-git-platform/provider"
)

// fakeTCStats embeds the nil TencentCodeStatsExtras interface; only what the
// tools touch is real.
type fakeTCStats struct {
	tencentcode.TencentCodeStatsExtras
	dailyCommitsOpts tencentcode.StatsQueryOptions
	userDailyOpts    tencentcode.StatsQueryOptions
	userDailyID      int
	lifecycleOpts    tencentcode.BranchLifecycleOptions
}

func (f *fakeTCStats) ListDailyCommitStats(ctx context.Context, owner, repo string, opts tencentcode.StatsQueryOptions) ([]*tencentcode.DailyCommitStat, error) {
	f.dailyCommitsOpts = opts
	return []*tencentcode.DailyCommitStat{{Day: "2026-01-02", CommitUserCount: 2, CommitCount: 5}}, nil
}

func (f *fakeTCStats) ListUserDailyLineDiff(ctx context.Context, owner, repo string, userID int, opts tencentcode.StatsQueryOptions) ([]*tencentcode.LineDiffStat, error) {
	f.userDailyID = userID
	f.userDailyOpts = opts
	return []*tencentcode.LineDiffStat{{Day: "2026-01-02", Username: "dev", SourceAdd: 12}}, nil
}

func (f *fakeTCStats) GetBranchLifecycle(ctx context.Context, owner, repo string, opts tencentcode.BranchLifecycleOptions) ([]*tencentcode.BranchLifecycleEntry, error) {
	f.lifecycleOpts = opts
	return []*tencentcode.BranchLifecycleEntry{{Creator: "dev", RefName: opts.BranchName, LastPushDate: "2026-01-03"}}, nil
}

// tcStatsToolNames is the full tcstats registration face — every entry is
// read-only by construction (task contract + add(..., false, ...) calls).
var tcStatsToolNames = []string{
	"list_daily_commit_stats", "list_daily_line_diff", "list_user_line_diff",
	"list_lang_line_diff", "list_file_line_diff", "get_user_line_stats",
	"get_user_lang_stats", "get_branch_lifecycle",
}

func TestTCStatsToolsetMounting(t *testing.T) {
	p := struct {
		*fakeTCStats
		fakeProvider
	}{fakeTCStats: &fakeTCStats{}}
	names := listTools(t, connect(t, p, Options{}))

	for _, want := range tcStatsToolNames {
		if !names[want] {
			t.Errorf("tool %q not mounted (have %v)", want, names)
		}
	}
}

// TestTCStatsToolsetSkippedOnOtherPlatforms pins the gate: a provider that
// does not implement TencentCodeStatsExtras mounts none of the tools —
// including the shared protection/core faces it may otherwise serve.
func TestTCStatsToolsetSkippedOnOtherPlatforms(t *testing.T) {
	names := listTools(t, connect(t, fakeProvider{caps: provider.CapabilitySet{}}, Options{}))
	for _, absent := range []string{"list_daily_commit_stats", "get_branch_lifecycle", "get_user_lang_stats"} {
		if names[absent] {
			t.Errorf("tool %q mounted without TencentCodeStatsExtras", absent)
		}
	}
}

// TestTCStatsReadOnlyMountsEverything pins that the tcstats face is purely
// read-only: read-only mode drops none of the eight tools.
func TestTCStatsReadOnlyMountsEverything(t *testing.T) {
	p := struct {
		*fakeTCStats
		fakeProvider
	}{fakeTCStats: &fakeTCStats{}}
	names := listTools(t, connect(t, p, Options{ReadOnly: true}))
	for _, want := range tcStatsToolNames {
		if !names[want] {
			t.Errorf("read-only tool %q missing under Options{ReadOnly:true}", want)
		}
	}
}

func TestTCStatsToolCalls(t *testing.T) {
	fts := &fakeTCStats{}
	p := struct {
		*fakeTCStats
		fakeProvider
	}{fakeTCStats: fts}
	sess := connect(t, p, Options{})

	// Optional-field passthrough: every non-empty/non-zero knob reaches the
	// adapter unchanged; explicit page passes through pageNum untouched.
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "list_daily_commit_stats",
		Arguments: map[string]any{
			"owner": "o", "repo": "r",
			"begin_date": "2026-01-01T00:00:00+08:00", "end_date": "2026-01-31T00:00:00+08:00",
			"branch": "main", "author": "dev", "lang": "Go",
			"timezone": 8, "commit_limit": 100, "page": 2,
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("list_daily_commit_stats: %v %v", err, res.Content)
	}
	want := tencentcode.StatsQueryOptions{
		BeginDate: "2026-01-01T00:00:00+08:00", EndDate: "2026-01-31T00:00:00+08:00",
		BranchName: "main", Author: "dev", Lang: "Go",
		Timezone: 8, CommitLimit: 100, Page: 2,
	}
	if fts.dailyCommitsOpts != want {
		t.Errorf("daily commit opts = %+v, want %+v", fts.dailyCommitsOpts, want)
	}

	// Empty window is a tool-level validation error, not a protocol error.
	res, err = sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "list_daily_commit_stats",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "begin_date": "", "end_date": "2026-01-31T00:00:00+08:00",
		},
	})
	if err != nil {
		t.Fatalf("protocol error on empty window: %v", err)
	}
	if !res.IsError {
		t.Fatalf("empty window must be a tool error, got %v", res.Content)
	}

	// Per-user drilldown: user_id + window + branch/page passthrough with
	// page omitted (normalized to page 1).
	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "get_user_line_stats",
		Arguments: map[string]any{
			"owner": "o", "repo": "r", "user_id": 7,
			"begin_date": "2026-01-01T00:00:00+08:00", "end_date": "2026-01-31T00:00:00+08:00",
			"branch": "main",
		},
	}); err != nil {
		t.Fatalf("get_user_line_stats: %v", err)
	}
	if fts.userDailyID != 7 {
		t.Errorf("user drilldown user_id = %d, want 7", fts.userDailyID)
	}
	if fts.userDailyOpts.Page != 1 || fts.userDailyOpts.BranchName != "main" ||
		fts.userDailyOpts.BeginDate != "2026-01-01T00:00:00+08:00" {
		t.Errorf("user drilldown opts = %+v", fts.userDailyOpts)
	}

	// Branch lifecycle: branch/tag pass through as given (exclusivity is a
	// platform-side semantic; no date window involved).
	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_branch_lifecycle",
		Arguments: map[string]any{"owner": "o", "repo": "r", "branch": "main", "tag": "v1.0.0"},
	}); err != nil {
		t.Fatalf("get_branch_lifecycle: %v", err)
	}
	if fts.lifecycleOpts.BranchName != "main" || fts.lifecycleOpts.TagName != "v1.0.0" {
		t.Errorf("lifecycle opts = %+v", fts.lifecycleOpts)
	}
}

// TestTCStatsWindowRequiredAtSchema pins the schema-level requiredness: a
// call omitting begin_date outright is rejected by the generated input
// schema (IsError result, not a protocol error) before any handler runs.
func TestTCStatsWindowRequiredAtSchema(t *testing.T) {
	p := struct {
		*fakeTCStats
		fakeProvider
	}{fakeTCStats: &fakeTCStats{}}
	sess := connect(t, p, Options{})

	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_user_lang_stats",
		Arguments: map[string]any{"owner": "o", "repo": "r", "user_id": 7},
	})
	if err != nil {
		t.Fatalf("protocol error on omitted window: %v", err)
	}
	if !res.IsError {
		t.Fatalf("omitted required window must fail input validation, got %v", res.Content)
	}
}
