package gitlab_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestCreateRepo_OwnerNamespaceFailureIsNotSilent pins the namespace lookup
// contract: when the caller names an owner, a failed or empty group lookup
// must fail the call instead of falling through to CreateProject's default
// (the token user's namespace) — that silently created the repository under
// the wrong owner.
func TestCreateRepo_OwnerNamespaceFailureIsNotSilent(t *testing.T) {
	tests := []struct {
		name       string
		nsStatus   int
		nsBody     string
		wantErrIs  error
		wantCreate int32
	}{
		{name: "lookup error", nsStatus: http.StatusInternalServerError, nsBody: `{"message":"boom"}`},
		{name: "empty lookup", nsStatus: http.StatusOK, nsBody: `[]`, wantErrIs: provider.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var creates atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/api/v4/namespaces":
					w.WriteHeader(tt.nsStatus)
					_, _ = w.Write([]byte(tt.nsBody))
				case r.Method == http.MethodPost && r.URL.Path == "/api/v4/projects":
					creates.Add(1)
					writeJSON(w, map[string]any{"id": 1, "name": "repo"})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			p := newTestProvider(t, srv)

			_, err := p.CreateRepo(context.Background(), "missing-group", provider.CreateRepoOptions{Name: "repo"})
			if err == nil {
				t.Fatal("CreateRepo must fail when the named owner namespace cannot be resolved")
			}
			if tt.wantErrIs != nil && !errors.Is(err, tt.wantErrIs) {
				t.Fatalf("error = %v, want errors.Is(%v)", err, tt.wantErrIs)
			}
			if n := creates.Load(); n != 0 {
				t.Fatalf("CreateProject must not run after a failed namespace lookup (calls=%d)", n)
			}
		})
	}
}
