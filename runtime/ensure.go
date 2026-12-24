package runtime

import (
	"context"
	"slices"
	"strings"

	oekiterrors "github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/slicex"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// MutationOutcome 是统一变更结果（2B spec 2026-11-14-phase2b）：自动化按
// outcome 分支，不必解析错误文本或比对返回对象。
type MutationOutcome string

const (
	OutcomeCreated   MutationOutcome = "created"   // 资源原本不存在，已创建
	OutcomeUpdated   MutationOutcome = "updated"   // 存在且发生了写入
	OutcomeUnchanged MutationOutcome = "unchanged" // 已达期望态，零写入
	// OutcomeConflict 是唯一同时携带 outcome 与非 nil error 的分支
	// （并发冲突 409，err 经 provider.IsConflict 可判）；其余 outcome 错误一律
	// ("", nil, err)。实体是写前快照（pre-write snapshot），冲突浮出时
	// 可能已被并发改动/删除——以 err 为准。
	OutcomeConflict MutationOutcome = "conflict"
)

// EnsureAction 是 MutationOutcome 的既有名——类型别名，源码完全兼容；
// 既有 EnsureCreated/EnsureUpdated/EnsureUnchanged 常量保留（新代码
// 优先用 Outcome* 名）。
type EnsureAction = MutationOutcome

// Ensure* outcomes (aliases of the Outcome* names, kept for source
// compatibility).
const (
	// EnsureCreated: the resource did not exist and was created.
	EnsureCreated = OutcomeCreated
	// EnsureUpdated: the resource existed with different content and was
	// updated (for webhooks and deploy keys: replaced, see below).
	EnsureUpdated = OutcomeUpdated
	// EnsureUnchanged: the resource already matched the desired state.
	EnsureUnchanged = OutcomeUnchanged
)

// EnsureWebhook makes the repository carry exactly one webhook for
// opts.URL with opts.Events, creating or replacing as needed, and returns
// the resulting webhook plus the action taken. It is the idempotent
// building block automation wants: "make this hook exist, whatever it
// takes", safe to re-run.
//
// Semantics:
//
//   - No webhook with that URL → created.
//   - Same URL, same event set → unchanged. Secrets are write-only on
//     every platform (list responses never return them), so an existing
//     hook's secret is not comparable; re-running with a different secret
//     reports unchanged and keeps the old secret. Set
//     provider.CreateWebhookOptions.EnsureSecretMode to provider.EnsureSecretAlwaysUpdate
//     to rewrite the secret in that case instead (rotation convergence).
//   - Same URL, different event set → updated. The provider.WebhookManager
//     interface has no update method, so the hook is deleted and
//     recreated; its platform ID changes as a result.
//   - Empty opts.Events defaults to {push, pull_request}, matching
//     CreateWebhook's platform-side default.
//
// Multiple existing hooks with the same URL are all replaced by one.
func EnsureWebhook(ctx context.Context, p provider.WebhookManager, opts provider.CreateWebhookOptions) (EnsureAction, *model.PlatformWebhook, error) {
	events := opts.Events
	if len(events) == 0 {
		events = []string{"push", "pull_request"}
	}
	desired := canonicalWebhookEvents(events)

	existing, err := p.ListWebhooks(ctx, opts.Owner, opts.Repo)
	if err != nil {
		return "", nil, err
	}

	matches := slicex.Filter(existing, func(h *model.PlatformWebhook) bool {
		return h != nil && h.URL == opts.URL
	})

	if len(matches) == 1 && equalEvents(canonicalWebhookEvents(matches[0].Events), desired) {
		// Secret write-only: the match says nothing about the stored
		// secret. always-update converges a rotated secret in place
		// instead of trusting the match.
		if opts.EnsureSecretMode == provider.EnsureSecretAlwaysUpdate && opts.Secret != "" {
			return ensureWebhookSecret(ctx, p, opts, matches[0])
		}
		return EnsureUnchanged, matches[0], nil
	}

	// Drift (or duplicates): replace every matching hook with one fresh one.
	for _, h := range matches {
		if err := p.DeleteWebhook(ctx, opts.Owner, opts.Repo, h.ID); err != nil {
			if provider.IsConflict(err) {
				return OutcomeConflict, matches[0], err
			}
			return "", nil, err
		}
	}
	hook, err := p.CreateWebhook(ctx, provider.CreateWebhookOptions{
		Owner: opts.Owner, Repo: opts.Repo, URL: opts.URL,
		Secret: opts.Secret, Events: events,
	})
	if err != nil {
		if provider.IsConflict(err) {
			var prior *model.PlatformWebhook
			if len(matches) > 0 {
				prior = matches[0]
			}
			return OutcomeConflict, prior, err
		}
		return "", nil, err
	}
	if len(matches) == 0 {
		return EnsureCreated, hook, nil
	}
	return EnsureUpdated, hook, nil
}

// webhookEventCanonical 把各后端 webhook 事件名归一到比对用的 canonical
// 族（issue #40）。写侧与读侧词表不同源是 GitLab 家族的结构：Create/Update
// 接受 pull_request/cr 等输入名并落到 merge_requests_events 布尔位，而
// List/Get 的 convertHook 把同一布尔位读回 merge_request——归一不做，
// EnsureWebhook 的「同 URL 同事件集 ⇒ unchanged」永不成立，每次调用都走
// delete+recreate（钩子 ID 翻动、删除与重建之间丢投递、重建失败即裸奔）。
// 比对两侧（desired 与 list 输出）都过这一张表；未登记名原样透传
// （平台特定事件不误判漂移）。
var webhookEventCanonical = map[string]string{
	"push":           "push",
	"merge_request":  "pull_request",
	"merge_requests": "pull_request",
	"pull_request":   "pull_request",
	"cr":             "pull_request",
	"tag_push":       "tag_push",
	"tag":            "tag_push",
	"note":           "note",
	"comment":        "note",
	"issue_comment":  "note",
	"issues":         "issue",
	"issue":          "issue",
}

func canonicalWebhookEvents(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if c, ok := webhookEventCanonical[n]; ok {
			out = append(out, c)
		} else {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	// Aliases collapse onto one canonical name ("note"+"comment" → "note"):
	// dedupe after the sort so equalEvents compares sets, not multisets —
	// a backend reading one flag back under two names (issue #85) must not
	// look like drift against the single-name desired set.
	return slices.Compact(out)
}

func equalEvents(a, sortedB []string) bool {
	sa := slices.Clone(a)
	slices.Sort(sa)
	return slices.Equal(sa, sortedB)
}

// boolPtrEqual 比较两个 *bool 的「解析值」:平台未返回(nil)只有对
// 方也是 nil 时才相等;一方 nil 一方有值(无论 true/false)都算漂移。
func boolPtrEqual(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// effectiveRequiredStatusChecks 计算期望的 required status checks 开关：
// 契约规定 Contexts 非空蕴含启用 checks（provider/options.go
// CreateBranchProtectionOptions 注释）——与 RequiredStatusChecks 显式
// false 冲突时以 Contexts 为准。漂移判定与 Update 下发都用这个有效值，
// 否则 RequiredStatusChecks 留零值 + Contexts 非空的组合永远判漂移
// （issue #264）。
func effectiveRequiredStatusChecks(opts provider.CreateBranchProtectionOptions) bool {
	return opts.RequiredStatusChecks || len(opts.Contexts) > 0
}

// normalizedStringSet 返回排序且去重后的副本：Contexts 在平台侧是集合
// 语义（平台可能重排/去重读回），顺序敏感比较会导致永远漂移（issue #264）。
func normalizedStringSet(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

// branchProtectionContextsMatch 判定存量 Contexts 是否已达期望：opts 未
// 给出（空）无意见；非空按集合比较（顺序/重复不敏感，issue #264）。
func branchProtectionContextsMatch(cur, want []string) bool {
	if len(want) == 0 {
		return true
	}
	return slices.Equal(normalizedStringSet(cur), normalizedStringSet(want))
}

// ensureUnconvergedFields lists v1.5.0 value-typed extension fields whose
// desired non-zero value differs from the current rule. EnsureBranchProtection
// cannot converge them: CreateBranchProtectionOptions uses value semantics for
// these, so "omitted" and "explicit false/empty" are indistinguishable.
// Treating zero as "keep current" avoids stripping existing values, but a
// differing non-zero desire would otherwise be silently ignored and reported
// as Unchanged. Callers must use UpdateBranchProtection directly for them.
func ensureUnconvergedFields(cur *model.BranchProtection, opts provider.CreateBranchProtectionOptions) []string {
	out := unconvergedBooleanFields(cur, opts)
	return append(out, unconvergedValueFields(cur, opts)...)
}

// unconvergedBooleanFields lists boolean create options that can express only
// "enable": a true desire against a false current value cannot be converged.
func unconvergedBooleanFields(cur *model.BranchProtection, opts provider.CreateBranchProtectionOptions) []string {
	fields := []struct {
		name string
		want bool
		have bool
	}{
		{"EnablePush", opts.EnablePush, cur.EnablePush},
		{"EnablePushWhitelist", opts.EnablePushWhitelist, cur.EnablePushWhitelist},
		{"PushWhitelistDeployKeys", opts.PushWhitelistDeployKeys, cur.PushWhitelistDeployKeys},
		{"RequireSignedCommits", opts.RequireSignedCommits, cur.RequireSignedCommits},
	}
	var out []string
	for _, f := range fields {
		if f.want && !f.have {
			out = append(out, f.name)
		}
	}
	return out
}

// unconvergedValueFields lists string/list create options whose explicit
// non-zero desire differs from the current value; nil/empty means no opinion.
func unconvergedValueFields(cur *model.BranchProtection, opts provider.CreateBranchProtectionOptions) []string {
	var out []string
	if opts.RuleName != "" && cur.RuleName != opts.RuleName {
		out = append(out, "RuleName")
	}
	if opts.PushWhitelistUsernames != nil && !slices.Equal(cur.PushWhitelistUsernames, opts.PushWhitelistUsernames) {
		out = append(out, "PushWhitelistUsernames")
	}
	if opts.PushWhitelistTeams != nil && !slices.Equal(cur.PushWhitelistTeams, opts.PushWhitelistTeams) {
		out = append(out, "PushWhitelistTeams")
	}
	if opts.ProtectedFilePatterns != "" && cur.ProtectedFilePatterns != opts.ProtectedFilePatterns {
		out = append(out, "ProtectedFilePatterns")
	}
	return out
}

// branchProtectionMatches 判定存量规则是否已达 opts 期望态。旧四字段
// (值语义)逐字相等;三扩展字段(issue #171)no-opinion 不判定——
// opts 未显式给出(nil/空)即视为对该字段无意见,不因存量值漂移。
// 归一化(issue #264):RequiredStatusChecks 按「Contexts 非空蕴含启用」
// 的有效值比较;Contexts 按集合(排序去重)比较。
func branchProtectionMatches(cur *model.BranchProtection, opts provider.CreateBranchProtectionOptions) bool {
	return cur.RequiredApprovingReviews == opts.RequiredApprovingReviews &&
		cur.RequiredStatusChecks == effectiveRequiredStatusChecks(opts) &&
		cur.AllowForcePushes == opts.AllowForcePushes &&
		cur.AllowDeletions == opts.AllowDeletions &&
		branchProtectionContextsMatch(cur.Contexts, opts.Contexts) &&
		(opts.RequireCodeOwnerReviews == nil || boolPtrEqual(cur.RequireCodeOwnerReviews, opts.RequireCodeOwnerReviews)) &&
		(opts.EnforceAdmins == nil || boolPtrEqual(cur.EnforceAdmins, opts.EnforceAdmins))
}

// branchProtectionUpdateOpts 从 Create opts 推导 Update 请求:旧四字段
// 值语义恒下发(既有行为);三扩展字段(issue #171)只在显式给出时
// 下发——未指定的保持 nil,把「不动」的保值语义传递给后端。
// RequiredStatusChecks 下发有效值(Contexts 非空蕴含启用,issue #264);
// Contexts 下发排序去重后的规范形(集合语义)。
func branchProtectionUpdateOpts(opts provider.CreateBranchProtectionOptions) provider.UpdateBranchProtectionOptions {
	requiredChecks := effectiveRequiredStatusChecks(opts)
	upd := provider.UpdateBranchProtectionOptions{
		RequiredApprovingReviews: &opts.RequiredApprovingReviews,
		RequiredStatusChecks:     &requiredChecks,
		AllowForcePushes:         &opts.AllowForcePushes,
		AllowDeletions:           &opts.AllowDeletions,
		RequireCodeOwnerReviews:  opts.RequireCodeOwnerReviews,
		EnforceAdmins:            opts.EnforceAdmins,
	}
	if len(opts.Contexts) > 0 {
		contexts := normalizedStringSet(opts.Contexts)
		upd.Contexts = &contexts
	}
	return upd
}

// divergenceLedgerReporter 是分支保护管理器可选暴露的 divergence 台账面：
// provider.Provider 实现 Divergences()，而 EnsureBranchProtection 的入参是
// 更窄的 provider.BranchProtectionManager，最小测试替身可能没有台账。
type divergenceLedgerReporter interface {
	Divergences() []provider.Divergence
}

// branchProtectionDivergences 读取后端的 divergence 台账（未暴露返回 nil）。
// 部分测试替身为了满足 provider.Provider 嵌入了 nil 接口，提升的
// Divergences 方法一调就 panic——按「无台账」处理而不是炸 Ensure。
func branchProtectionDivergences(bpm provider.BranchProtectionManager) (divs []provider.Divergence) {
	reporter, ok := bpm.(divergenceLedgerReporter)
	if !ok {
		return nil
	}
	defer func() {
		if recover() != nil {
			divs = nil
		}
	}()
	return reporter.Divergences()
}

// ledgerIgnoresField reports whether the backend's divergence ledger
// registers a DivergenceIgnore for method that names field. Ledger Field
// values carry comma-separated lists (e.g. "opts.Contexts, opts.EnforceAdmins"),
// so exact provider.Ignores matching would miss every combined entry.
func ledgerIgnoresField(divs []provider.Divergence, method, field string) bool {
	for _, d := range divs {
		if d.Method != method || d.Kind != provider.DivergenceIgnore {
			continue
		}
		for _, entry := range strings.Split(d.Field, ",") {
			if strings.TrimSpace(entry) == field {
				return true
			}
		}
	}
	return false
}

// branchProtectionFieldIgnored 报告后端在写或读路径登记了该字段的
// DivergenceIgnore：写侧忽略时期望值永远落不下去，读侧忽略时期望值永远
// 读不回——两种情况 Ensure 都无法收敛。
func branchProtectionFieldIgnored(divs []provider.Divergence, name string) bool {
	return ledgerIgnoresField(divs, "CreateBranchProtection", "opts."+name) ||
		ledgerIgnoresField(divs, "UpdateBranchProtection", "opts."+name) ||
		ledgerIgnoresField(divs, "GetBranchProtection", name)
}

// ensureIgnoredBranchProtectionFields lists explicitly desired fields whose
// value the backend registers as DivergenceIgnore and which differ from cur.
// Such a field can never converge: every Ensure would see a mismatch, issue
// Update, and report EnsureUpdated while the backend keeps dropping it
// (issue #263). Matches on an ignored field still converge as unchanged
// (e.g. a zero-valued desire the backend already reports as zero).
func ensureIgnoredBranchProtectionFields(cur *model.BranchProtection, opts provider.CreateBranchProtectionOptions, divs []provider.Divergence) []string {
	if len(divs) == 0 {
		return nil
	}
	fields := []struct {
		name    string
		differs bool
	}{
		{"RequiredApprovingReviews", cur.RequiredApprovingReviews != opts.RequiredApprovingReviews},
		{"RequiredStatusChecks", cur.RequiredStatusChecks != effectiveRequiredStatusChecks(opts)},
		{"AllowForcePushes", cur.AllowForcePushes != opts.AllowForcePushes},
		{"AllowDeletions", cur.AllowDeletions != opts.AllowDeletions},
		{"Contexts", len(opts.Contexts) > 0 && !branchProtectionContextsMatch(cur.Contexts, opts.Contexts)},
		{"RequireCodeOwnerReviews", opts.RequireCodeOwnerReviews != nil && !boolPtrEqual(cur.RequireCodeOwnerReviews, opts.RequireCodeOwnerReviews)},
		{"EnforceAdmins", opts.EnforceAdmins != nil && !boolPtrEqual(cur.EnforceAdmins, opts.EnforceAdmins)},
	}
	var out []string
	for _, f := range fields {
		if f.differs && branchProtectionFieldIgnored(divs, f.name) {
			out = append(out, f.name)
		}
	}
	return out
}

// ensureWebhookSecret is the provider.EnsureSecretAlwaysUpdate convergence path for
// a hook that already matches URL + events: patch the secret in place via
// provider.WebhookConfigManager (keeps the platform ID, one API round-trip). A
// manager without the config surface is an error — silently keeping a
// possibly-stale secret would defeat the mode.
func ensureWebhookSecret(ctx context.Context, p provider.WebhookManager, opts provider.CreateWebhookOptions, hook *model.PlatformWebhook) (EnsureAction, *model.PlatformWebhook, error) {
	wcm, ok := p.(provider.WebhookConfigManager)
	if !ok {
		// 缺能力统一 provider.ErrNotImplemented（与 ensure_issue 侧惯例一致；
		// v1.0.6 修复——旧实现裸 errors.New 无哨兵链，消费方无法分类「缺能力
		// 勿重试」与传输错误）。
		return "", nil, oekiterrors.Wrap(provider.ErrNotImplemented, "EnsureSecretAlwaysUpdate requires WebhookConfigManager")
	}
	secret := opts.Secret
	out, err := wcm.UpdateWebhook(ctx, opts.Owner, opts.Repo, hook.ID, provider.UpdateWebhookOptions{Secret: &secret})
	if err != nil {
		if provider.IsConflict(err) {
			return OutcomeConflict, hook, err
		}
		return "", nil, err
	}
	return EnsureUpdated, out, nil
}

// EnsureBranchProtection converges the branch protection rule for
// opts.BranchName onto opts, creating, updating, or leaving it untouched
// as required, and returns the resulting rule plus the action taken.
// It targets the provider.BranchProtectionManager directly so it works with any
// provider.Provider (type-assert it at the call site) or test double.
// 契约防御：Get 违约返回 (nil, nil)（iface 契约禁止）时视为缺席走 Create
// 而非 Update——见 iface_branch_protection.go Get 的契约注释。
//
// 三扩展字段(issue #171)的语义升级:Contexts / RequireCodeOwnerReviews /
// EnforceAdmins 为「显式才生效」——未指定(nil/空)不参与漂移判定,也不
// 进 Update 请求(保值,防 GitHub 全量替换语义复位);显式给出的字段按
// 显式值收敛。Contexts 非空蕴含启用 required status checks、Contexts
// 按集合比较(issue #264)。后端 divergence 台账登记为 DivergenceIgnore
// 的核心字段若期望值异于存量则 fail loud(绝不每次 Update 报
// EnsureUpdated,issue #263);期望值与存量一致时仍按 unchanged 收敛。
func EnsureBranchProtection(ctx context.Context, bpm provider.BranchProtectionManager, owner, repo string, opts provider.CreateBranchProtectionOptions) (EnsureAction, *model.BranchProtection, error) {
	cur, err := bpm.GetBranchProtection(ctx, owner, repo, opts.BranchName)
	if err == nil && cur != nil {
		if bad := ensureUnconvergedFields(cur, opts); len(bad) > 0 {
			return "", nil, oekiterrors.Newf(
				"EnsureBranchProtection cannot converge %s: value-typed create options cannot express \"omitted\"; use UpdateBranchProtection directly",
				strings.Join(bad, ", "))
		}
		if bad := ensureIgnoredBranchProtectionFields(cur, opts, branchProtectionDivergences(bpm)); len(bad) > 0 {
			return "", nil, oekiterrors.Newf(
				"EnsureBranchProtection cannot converge %s: the backend's divergence ledger registers the field as ignored (DivergenceIgnore); use UpdateBranchProtection directly or drop the unsupported field",
				strings.Join(bad, ", "))
		}
		if branchProtectionMatches(cur, opts) {
			return EnsureUnchanged, cur, nil
		}
		out, err := bpm.UpdateBranchProtection(ctx, owner, repo, opts.BranchName, branchProtectionUpdateOpts(opts))
		if err != nil {
			if provider.IsConflict(err) {
				return OutcomeConflict, cur, err
			}
			return "", nil, err
		}
		return EnsureUpdated, out, nil
	}
	if err != nil && !provider.IsNotFound(err) {
		return "", nil, err
	}
	// 缺席：provider.IsNotFound，或违约的 (nil, nil)——统一 Create。
	out, err := bpm.CreateBranchProtection(ctx, owner, repo, opts)
	if err != nil {
		if provider.IsConflict(err) {
			return OutcomeConflict, nil, err
		}
		return "", nil, err
	}
	return EnsureCreated, out, nil
}

// EnsureDeployKey converges the repository's deploy key titled
// opts.Title onto opts, creating, replacing, or leaving it untouched as
// required, and returns the resulting key plus the action taken.
//
// Existing keys are matched by title; a title collision with different
// key material or read-only flag replaces the key (the manager interface
// has no update: delete + re-add), which changes its platform ID.
func EnsureDeployKey(ctx context.Context, dkm provider.DeploymentKeyManager, owner, repo string, opts provider.AddDeployKeyOptions) (EnsureAction, *model.DeployKey, error) {
	existing, err := dkm.ListDeployKeys(ctx, owner, repo)
	if err != nil {
		return "", nil, err
	}
	for _, k := range existing {
		if k == nil || k.Title != opts.Title {
			continue
		}
		if k.Key == opts.Key && k.ReadOnly == opts.ReadOnly {
			return EnsureUnchanged, k, nil
		}
		if err := dkm.DeleteDeployKey(ctx, owner, repo, k.ID); err != nil {
			if provider.IsConflict(err) {
				return OutcomeConflict, k, err
			}
			return "", nil, err
		}
		out, err := dkm.AddDeployKey(ctx, owner, repo, opts)
		if err != nil {
			if provider.IsConflict(err) {
				return OutcomeConflict, k, err
			}
			return "", nil, err
		}
		return EnsureUpdated, out, nil
	}
	out, err := dkm.AddDeployKey(ctx, owner, repo, opts)
	if err != nil {
		if provider.IsConflict(err) {
			return OutcomeConflict, nil, err
		}
		return "", nil, err
	}
	return EnsureCreated, out, nil
}
