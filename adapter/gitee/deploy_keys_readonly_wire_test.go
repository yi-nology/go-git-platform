package gitee_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestDeployKeys_ReadOnlyRegisteredDivergence pins issue #245: go-gitee's
// CreateKeyOptions carries Title/Key only and SSHKey has no read_only field,
// so AddDeployKey cannot express opts.ReadOnly and ListDeployKeys always
// reports ReadOnly=false. Both directions must be registered in the
// divergence ledger (field-scoped ignores) and the call must still succeed
// with the platform default (read-write).
func TestDeployKeys_ReadOnlyRegisteredDivergence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The wire carries read_only:true, but the SDK model cannot decode
		// it; the ledger documents that the read side stays false.
		key := map[string]any{
			"id": 1, "title": "CI", "key": "ssh-rsa AAAA", "read_only": true,
		}
		if r.Method == http.MethodPost {
			writeJSON(w, key)
			return
		}
		if r.URL.Query().Get("page") != "" && r.URL.Query().Get("page") != "1" {
			writeJSON(w, []any{})
			return
		}
		writeJSON(w, []any{key})
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	divs := p.Divergences()
	if !provider.Ignores(divs, "AddDeployKey", "opts.ReadOnly") {
		t.Errorf("divergence ledger must register ignore AddDeployKey opts.ReadOnly")
	}
	if !provider.Ignores(divs, "ListDeployKeys", "DeployKey.ReadOnly") {
		t.Errorf("divergence ledger must register ignore ListDeployKeys DeployKey.ReadOnly")
	}

	ctx := context.Background()
	key, err := p.AddDeployKey(ctx, "owner", "repo", provider.AddDeployKeyOptions{
		Title: "CI", Key: "ssh-rsa AAAA", ReadOnly: true,
	})
	if err != nil {
		t.Fatalf("AddDeployKey: %v", err)
	}
	if key == nil || key.ReadOnly {
		t.Fatalf("AddDeployKey result = %+v, want ReadOnly=false (platform default)", key)
	}

	keys, err := p.ListDeployKeys(ctx, "owner", "repo")
	if err != nil {
		t.Fatalf("ListDeployKeys: %v", err)
	}
	if len(keys) != 1 || keys[0].ReadOnly {
		t.Fatalf("ListDeployKeys = %+v, want one key with ReadOnly=false (documented divergence)", keys)
	}
}
