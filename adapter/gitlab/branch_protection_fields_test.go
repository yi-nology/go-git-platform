package gitlab_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
	"github.com/yi-nology/go-git-platform/runtime"
)

func registeredBPIgnore(divs []provider.Divergence, method, field string) bool {
	for _, d := range divs {
		if d.Capability != "BranchProtectionManager" || d.Method != method || d.Kind != provider.DivergenceIgnore {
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

// TestBranchProtection_UnsupportedFieldsFailLoudOnCreate pins issue #251: the
// three unified protections GitLab's protect-branch API cannot enforce must
// fail loud with ErrNotImplemented before touching the wire, instead of
// succeeding with a silently weaker rule.
func TestBranchProtection_UnsupportedFieldsFailLoudOnCreate(t *testing.T) {
	cases := []struct {
		name      string
		opts      provider.CreateBranchProtectionOptions
		wantField string
	}{
		{
			name:      "required_approving_reviews",
			opts:      provider.CreateBranchProtectionOptions{BranchName: "main", RequiredApprovingReviews: 2},
			wantField: "RequiredApprovingReviews",
		},
		{
			name:      "required_status_checks",
			opts:      provider.CreateBranchProtectionOptions{BranchName: "main", RequiredStatusChecks: true},
			wantField: "RequiredStatusChecks",
		},
		{
			name:      "allow_deletions",
			opts:      provider.CreateBranchProtectionOptions{BranchName: "main", AllowDeletions: true},
			wantField: "AllowDeletions",
		},
		{
			name: "all_three",
			opts: provider.CreateBranchProtectionOptions{
				BranchName:               "main",
				RequiredApprovingReviews: 2,
				RequiredStatusChecks:     true,
				AllowDeletions:           true,
			},
			wantField: "RequiredApprovingReviews",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var wire atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				wire.Add(1)
				t.Errorf("unexpected wire call %s %s: unsupported fields must fail before any request", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(srv.Close)
			p := newTestProvider(t, srv)

			bp, err := p.CreateBranchProtection(context.Background(), "owner", "repo", tc.opts)
			if !errors.Is(err, provider.ErrNotImplemented) {
				t.Fatalf("want errors.Is(ErrNotImplemented), got %v", err)
			}
			if bp != nil {
				t.Fatalf("want nil protection alongside the error, got %+v", bp)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("error must name the unsupported field %q: %v", tc.wantField, err)
			}
			if got := wire.Load(); got != 0 {
				t.Fatalf("want 0 wire calls, got %d", got)
			}
		})
	}
}

// TestBranchProtection_UnsupportedFieldsFailLoudOnUpdate pins the update half
// of #251: an explicit non-zero/true desire for the three unsupported
// protections fails loud without a PATCH; explicit zero/false pointers match
// GitLab's fixed semantics and stay accepted (and never appear in the body).
func TestBranchProtection_UnsupportedFieldsFailLoudOnUpdate(t *testing.T) {
	two := 2
	yes, no := true, false
	reject := []struct {
		name      string
		opts      provider.UpdateBranchProtectionOptions
		wantField string
	}{
		{name: "approvals", opts: provider.UpdateBranchProtectionOptions{RequiredApprovingReviews: &two}, wantField: "RequiredApprovingReviews"},
		{name: "status_checks", opts: provider.UpdateBranchProtectionOptions{RequiredStatusChecks: &yes}, wantField: "RequiredStatusChecks"},
		{name: "allow_deletions", opts: provider.UpdateBranchProtectionOptions{AllowDeletions: &yes}, wantField: "AllowDeletions"},
	}
	for _, tc := range reject {
		t.Run(tc.name, func(t *testing.T) {
			var wire atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				wire.Add(1)
				t.Errorf("unexpected wire call %s %s: unsupported fields must fail before any request", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			t.Cleanup(srv.Close)
			p := newTestProvider(t, srv)

			bp, err := p.UpdateBranchProtection(context.Background(), "owner", "repo", "main", tc.opts)
			if !errors.Is(err, provider.ErrNotImplemented) {
				t.Fatalf("want errors.Is(ErrNotImplemented), got %v", err)
			}
			if bp != nil {
				t.Fatalf("want nil protection alongside the error, got %+v", bp)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("error must name the unsupported field %q: %v", tc.wantField, err)
			}
			if got := wire.Load(); got != 0 {
				t.Fatalf("want 0 wire calls, got %d", got)
			}
		})
	}

	t.Run("zero_pointers_accepted_without_unsupported_keys", func(t *testing.T) {
		var patches atomic.Int32
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPatch || !strings.HasSuffix(r.URL.Path, "/protected_branches/main") {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			patches.Add(1)
			_ = json.NewDecoder(r.Body).Decode(&body)
			writeJSON(w, map[string]any{"name": "main", "allow_force_push": true, "code_owner_approval_required": false})
		}))
		t.Cleanup(srv.Close)
		p := newTestProvider(t, srv)

		zero := 0
		bp, err := p.UpdateBranchProtection(context.Background(), "owner", "repo", "main", provider.UpdateBranchProtectionOptions{
			RequiredApprovingReviews: &zero,
			RequiredStatusChecks:     &no,
			AllowDeletions:           &no,
			AllowForcePushes:         &yes,
		})
		if err != nil {
			t.Fatalf("zero/false unsupported desires must stay accepted: %v", err)
		}
		if bp == nil || !bp.AllowForcePushes {
			t.Fatalf("unexpected protection: %+v", bp)
		}
		if got := patches.Load(); got != 1 {
			t.Fatalf("want 1 PATCH, got %d", got)
		}
		if body["allow_force_push"] != true {
			t.Fatalf("supported field missing from PATCH body: %v", body)
		}
		for _, key := range []string{"required_approving_reviews", "required_status_checks", "allow_deletions"} {
			if _, ok := body[key]; ok {
				t.Fatalf("unsupported key %q must not be sent on the wire: %v", key, body)
			}
		}
	})
}

// TestBranchProtection_UnsupportedFieldsReadAsZero pins the read-side half of
// #251: GitLab's protected-branch payload reports none of the three fields, so
// reads consistently return their zero values.
func TestBranchProtection_UnsupportedFieldsReadAsZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"name":                         "main",
			"allow_force_push":             false,
			"code_owner_approval_required": false,
		})
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	bp, err := p.GetBranchProtection(context.Background(), "owner", "repo", "main")
	if err != nil {
		t.Fatalf("GetBranchProtection: %v", err)
	}
	if bp.RequiredApprovingReviews != 0 || bp.RequiredStatusChecks || bp.AllowDeletions {
		t.Fatalf("want zero values for unsupported fields, got approvals=%d checks=%v deletions=%v",
			bp.RequiredApprovingReviews, bp.RequiredStatusChecks, bp.AllowDeletions)
	}
}

