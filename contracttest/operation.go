package contracttest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// operationExpectation is one row of the operation-level expectation table:
// the provider-side requirement the suite independently recomputes, plus the
// behavior pin for stub-derived ops.
type operationExpectation struct {
	op         provider.Operation
	capability string
	method     string
	hasIface   func(provider.Provider) bool
	invoke     func(provider.Provider) error // 仅 stub 派生项用于行为钉
}

// hasIface reports whether p implements I. The generic form keeps one-line
// rows; the type assertion (target = type parameter) is legal Go and the
// assertion itself is what DeriveOperationSupport also performs.
func hasIface[I any](p provider.Provider) bool {
	_, ok := any(p).(I)
	return ok
}

// OperationSuite 钉操作级三层一致（2B spec §3.2）：台账/接口（测试侧
// 独立直查）→ CheckOperation 哨兵 → stub 派生项的行为。
// 测试侧期望值不调 DeriveOperationSupport（否则同义反复）——直接用
// provider.IsStub + 接口断言计算。
//
// 自有 httptest：418 Teapot 兜底任何真 wire 调用（stub 派生项必须在
// wire 前被 ErrNotImplemented 拦下，落网即套件红）。与 ErrorClassSuite
// 同模式（stubHandler 不能改状态码）。
func testOperationSuite(t *testing.T, h Harness) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot) // 任何真调用都该在 wire 前被 stub 拦下
	}))
	defer srv.Close()
	p := h.NewProvider(t, baseCfg(h, srv.URL))

	// 维护红线（2026-12-06 P2 扩展）：后端台账里每个整方法级 stub
	// （Field 为空）都必须能反查到一个操作。新增方法级 stub 时操作
	// 枚举必须同步扩展，否则预检面与平台台账静默漂移。
	for _, d := range p.Divergences() {
		if d.Kind != provider.DivergenceStub || d.Field != "" {
			continue
		}
		if _, ok := provider.OperationForMethod(d.Capability, d.Method); !ok {
			t.Errorf("method-scoped stub %s.%s has no Operation — extend opRequirements", d.Capability, d.Method)
		}
	}

	for _, e := range operationExpectations() {
		t.Run(string(e.op), func(t *testing.T) {
			stubbed := provider.IsStub(p.Divergences(), e.capability, e.method)
			ifaceOK := e.hasIface(p)
			err := provider.CheckOperation(p, e.op)
			switch {
			case stubbed || !ifaceOK:
				if !errors.Is(err, provider.ErrNotImplemented) {
					t.Fatalf("expected ErrNotImplemented (stub=%v iface=%v), got %v", stubbed, ifaceOK, err)
				}
				if stubbed && e.invoke != nil {
					// 行为钉：真实方法调用也必须是 ErrNotImplemented（wire 前拦截）。
					if ierr := e.invoke(p); !errors.Is(ierr, provider.ErrNotImplemented) {
						t.Fatalf("stubbed method call: want ErrNotImplemented, got %v", ierr)
					}
				}
			default:
				if err != nil {
					t.Fatalf("expected Supported (nil), got %v", err)
				}
			}
		})
	}
}

// operationExpectations assembles the full table from per-family builders.
// The split is not cosmetic: gocyclo counts closures toward the enclosing
// function, and the 21-row table in one function trips the gate.
func operationExpectations() []operationExpectation {
	out := make([]operationExpectation, 0, 21)
	out = append(out, notificationOperationRows()...)
	out = append(out, webhookOperationRows()...)
	out = append(out, reactionOperationRows()...)
	out = append(out, crReviewOperationRows()...)
	out = append(out, protectionStatsReleaseOperationRows()...)
	return out
}

