package giteafamily

import (
	"context"
	"time"

	"github.com/yi-nology/go-git-platform/adapter/internal/backendutil"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// --- releases ---

// FamilyTag is the slice of the family's tag object the engine consumes.
type FamilyTag struct {
	Name      string
	CommitSHA string
}

// FamilyRelease is the slice of the family's release object the engine
// consumes.
type FamilyRelease struct {
	ID           int64
	TagName      string
	Title        string
	Note         string
	URL          string
	IsDraft      bool
	IsPrerelease bool
	CreatedAt    time.Time
	PublishedAt  time.Time
}

// FamilyCreateReleaseOption mirrors the family's release create body.
type FamilyCreateReleaseOption struct {
	TagName      string
	Target       string
	Title        string
	Note         string
	IsDraft      bool
	IsPrerelease bool
}

// FamilyEditReleaseOption mirrors the family's release edit body (draft and
// prerelease are pointers so nil passes through untouched).
type FamilyEditReleaseOption struct {
	TagName      string
	Title        string
	Note         string
	IsDraft      *bool
	IsPrerelease *bool
}

// ReleasePort is the release + tag + archive endpoint of the family SDK
// surface. format is the provider's archive vocabulary ("zip" or anything
// else for tar.gz); the adapters map it onto the SDK's ArchiveType.
type ReleasePort interface {
	ListRepoTags(ctx context.Context, owner, repo string, opt ListOptions) ([]*FamilyTag, error)
	ListReleases(ctx context.Context, owner, repo string, opt ListOptions) ([]*FamilyRelease, error)
	CreateRelease(ctx context.Context, owner, repo string, opt FamilyCreateReleaseOption) (*FamilyRelease, error)
	GetReleaseByTag(ctx context.Context, owner, repo, tag string) (*FamilyRelease, error)
	EditRelease(ctx context.Context, owner, repo string, id int64, opt FamilyEditReleaseOption) (*FamilyRelease, error)
	DeleteReleaseByTag(ctx context.Context, owner, repo, tag string) error
	GetArchive(ctx context.Context, owner, repo, ref, format string) ([]byte, error)
}

// ListTags lists every tag (the provider surface carries no pagination
// parameters; the engine walks the endpoint).
func ListTags(ctx context.Context, f Family, c ReleasePort, owner, repo string) ([]*model.TagInfo, error) {
	tags, err := backendutil.AllPages(func(page int) ([]*FamilyTag, error) {
		return c.ListRepoTags(ctx, owner, repo, ListOptions{Page: page, PageSize: f.PageSize})
	})
	if err != nil {
		return nil, provider.Wrap(f.Platform, "ListTags", err)
	}
	result := make([]*model.TagInfo, 0, len(tags))
	for _, t := range tags {
		result = append(result, &model.TagInfo{Name: t.Name, Commit: t.CommitSHA})
	}
	return result, nil
}

// ListReleases lists every release (the provider surface carries no
// pagination parameters; the engine walks the endpoint).
func ListReleases(ctx context.Context, f Family, c ReleasePort, owner, repo string) ([]*model.ReleaseInfo, error) {
	releases, err := backendutil.AllPages(func(page int) ([]*FamilyRelease, error) {
		return c.ListReleases(ctx, owner, repo, ListOptions{Page: page, PageSize: f.PageSize})
	})
	if err != nil {
		return nil, provider.Wrap(f.Platform, "ListReleases", err)
	}
	result := make([]*model.ReleaseInfo, 0, len(releases))
	for _, r := range releases {
		result = append(result, convertRelease(r))
	}
	return result, nil
}

// CreateRelease creates a release. The family's CreateReleaseOption.Target
// always serializes (target_commitish carries no omitempty), so a
// Target-less create sends an empty string, which the server treats as
// unchanged (the default branch).
func CreateRelease(ctx context.Context, f Family, c ReleasePort, owner, repo string, opts provider.CreateReleaseOptions) (*model.ReleaseInfo, error) {
	r, err := c.CreateRelease(ctx, owner, repo, FamilyCreateReleaseOption{
		TagName:      opts.TagName,
		Target:       opts.Target,
		Title:        opts.Title,
		Note:         opts.Body,
		IsDraft:      opts.Draft,
		IsPrerelease: opts.Prerelease,
	})
	if err != nil {
		return nil, provider.Wrap(f.Platform, "CreateRelease", err)
	}
	return convertRelease(r), nil
}

// GetReleaseByTag fetches one release addressed by its tag (the family
// exposes a dedicated tag-addressed endpoint).
func GetReleaseByTag(ctx context.Context, f Family, c ReleasePort, owner, repo, tag string) (*model.ReleaseInfo, error) {
	r, err := c.GetReleaseByTag(ctx, owner, repo, tag)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "GetReleaseByTag", err)
	}
	return convertRelease(r), nil
}

