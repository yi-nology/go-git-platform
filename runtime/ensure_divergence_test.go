package runtime_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	_ "github.com/yi-nology/go-git-platform/adapter/all"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
	"github.com/yi-nology/go-git-platform/runtime"
)

// divergenceBPM is a BranchProtectionManager double carrying a backend's
// registered divergence ledger. Get returns the fixed current rule; writes
// are only counted (a backend ignoring the field would keep reading back the
// same cur, which is exactly the non-convergence issue #263 describes).
type divergenceBPM struct {
	cur     *model.BranchProtection
	divs    []provider.Divergence
	updates int
	creates int
}

func (f *divergenceBPM) ListBranchProtections(context.Context, string, string) ([]*model.BranchProtection, error) {
	return []*model.BranchProtection{f.cur}, nil
}

func (f *divergenceBPM) GetBranchProtection(context.Context, string, string, string) (*model.BranchProtection, error) {
	return f.cur, nil
}

func (f *divergenceBPM) CreateBranchProtection(context.Context, string, string, provider.CreateBranchProtectionOptions) (*model.BranchProtection, error) {
	f.creates++
	return f.cur, nil
}

func (f *divergenceBPM) UpdateBranchProtection(context.Context, string, string, string, provider.UpdateBranchProtectionOptions) (*model.BranchProtection, error) {
	f.updates++
	return f.cur, nil
}

func (f *divergenceBPM) DeleteBranchProtection(context.Context, string, string, string) error {
	return nil
}

func (f *divergenceBPM) Divergences() []provider.Divergence { return f.divs }

// realDivergences returns a platform's real registered ledger through the
// provider factory. Forgejo's constructor probes GET /api/v1/version, so a
// local httptest server answers it (no external network).
func realDivergences(t *testing.T, platform model.Platform) []provider.Divergence {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"version\":\"8.0.0\"}"))
	}))
	defer srv.Close()
	p, err := provider.NewProvider(provider.Config{
		Platform: platform,
		BaseURL:  srv.URL,
		Token:    "tok",
	})
	if err != nil {
		t.Fatalf("NewProvider(%s): %v", platform, err)
	}
	divs := p.Divergences()
	if len(divs) == 0 {
		t.Fatalf("platform %s registered no divergences", platform)
	}
	return divs
}

// TestEnsureBranchProtection_RealLedgerIgnoredFieldFailsLoud 回归 issue #263:
// 后端 divergence 台账登记为 DivergenceIgnore 的字段（写侧丢弃/读侧读不回）
// 期望值与存量不同时，Ensure 必须响亮失败且绝不 Update——旧实现每次调用都
// Update 并报 EnsureUpdated（永不收敛），字段却始终落不下去。
func TestEnsureBranchProtection_RealLedgerIgnoredFieldFailsLoud(t *testing.T) {
	yes := true
	cases := []struct {
		name     string
		platform model.Platform
		cur      *model.BranchProtection
		opts     provider.CreateBranchProtectionOptions
		wantErr  string
	}{
		{
			name:     "gitea_require_code_owner_reviews",
			platform: model.PlatformGitea,
			cur:      &model.BranchProtection{BranchName: "main"},
			opts:     provider.CreateBranchProtectionOptions{BranchName: "main", RequireCodeOwnerReviews: &yes},
			wantErr:  "RequireCodeOwnerReviews",
		},
		{
			// #236 后 Gitea 已映射 enable_deletion（不再 Ignore），Forgejo 仍忽略 AllowDeletions。
			name:     "forgejo_allow_deletions",
			platform: model.PlatformForgejo,
			cur:      &model.BranchProtection{BranchName: "main"},
			opts:     provider.CreateBranchProtectionOptions{BranchName: "main", AllowDeletions: true},
			wantErr:  "AllowDeletions",
		},
		{
			name:     "forgejo_allow_force_pushes",
			platform: model.PlatformForgejo,
			cur:      &model.BranchProtection{BranchName: "main"},
			opts:     provider.CreateBranchProtectionOptions{BranchName: "main", AllowForcePushes: true},
			wantErr:  "AllowForcePushes",
		},
		{
			name:     "forgejo_enforce_admins",
			platform: model.PlatformForgejo,
			cur:      &model.BranchProtection{BranchName: "main"},
			opts:     provider.CreateBranchProtectionOptions{BranchName: "main", EnforceAdmins: &yes},
			wantErr:  "EnforceAdmins",
		},
		{
			name:     "gitlab_contexts",
			platform: model.PlatformGitLab,
			cur:      &model.BranchProtection{BranchName: "main", RequiredStatusChecks: true},
			opts:     provider.CreateBranchProtectionOptions{BranchName: "main", RequiredStatusChecks: true, Contexts: []string{"ci"}},
			wantErr:  "Contexts",
		},
		{
			name:     "gitlab_enforce_admins",
			platform: model.PlatformGitLab,
			cur:      &model.BranchProtection{BranchName: "main"},
			opts:     provider.CreateBranchProtectionOptions{BranchName: "main", EnforceAdmins: &yes},
			wantErr:  "EnforceAdmins",
		},
		{
			name:     "tencentcode_contexts_and_status_checks",
			platform: model.PlatformTencentCode,
			cur:      &model.BranchProtection{BranchName: "main"},
			opts:     provider.CreateBranchProtectionOptions{BranchName: "main", Contexts: []string{"ci"}},
			wantErr:  "Contexts",
		},
		{
			name:     "tencentcode_allow_deletions",
			platform: model.PlatformTencentCode,
			cur:      &model.BranchProtection{BranchName: "main"},
			opts:     provider.CreateBranchProtectionOptions{BranchName: "main", AllowDeletions: true},
			wantErr:  "AllowDeletions",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &divergenceBPM{cur: tc.cur, divs: realDivergences(t, tc.platform)}
			for i := 0; i < 2; i++ {
				action, rule, err := runtime.EnsureBranchProtection(t.Context(), f, "o", "r", tc.opts)
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("run %d: err = %v, want mention of %s", i+1, err, tc.wantErr)
				}
				if action != "" || rule != nil {
					t.Fatalf("run %d: action=%q rule=%+v, want zero/nil on failure", i+1, action, rule)
				}
			}
			if f.updates != 0 {
				t.Fatalf("updates = %d, want 0 (ignored field must fail loud before Update)", f.updates)
			}
		})
	}
}