// TestBranchProtection_UnsupportedFieldsRegistered pins that the three
// dropped protections are registered as DivergenceIgnore on write and read
// paths (issue #251 — the ledger was silent about them).
func TestBranchProtection_UnsupportedFieldsRegistered(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	want := map[string][]string{
		"CreateBranchProtection": {"opts.RequiredApprovingReviews", "opts.RequiredStatusChecks", "opts.AllowDeletions"},
		"UpdateBranchProtection": {"opts.RequiredApprovingReviews", "opts.RequiredStatusChecks", "opts.AllowDeletions"},
		"GetBranchProtection":    {"RequiredApprovingReviews", "RequiredStatusChecks", "AllowDeletions"},
	}
	divs := p.Divergences()
	for method, fields := range want {
		for _, field := range fields {
			if !registeredBPIgnore(divs, method, field) {
				t.Errorf("%s %s is not registered as DivergenceIgnore: %+v", method, field, divs)
			}
		}
	}
}

// TestEnsureBranchProtection_UnsupportedFieldsFailLoud pins the reported
// impact of #251: without ledger entries runtime.EnsureBranchProtection saw
// read-side 0/false and issued an update on every call (never converging).
// With the ledger registered it must fail loud before any PATCH.
func TestEnsureBranchProtection_UnsupportedFieldsFailLoud(t *testing.T) {
	var patches atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/protected_branches/main"):
			writeJSON(w, map[string]any{"name": "main", "allow_force_push": false, "code_owner_approval_required": false})
		case r.Method == http.MethodPatch:
			patches.Add(1)
			writeJSON(w, map[string]any{"name": "main"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	_, _, err := runtime.EnsureBranchProtection(context.Background(), p, "owner", "repo", provider.CreateBranchProtectionOptions{
		BranchName:               "main",
		RequiredApprovingReviews: 2,
		RequiredStatusChecks:     true,
		AllowDeletions:           true,
	})
	if err == nil {
		t.Fatal("EnsureBranchProtection must fail loud when an ignored protection differs from the current rule")
	}
	for _, field := range []string{"RequiredApprovingReviews", "RequiredStatusChecks", "AllowDeletions"} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("error must name the unconvergeable field %q: %v", field, err)
		}
	}
	if got := patches.Load(); got != 0 {
		t.Fatalf("ignored fields must fail before Update; got %d PATCH calls", got)
	}
}