// UpdateRelease edits a release addressed by tag. The edit endpoint is
// id-addressed, so the tag is resolved through the by-tag endpoint first
// (exact lookup, no list window). The family's EditReleaseOption name/note
// fields are plain strings that would clobber the release when sent empty,
// so the current values from the resolution fetch backfill every option the
// caller left nil; draft/prerelease are pointers that pass through.
func UpdateRelease(ctx context.Context, f Family, c ReleasePort, owner, repo, tag string, opts provider.UpdateReleaseOptions) (*model.ReleaseInfo, error) {
	cur, err := c.GetReleaseByTag(ctx, owner, repo, tag)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "UpdateRelease", err)
	}
	title, note := cur.Title, cur.Note
	if opts.Name != nil {
		title = *opts.Name
	}
	if opts.Body != nil {
		note = *opts.Body
	}
	r, err := c.EditRelease(ctx, owner, repo, cur.ID, FamilyEditReleaseOption{
		TagName:      tag,
		Title:        title,
		Note:         note,
		IsDraft:      opts.Draft,
		IsPrerelease: opts.Prerelease,
	})
	if err != nil {
		return nil, provider.Wrap(f.Platform, "UpdateRelease", err)
	}
	return convertRelease(r), nil
}

// DeleteRelease removes a release via the tag-addressed delete (the family's
// server keeps the tag).
func DeleteRelease(ctx context.Context, f Family, c ReleasePort, owner, repo, tag string) error {
	if err := c.DeleteReleaseByTag(ctx, owner, repo, tag); err != nil {
		return provider.Wrap(f.Platform, "DeleteRelease", err)
	}
	return nil
}

// GetArchive downloads a repository archive at ref in the requested canonical
// format ("zip" or "tar.gz"; issue #238). Unknown values are rejected before
// the wire with ErrInvalidInput; the ports receive the canonical spelling and
// map it onto the family SDK's archive kind.
func GetArchive(ctx context.Context, f Family, c ReleasePort, owner, repo, ref, format string) ([]byte, error) {
	canonical, ok := backendutil.NormalizeArchiveFormat(format)
	if !ok {
		return nil, provider.Wrapf(f.Platform, "GetArchive",
			"unsupported archive format %q (want zip or tar.gz): %w", format, provider.ErrInvalidInput)
	}
	data, err := c.GetArchive(ctx, owner, repo, ref, canonical)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "GetArchive", err)
	}
	return data, nil
}

// convertRelease maps a family release to the provider shape.
func convertRelease(r *FamilyRelease) *model.ReleaseInfo {
	if r == nil {
		return nil
	}
	return &model.ReleaseInfo{
		ID:          r.ID,
		TagName:     r.TagName,
		Title:       r.Title,
		Body:        r.Note,
		URL:         r.URL,
		Draft:       r.IsDraft,
		Prerelease:  r.IsPrerelease,
		CreatedAt:   r.CreatedAt,
		PublishedAt: r.PublishedAt,
	}
}

// --- reactions ---

// FamilyReaction is the slice of the family's reaction object the engine
// consumes. The family has no reaction IDs: DeleteIssueReaction takes the
// reaction content string, so Reaction (the emoji) doubles as the delete
// key while UserID addresses the reaction for removal lookups.
type FamilyReaction struct {
	UserID   int64
	Username string
	Reaction string
}

