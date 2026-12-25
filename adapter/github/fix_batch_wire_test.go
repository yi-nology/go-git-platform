package github_test

// Regression wire tests for the GitHub adapter issue batch
// (#270/#271/#272/#273/#274/#276/#277/#279). Each test fails if the fix is
// reverted.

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
	"github.com/yi-nology/go-git-platform/runtime"
)

// TestGetFileContent_CrossHostDownload_NoCredentialLeak (#270): the
// download_url second hop is a fresh request to a host chosen by the API.
// It must run through the token-less followClient so neither the Authorization
// bearer nor any platform header reaches the CDN/origin host.
func TestGetFileContent_CrossHostDownload_NoCredentialLeak(t *testing.T) {
	var (
		mu          sync.Mutex
		cdnAuth     string
		cdnToken    string
		apiAuth     string
		cdnRequests int
	)
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		cdnAuth = r.Header.Get("Authorization")
		cdnToken = r.Header.Get("X-Auth-Token")
		cdnRequests++
		mu.Unlock()
		_, _ = w.Write([]byte("FILE-BYTES"))
	}))
	defer cdn.Close()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		apiAuth = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"file","name":"big.txt","path":"big.txt","download_url":"` + cdn.URL + `/raw/big.txt"}`))
	}))
	defer api.Close()

	p := newTestProvider(t, api.URL+"/api/v3")
	content, err := p.GetFileContent(context.Background(), "owner", "repo", "big.txt", "main")
	require.NoError(t, err)
	assert.Equal(t, "FILE-BYTES", content)

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, 1, cdnRequests, "the download_url host must be fetched exactly once")
	assert.NotEmpty(t, apiAuth, "first hop must carry the API credential")
	assert.Empty(t, cdnAuth, "second hop must not send Authorization to the download_url host")
	assert.Empty(t, cdnToken, "second hop must not send platform credentials to the download_url host")
}

// TestWebhooks_ConfigURLReadBack (#271): GitHub's Hook.URL is the API
// resource URL; the callback address lives in config.url and must surface as
// PlatformWebhook.URL. An absent config.url falls back to url.
func TestWebhooks_ConfigURLReadBack(t *testing.T) {
	cases := []struct {
		name     string
		response string
		want     string
	}{
		{
			name:     "config_url_is_callback",
			response: `{"id":42,"url":"https://api.github.com/repos/owner/repo/hooks/42","config":{"url":"https://hooks.example/ci"},"events":["push"]}`,
			want:     "https://hooks.example/ci",
		},
		{
			name:     "missing_config_falls_back_to_url",
			response: `{"id":42,"url":"https://hooks.example/legacy","events":["push"]}`,
			want:     "https://hooks.example/legacy",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.response))
			}))
			defer srv.Close()
			p := newTestProvider(t, srv.URL+"/api/v3")
			hook, err := p.GetWebhook(context.Background(), "owner", "repo", 42)
			require.NoError(t, err)
			require.NotNil(t, hook)
			assert.Equal(t, tc.want, hook.URL)
		})
	}
}

// TestEnsureWebhook_IdempotentOnGitHub (#271): with convertHook returning the
// callback URL, EnsureWebhook matches the existing hook and converges to
// EnsureUnchanged instead of deleting/recreating it on every call.
func TestEnsureWebhook_IdempotentOnGitHub(t *testing.T) {
	var (
		mu      sync.Mutex
		methods []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			if page := r.URL.Query().Get("page"); page != "" && page != "1" {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_, _ = w.Write([]byte(`[{"id":42,"url":"https://api.github.com/repos/owner/repo/hooks/42","config":{"url":"https://hooks.example/ci"},"events":["push","pull_request"]}]`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")
	opts := provider.CreateWebhookOptions{
		Owner: "owner", Repo: "repo", URL: "https://hooks.example/ci",
		Events: []string{"push", "pull_request"},
	}
	for i := range 2 {
		action, hook, err := runtime.EnsureWebhook(context.Background(), p, opts)
		require.NoError(t, err, "EnsureWebhook call %d", i+1)
		assert.Equal(t, runtime.EnsureUnchanged, action, "repeated ensure must converge to unchanged")
		require.NotNil(t, hook)
		assert.Equal(t, "https://hooks.example/ci", hook.URL)
	}
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{http.MethodGet, http.MethodGet, http.MethodGet, http.MethodGet}, methods,
		"each list walks page 1 + the empty terminator page; no create/delete may happen on a converged hook")
}

// TestListCRs_ZeroStateSendsAll (#272): empty State means no filter, so the
// wire must carry state=all; GitHub otherwise defaults to open.
func TestListCRs_ZeroStateSendsAll(t *testing.T) {
	var (
		mu      sync.Mutex
		queries []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	_, _, err := p.ListCRs(context.Background(), provider.ListCROptions{Owner: "owner", Repo: "repo"})
	require.NoError(t, err)
	_, _, err = p.ListCRs(context.Background(), provider.ListCROptions{Owner: "owner", Repo: "repo", State: "opened"})
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, queries, 2)
	assert.Contains(t, queries[0], "state=all", "zero State must send state=all (query=%q)", queries[0])
	assert.Contains(t, queries[1], "state=open", "explicit opened must send state=open (query=%q)", queries[1])
}

const protectionWithExtraFieldsJSON = `{
  "required_status_checks": {"strict": true, "contexts": ["ci/build"]},
  "required_pull_request_reviews": {
    "dismiss_stale_reviews": true,
    "require_code_owner_reviews": true,
    "required_approving_review_count": 1,
    "dismissal_restrictions": {
      "users": [{"login": "alice"}],
      "teams": [{"slug": "release-eng"}],
      "apps": [{"slug": "ci-bot"}]
    },
    "bypass_pull_request_allowances": {
      "users": [{"login": "bob"}],
      "teams": [{"slug": "admins"}],
      "apps": [{"slug": "deploy-bot"}]
    }
  },
  "enforce_admins": {"enabled": true},
  "required_linear_history": {"enabled": true},
  "required_conversation_resolution": {"enabled": true},
  "lock_branch": {"enabled": true},
  "block_creations": {"enabled": true},
  "allow_fork_syncing": {"enabled": true},
  "allow_force_pushes": {"enabled": false},
  "allow_deletions": {"enabled": false}
}`

// TestUpdateBranchProtection_BackfillsUnmodelledFields (#273): the PUT is a
// full replacement, so every protection setting go-github models must be
// carried over from current or a routine update silently disables it.
func TestUpdateBranchProtection_BackfillsUnmodelledFields(t *testing.T) {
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
		_, _ = w.Write([]byte(protectionWithExtraFieldsJSON))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	two := 2
	_, err := p.UpdateBranchProtection(context.Background(), "owner", "repo", "main",
		provider.UpdateBranchProtectionOptions{RequiredApprovingReviews: &two})
	require.NoError(t, err)

	mu.Lock()
	raw := putRaw
	mu.Unlock()
	require.NotEmpty(t, raw)

	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &body))
	assert.Equal(t, true, body["required_linear_history"], "RequiredLinearHistory must be backfilled")
	assert.Equal(t, true, body["required_conversation_resolution"], "RequiredConversationResolution must be backfilled")
	assert.Equal(t, true, body["lock_branch"], "LockBranch must be backfilled")
	assert.Equal(t, true, body["block_creations"], "BlockCreations must be backfilled")
	assert.Equal(t, true, body["allow_fork_syncing"], "AllowForkSyncing must be backfilled")

	rpr, ok := body["required_pull_request_reviews"].(map[string]any)
	require.True(t, ok)
	assert.InEpsilon(t, 2, rpr["required_approving_review_count"], 0)

	dismissal, ok := rpr["dismissal_restrictions"].(map[string]any)
	require.True(t, ok, "dismissal_restrictions must be backfilled")
	assert.Contains(t, dismissal["users"], "alice")
	assert.Contains(t, dismissal["teams"], "release-eng")
	assert.Contains(t, dismissal["apps"], "ci-bot")

	bypass, ok := rpr["bypass_pull_request_allowances"].(map[string]any)
	require.True(t, ok, "bypass_pull_request_allowances must be backfilled")
	assert.Contains(t, bypass["users"], "bob")
	assert.Contains(t, bypass["teams"], "admins")
	assert.Contains(t, bypass["apps"], "deploy-bot")
}

// TestUpdateBranchProtection_ExplicitContextsClearsChecks (#274): GitHub only
// uses checks when both contexts and checks are populated, so an explicit
// Contexts replace must drop the carried-over app-bound checks array.
func TestUpdateBranchProtection_ExplicitContextsClearsChecks(t *testing.T) {
	current := `{
	  "required_status_checks": {"strict": true, "contexts": ["ci/build"], "checks": [{"context": "app/x", "app_id": 1}]},
	  "enforce_admins": {"enabled": false},
	  "allow_force_pushes": {"enabled": false},
	  "allow_deletions": {"enabled": false}
	}`
	cases := []struct {
		name         string
		contexts     []string
		wantContexts []any
	}{
		{name: "non_empty_contexts", contexts: []string{"ci/lint"}, wantContexts: []any{"ci/lint"}},
		{name: "empty_contexts_clears", contexts: []string{}, wantContexts: []any{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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
				_, _ = w.Write([]byte(current))
			}))
			defer srv.Close()
			p := newTestProvider(t, srv.URL+"/api/v3")

			contexts := tc.contexts
			_, err := p.UpdateBranchProtection(context.Background(), "owner", "repo", "main",
				provider.UpdateBranchProtectionOptions{Contexts: &contexts})
			require.NoError(t, err)

			mu.Lock()
			raw := putRaw
			mu.Unlock()
			var body map[string]any
			require.NoError(t, json.Unmarshal([]byte(raw), &body))
			sc, ok := body["required_status_checks"].(map[string]any)
			require.True(t, ok, "required_status_checks must stay enabled")
			assert.Equal(t, tc.wantContexts, sc["contexts"], "explicit Contexts must be applied")
			_, hasChecks := sc["checks"]
			assert.False(t, hasChecks, "carried-over checks must be cleared so explicit contexts are authoritative (body=%s)", raw)
		})
	}
}

// TestAddCollaborator_PermissionMapping (#276): the unified read/write/admin
// vocabulary maps onto GitHub's pull/push values, native values pass through,
// and an empty permission is omitted (platform default) instead of "".
func TestAddCollaborator_PermissionMapping(t *testing.T) {
	var (
		mu     sync.Mutex
		bodies []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readAllBody(t, r)
		var decoded map[string]any
		if body != "" {
			_ = json.Unmarshal([]byte(body), &decoded)
		}
		mu.Lock()
		bodies = append(bodies, decoded)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":1}`))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	cases := []struct {
		permission string
		want       string
		present    bool
	}{
		{permission: "write", want: "push", present: true},
		{permission: "read", want: "pull", present: true},
		{permission: "admin", want: "admin", present: true},
		{permission: "triage", want: "triage", present: true},
		{permission: "", want: "", present: false},
	}
	for _, tc := range cases {
		require.NoError(t, p.AddCollaborator(context.Background(), "owner", "repo", "dev",
			provider.AddCollaboratorOptions{Permission: tc.permission}), "permission=%q", tc.permission)
	}
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, bodies, len(cases))
	for i, tc := range cases {
		got, has := bodies[i]["permission"]
		if !tc.present {
			assert.False(t, has, "empty permission must be omitted (body=%v)", bodies[i])
			continue
		}
		assert.True(t, has, "permission %q must be sent", tc.permission)
		assert.Equal(t, tc.want, got, "permission %q", tc.permission)
	}
}

