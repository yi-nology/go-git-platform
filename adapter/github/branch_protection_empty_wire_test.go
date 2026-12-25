package github_test

// Wire tests for issue #316: all-empty dismissal_restrictions /
// bypass_pull_request_allowances / restrictions objects present in the GET
// response must be omitted from the PUT body (GitHub requires them absent on
// personal repositories), while partially populated objects still serialize.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/go-git-platform/provider"
)

func updateProtectionPutBody(t *testing.T, currentJSON string) map[string]any {
	t.Helper()
	var (
		mu     sync.Mutex
		putRaw string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPut {
			body := readAllBody(t, r)
			mu.Lock()
			putRaw = body
			mu.Unlock()
		}
		_, _ = w.Write([]byte(currentJSON))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	_, err := p.UpdateBranchProtection(context.Background(), "owner", "repo", "main",
		provider.UpdateBranchProtectionOptions{})
	require.NoError(t, err)

	mu.Lock()
	raw := putRaw
	mu.Unlock()
	require.NotEmpty(t, raw, "PUT body must be sent")
	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &body), "PUT body must be JSON: %s", raw)
	return body
}

func TestUpdateBranchProtection_OmitsAllEmptyRestrictionObjects(t *testing.T) {
	body := updateProtectionPutBody(t, `{
	  "required_pull_request_reviews": {
	    "dismiss_stale_reviews": true,
	    "dismissal_restrictions": {"users": [], "teams": [], "apps": []},
	    "bypass_pull_request_allowances": {"users": [], "teams": [], "apps": []}
	  },
	  "restrictions": {"users": [], "teams": [], "apps": []},
	  "enforce_admins": {"enabled": false}
	}`)

	_, hasRestrictions := body["restrictions"]
	assert.False(t, hasRestrictions, "all-empty restrictions object must be omitted (body=%v)", body)

	rpr, ok := body["required_pull_request_reviews"].(map[string]any)
	require.True(t, ok, "required_pull_request_reviews must stay present")
	_, hasDismissal := rpr["dismissal_restrictions"]
	assert.False(t, hasDismissal, "all-empty dismissal_restrictions must be omitted (rpr=%v)", rpr)
	_, hasBypass := rpr["bypass_pull_request_allowances"]
	assert.False(t, hasBypass, "all-empty bypass_pull_request_allowances must be omitted (rpr=%v)", rpr)
}

func TestUpdateBranchProtection_SerializesPartiallyPopulatedRestrictions(t *testing.T) {
	body := updateProtectionPutBody(t, `{
	  "required_pull_request_reviews": {
	    "dismiss_stale_reviews": true,
	    "dismissal_restrictions": {"users": [{"login": "alice"}]},
	    "bypass_pull_request_allowances": {"teams": [{"slug": "admins"}]}
	  },
	  "restrictions": {"apps": [{"slug": "ci-bot"}]},
	  "enforce_admins": {"enabled": false}
	}`)

	res, ok := body["restrictions"].(map[string]any)
	require.True(t, ok, "partially populated restrictions must serialize (body=%v)", body)
	assert.Equal(t, []any{"ci-bot"}, res["apps"])
	assert.Equal(t, []any{}, res["users"])
	assert.Equal(t, []any{}, res["teams"])

	rpr, ok := body["required_pull_request_reviews"].(map[string]any)
	require.True(t, ok)
	dismissal, ok := rpr["dismissal_restrictions"].(map[string]any)
	require.True(t, ok, "partially populated dismissal_restrictions must serialize (rpr=%v)", rpr)
	assert.Equal(t, []any{"alice"}, dismissal["users"])
	assert.Equal(t, []any{}, dismissal["teams"])
	assert.Equal(t, []any{}, dismissal["apps"])

	bypass, ok := rpr["bypass_pull_request_allowances"].(map[string]any)
	require.True(t, ok, "partially populated bypass_pull_request_allowances must serialize (rpr=%v)", rpr)
	assert.Equal(t, []any{"admins"}, bypass["teams"])
	assert.Equal(t, []any{}, bypass["users"])
	assert.Equal(t, []any{}, bypass["apps"])
}