// ReactionPort is the reaction endpoint of the family SDK surface.
// ListIssueReactions returns the FULL list (gitea walks pages internally;
// forgejo's endpoint is served unpaginated) — the port's contract is
// "all reactions", the pagination detail stays in the adapter.
type ReactionPort interface {
	ListIssueReactions(ctx context.Context, owner, repo string, index int64) ([]*FamilyReaction, error)
	PostIssueReaction(ctx context.Context, owner, repo string, index int64, emoji string) (*FamilyReaction, error)
	DeleteIssueReaction(ctx context.Context, owner, repo string, index int64, content string) error
	GetIssueCommentReactions(ctx context.Context, owner, repo string, commentID int64) ([]*FamilyReaction, error)
	PostIssueCommentReaction(ctx context.Context, owner, repo string, commentID int64, emoji string) (*FamilyReaction, error)
	DeleteIssueCommentReaction(ctx context.Context, owner, repo string, commentID int64, content string) error
}

// ListIssueReactions lists every reaction on an issue.
func ListIssueReactions(ctx context.Context, f Family, c ReactionPort, owner, repo, number string) ([]*model.Reaction, error) {
	n, err := backendutil.ParseIssueNumber64(f.Platform, "ListIssueReactions", number)
	if err != nil {
		return nil, err
	}
	reactions, err := c.ListIssueReactions(ctx, owner, repo, n)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "ListIssueReactions", err)
	}
	return convertReactions(reactions), nil
}

// AddIssueReaction adds an emoji reaction to an issue.
func AddIssueReaction(ctx context.Context, f Family, c ReactionPort, owner, repo, number, emoji string) (*model.Reaction, error) {
	n, err := backendutil.ParseIssueNumber64(f.Platform, "AddIssueReaction", number)
	if err != nil {
		return nil, err
	}
	r, err := c.PostIssueReaction(ctx, owner, repo, n, emoji)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "AddIssueReaction", err)
	}
	return convertReaction(r), nil
}

// RemoveIssueReaction removes a reaction.
//
// KNOWN N+1 COST: the family's reactions have no IDs — reactionID is the
// reacting user's UserID (set in convertReaction) and
// DeleteIssueReaction only accepts the reaction content string, so the full
// list is scanned for the matching user's reaction first. An O(reactions)
// scan per call; unavoidable given the family's API design.
func RemoveIssueReaction(ctx context.Context, f Family, c ReactionPort, owner, repo, number string, reactionID int64) error {
	n, err := backendutil.ParseIssueNumber64(f.Platform, "RemoveIssueReaction", number)
	if err != nil {
		return err
	}
	reactions, err := c.ListIssueReactions(ctx, owner, repo, n)
	if err != nil {
		return provider.Wrap(f.Platform, "RemoveIssueReaction", err)
	}
	for _, r := range reactions {
		if r.UserID == reactionID {
			return provider.Wrap(f.Platform, "RemoveIssueReaction", c.DeleteIssueReaction(ctx, owner, repo, n, r.Reaction))
		}
	}
	return provider.Wrapf(f.Platform, "RemoveIssueReaction", "%w: reaction %d not found", provider.ErrNotFound, reactionID)
}

// ListCRReactions lists every reaction on a change request. The family has
// no dedicated PR-level reaction API because it needs none: a PR IS an issue
// sharing the same index (the family's own CR surface relies on this —
// ListCRComments walks the issue-comment endpoint), so PR-level reactions
// are the issue reactions of that index — the same delegation the GitHub
// backend makes (issue #57: 实装 instead of a sentinel-less stub).
func ListCRReactions(ctx context.Context, f Family, c ReactionPort, owner, repo, number string) ([]*model.Reaction, error) {
	n, err := backendutil.ParseIssueNumber64(f.Platform, "ListCRReactions", number)
	if err != nil {
		return nil, err
	}
	reactions, err := c.ListIssueReactions(ctx, owner, repo, n)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "ListCRReactions", err)
	}
	return convertReactions(reactions), nil
}

