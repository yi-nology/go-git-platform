package gitea_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestGitea_BranchProtectionWire pins the branch-protection option mapping at
// the real wire level (issue #130): the create/update request bodies must
// carry the platform's REAL keys — enable_force_push for AllowForcePushes
// (gitea.dev/sdk models it) — and must never touch block_on_rejected_reviews
// on AllowDeletions' behalf (the pre-#130 inverse mapping silently flipped
// that unrelated merge-blocking switch). Reads map enable_force_push back.
func TestGitea_BranchProtectionWire(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	record := func(r *http.Request) {
		var raw []byte
		if r.Body != nil {
			raw, _ = io.ReadAll(r.Body)
		}
		m := map[string]any{}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &m)
		}
		mu.Lock()
		bodies = append(bodies, m)
		mu.Unlock()
	}

	writeBP := func(w http.ResponseWriter, forcePush bool) {
		writeJSON(w, map[string]any{"branch_name": "main", "required_approvals": 2,
			"enable_status_check": true, "enable_push": false, "enable_force_push": forcePush,
			"block_on_rejected_reviews": false})
	}

	mux := http.NewServeMux()
	// create:POST /api/v1/repos/{o}/{r}/branch_protections
	mux.HandleFunc("/api/v1/repos/owner/repo/branch_protections", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
			return
		}
		record(r)
		writeBP(w, true)
	})
	// edit/get:.../branch_protections/{branch}
	mux.HandleFunc("/api/v1/repos/owner/repo/branch_protections/", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPatch:
			record(r)
			writeBP(w, false)
		case http.MethodGet:
			// 读侧夹具:enable_force_push=true ⇒ AllowForcePushes 应映射回 true。
			writeJSON(w, map[string]any{"branch_name": "main", "required_approvals": 2,
				"enable_status_check": true, "enable_push": false, "enable_force_push": true,
				"block_on_rejected_reviews": false})
		default:
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	p := newTestProvider(t, srv)
	var bpm provider.BranchProtectionManager = p

	t.Run("create_maps_real_force_push_key", func(t *testing.T) {
		mu.Lock()
		bodies = nil
		mu.Unlock()
		if _, err := bpm.CreateBranchProtection(context.Background(), "owner", "repo",
			provider.CreateBranchProtectionOptions{BranchName: "main", AllowForcePushes: true}); err != nil {
			t.Fatalf("CreateBranchProtection: %v", err)
		}
		mu.Lock()
		body := bodies[0]
		mu.Unlock()
		if v, ok := body["enable_force_push"].(bool); !ok || !v {
			t.Errorf("create body must carry enable_force_push=true (the real gitea wire key), got %v", body)
		}
		if v, ok := body["block_on_rejected_reviews"].(bool); ok && v {
			t.Errorf("create body must not open block_on_rejected_reviews, got %v", body)
		}
		if _, ok := body["allow_deletions"]; ok {
			t.Errorf("create body must not carry a GitHub-shaped allow_deletions key, got %v", body)
		}
	})

	t.Run("update_never_writes_block_on_rejected_reviews", func(t *testing.T) {
		mu.Lock()
		bodies = nil
		mu.Unlock()
		off := false
		if _, err := bpm.UpdateBranchProtection(context.Background(), "owner", "repo", "main",
			provider.UpdateBranchProtectionOptions{AllowDeletions: &off}); err != nil {
			t.Fatalf("UpdateBranchProtection: %v", err)
		}
		mu.Lock()
		body := bodies[0]
		mu.Unlock()
		if v, ok := body["block_on_rejected_reviews"].(bool); ok && v {
			t.Errorf("AllowDeletions update must not flip block_on_rejected_reviews (the #130 defect), got %v", body)
		}
		// SDK 的 edit 模型对 nil *bool 字段编出显式 null(平台语义=不动);
		// 断言口径只禁布尔 true——force-push 开关不得被这条更新打开。
		if v, ok := body["enable_force_push"].(bool); ok && v {
			t.Errorf("AllowDeletions-only update must not open the force-push toggle, got %v", body)
		}
	})

	t.Run("read_maps_enable_force_push_back", func(t *testing.T) {
		bp, err := bpm.GetBranchProtection(context.Background(), "owner", "repo", "main")
		if err != nil {
			t.Fatalf("GetBranchProtection: %v", err)
		}
		if !bp.AllowForcePushes {
			t.Errorf("read must map the wire's enable_force_push=true back to AllowForcePushes=true, got %+v", bp)
		}
		if bp.AllowDeletions {
			t.Errorf("read must report AllowDeletions=false when the fixture omits enable_deletion (issue #236), got true")
		}
		if bp.RequiredApprovingReviews != 2 || bp.RequiredStatusChecks != true {
			t.Errorf("read conversion drifted: %+v", bp)
		}
	})
}

