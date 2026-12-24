package github_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
)

// TestListFailedJobLogs_PaginatesRunsAndJobs pins issue #288: a SHA can fan
// out to more than one page of workflow runs, and a matrix run can have more
// than one page of jobs. Failed jobs on page 2 of either list must be
// attributed; the old single-page PerPage=100 calls silently dropped them.
//
// Layout: runs page 1 holds 100 runs of workflow 1 (dedup keeps only the
// first, run 1); runs page 2 holds workflow 2 (run 201). Run 1's jobs page 1
// is 100 green jobs, page 2 holds the failed "matrix-page2"; run 201's jobs
// page 1 holds the failed "release-publish".
//
// 反向验证：退回单页拉取，runs page 2 的 run 201 与 run 1 jobs page 2 的
// 失败 job 都不会出现，本用例变红。
func TestListFailedJobLogs_PaginatesRunsAndJobs(t *testing.T) {
	var mu sync.Mutex
	var runPages []string
	jobPages := map[string][]string{}
	var srv *httptest.Server

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path
		page := r.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		switch {
		case strings.HasSuffix(path, "/actions/runs"):
			if pp := r.URL.Query().Get("per_page"); pp != "100" {
				t.Errorf("runs per_page = %q, want 100", pp)
			}
			runPages = append(runPages, page)
			switch page {
			case "1":
				runs := make([]map[string]any, 0, 100)
				for i := 1; i <= 100; i++ {
					runs = append(runs, map[string]any{"id": i, "name": "ci", "workflow_id": 1, "head_sha": "abc"})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 101, "workflow_runs": runs})
			case "2":
				_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 101, "workflow_runs": []map[string]any{
					{"id": 201, "name": "release", "workflow_id": 2, "head_sha": "abc"},
				}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 101, "workflow_runs": []any{}})
			}
		case strings.HasSuffix(path, "/actions/runs/1/jobs"):
			jobPages["1"] = append(jobPages["1"], page)
			switch page {
			case "1":
				jobs := make([]map[string]any, 0, 100)
				for i := 1; i <= 100; i++ {
					jobs = append(jobs, map[string]any{
						"id": 8000 + i, "name": fmt.Sprintf("green-%d", i), "conclusion": "success",
					})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 101, "jobs": jobs})
			case "2":
				_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 101, "jobs": []map[string]any{
					{"id": 9500, "name": "matrix-page2", "conclusion": "failure", "html_url": "https://example.com/jobs/9500"},
				}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 101, "jobs": []any{}})
			}
		case strings.HasSuffix(path, "/actions/runs/201/jobs"):
			jobPages["201"] = append(jobPages["201"], page)
			switch page {
			case "1":
				_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 1, "jobs": []map[string]any{
					{"id": 9600, "name": "release-publish", "conclusion": "timed_out", "html_url": "https://example.com/jobs/9600"},
				}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 1, "jobs": []any{}})
			}
		case strings.Contains(path, "/actions/jobs/") && strings.HasSuffix(path, "/logs"):
			// GetWorkflowJobLogs resolves the presigned URL through a 302.
			jobID := strings.TrimSuffix(path, "/logs")
			http.Redirect(w, r, srv.URL+"/logs/"+jobID[strings.LastIndex(jobID, "/")+1:], http.StatusFound)
		case strings.HasPrefix(path, "/logs/"):
			_, _ = w.Write([]byte("setup ok\nerror: failed on page 2\n"))
		default:
			if strings.HasSuffix(path, "/jobs") {
				t.Errorf("unexpected workflow-run jobs route %q (dedup violated?)", path)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer srv.Close()

	p := newTestProvider(t, srv.URL)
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
	if got := strings.Join(jobPages["201"], ","); got != "1,2" {
		t.Errorf("run 201 jobs pages requested = %s, want 1,2", got)
	}
	if len(logs) != 2 {
		t.Fatalf("want 2 failed jobs (page-2 matrix job + release job), got %d: %+v", len(logs), logs)
	}
	byName := map[string]model.JobLog{}
	for _, l := range logs {
		byName[l.Name] = l
	}
	page2, ok := byName["matrix-page2"]
	if !ok {
		t.Fatalf("failed job on jobs page 2 missing (issue #288): %+v", logs)
	}
	if page2.Stage != "ci" {
		t.Errorf("matrix-page2 stage = %q, want ci", page2.Stage)
	}
	rel, ok := byName["release-publish"]
	if !ok {
		t.Fatalf("failed job from runs page 2 missing (issue #288): %+v", logs)
	}
	if rel.Stage != "release" {
		t.Errorf("release-publish stage = %q, want release", rel.Stage)
	}
	for _, l := range logs {
		if !strings.Contains(l.Trace, "failed on page 2") {
			t.Errorf("job %q trace not tailed: %q", l.Name, l.Trace)
		}
	}
}