// ListIssueCommentReactions lists every reaction on an issue comment.
func ListIssueCommentReactions(ctx context.Context, f Family, c ReactionPort, owner, repo string, commentID int64) ([]*model.Reaction, error) {
	reactions, err := c.GetIssueCommentReactions(ctx, owner, repo, commentID)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "ListIssueCommentReactions", err)
	}
	return convertReactions(reactions), nil
}

// AddIssueCommentReaction adds an emoji reaction to an issue comment.
func AddIssueCommentReaction(ctx context.Context, f Family, c ReactionPort, owner, repo string, commentID int64, emoji string) (*model.Reaction, error) {
	r, err := c.PostIssueCommentReaction(ctx, owner, repo, commentID, emoji)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "AddIssueCommentReaction", err)
	}
	return convertReaction(r), nil
}

// RemoveIssueCommentReaction removes a comment reaction (same N+1 scan as
// RemoveIssueReaction: the ID is the reacting user's UserID).
func RemoveIssueCommentReaction(ctx context.Context, f Family, c ReactionPort, owner, repo string, commentID, reactionID int64) error {
	reactions, err := c.GetIssueCommentReactions(ctx, owner, repo, commentID)
	if err != nil {
		return provider.Wrap(f.Platform, "RemoveIssueCommentReaction", err)
	}
	for _, r := range reactions {
		if r.UserID == reactionID {
			return provider.Wrap(f.Platform, "RemoveIssueCommentReaction", c.DeleteIssueCommentReaction(ctx, owner, repo, commentID, r.Reaction))
		}
	}
	return provider.Wrapf(f.Platform, "RemoveIssueCommentReaction", "%w: reaction %d not found", provider.ErrNotFound, reactionID)
}

// ListCRCommentReactions lists every reaction on a change-request comment.
// The family's CR comments ARE issue comments (ListCRComments walks the
// issue-comment endpoint), so the comment ID is an issue-comment ID and the
// issue-comment reaction endpoints address it directly (issue #57 实装;
// the (nil, nil) silent-empty form was indistinguishable from "no reactions").
func ListCRCommentReactions(ctx context.Context, f Family, c ReactionPort, owner, repo string, commentID int64) ([]*model.Reaction, error) {
	reactions, err := c.GetIssueCommentReactions(ctx, owner, repo, commentID)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "ListCRCommentReactions", err)
	}
	return convertReactions(reactions), nil
}

// AddCRCommentReaction adds an emoji reaction to a change-request comment
// (an issue comment, see ListCRCommentReactions).
func AddCRCommentReaction(ctx context.Context, f Family, c ReactionPort, owner, repo string, commentID int64, emoji string) (*model.Reaction, error) {
	r, err := c.PostIssueCommentReaction(ctx, owner, repo, commentID, emoji)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "AddCRCommentReaction", err)
	}
	return convertReaction(r), nil
}

// RemoveCRCommentReaction removes a change-request comment reaction (same
// N+1 scan as RemoveIssueCommentReaction: the ID is the reacting user's
// UserID).
func RemoveCRCommentReaction(ctx context.Context, f Family, c ReactionPort, owner, repo string, commentID, reactionID int64) error {
	reactions, err := c.GetIssueCommentReactions(ctx, owner, repo, commentID)
	if err != nil {
		return provider.Wrap(f.Platform, "RemoveCRCommentReaction", err)
	}
	for _, r := range reactions {
		if r.UserID == reactionID {
			return provider.Wrap(f.Platform, "RemoveCRCommentReaction", c.DeleteIssueCommentReaction(ctx, owner, repo, commentID, r.Reaction))
		}
	}
	return provider.Wrapf(f.Platform, "RemoveCRCommentReaction", "%w: reaction %d not found", provider.ErrNotFound, reactionID)
}

func convertReactions(in []*FamilyReaction) []*model.Reaction {
	out := make([]*model.Reaction, 0, len(in))
	for _, r := range in {
		out = append(out, convertReaction(r))
	}
	return out
}

