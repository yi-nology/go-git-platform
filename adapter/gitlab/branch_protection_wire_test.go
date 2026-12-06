package gitlab_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestBranchProtection_CodeOwnerApprovalWire pins the code-owner gate mapping:
// client-go exposes code_owner_approval_required on create/update and returns
// it on read; the adapter used to drop it in both directions, so a caller
// asking for the gate silently got none and reads reported nil.
func TestBranchProtection_CodeOwnerApprovalWire(t *testing.T) {
	protected := map[string]any{
		"name":                         "main",
		"allow_force_push":             false,
		"code_owner_approval_required": true,
	}
	var mu sync.Mutex
	var createBody, updateBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/protected_branches/main"):
			switch r.Method {
			case http.MethodGet:
				_ = json.NewEncoder(w).Encode(protected)
			case http.MethodPatch:
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				updateBody = body
				_ = json.NewEncoder(w).Encode(protected)
			default:
				t.Errorf("unexpected method %s on %s", r.Method, r.URL.Path)
			}
		case strings.HasSuffix(r.URL.Path, "/protected_branches") && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			createBody = body
			_ = json.NewEncoder(w).Encode(protected)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	p := newTestProvider(t, srv)

	yes, no := true, false
	created, err := p.CreateBranchProtection(context.Background(), "owner", "repo", provider.CreateBranchProtectionOptions{
		BranchName:              "main",
		RequireCodeOwnerReviews: &yes,
	})
	if err != nil {
		t.Fatalf("CreateBranchProtection: %v", err)
	}
	if createBody["code_owner_approval_required"] != true {
		t.Fatalf("create body missing code_owner_approval_required=true: %v", createBody)
	}
	if created.RequireCodeOwnerReviews == nil || !*created.RequireCodeOwnerReviews {
		t.Fatalf("created.RequireCodeOwnerReviews = %v, want true", created.RequireCodeOwnerReviews)
	}

	updated, err := p.UpdateBranchProtection(context.Background(), "owner", "repo", "main", provider.UpdateBranchProtectionOptions{
		RequireCodeOwnerReviews: &no,
	})
	if err != nil {
		t.Fatalf("UpdateBranchProtection: %v", err)
	}
	if got, ok := updateBody["code_owner_approval_required"]; !ok || got != false {
		t.Fatalf("update body must carry code_owner_approval_required=false: %v", updateBody)
	}
	_ = updated

	got, err := p.GetBranchProtection(context.Background(), "owner", "repo", "main")
	if err != nil {
		t.Fatalf("GetBranchProtection: %v", err)
	}
	if got.RequireCodeOwnerReviews == nil || !*got.RequireCodeOwnerReviews {
		t.Fatalf("read-side RequireCodeOwnerReviews = %v, want *true", got.RequireCodeOwnerReviews)
	}
}
