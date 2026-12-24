package provider

import (
	"slices"

	oekiterrors "github.com/oekit/pkg/errors"
)

// Operation 是操作级能力的封闭枚举（2B spec）：只增不改，值即契约。
// 粒度案例：仓库级 vs 全局通知、单 webhook get/update——CapabilitySet
// 的 manager 级 bool 表达不了的层。
type Operation string

const (
	OpListRepoNotifications   Operation = "list_repo_notifications"
	OpListGlobalNotifications Operation = "list_global_notifications"
	OpUpdateGlobalInbox       Operation = "update_global_inbox"
	OpGetSingleWebhook        Operation = "get_single_webhook"
	OpUpdateSingleWebhook     Operation = "update_single_webhook"

	// 2026-12-06 扩展批次（P2）：覆盖各后端台账里**整方法级 stub**
	// （DivergenceStub 且 Field 为空）的全部方法，使操作级预检与平台
	// 台账同源。字段级 stub（如 UpdateIssue/UpdateCR 的 patch 字段）
	// 不提升为操作——它们只有部分字段不可用，整 op 仍是 Supported，
	// 字段细节继续走 IsStub/台账。
	OpAddCRCommentReaction       Operation = "add_cr_comment_reaction"
	OpAddIssueCommentReaction    Operation = "add_issue_comment_reaction"
	OpDismissReview              Operation = "dismiss_review"
	OpGetBranchProtection        Operation = "get_branch_protection"
	OpGetReleaseArchive          Operation = "get_release_archive"
	OpListBranchProtections      Operation = "list_branch_protections"
	OpListContributors           Operation = "list_contributors"
	OpListCRCommentReactions     Operation = "list_cr_comment_reactions"
	OpListForks                  Operation = "list_forks"
	OpListIssueCommentReactions  Operation = "list_issue_comment_reactions"
	OpListStargazers             Operation = "list_stargazers"
	OpMarkNotificationRead       Operation = "mark_notification_read"
	OpMarkRepoNotificationsRead  Operation = "mark_repo_notifications_read"
	OpRemoveCRCommentReaction    Operation = "remove_cr_comment_reaction"
	OpRemoveIssueCommentReaction Operation = "remove_issue_comment_reaction"
	OpUpdateCRLabels             Operation = "update_cr_labels"
)

// OperationSupport 是操作级三态（2B）：平台轴与凭据轴分开表示。
//
// Supported 的语义边界（评审 2026-12-06 P2）：它表示**平台面支持且未
// 声明凭据限制**，不是「当前 token 一定有权限」的承诺。凭据权限只有实现
// OperationCapable 的 provider 能静态声明（CredentialDenied）；未声明的
// provider 在真实调用收到 403 时按 ErrForbidden 处理，消费方不得把
// Supported 当作授权判定。
type OperationSupport uint8

const (
	Supported        OperationSupport = iota // 平台支持且未声明凭据限制
	Unsupported                              // 平台不支持——调用必得 ErrNotImplemented
	CredentialDenied                         // 平台支持但当前凭据无权限
)

// OperationCapable 是可选能力接口（规则二：新面走可选接口）：实现方可
// 覆盖派生（典型：凭据轴声明）。未实现的 provider 走 DeriveOperationSupport。
type OperationCapable interface {
	OperationSupport(op Operation) OperationSupport
}

// opRequirement 把种子操作映射到两个单一真源：门接口（iface 断言）与
// 台账 method（Capability 感知查 stub）。表只增不改。
type opRequirement struct {
	capability string              // Divergence.Capability 字面（如 "NotificationManager"）
	method     string              // Divergence.Method 字面（如 "ListNotifications"）
	iface      func(Provider) bool // 门接口断言
}

