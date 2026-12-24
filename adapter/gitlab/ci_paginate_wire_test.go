package gitlab_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// TestListFailedJobLogs_PaginatesJobs pins issue #288: a matrix pipeline can
// have more than one page of jobs (PerPage=100). The failed job on page 2
// must be attributed with its trace; the old single-page call dropped it.
//
// 反向验证：退回单页拉取，page 2 的 deploy-page2 不出现，本用例变红。
func TestListFailedJobLogs_PaginatesJobs(t *testing.T) {
	var mu sync.Mutex
	var jobPages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path
		switch {
		case strings.Contains(path, "/trace"):
			_, _ = w.Write([]byte("setup ok\nerror: deploy failed on page 2\n"))
		case strings.HasSuffix(path, "/pipelines"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 1, "status": "failed", "sha": "abc"},
			})
		case strings.HasSuffix(path, "/jobs"):
			page := r.URL.Query().Get("page")
			if page == "" {
				page = "1"
			}
			if pp := r.URL.Query().Get("per_page"); pp != "100" {
				t.Errorf("jobs per_page = %q, want 100", pp)
			}
			jobPages = append(jobPages, page)
			switch page {
			case "1":
				jobs := make([]map[string]any, 0, 100)
				for i := 1; i <= 100; i++ {
					jobs = append(jobs, map[string]any{
						"id": i, "name": fmt.Sprintf("green-%d", i), "stage": "test",
						"status": "success", "web_url": fmt.Sprintf("https://x/%d", i),
					})
				}
				_ = json.NewEncoder(w).Encode(jobs)
			case "2":
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": 200, "name": "deploy-page2", "stage": "deploy", "status": "failed", "web_url": "https://x/200"},
				})
			default:
				_ = json.NewEncoder(w).Encode([]map[string]any{})
			}
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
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
	if got := strings.Join(jobPages, ","); got != "1,2,3" {
		t.Errorf("jobs pages requested = %s, want 1,2,3 (must walk past page 1 to the empty page)", got)
	}
	if len(logs) != 1 {
		t.Fatalf("want 1 failed job from page 2, got %d: %+v", len(logs), logs)
	}
	if logs[0].Name != "deploy-page2" || logs[0].Stage != "deploy" {
		t.Errorf("job mapping = %+v, want deploy-page2/deploy", logs[0])
	}
	if !strings.Contains(logs[0].Trace, "deploy failed on page 2") {
		t.Errorf("trace tail not fetched: %q", logs[0].Trace)
	}
}