func notificationOperationRows() []operationExpectation {
	return []operationExpectation{
		{
			op:         provider.OpListRepoNotifications,
			capability: "NotificationManager",
			method:     "ListRepoNotifications",
			hasIface:   hasIface[provider.NotificationManager],
			invoke: func(p provider.Provider) error {
				nm, ok := p.(provider.NotificationManager)
				if !ok {
					// 无真实方法可调——层 1 已断言 CheckOperation 给
					// ErrNotImplemented，行为钉按未实现语义收口。
					return provider.ErrNotImplemented
				}
				_, err := nm.ListRepoNotifications(context.Background(), "owner", "repo", provider.ListNotificationsOptions{})
				return err
			},
		},
		{
			op:         provider.OpListGlobalNotifications,
			capability: "NotificationManager",
			method:     "ListNotifications",
			hasIface:   hasIface[provider.NotificationManager],
			invoke: func(p provider.Provider) error {
				nm, ok := p.(provider.NotificationManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := nm.ListNotifications(context.Background(), provider.ListNotificationsOptions{})
				return err
			},
		},
		{
			op:         provider.OpUpdateGlobalInbox,
			capability: "NotificationManager",
			method:     "MarkNotificationsRead",
			hasIface:   hasIface[provider.NotificationManager],
			invoke: func(p provider.Provider) error {
				nm, ok := p.(provider.NotificationManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				return nm.MarkNotificationsRead(context.Background(), provider.MarkNotificationsOptions{})
			},
		},
		{
			op:         provider.OpMarkNotificationRead,
			capability: "NotificationManager",
			method:     "MarkNotificationRead",
			hasIface:   hasIface[provider.NotificationManager],
			invoke: func(p provider.Provider) error {
				nm, ok := p.(provider.NotificationManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				return nm.MarkNotificationRead(context.Background(), "thread-1")
			},
		},
		{
			op:         provider.OpMarkRepoNotificationsRead,
			capability: "NotificationManager",
			method:     "MarkRepoNotificationsRead",
			hasIface:   hasIface[provider.NotificationManager],
			invoke: func(p provider.Provider) error {
				nm, ok := p.(provider.NotificationManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				return nm.MarkRepoNotificationsRead(context.Background(), "owner", "repo", provider.MarkNotificationsOptions{})
			},
		},
	}
}

func webhookOperationRows() []operationExpectation {
	return []operationExpectation{
		{
			op:         provider.OpGetSingleWebhook,
			capability: "WebhookConfigManager",
			method:     "GetWebhook",
			hasIface:   hasIface[provider.WebhookConfigManager],
			invoke: func(p provider.Provider) error {
				wcm, ok := p.(provider.WebhookConfigManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := wcm.GetWebhook(context.Background(), "owner", "repo", 1)
				return err
			},
		},
		{
			op:         provider.OpUpdateSingleWebhook,
			capability: "WebhookConfigManager",
			method:     "UpdateWebhook",
			hasIface:   hasIface[provider.WebhookConfigManager],
			invoke: func(p provider.Provider) error {
				wcm, ok := p.(provider.WebhookConfigManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := wcm.UpdateWebhook(context.Background(), "owner", "repo", 1, provider.UpdateWebhookOptions{})
				return err
			},
		},
	}
}

func reactionOperationRows() []operationExpectation {
	return []operationExpectation{
		{
			op:         provider.OpAddIssueCommentReaction,
			capability: "ReactionManager",
			method:     "AddIssueCommentReaction",
			hasIface:   hasIface[provider.ReactionManager],
			invoke: func(p provider.Provider) error {
				rm, ok := p.(provider.ReactionManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := rm.AddIssueCommentReaction(context.Background(), "owner", "repo", 1, "+1")
				return err
			},
		},
		{
			op:         provider.OpRemoveIssueCommentReaction,
			capability: "ReactionManager",
			method:     "RemoveIssueCommentReaction",
			hasIface:   hasIface[provider.ReactionManager],
			invoke: func(p provider.Provider) error {
				rm, ok := p.(provider.ReactionManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				return rm.RemoveIssueCommentReaction(context.Background(), "owner", "repo", 1, 2)
			},
		},
		{
			op:         provider.OpAddCRCommentReaction,
			capability: "ReactionManager",
			method:     "AddCRCommentReaction",
			hasIface:   hasIface[provider.ReactionManager],
			invoke: func(p provider.Provider) error {
				rm, ok := p.(provider.ReactionManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := rm.AddCRCommentReaction(context.Background(), "owner", "repo", 1, "+1")
				return err
			},
		},
		{
			op:         provider.OpRemoveCRCommentReaction,
			capability: "ReactionManager",
			method:     "RemoveCRCommentReaction",
			hasIface:   hasIface[provider.ReactionManager],
			invoke: func(p provider.Provider) error {
				rm, ok := p.(provider.ReactionManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				return rm.RemoveCRCommentReaction(context.Background(), "owner", "repo", 1, 2)
			},
		},
		{
			op:         provider.OpListIssueCommentReactions,
			capability: "ReactionManager",
			method:     "ListIssueCommentReactions",
			hasIface:   hasIface[provider.ReactionManager],
			invoke: func(p provider.Provider) error {
				rm, ok := p.(provider.ReactionManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := rm.ListIssueCommentReactions(context.Background(), "owner", "repo", 1)
				return err
			},
		},
		{
			op:         provider.OpListCRCommentReactions,
			capability: "ReactionManager",
			method:     "ListCRCommentReactions",
			hasIface:   hasIface[provider.ReactionManager],
			invoke: func(p provider.Provider) error {
				rm, ok := p.(provider.ReactionManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := rm.ListCRCommentReactions(context.Background(), "owner", "repo", 1)
				return err
			},
		},
	}
}

func crReviewOperationRows() []operationExpectation {
	return []operationExpectation{
		{
			op:         provider.OpDismissReview,
			capability: "ReviewManager",
			method:     "DismissReview",
			hasIface:   hasIface[provider.ReviewManager],
			invoke: func(p provider.Provider) error {
				rm, ok := p.(provider.ReviewManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				return rm.DismissReview(context.Background(), "owner", "repo", "1", 1, "dismissed")
			},
		},
		{
			op:         provider.OpUpdateCRLabels,
			capability: "ChangeRequestManager",
			method:     "UpdateCRLabels",
			hasIface:   hasIface[provider.ChangeRequestManager],
			invoke: func(p provider.Provider) error {
				cm, ok := p.(provider.ChangeRequestManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				return cm.UpdateCRLabels(context.Background(), "owner", "repo", "1", []string{"bug"})
			},
		},
	}
}

func protectionStatsReleaseOperationRows() []operationExpectation {
	return []operationExpectation{
		{
			op:         provider.OpListBranchProtections,
			capability: "BranchProtectionManager",
			method:     "ListBranchProtections",
			hasIface:   hasIface[provider.BranchProtectionManager],
			invoke: func(p provider.Provider) error {
				bpm, ok := p.(provider.BranchProtectionManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := bpm.ListBranchProtections(context.Background(), "owner", "repo")
				return err
			},
		},
		{
			op:         provider.OpGetBranchProtection,
			capability: "BranchProtectionManager",
			method:     "GetBranchProtection",
			hasIface:   hasIface[provider.BranchProtectionManager],
			invoke: func(p provider.Provider) error {
				bpm, ok := p.(provider.BranchProtectionManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := bpm.GetBranchProtection(context.Background(), "owner", "repo", "main")
				return err
			},
		},
		{
			op:         provider.OpListStargazers,
			capability: "RepoStatsManager",
			method:     "ListStargazers",
			hasIface:   hasIface[provider.RepoStatsManager],
			invoke: func(p provider.Provider) error {
				sm, ok := p.(provider.RepoStatsManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := sm.ListStargazers(context.Background(), "owner", "repo")
				return err
			},
		},
		{
			op:         provider.OpListForks,
			capability: "RepoStatsManager",
			method:     "ListForks",
			hasIface:   hasIface[provider.RepoStatsManager],
			invoke: func(p provider.Provider) error {
				sm, ok := p.(provider.RepoStatsManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := sm.ListForks(context.Background(), "owner", "repo")
				return err
			},
		},
		{
			op:         provider.OpListContributors,
			capability: "RepoStatsManager",
			method:     "ListContributors",
			hasIface:   hasIface[provider.RepoStatsManager],
			invoke: func(p provider.Provider) error {
				sm, ok := p.(provider.RepoStatsManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := sm.ListContributors(context.Background(), "owner", "repo")
				return err
			},
		},
		{
			op:         provider.OpGetReleaseArchive,
			capability: "ReleaseManager",
			method:     "GetArchive",
			hasIface:   hasIface[provider.ReleaseManager],
			invoke: func(p provider.Provider) error {
				rm, ok := p.(provider.ReleaseManager)
				if !ok {
					return provider.ErrNotImplemented
				}
				_, err := rm.GetArchive(context.Background(), "owner", "repo", "main", "zip")
				return err
			},
		},
	}
}