func convertReaction(r *FamilyReaction) *model.Reaction {
	if r == nil {
		return nil
	}
	out := &model.Reaction{Emoji: r.Reaction, ID: r.UserID}
	if r.UserID != 0 || r.Username != "" {
		out.User = &model.CRUser{ID: r.UserID, Username: r.Username}
	}
	return out
}

// --- branch protection ---

// FamilyBranchProtection is the slice of the family's branch-protection
// object the engine consumes.
type FamilyBranchProtection struct {
	BranchName        string
	RequiredApprovals int64
	EnableStatusCheck bool
	// ForcePushes is the family wire's force-push toggle — mapped only when
	// the family SDK actually models it (gitea: enable_force_push; forgejo's
	// SDK has no such field and its port leaves the read at false, registered
	// DivergenceIgnore).
	ForcePushes bool
	// EnableDeletion is the family wire's allow-deletion toggle — gitea.dev/sdk
	// v1.6.0 models it (enable_deletion, issue #236); forgejo's SDK has no such
	// field and its port leaves the read at false (registered DivergenceIgnore).
	EnableDeletion bool
	// 2026-12-06 扩展批次: 以下字段两家族 SDK 都有真实 wire 面(Gitea 与
	// Forgejo 的 branch_protection 模型), 直通映射; EnforceAdmins 只有
	// gitea SDK 有 block_admin_merge_override, forgejo 置 nil(登记 ignore).
	RuleName                string
	EnablePush              bool
	EnablePushWhitelist     bool
	PushWhitelistUsernames  []string
	PushWhitelistTeams      []string
	PushWhitelistDeployKeys bool
	StatusCheckContexts     []string
	RequireSignedCommits    bool
	ProtectedFilePatterns   string
	EnforceAdmins           *bool
	Created                 time.Time
	Updated                 time.Time
}

// FamilyCreateBranchProtectionOption mirrors the family's protection create
// body.
type FamilyCreateBranchProtectionOption struct {
	BranchName              string
	RuleName                string
	RequiredApprovals       int64
	EnableStatusCheck       bool
	StatusCheckContexts     []string
	ForcePushes             bool
	EnableDeletion          bool
	EnablePush              bool
	EnablePushWhitelist     bool
	PushWhitelistUsernames  []string
	PushWhitelistTeams      []string
	PushWhitelistDeployKeys bool
	RequireSignedCommits    bool
	ProtectedFilePatterns   string
	EnforceAdmins           *bool
}

// FamilyEditBranchProtectionOption mirrors the family's protection edit body
// (nil fields pass through untouched).
type FamilyEditBranchProtectionOption struct {
	RequiredApprovals *int64
	EnableStatusCheck *bool
	ForcePushes       *bool
	EnableDeletion    *bool
	// 名单 nil = 不动(平台把 JSON null 视为不变); 显式空切片 = 清空。
	StatusCheckContexts     []string
	EnablePush              *bool
	EnablePushWhitelist     *bool
	PushWhitelistUsernames  []string
	PushWhitelistTeams      []string
	PushWhitelistDeployKeys *bool
	RequireSignedCommits    *bool
	ProtectedFilePatterns   *string
	EnforceAdmins           *bool
}

// BranchProtectionPort is the branch-protection endpoint of the family SDK
// surface.
type BranchProtectionPort interface {
	ListBranchProtections(ctx context.Context, owner, repo string, opt ListOptions) ([]*FamilyBranchProtection, error)
	GetBranchProtection(ctx context.Context, owner, repo, branch string) (*FamilyBranchProtection, error)
	CreateBranchProtection(ctx context.Context, owner, repo string, opt FamilyCreateBranchProtectionOption) (*FamilyBranchProtection, error)
	EditBranchProtection(ctx context.Context, owner, repo, branch string, opt FamilyEditBranchProtectionOption) (*FamilyBranchProtection, error)
	DeleteBranchProtection(ctx context.Context, owner, repo, branch string) error
}

