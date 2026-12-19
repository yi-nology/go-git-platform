package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	oekiterrors "github.com/oekit/pkg/errors"

	"github.com/yi-nology/go-git-platform/adapter/tencentcode"
)

// --- tencentcode stats (toolset "tcstats") ---
//
// 工蜂 tloc 代码行统计与分支生命周期 behind TencentCodeStatsExtras: the
// statisticsCodeLine family (daily commits, daily/user/lang/file line-diff,
// per-user drilldowns) and tloc/branch/lifecycle. All tools are read-only.
// The toolset mounts only when the concrete provider implements the stats
// extras interface — every other platform never sees these tools.

// tcStatsIn is the shared input of the repo-wide tloc list endpoints.
// begin_date/end_date carry no omitempty so the generated schema marks them
// required; optional fields stay omitted when unset.
type tcStatsIn struct {
	Owner       string `json:"owner"`
	Repo        string `json:"repo"`
	BeginDate   string `json:"begin_date" jsonschema:"required, format yyyy-MM-dd'T'HH:mm:ssZ e.g. 2026-01-01T00:00:00+08:00"`
	EndDate     string `json:"end_date" jsonschema:"required, format yyyy-MM-dd'T'HH:mm:ssZ e.g. 2026-01-01T00:00:00+08:00"`
	BranchName  string `json:"branch,omitempty" jsonschema:"filter to one branch"`
	Author      string `json:"author,omitempty" jsonschema:"filter to one committer username"`
	Lang        string `json:"lang,omitempty" jsonschema:"filter to one language, e.g. Go"`
	Timezone    int    `json:"timezone,omitempty" jsonschema:"UTC offset -11..11; 0 = platform default"`
	CommitLimit int    `json:"commit_limit,omitempty" jsonschema:"only days/entries from commits exceeding this many changed lines; 0 = no filter"`
	Page        int    `json:"page,omitempty"`
}

// tcUserStatsIn is the input of the per-user drilldown endpoints (user_id
// is the platform-global numeric ID, not a username).
type tcUserStatsIn struct {
	Owner      string `json:"owner"`
	Repo       string `json:"repo"`
	UserID     int    `json:"user_id" jsonschema:"platform-global numeric user ID"`
	BeginDate  string `json:"begin_date" jsonschema:"required, format yyyy-MM-dd'T'HH:mm:ssZ e.g. 2026-01-01T00:00:00+08:00"`
	EndDate    string `json:"end_date" jsonschema:"required, format yyyy-MM-dd'T'HH:mm:ssZ e.g. 2026-01-01T00:00:00+08:00"`
	BranchName string `json:"branch,omitempty" jsonschema:"filter to one branch"`
	Page       int    `json:"page,omitempty"`
}

// tcStatsQuery maps the shared tool input onto StatsQueryOptions: empty
// strings / zero ints pass through as-is — the adapter's statsQuery maps
// them to "omit on the wire" (0 is the platform's no-filter semantics).
// Page is normalized to page 1: no implicit full walk through the MCP face.
func tcStatsQuery(in tcStatsIn) tencentcode.StatsQueryOptions {
	return tencentcode.StatsQueryOptions{
		BeginDate:   in.BeginDate,
		EndDate:     in.EndDate,
		BranchName:  in.BranchName,
		Author:      in.Author,
		Lang:        in.Lang,
		Timezone:    in.Timezone,
		CommitLimit: in.CommitLimit,
		Page:        pageNum(in.Page),
	}
}

// tcUserStatsQuery is tcStatsQuery for the per-user drilldown input.
func tcUserStatsQuery(in tcUserStatsIn) tencentcode.StatsQueryOptions {
	return tencentcode.StatsQueryOptions{
		BeginDate:  in.BeginDate,
		EndDate:    in.EndDate,
		BranchName: in.BranchName,
		Page:       pageNum(in.Page),
	}
}

// checkStatsWindow pins the required date window at the tool boundary: the
// adapter rejects it too, but a readable local error beats a wire round trip
// and an omitted-but-schema-required field surfaces as IsError either way.
func checkStatsWindow(begin, end string) error {
	if begin == "" || end == "" {
		return oekiterrors.Newf("begin_date and end_date are required (统计窗口必填; format yyyy-MM-dd'T'HH:mm:ssZ e.g. 2026-01-01T00:00:00+08:00)")
	}
	return nil
}