var opRequirements = map[Operation]opRequirement{
	OpListRepoNotifications: {capability: "NotificationManager", method: "ListRepoNotifications",
		iface: func(p Provider) bool { _, ok := p.(NotificationManager); return ok }},
	OpListGlobalNotifications: {capability: "NotificationManager", method: "ListNotifications",
		iface: func(p Provider) bool { _, ok := p.(NotificationManager); return ok }},
	OpUpdateGlobalInbox: {capability: "NotificationManager", method: "MarkNotificationsRead",
		iface: func(p Provider) bool { _, ok := p.(NotificationManager); return ok }},
	OpGetSingleWebhook: {capability: "WebhookConfigManager", method: "GetWebhook",
		iface: func(p Provider) bool { _, ok := p.(WebhookConfigManager); return ok }},
	OpUpdateSingleWebhook: {capability: "WebhookConfigManager", method: "UpdateWebhook",
		iface: func(p Provider) bool { _, ok := p.(WebhookConfigManager); return ok }},
	OpAddIssueCommentReaction: {capability: "ReactionManager", method: "AddIssueCommentReaction",
		iface: func(p Provider) bool { _, ok := p.(ReactionManager); return ok }},
	OpRemoveIssueCommentReaction: {capability: "ReactionManager", method: "RemoveIssueCommentReaction",
		iface: func(p Provider) bool { _, ok := p.(ReactionManager); return ok }},
	OpAddCRCommentReaction: {capability: "ReactionManager", method: "AddCRCommentReaction",
		iface: func(p Provider) bool { _, ok := p.(ReactionManager); return ok }},
	OpRemoveCRCommentReaction: {capability: "ReactionManager", method: "RemoveCRCommentReaction",
		iface: func(p Provider) bool { _, ok := p.(ReactionManager); return ok }},
	OpListIssueCommentReactions: {capability: "ReactionManager", method: "ListIssueCommentReactions",
		iface: func(p Provider) bool { _, ok := p.(ReactionManager); return ok }},
	OpListCRCommentReactions: {capability: "ReactionManager", method: "ListCRCommentReactions",
		iface: func(p Provider) bool { _, ok := p.(ReactionManager); return ok }},
	OpDismissReview: {capability: "ReviewManager", method: "DismissReview",
		iface: func(p Provider) bool { _, ok := p.(ReviewManager); return ok }},
	OpUpdateCRLabels: {capability: "ChangeRequestManager", method: "UpdateCRLabels",
		iface: func(p Provider) bool { _, ok := p.(ChangeRequestManager); return ok }},
	OpMarkNotificationRead: {capability: "NotificationManager", method: "MarkNotificationRead",
		iface: func(p Provider) bool { _, ok := p.(NotificationManager); return ok }},
	OpMarkRepoNotificationsRead: {capability: "NotificationManager", method: "MarkRepoNotificationsRead",
		iface: func(p Provider) bool { _, ok := p.(NotificationManager); return ok }},
	OpListBranchProtections: {capability: "BranchProtectionManager", method: "ListBranchProtections",
		iface: func(p Provider) bool { _, ok := p.(BranchProtectionManager); return ok }},
	OpGetBranchProtection: {capability: "BranchProtectionManager", method: "GetBranchProtection",
		iface: func(p Provider) bool { _, ok := p.(BranchProtectionManager); return ok }},
	OpListStargazers: {capability: "RepoStatsManager", method: "ListStargazers",
		iface: func(p Provider) bool { _, ok := p.(RepoStatsManager); return ok }},
	OpListForks: {capability: "RepoStatsManager", method: "ListForks",
		iface: func(p Provider) bool { _, ok := p.(RepoStatsManager); return ok }},
	OpListContributors: {capability: "RepoStatsManager", method: "ListContributors",
		iface: func(p Provider) bool { _, ok := p.(RepoStatsManager); return ok }},
	OpGetReleaseArchive: {capability: "ReleaseManager", method: "GetArchive",
		iface: func(p Provider) bool { _, ok := p.(ReleaseManager); return ok }},
}

// AllOperations 返回种子操作全集（按值升序，每次返回新切片）——消费方
// 遍历能力矩阵（下游 TestConnection 能力输出等）的权威入口，
// 单一真源 = opRequirements：SDK 按「只增不改」演进时全集自动跟随，
// 消费方勿再硬编码种子清单。全集遍历后逐 op 走 DeriveOperationSupport /
// CheckOperation。
func AllOperations() []Operation {
	ops := make([]Operation, 0, len(opRequirements))
	for op := range opRequirements {
		ops = append(ops, op)
	}
	slices.Sort(ops)
	return ops
}

// OperationForMethod returns the operation backed by the given
// (capability, method) pair. It bridges a backend's divergence ledger entry
// to the operation-level preflight surface: contract tests use it to prove
// that every method-scoped stub is representable as an operation. The table
// is one-to-one today, so at most one operation matches.
func OperationForMethod(capability, method string) (Operation, bool) {
	for op, req := range opRequirements {
		if req.capability == capability && req.method == method {
			return op, true
		}
	}
	return "", false
}

// DeriveOperationSupport 从既有单一真源推导操作级支持态（2B spec 2.2）：
// 封闭枚举校验 > OperationCapable 覆盖 > 台账 stub > 门接口缺失 > Supported。
// 未知 op 先于 OperationCapable 拒绝（issue #266）：覆盖实现按自然缺省返回
// Supported 时，拼写错误/域外 op 不得借覆盖绕过封闭枚举契约。
// 凭据轴静态派生不了——只经 OperationCapable 声明。
// 全集遍历用 AllOperations。
func DeriveOperationSupport(p Provider, op Operation) OperationSupport {
	req, known := opRequirements[op]
	if !known {
		return Unsupported // 封闭枚举：未知 op 不在契约内，保守拒绝（覆盖实现也不例外）
	}
	if oc, ok := p.(OperationCapable); ok {
		return oc.OperationSupport(op)
	}
	if IsStub(p.Divergences(), req.capability, req.method) {
		return Unsupported
	}
	if !req.iface(p) {
		return Unsupported
	}
	return Supported
}

// CheckOperation 返回 nil（可执行）/ ErrNotImplemented（平台不支持）/
// ErrPermissionDenied（凭据无权限）。未知 op 按 Unsupported 处理。
func CheckOperation(p Provider, op Operation) error {
	switch DeriveOperationSupport(p, op) {
	case Supported:
		return nil
	case CredentialDenied:
		return oekiterrors.Wrap(ErrPermissionDenied, "operation denied for this credential", "op", string(op))
	default:
		return oekiterrors.Wrap(ErrNotImplemented, "operation not supported on this platform", "op", string(op))
	}
}