// ListBranchProtections lists every protection rule (the provider surface
// carries no pagination parameters; the engine walks the endpoint).
func ListBranchProtections(ctx context.Context, f Family, c BranchProtectionPort, owner, repo string) ([]*model.BranchProtection, error) {
	bps, err := backendutil.AllPages(func(page int) ([]*FamilyBranchProtection, error) {
		return c.ListBranchProtections(ctx, owner, repo, ListOptions{Page: page, PageSize: f.PageSize})
	})
	if err != nil {
		return nil, provider.Wrap(f.Platform, "ListBranchProtections", err)
	}
	result := make([]*model.BranchProtection, 0, len(bps))
	for _, bp := range bps {
		result = append(result, convertBranchProtection(bp))
	}
	return result, nil
}

// GetBranchProtection fetches one protection rule by branch name.
func GetBranchProtection(ctx context.Context, f Family, c BranchProtectionPort, owner, repo, branch string) (*model.BranchProtection, error) {
	bp, err := c.GetBranchProtection(ctx, owner, repo, branch)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "GetBranchProtection", err)
	}
	return convertBranchProtection(bp), nil
}

// CreateBranchProtection creates a protection rule.
//
// 映射语义（issue #130 推翻 #93 的反号替身）：AllowForcePushes 只映射到
// 家族 wire 的 force-push 开关（gitea 的 enable_force_push；forgejo 的
// SDK 无该字段，由各自 port 决定映射或忽略——引擎不分支平台名）；
// AllowDeletions 映射到家族 wire 的 enable_deletion——gitea.dev/sdk
// v1.6.0 建模了该字段（issue #236，逐端口的映射由各自 port 决定：gitea
// 落到 enable_deletion，forgejo SDK 无该字段保持 Ignore）。绝不再拿语义
// 无关的开关当替身——#93 把 AllowDeletions 反号写进
// BlockOnRejectedReviews（评审驳回阻塞合并），Create(AllowDeletions=false)
// 会静默打开一个调用意图之外的保护特性。
func CreateBranchProtection(ctx context.Context, f Family, c BranchProtectionPort, owner, repo string, opts provider.CreateBranchProtectionOptions) (*model.BranchProtection, error) {
	// Contexts 非空蕴含启用 required status checks（与统一契约一致）：
	// 平台在 EnableStatusCheck=false 时忽略 contexts，必须一并置位。
	enableChecks := opts.RequiredStatusChecks || len(opts.Contexts) > 0
	bp, err := c.CreateBranchProtection(ctx, owner, repo, FamilyCreateBranchProtectionOption{
		BranchName:              opts.BranchName,
		RuleName:                opts.RuleName,
		RequiredApprovals:       int64(opts.RequiredApprovingReviews),
		EnableStatusCheck:       enableChecks,
		StatusCheckContexts:     cloneStrings(opts.Contexts),
		ForcePushes:             opts.AllowForcePushes,
		EnableDeletion:          opts.AllowDeletions,
		EnablePush:              opts.EnablePush,
		EnablePushWhitelist:     opts.EnablePushWhitelist,
		PushWhitelistUsernames:  cloneStrings(opts.PushWhitelistUsernames),
		PushWhitelistTeams:      cloneStrings(opts.PushWhitelistTeams),
		PushWhitelistDeployKeys: opts.PushWhitelistDeployKeys,
		RequireSignedCommits:    opts.RequireSignedCommits,
		ProtectedFilePatterns:   opts.ProtectedFilePatterns,
		EnforceAdmins:           opts.EnforceAdmins,
	})
	if err != nil {
		return nil, provider.Wrap(f.Platform, "CreateBranchProtection", err)
	}
	return convertBranchProtection(bp), nil
}

