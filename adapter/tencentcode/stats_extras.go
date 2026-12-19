package tencentcode

// stats_extras.go — 工蜂 tloc 代码行统计与分支生命周期（平台自有可选能力，
// 2026-12-19 官方文档对齐轮引入的 go-gongfeng v0.7.x StatisticsService 面；
// docs/api/tloc.md 镜像为 wire 依据）。统一 provider 契约不建模这一域
// （其他平台无此原生能力），故走平台 extras 而非 iface_*。消费方 type-assert：
//
//	if sx, ok := p.(tencentcode.TencentCodeStatsExtras); ok { ... }

import (
	"context"

	gongfeng "github.com/yi-nology/go-gongfeng"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// TencentCodeStatsExtras 是工蜂 tloc 代码行统计（孤儿页
// statisticsCodeLine；users/:uid 与 users/:user_id 为官方文档占位符双
// 拼写同一端点）与分支生命周期（tloc/branch/lifecycle）的平台自有可选
// 能力面。全部只读。
type TencentCodeStatsExtras interface {
	ListDailyCommitStats(ctx context.Context, owner, repo string, opts StatsQueryOptions) ([]*DailyCommitStat, error)
	ListDailyLineDiff(ctx context.Context, owner, repo string, opts StatsQueryOptions) ([]*LineDiffStat, error)
	ListUserLineDiff(ctx context.Context, owner, repo string, opts StatsQueryOptions) ([]*LineDiffStat, error)
	ListLangLineDiff(ctx context.Context, owner, repo string, opts StatsQueryOptions) ([]*LineDiffStat, error)
	ListFileLineDiff(ctx context.Context, owner, repo string, opts StatsQueryOptions) ([]*LineDiffStat, error)
	ListUserDailyLineDiff(ctx context.Context, owner, repo string, userID int, opts StatsQueryOptions) ([]*LineDiffStat, error)
	ListUserLangLineDiff(ctx context.Context, owner, repo string, userID int, opts StatsQueryOptions) ([]*LineDiffStat, error)
	GetBranchLifecycle(ctx context.Context, owner, repo string, opts BranchLifecycleOptions) ([]*BranchLifecycleEntry, error)
}

// StatsQueryOptions 是 tloc 统计端点的公共查询参数。BeginDate / EndDate
// 必填（服务端格式 yyyy-MM-dd'T'HH:mm:ssZ，SDK 走 go-querystring 自动
// 编码）；CommitLimit=0 表示不过滤（平台语义），Timezone 取值 -11~11。
type StatsQueryOptions struct {
	BeginDate   string
	EndDate     string
	BranchName  string
	Author      string
	Lang        string
	Timezone    int
	CommitLimit int
	WhitePaths  string
	BlackPaths  string
	Page        int
}

// BranchLifecycleOptions 是 GetBranchLifecycle 的参数。
type BranchLifecycleOptions struct {
	BranchName string
	TagName    string
}

// DailyCommitStat 是按天统计的提交次数与提交用户数。
type DailyCommitStat struct {
	Day             string
	CommitUserCount int
	CommitCount     int
}

// LineDiffStat 是代码行增量统计条目（各 tloc diff 端点的响应形态）。
type LineDiffStat struct {
	Day             string
	Username        string
	Lang            string
	Path            string
	Commit          string
	Time            string
	SourceAdd       int
	SourceMod       int
	SourceDel       int
	CommentAdd      int
	CommentMod      int
	CommentDel      int
	BlankAdd        int
	BlankMod        int
	BlankDel        int
	CommitCount     int
	CommitFileCount int
}

// BranchLifecycleEntry 是单个分支/标签的生命周期。
type BranchLifecycleEntry struct {
	Creator      string
	RefName      string
	CreateDate   string
	DeleteUser   string
	DeleteDate   string
	LastPusher   string
	LastPushDate string
}

var _ TencentCodeStatsExtras = (*Provider)(nil)

// ---------------------------------------------------------------------------
// Option mapping helpers
// ---------------------------------------------------------------------------

// optString maps an optional string query field: 空串 → nil（SDK 侧
// omitempty 丢弃），非空 → 指针。
func optString(s string) *string {
	if s == "" {
		return nil
	}
	return gongfeng.Ptr(s)
}

// statsQuery 校验必填的 tloc 统计窗口并映射公共查询参数。begin_date /
// end_date 缺失直接在本地拒绝（ErrInvalidInput 链，消费方 errors.Is 可判，
// 不落 wire）；其余字段按「空串/零值省略」映射（Timezone/CommitLimit 非零
// 才带，Page > 0 才带——0 是平台语义的「不过滤」而非显式值）。
func statsQuery(opts StatsQueryOptions) (*gongfeng.StatisticsOptions, error) {
	if opts.BeginDate == "" || opts.EndDate == "" {
		return nil, provider.Wrapf(model.PlatformTencentCode, "StatsQuery",
			"%w: begin_date and end_date are required", provider.ErrInvalidInput)
	}
	q := &gongfeng.StatisticsOptions{
		BeginDate:  gongfeng.Ptr(opts.BeginDate),
		EndDate:    gongfeng.Ptr(opts.EndDate),
		BranchName: optString(opts.BranchName),
		Lang:       optString(opts.Lang),
		Author:     optString(opts.Author),
		WhitePaths: optString(opts.WhitePaths),
		BlackPaths: optString(opts.BlackPaths),
	}
	if opts.Timezone != 0 {
		q.Timezone = gongfeng.Ptr(opts.Timezone)
	}
	if opts.CommitLimit != 0 {
		q.CommitLimit = gongfeng.Ptr(opts.CommitLimit)
	}
	if opts.Page > 0 {
		q.Page = gongfeng.Ptr(opts.Page)
	}
	return q, nil
}

// convertLineDiffStats 把 SDK 代码行增量条目逐字段拷贝到 adapter 面。
func convertLineDiffStats(list []*gongfeng.LineDiffStat) []*LineDiffStat {
	result := make([]*LineDiffStat, 0, len(list))
	for _, s := range list {
		result = append(result, &LineDiffStat{
			Day:             s.Day,
			Username:        s.Username,
			Lang:            s.Lang,
			Path:            s.Path,
			Commit:          s.Commit,
			Time:            s.Time,
			SourceAdd:       s.SourceAdd,
			SourceMod:       s.SourceMod,
			SourceDel:       s.SourceDel,
			CommentAdd:      s.CommentAdd,
			CommentMod:      s.CommentMod,
			CommentDel:      s.CommentDel,
			BlankAdd:        s.BlankAdd,
			BlankMod:        s.BlankMod,
			BlankDel:        s.BlankDel,
			CommitCount:     s.CommitCount,
			CommitFileCount: s.CommitFileCount,
		})
	}
	return result
}

// gongTimeStr 渲染可选的 SDK 时间戳：nil → ""，否则 SDK 的规范格式
// （"2006-01-02T15:04:05+08:00"）。
func gongTimeStr(t *gongfeng.Time) string {
	if t == nil {
		return ""
	}
	return t.String()
}

// ---------------------------------------------------------------------------
// tloc 统计（statisticsCodeLine 孤儿页）与分支生命周期
// ---------------------------------------------------------------------------

// ListDailyCommitStats implements TencentCodeStatsExtras.
func (t *Provider) ListDailyCommitStats(ctx context.Context, owner, repo string, opts StatsQueryOptions) ([]*DailyCommitStat, error) {
	q, err := statsQuery(opts)
	if err != nil {
		return nil, err
	}
	list, _, err := t.client.Statistics.ListDailyCommitCount(ctx, pid(owner, repo), q)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "ListDailyCommitStats", err)
	}
	result := make([]*DailyCommitStat, 0, len(list))
	for _, s := range list {
		result = append(result, &DailyCommitStat{
			Day:             s.Day,
			CommitUserCount: s.CommitUserCount,
			CommitCount:     s.CommitCount,
		})
	}
	return result, nil
}

