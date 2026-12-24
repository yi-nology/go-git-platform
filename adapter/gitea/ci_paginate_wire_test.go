package gitea_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
)

// TestListFailedJobLogs_PaginatesRunsAndJobs pins issue #288: the Gitea SDK
// leaves PageSize unset by default, so runs/jobs were fetched at the server's
// default page size and TotalCount was ignored — failures past the first page
// disappeared. The backend must walk every page at listPageSize (50).
//
// Layout: runs page 1 holds 50 runs of ci.yml (dedup keeps run 1); runs page
// 2 holds release.yml (run 101). Run 1's jobs page 1 is 50 green jobs, page 2
// holds the failed "gitea-matrix-page2"; run 101's jobs page 1 holds the
// failed "gitea-release-job".
//
// 反向验证：退回无分页的零值 ListOptions，page 2 的 run/job 都不会被请求，
// 本用例变红。
func TestListFailedJobLogs_PaginatesRunsAndJobs(t *testing.T) {
	var mu sync.Mutex
	var runPages []string
	jobPages := map[string][]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := r.URL.Path
		page := r.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		switch {
		case strings.HasSuffix(path, "/actions/runs"):
			if lim := r.URL.Query().Get("limit"); lim != "50" {
				t.Errorf("runs limit = %q, want 50 (listPageSize)", lim)
			}
			runPages = append(runPages, page)
			switch page {
			case "1":
				runs := make([]map[string]any, 0, 50)
				for i := 1; i <= 50; i++ {
					runs = append(runs, map[string]any{"id": i, "path": ".gitea/workflows/ci.yml", "head_sha": "abc"})
				}
				writeJSON(w, map[string]any{"total_count": 51, "workflow_runs": runs})
			case "2":
				writeJSON(w, map[string]any{"total_count": 51, "workflow_runs": []map[string]any{
					{"id": 101, "path": ".gitea/workflows/release.yml", "head_sha": "abc"},
				}})
			default:
				writeJSON(w, map[string]any{"total_count": 51, "workflow_runs": []any{}})
			}
		case strings.HasSuffix(path, "/actions/runs/1/jobs"):
			if lim := r.URL.Query().Get("limit"); lim != "50" {
				t.Errorf("jobs limit = %q, want 50 (listPageSize)", lim)
			}
			jobPages["1"] = append(jobPages["1"], page)
			switch page {
			case "1":
				jobs := make([]map[string]any, 0, 50)
				for i := 1; i <= 50; i++ {
					jobs = append(jobs, map[string]any{
						"id": 3000 + i, "name": fmt.Sprintf("green-%d", i), "conclusion": "success",
					})
				}
				writeJSON(w, map[string]any{"total_count": 51, "jobs": jobs})
			case "2":
				writeJSON(w, map[string]any{"total_count": 51, "jobs": []map[string]any{
					{"id": 500, "name": "gitea-matrix-page2", "conclusion": "failure", "html_url": "https://example.com/jobs/500"},
				}})
			default:
				writeJSON(w, map[string]any{"total_count": 51, "jobs": []any{}})
			}
		case strings.HasSuffix(path, "/actions/runs/101/jobs"):
			jobPages["101"] = append(jobPages["101"], page)
			switch page {
			case "1":
				writeJSON(w, map[string]any{"total_count": 1, "jobs": []map[string]any{
					{"id": 600, "name": "gitea-release-job", "conclusion": "startup_failure", "html_url": "https://example.com/jobs/600"},
				}})
			default:
				writeJSON(w, map[string]any{"total_count": 1, "jobs": []any{}})
			}
		case strings.HasSuffix(path, "/logs"):
			_, _ = w.Write([]byte("setup ok\nerror: gitea job failed on page 2\n"))
		default:
			if strings.HasSuffix(path, "/jobs") {
				t.Errorf("unexpected workflow-run jobs route %q (dedup violated?)", path)
			}
			writeJSON(w, map[string]any{})
		}
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	logs, err := p.ListFailedJobLogs(context.Background(), "owner", "repo", "abc")
	if err != nil {
		t.Fatalf("ListFailedJobLogs: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(runPages, ","); got != "1,2,3" {
		t.Errorf("runs pages requested = %s, want 1,2,3 (must walk past page 1 to the empty page)", got)
	}
	if got := strings.Join(jobPages["1"], ","); got != "1,2,3" {
		t.Errorf("run 1 jobs pages requested = %s, want 1,2,3", got)
	}
	if got := strings.Join(jobPages["101"], ","); got != "1,2" {
		t.Errorf("run 101 jobs pages requested = %s, want 1,2", got)
	}
	if len(logs) != 2 {
		t.Fatalf("want 2 failed jobs (page-2 matrix job + release job), got %d: %+v", len(logs), logs)
	}
	byName := map[string]model.JobLog{}
	for _, l := range logs {
		byName[l.Name] = l
	}
	page2, ok := byName["gitea-matrix-page2"]
	if !ok {
		t.Fatalf("failed job on jobs page 2 missing (issue #288): %+v", logs)
	}
	if page2.Stage != ".gitea/workflows/ci.yml" {
		t.Errorf("gitea-matrix-page2 stage = %q, want .gitea/workflows/ci.yml", page2.Stage)
	}
	rel, ok := byName["gitea-release-job"]
	if !ok {
		t.Fatalf("failed job from runs page 2 missing (issue #288): %+v", logs)
	}
	if rel.Stage != ".gitea/workflows/release.yml" {
		t.Errorf("gitea-release-job stage = %q, want .gitea/workflows/release.yml", rel.Stage)
	}
	for _, l := range logs {
		if !strings.Contains(l.Trace, "gitea job failed on page 2") {
			t.Errorf("job %q trace not tailed: %q", l.Name, l.Trace)
		}
	}
}
