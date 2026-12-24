package github_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// TestListIssues_ZeroStateSendsAll (#295): the unified State contract says
// empty = no filter (all issues). GitHub defaults an omitted state to "open",
// so the wire must carry state=all for the zero value.
func TestListIssues_ZeroStateSendsAll(t *testing.T) {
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

	_, _, err := p.ListIssues(context.Background(), provider.ListIssuesOptions{Owner: "owner", Repo: "repo"})
	require.NoError(t, err)
	_, _, err = p.ListIssues(context.Background(), provider.ListIssuesOptions{Owner: "owner", Repo: "repo", State: model.IssueStateClosed})
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, queries, 2)
	assert.Contains(t, queries[0], "state=all", "zero State must send state=all (query=%q)", queries[0])
	assert.Contains(t, queries[1], "state=closed", "explicit closed must send state=closed (query=%q)", queries[1])
}