// ListDailyLineDiff implements TencentCodeStatsExtras.
func (t *Provider) ListDailyLineDiff(ctx context.Context, owner, repo string, opts StatsQueryOptions) ([]*LineDiffStat, error) {
	q, err := statsQuery(opts)
	if err != nil {
		return nil, err
	}
	list, _, err := t.client.Statistics.ListDailyLineDiff(ctx, pid(owner, repo), q)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "ListDailyLineDiff", err)
	}
	return convertLineDiffStats(list), nil
}

// ListUserLineDiff implements TencentCodeStatsExtras.
func (t *Provider) ListUserLineDiff(ctx context.Context, owner, repo string, opts StatsQueryOptions) ([]*LineDiffStat, error) {
	q, err := statsQuery(opts)
	if err != nil {
		return nil, err
	}
	list, _, err := t.client.Statistics.ListUserLineDiff(ctx, pid(owner, repo), q)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "ListUserLineDiff", err)
	}
	return convertLineDiffStats(list), nil
}

// ListLangLineDiff implements TencentCodeStatsExtras.
func (t *Provider) ListLangLineDiff(ctx context.Context, owner, repo string, opts StatsQueryOptions) ([]*LineDiffStat, error) {
	q, err := statsQuery(opts)
	if err != nil {
		return nil, err
	}
	list, _, err := t.client.Statistics.ListLangLineDiff(ctx, pid(owner, repo), q)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "ListLangLineDiff", err)
	}
	return convertLineDiffStats(list), nil
}