// TestGitea_BranchProtectionExtendedWire 钉住 2026-12-06 扩展批次的真实
// wire 键：直推/白名单/上下文/签名/文件模式/管理员不可绕过必须逐个落到
// gitea 的原生字段，且 contexts 非空必须同时打开 enable_status_check
// （否则平台忽略 contexts，配置静默失效）。
func TestGitea_BranchProtectionExtendedWire(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	record := func(r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		m := map[string]any{}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &m)
		}
		mu.Lock()
		bodies = append(bodies, m)
		mu.Unlock()
	}
	readFixture := map[string]any{
		"branch_name":                "",
		"rule_name":                  "release/*",
		"required_approvals":         2,
		"enable_status_check":        true,
		"status_check_contexts":      []string{"ci/build", "ci/test"},
		"enable_push":                true,
		"enable_push_whitelist":      true,
		"push_whitelist_usernames":   []string{"fuxi-ci"},
		"push_whitelist_teams":       []string{"release"},
		"push_whitelist_deploy_keys": true,
		"require_signed_commits":     true,
		"protected_file_patterns":    "deploy/**\nMakefile",
		"block_admin_merge_override": true,
		"enable_force_push":          false,
		"created_at":                 "2026-12-06T10:00:00Z",
		"updated_at":                 "2026-12-06T11:00:00Z",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/repos/owner/repo/branch_protections", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		writeJSON(w, readFixture)
	})
	mux.HandleFunc("/api/v1/repos/owner/repo/branch_protections/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			record(r)
		}
		writeJSON(w, readFixture)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	p := newTestProvider(t, srv)
	var bpm provider.BranchProtectionManager = p
	on := true

	t.Run("create_maps_extended_keys", func(t *testing.T) {
		mu.Lock()
		bodies = nil
		mu.Unlock()
		if _, err := bpm.CreateBranchProtection(context.Background(), "owner", "repo", provider.CreateBranchProtectionOptions{
			BranchName:               "release/1.0",
			RuleName:                 "release/*",
			RequiredApprovingReviews: 2,
			Contexts:                 []string{"ci/build"},
			EnablePush:               true,
			EnablePushWhitelist:      true,
			PushWhitelistUsernames:   []string{"fuxi-ci"},
			PushWhitelistTeams:       []string{"release"},
			PushWhitelistDeployKeys:  true,
			RequireSignedCommits:     true,
			ProtectedFilePatterns:    "deploy/**",
			EnforceAdmins:            &on,
		}); err != nil {
			t.Fatalf("CreateBranchProtection: %v", err)
		}
		mu.Lock()
		body := bodies[0]
		mu.Unlock()

		if got := body["rule_name"]; got != "release/*" {
			t.Errorf("rule_name = %v, want release/*", got)
		}
		if got, ok := body["enable_status_check"].(bool); !ok || !got {
			t.Errorf("contexts 非空必须蕴含 enable_status_check=true, got %v", body["enable_status_check"])
		}
		if got := body["status_check_contexts"]; !sameStrings(got, []string{"ci/build"}) {
			t.Errorf("status_check_contexts = %v, want [ci/build]", got)
		}
		if got, ok := body["enable_push"].(bool); !ok || !got {
			t.Errorf("enable_push = %v, want true", body["enable_push"])
		}
		if got, ok := body["push_whitelist_deploy_keys"].(bool); !ok || !got {
			t.Errorf("push_whitelist_deploy_keys = %v, want true", body["push_whitelist_deploy_keys"])
		}
		if got := body["push_whitelist_usernames"]; !sameStrings(got, []string{"fuxi-ci"}) {
			t.Errorf("push_whitelist_usernames = %v", got)
		}
		if got, ok := body["require_signed_commits"].(bool); !ok || !got {
			t.Errorf("require_signed_commits = %v, want true", body["require_signed_commits"])
		}
		if got := body["protected_file_patterns"]; got != "deploy/**" {
			t.Errorf("protected_file_patterns = %v", got)
		}
		if got, ok := body["block_admin_merge_override"].(bool); !ok || !got {
			t.Errorf("block_admin_merge_override = %v, want true (EnforceAdmins 的 gitea 落点)", body["block_admin_merge_override"])
		}
	})

	t.Run("update_passes_pointers_through", func(t *testing.T) {
		mu.Lock()
		bodies = nil
		mu.Unlock()
		off := false
		empty := []string{}
		if _, err := bpm.UpdateBranchProtection(context.Background(), "owner", "repo", "release/*", provider.UpdateBranchProtectionOptions{
			EnablePush:    &off,
			Contexts:      &empty,
			EnforceAdmins: &on,
		}); err != nil {
			t.Fatalf("UpdateBranchProtection: %v", err)
		}
		mu.Lock()
		body := bodies[0]
		mu.Unlock()
		if got, ok := body["enable_push"].(bool); !ok || got {
			t.Errorf("enable_push = %v, want explicit false", body["enable_push"])
		}
		if got, ok := body["status_check_contexts"].([]any); !ok || len(got) != 0 {
			t.Errorf("status_check_contexts = %v, want empty array (清空语义)", body["status_check_contexts"])
		}
		if got, ok := body["block_admin_merge_override"].(bool); !ok || !got {
			t.Errorf("block_admin_merge_override = %v, want true", body["block_admin_merge_override"])
		}
	})

	t.Run("read_maps_extended_fields_back", func(t *testing.T) {
		bp, err := bpm.GetBranchProtection(context.Background(), "owner", "repo", "release/*")
		if err != nil {
			t.Fatalf("GetBranchProtection: %v", err)
		}
		if bp.RuleName != "release/*" {
			t.Errorf("RuleName = %q", bp.RuleName)
		}
		if !bp.EnablePush || !bp.EnablePushWhitelist || !bp.PushWhitelistDeployKeys {
			t.Errorf("push switches not mapped back: %+v", bp)
		}
		if !slices.Equal(bp.PushWhitelistUsernames, []string{"fuxi-ci"}) || !slices.Equal(bp.PushWhitelistTeams, []string{"release"}) {
			t.Errorf("whitelists not mapped back: %+v", bp)
		}
		if !slices.Equal(bp.Contexts, []string{"ci/build", "ci/test"}) {
			t.Errorf("Contexts = %v", bp.Contexts)
		}
		if !bp.RequireSignedCommits || bp.ProtectedFilePatterns != "deploy/**\nMakefile" {
			t.Errorf("signed/file patterns not mapped back: %+v", bp)
		}
		if bp.EnforceAdmins == nil || !*bp.EnforceAdmins {
			t.Errorf("EnforceAdmins = %v, want true from block_admin_merge_override", bp.EnforceAdmins)
		}
		if bp.CreatedAt.IsZero() || bp.UpdatedAt.IsZero() {
			t.Errorf("timestamps must be mapped back, got %v / %v", bp.CreatedAt, bp.UpdatedAt)
		}
	})
}