// UpdateBranchProtection edits a protection rule; nil option fields pass
// through untouched. AllowForcePushes maps onto the family wire's
// force-push toggle where the SDK models it (issue #130) and AllowDeletions
// onto enable_deletion where the SDK models it (issue #236); per-port
// unsupported faces stay ledger-registered ignores, never substituted onto
// an unrelated switch.
func UpdateBranchProtection(ctx context.Context, f Family, c BranchProtectionPort, owner, repo, branch string, opts provider.UpdateBranchProtectionOptions) (*model.BranchProtection, error) {
	edit := FamilyEditBranchProtectionOption{}
	if opts.RequiredApprovingReviews != nil {
		v := int64(*opts.RequiredApprovingReviews)
		edit.RequiredApprovals = &v
	}
	if opts.RequiredStatusChecks != nil {
		edit.EnableStatusCheck = opts.RequiredStatusChecks
	}
	if opts.AllowForcePushes != nil {
		edit.ForcePushes = opts.AllowForcePushes
	}
	if opts.AllowDeletions != nil {
		edit.EnableDeletion = opts.AllowDeletions
	}
	// contexts 非空同样蕴含启用 checks（与 Create 一致）；空切片 = 清空
	// 但保持 checks 启用（统一契约语义），nil = 不动。
	if opts.Contexts != nil {
		edit.StatusCheckContexts = cloneStrings(*opts.Contexts)
		if len(edit.StatusCheckContexts) > 0 {
			on := true
			edit.EnableStatusCheck = &on
		}
	}
	edit.EnablePush = opts.EnablePush
	edit.EnablePushWhitelist = opts.EnablePushWhitelist
	edit.PushWhitelistUsernames = opts.PushWhitelistUsernames
	edit.PushWhitelistTeams = opts.PushWhitelistTeams
	edit.PushWhitelistDeployKeys = opts.PushWhitelistDeployKeys
	edit.RequireSignedCommits = opts.RequireSignedCommits
	edit.ProtectedFilePatterns = opts.ProtectedFilePatterns
	edit.EnforceAdmins = opts.EnforceAdmins
	bp, err := c.EditBranchProtection(ctx, owner, repo, branch, edit)
	if err != nil {
		return nil, provider.Wrap(f.Platform, "UpdateBranchProtection", err)
	}
	return convertBranchProtection(bp), nil
}

// DeleteBranchProtection removes a protection rule.
func DeleteBranchProtection(ctx context.Context, f Family, c BranchProtectionPort, owner, repo, branch string) error {
	if err := c.DeleteBranchProtection(ctx, owner, repo, branch); err != nil {
		return provider.Wrap(f.Platform, "DeleteBranchProtection", err)
	}
	return nil
}

// convertBranchProtection maps a family protection rule to the provider
// shape. AllowForcePushes reads from the wire's force-push toggle and
// AllowDeletions from the wire's allow-deletion toggle (both gitea-only —
// forgejo's port leaves them false; fabricating either from an unrelated
// switch was exactly the #130 defect).
func convertBranchProtection(bp *FamilyBranchProtection) *model.BranchProtection {
	return &model.BranchProtection{
		BranchName:               bp.BranchName,
		RuleName:                 bp.RuleName,
		RequiredApprovingReviews: int(bp.RequiredApprovals),
		RequiredStatusChecks:     bp.EnableStatusCheck,
		AllowForcePushes:         bp.ForcePushes,
		AllowDeletions:           bp.EnableDeletion,
		EnablePush:               bp.EnablePush,
		EnablePushWhitelist:      bp.EnablePushWhitelist,
		PushWhitelistUsernames:   cloneStrings(bp.PushWhitelistUsernames),
		PushWhitelistTeams:       cloneStrings(bp.PushWhitelistTeams),
		PushWhitelistDeployKeys:  bp.PushWhitelistDeployKeys,
		Contexts:                 cloneStrings(bp.StatusCheckContexts),
		RequireSignedCommits:     bp.RequireSignedCommits,
		ProtectedFilePatterns:    bp.ProtectedFilePatterns,
		EnforceAdmins:            bp.EnforceAdmins,
		CreatedAt:                bp.Created,
		UpdatedAt:                bp.Updated,
	}
}

// cloneStrings 复制切片（nil 保持 nil，空切片保持非 nil），避免把端口层
// 的缓冲区泄露给调用方。
func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	// make+copy 而非 append(nil,...): 空但非 nil 的输入必须保持非 nil,
	// 否则 update 的「显式清空」会被序列化成 null(=不动), 语义静默丢失。
	out := make([]string, len(in))
	copy(out, in)
	return out
}