// ListFileLineDiff implements TencentCodeStatsExtras.
func (t *Provider) ListFileLineDiff(ctx context.Context, owner, repo string, opts StatsQueryOptions) ([]*LineDiffStat, error) {
	q, err := statsQuery(opts)
	if err != nil {
		return nil, err
	}
	list, _, err := t.client.Statistics.ListFileLineDiff(ctx, pid(owner, repo), q)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "ListFileLineDiff", err)
	}
	return convertLineDiffStats(list), nil
}

// ListUserDailyLineDiff implements TencentCodeStatsExtras.
func (t *Provider) ListUserDailyLineDiff(ctx context.Context, owner, repo string, userID int, opts StatsQueryOptions) ([]*LineDiffStat, error) {
	q, err := statsQuery(opts)
	if err != nil {
		return nil, err
	}
	list, _, err := t.client.Statistics.ListUserDailyLineDiff(ctx, pid(owner, repo), userID, q)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "ListUserDailyLineDiff", err)
	}
	return convertLineDiffStats(list), nil
}

// ListUserLangLineDiff implements TencentCodeStatsExtras.
func (t *Provider) ListUserLangLineDiff(ctx context.Context, owner, repo string, userID int, opts StatsQueryOptions) ([]*LineDiffStat, error) {
	q, err := statsQuery(opts)
	if err != nil {
		return nil, err
	}
	list, _, err := t.client.Statistics.ListUserLangLineDiff(ctx, pid(owner, repo), userID, q)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "ListUserLangLineDiff", err)
	}
	return convertLineDiffStats(list), nil
}

// GetBranchLifecycle implements TencentCodeStatsExtras. tag_name 仅在
// branch_name 为空时生效（服务端语义，透传即可）。
func (t *Provider) GetBranchLifecycle(ctx context.Context, owner, repo string, opts BranchLifecycleOptions) ([]*BranchLifecycleEntry, error) {
	sdkOpts := &gongfeng.GetBranchLifecycleOptions{
		BranchName: optString(opts.BranchName),
		TagName:    optString(opts.TagName),
	}
	list, _, err := t.client.Branches.GetBranchLifecycle(ctx, pid(owner, repo), sdkOpts)
	if err != nil {
		return nil, provider.Wrap(model.PlatformTencentCode, "GetBranchLifecycle", err)
	}
	result := make([]*BranchLifecycleEntry, 0, len(list))
	for _, b := range list {
		result = append(result, &BranchLifecycleEntry{
			Creator:      b.Creator,
			RefName:      b.RefName,
			CreateDate:   gongTimeStr(b.CreateDate),
			DeleteUser:   b.DeleteUser,
			DeleteDate:   gongTimeStr(b.DeleteDate),
			LastPusher:   b.LastPusher,
			LastPushDate: gongTimeStr(b.LastPushDate),
		})
	}
	return result, nil
}