// TestCreateReview_OmitsEmptyCommitIDAndEvent (#277/#317): omitempty only
// skips nil pointers, so an empty CommitID must leave commit_id off the wire.
// An empty Event maps to COMMENT (matching the gitea family): GitHub's
// omitted-event default is PENDING, which creates an unsubmitted review.
func TestCreateReview_OmitsEmptyCommitIDAndEvent(t *testing.T) {
	var (
		mu     sync.Mutex
		bodies []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := readAllBody(t, r)
		var decoded map[string]any
		if body != "" {
			_ = json.Unmarshal([]byte(body), &decoded)
		}
		mu.Lock()
		bodies = append(bodies, decoded)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":1,"state":"APPROVED","body":"LGTM"}`))
	}))
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	// Standard APPROVE without an explicit CommitID must omit commit_id.
	_, err := p.CreateReview(context.Background(), "owner", "repo", "1",
		provider.CreateReviewOptions{Event: "APPROVE", Body: "LGTM"})
	require.NoError(t, err)
	// Explicit SHA + empty event: include commit_id, map event to COMMENT.
	_, err = p.CreateReview(context.Background(), "owner", "repo", "1",
		provider.CreateReviewOptions{CommitID: "abc123", Body: "LGTM"})
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, bodies, 2)
	_, hasCommitID := bodies[0]["commit_id"]
	assert.False(t, hasCommitID, "empty CommitID must be omitted (body=%v)", bodies[0])
	assert.Equal(t, "APPROVE", bodies[0]["event"])
	assert.Equal(t, "LGTM", bodies[0]["body"])

	assert.Equal(t, "abc123", bodies[1]["commit_id"])
	assert.Equal(t, "COMMENT", bodies[1]["event"], "empty Event must map to COMMENT, not be omitted into a PENDING review (body=%v)", bodies[1])
}

// TestGetCRDiff_PseudoPaginationStops (#279): a server that ignores the page
// parameter and repeats the same 100-file page must stop the walk instead of
// looping forever and duplicating rows into memory.
func TestGetCRDiff_PseudoPaginationStops(t *testing.T) {
	var (
		mu    sync.Mutex
		calls int
	)
	page := make([]map[string]any, 100)
	for i := range page {
		page[i] = map[string]any{"filename": "f", "status": "modified", "additions": 1, "deletions": 0}
	}
	payload, err := json.Marshal(page)
	require.NoError(t, err)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	p := newTestProvider(t, srv.URL+"/api/v3")

	diff, err := p.GetCRDiff(context.Background(), "owner", "repo", "1")
	require.NoError(t, err)
	assert.Len(t, diff.Files, 100, "the repeated page must not be appended twice")
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 2, calls, "the walk must stop after detecting a repeated page (budget guard)")
}
