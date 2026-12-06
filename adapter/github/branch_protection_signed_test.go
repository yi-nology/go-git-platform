package github_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestGetBranchProtection_ReadsSignedCommits pins the read side: GitHub's
// protection payload carries required_signatures as a sub-object; the flag
// used to be dropped (RequireSignedCommits always false).
func TestGetBranchProtection_ReadsSignedCommits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"enforce_admins":{"enabled":false},"required_signatures":{"enabled":true},"allow_force_pushes":{"enabled":false},"allow_deletions":{"enabled":false}}`))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	bp, err := p.GetBranchProtection(context.Background(), "owner", "repo", "main")
	if err != nil {
		t.Fatal(err)
	}
	if !bp.RequireSignedCommits {
		t.Fatalf("RequireSignedCommits = false, want true (required_signatures.enabled)")
	}
}

// TestBranchProtection_SignedCommitsWriteWire pins the write side: the
// flag rides the separate /protection/required_signatures sub-resource
// (POST = require, DELETE = optional), not the protection PUT body.
func TestBranchProtection_SignedCommitsWriteWire(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	record := func(r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/repos/owner/repo/branches/main/protection", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet || r.Method == http.MethodPut {
			_, _ = w.Write([]byte(`{"enforce_admins":{"enabled":false},"required_signatures":{"enabled":false},"allow_force_pushes":{"enabled":false},"allow_deletions":{"enabled":false}}`))
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	mux.HandleFunc("/api/v3/repos/owner/repo/branches/main/protection/required_signatures", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"enabled":true}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	ctx := context.Background()
	created, err := p.CreateBranchProtection(ctx, "owner", "repo", provider.CreateBranchProtectionOptions{
		BranchName:           "main",
		RequireSignedCommits: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !created.RequireSignedCommits {
		t.Fatal("CreateBranchProtection result must carry RequireSignedCommits=true")
	}

	yes := true
	updated, err := p.UpdateBranchProtection(ctx, "owner", "repo", "main", provider.UpdateBranchProtectionOptions{
		RequireSignedCommits: &yes,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !updated.RequireSignedCommits {
		t.Fatal("UpdateBranchProtection(true) result must carry RequireSignedCommits=true")
	}

	no := false
	updated, err = p.UpdateBranchProtection(ctx, "owner", "repo", "main", provider.UpdateBranchProtectionOptions{
		RequireSignedCommits: &no,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.RequireSignedCommits {
		t.Fatal("UpdateBranchProtection(false) result must carry RequireSignedCommits=false")
	}

	mu.Lock()
	defer mu.Unlock()
	var posts, deletes int
	for _, c := range calls {
		switch c {
		case "POST /api/v3/repos/owner/repo/branches/main/protection/required_signatures":
			posts++
		case "DELETE /api/v3/repos/owner/repo/branches/main/protection/required_signatures":
			deletes++
		}
	}
	if posts != 2 {
		t.Fatalf("require-signature POSTs = %d (%v), want 2 (create + update true)", posts, calls)
	}
	if deletes != 1 {
		t.Fatalf("optional-signature DELETEs = %d (%v), want 1 (update false)", deletes, calls)
	}
}