func registerTCStats(s *mcp.Server, st *state) {
	sx, ok := st.p.(tencentcode.TencentCodeStatsExtras)
	if !ok {
		return
	}

	add(s, st, "list_daily_commit_stats", "List daily commit stats",
		"Daily commit counts and distinct committer counts per day (工蜂 tloc). 统计窗口必填: begin_date/end_date (format yyyy-MM-dd'T'HH:mm:ssZ).",
		false, func(ctx context.Context, in tcStatsIn) ([]*tencentcode.DailyCommitStat, error) {
			if err := checkStatsWindow(in.BeginDate, in.EndDate); err != nil {
				return nil, err
			}
			return sx.ListDailyCommitStats(ctx, in.Owner, in.Repo, tcStatsQuery(in))
		})

	add(s, st, "list_daily_line_diff", "List daily line diff",
		"Daily repo-wide line-increment totals (工蜂 tloc 代码行增量). 统计窗口必填: begin_date/end_date (format yyyy-MM-dd'T'HH:mm:ssZ).",
		false, func(ctx context.Context, in tcStatsIn) ([]*tencentcode.LineDiffStat, error) {
			if err := checkStatsWindow(in.BeginDate, in.EndDate); err != nil {
				return nil, err
			}
			return sx.ListDailyLineDiff(ctx, in.Owner, in.Repo, tcStatsQuery(in))
		})

	add(s, st, "list_user_line_diff", "List per-user line diff",
		"Line-increment stats aggregated per user (工蜂 tloc). 统计窗口必填: begin_date/end_date (format yyyy-MM-dd'T'HH:mm:ssZ).",
		false, func(ctx context.Context, in tcStatsIn) ([]*tencentcode.LineDiffStat, error) {
			if err := checkStatsWindow(in.BeginDate, in.EndDate); err != nil {
				return nil, err
			}
			return sx.ListUserLineDiff(ctx, in.Owner, in.Repo, tcStatsQuery(in))
		})

	add(s, st, "list_lang_line_diff", "List per-language line diff",
		"Line-increment stats aggregated per language (工蜂 tloc); the optional lang filter is most useful here. 统计窗口必填: begin_date/end_date (format yyyy-MM-dd'T'HH:mm:ssZ).",
		false, func(ctx context.Context, in tcStatsIn) ([]*tencentcode.LineDiffStat, error) {
			if err := checkStatsWindow(in.BeginDate, in.EndDate); err != nil {
				return nil, err
			}
			return sx.ListLangLineDiff(ctx, in.Owner, in.Repo, tcStatsQuery(in))
		})

	add(s, st, "list_file_line_diff", "List per-file line diff",
		"Line-increment stats per file path (工蜂 tloc, highest-cardinality view — combine page with branch/author filters to keep payloads small). 统计窗口必填: begin_date/end_date (format yyyy-MM-dd'T'HH:mm:ssZ).",
		false, func(ctx context.Context, in tcStatsIn) ([]*tencentcode.LineDiffStat, error) {
			if err := checkStatsWindow(in.BeginDate, in.EndDate); err != nil {
				return nil, err
			}
			return sx.ListFileLineDiff(ctx, in.Owner, in.Repo, tcStatsQuery(in))
		})

	add(s, st, "get_user_line_stats", "Get user line stats",
		"Per-day line-increment drilldown for one user (工蜂 tloc; user_id is the platform-global numeric ID). 统计窗口必填: begin_date/end_date (format yyyy-MM-dd'T'HH:mm:ssZ).",
		false, func(ctx context.Context, in tcUserStatsIn) ([]*tencentcode.LineDiffStat, error) {
			if err := checkStatsWindow(in.BeginDate, in.EndDate); err != nil {
				return nil, err
			}
			return sx.ListUserDailyLineDiff(ctx, in.Owner, in.Repo, in.UserID, tcUserStatsQuery(in))
		})

	add(s, st, "get_user_lang_stats", "Get user language stats",
		"Per-language line-increment breakdown for one user (工蜂 tloc; user_id is the platform-global numeric ID). 统计窗口必填: begin_date/end_date (format yyyy-MM-dd'T'HH:mm:ssZ).",
		false, func(ctx context.Context, in tcUserStatsIn) ([]*tencentcode.LineDiffStat, error) {
			if err := checkStatsWindow(in.BeginDate, in.EndDate); err != nil {
				return nil, err
			}
			return sx.ListUserLangLineDiff(ctx, in.Owner, in.Repo, in.UserID, tcUserStatsQuery(in))
		})

	add(s, st, "get_branch_lifecycle", "Get branch lifecycle",
		"Branch/tag lifecycle entries: creator, create/delete dates, last push (工蜂 tloc/branch/lifecycle). branch and tag are mutually exclusive per platform semantics — pass at most one; both empty lists everything. No date window needed.",
		false, func(ctx context.Context, in struct {
			Owner  string `json:"owner"`
			Repo   string `json:"repo"`
			Branch string `json:"branch,omitempty" jsonschema:"branch name; mutually exclusive with tag"`
			Tag    string `json:"tag,omitempty" jsonschema:"tag name; mutually exclusive with branch"`
		}) ([]*tencentcode.BranchLifecycleEntry, error) {
			return sx.GetBranchLifecycle(ctx, in.Owner, in.Repo,
				tencentcode.BranchLifecycleOptions{BranchName: in.Branch, TagName: in.Tag})
		})
}