// TestGitea_BranchProtection_AllowDeletionsWire 钉 issue #236：gitea.dev/sdk
// v1.6.0 建模了 enable_deletion，AllowDeletions 必须写侧落到 enable_deletion、
// 读侧从该字段回填（此前被丢弃，读恒 false）。
func TestGitea_BranchProtection_AllowDeletionsWire(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	record := func(r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		m := map[string]any{}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &m)
		}
		mu.Lock()
		bodies = append(bodies, m)
		mu.Unlock()
	}
	readFixture := map[string]any{
		"branch_name":         "main",
		"required_approvals":  1,
		"enable_status_check": true,
		"enable_force_push":   false,
		"enable_deletion":     true,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/repos/owner/repo/branch_protections", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		writeJSON(w, readFixture)
	})
	mux.HandleFunc("/api/v1/repos/owner/repo/branch_protections/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			record(r)
		}
		writeJSON(w, readFixture)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	p := newTestProvider(t, srv)
	var bpm provider.BranchProtectionManager = p

	t.Run("create_writes_enable_deletion", func(t *testing.T) {
		mu.Lock()
		bodies = nil
		mu.Unlock()
		if _, err := bpm.CreateBranchProtection(context.Background(), "owner", "repo",
			provider.CreateBranchProtectionOptions{BranchName: "main", AllowDeletions: true}); err != nil {
			t.Fatalf("CreateBranchProtection: %v", err)
		}
		mu.Lock()
		body := bodies[0]
		mu.Unlock()
		if v, ok := body["enable_deletion"].(bool); !ok || !v {
			t.Errorf("create body must carry enable_deletion=true, got %v", body)
		}
	})

	t.Run("update_writes_enable_deletion", func(t *testing.T) {
		mu.Lock()
		bodies = nil
		mu.Unlock()
		off := false
		if _, err := bpm.UpdateBranchProtection(context.Background(), "owner", "repo", "main",
			provider.UpdateBranchProtectionOptions{AllowDeletions: &off}); err != nil {
			t.Fatalf("UpdateBranchProtection: %v", err)
		}
		mu.Lock()
		body := bodies[0]
		mu.Unlock()
		if v, ok := body["enable_deletion"].(bool); !ok || v {
			t.Errorf("update body must carry enable_deletion=false, got %v", body)
		}
	})

	t.Run("read_maps_enable_deletion_back", func(t *testing.T) {
		bp, err := bpm.GetBranchProtection(context.Background(), "owner", "repo", "main")
		if err != nil {
			t.Fatalf("GetBranchProtection: %v", err)
		}
		if !bp.AllowDeletions {
			t.Errorf("read must map enable_deletion=true back to AllowDeletions=true, got %+v", bp)
		}
	})
}

func sameStrings(got any, want []string) bool {
	arr, ok := got.([]any)
	if !ok {
		return false
	}
	if len(arr) != len(want) {
		return false
	}
	for i, v := range arr {
		s, _ := v.(string)
		if s != want[i] {
			return false
		}
	}
	return true
}