// TestEnsureBranchProtection_RealLedgerMatchingIgnoredFieldStaysUnchanged:
// 台账被忽略字段的期望值（零值/显式 nil）与存量一致时，Ensure 仍正常收敛
// 为 EnsureUnchanged，不因台账登记而误报。
func TestEnsureBranchProtection_RealLedgerMatchingIgnoredFieldStaysUnchanged(t *testing.T) {
	cases := []struct {
		name     string
		platform model.Platform
		cur      *model.BranchProtection
		opts     provider.CreateBranchProtectionOptions
	}{
		{
			name:     "gitea_zero_ignored_fields",
			platform: model.PlatformGitea,
			cur:      &model.BranchProtection{BranchName: "main"},
			opts:     provider.CreateBranchProtectionOptions{BranchName: "main"},
		},
		{
			name:     "forgejo_zero_ignored_fields",
			platform: model.PlatformForgejo,
			cur:      &model.BranchProtection{BranchName: "main"},
			opts:     provider.CreateBranchProtectionOptions{BranchName: "main"},
		},
		{
			name:     "gitlab_zero_ignored_fields",
			platform: model.PlatformGitLab,
			cur:      &model.BranchProtection{BranchName: "main"},
			opts:     provider.CreateBranchProtectionOptions{BranchName: "main"},
		},
		{
			name:     "github_no_core_ignores",
			platform: model.PlatformGitHub,
			cur:      &model.BranchProtection{BranchName: "main", RequiredApprovingReviews: 2, RequiredStatusChecks: true},
			opts:     provider.CreateBranchProtectionOptions{BranchName: "main", RequiredApprovingReviews: 2, RequiredStatusChecks: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &divergenceBPM{cur: tc.cur, divs: realDivergences(t, tc.platform)}
			for i := 0; i < 2; i++ {
				action, _, err := runtime.EnsureBranchProtection(t.Context(), f, "o", "r", tc.opts)
				if err != nil || action != runtime.EnsureUnchanged {
					t.Fatalf("run %d: action=%q err=%v, want unchanged", i+1, action, err)
				}
			}
			if f.updates != 0 {
				t.Fatalf("updates = %d, want 0", f.updates)
			}
		})
	}
}

// TestEnsureBranchProtection_RealLedgerDriftStillUpdates: 台账存在不等于
// 禁止更新——非忽略字段的真漂移仍走 Update 并报 EnsureUpdated。
func TestEnsureBranchProtection_RealLedgerDriftStillUpdates(t *testing.T) {
	f := &divergenceBPM{
		cur:  &model.BranchProtection{BranchName: "main", RequiredApprovingReviews: 1, RequiredStatusChecks: true},
		divs: realDivergences(t, model.PlatformGitHub),
	}
	action, _, err := runtime.EnsureBranchProtection(t.Context(), f, "o", "r", provider.CreateBranchProtectionOptions{
		BranchName:               "main",
		RequiredApprovingReviews: 2,
		RequiredStatusChecks:     true,
	})
	if err != nil || action != runtime.EnsureUpdated {
		t.Fatalf("action=%q err=%v, want updated", action, err)
	}
	if f.updates != 1 {
		t.Fatalf("updates = %d, want 1", f.updates)
	}
}
