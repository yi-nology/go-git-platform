package gitcode_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// TestGitCode_ListCRs_ZeroStateSendsAll 零值 State ⇒ **显式发 state=all**。
//
// 回归背景(P1):GitCode 曾把零值状态映射成 "open" ⇒ 调用方只想"列出 CR"时,
// closed/merged 的 PR **静默丢失**；只省略参数依赖平台缺省也不保证"全部"
// (issue #295)。契约要求空 = 不过滤(全部)，由适配器显式下发平台的 all 词表。
//
// 这条用例是**反向验证**:把零值又映射回 "open" 或省掉参数,本用例会变红。
func TestGitCode_ListCRs_ZeroStateSendsAll(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Query().Get("state"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	p, err := provider.NewProvider(provider.Config{Platform: model.PlatformGitCode, BaseURL: srv.URL, Token: "t"})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	cm := p.(provider.ChangeRequestManager)

	// 零值 State ⇒ 显式 state=all
	if _, _, err := cm.ListCRs(context.Background(), provider.ListCROptions{Owner: "o", Repo: "r"}); err != nil {
		t.Fatalf("ListCRs: %v", err)
	}
	// 显式 opened ⇒ state=open
	if _, _, err := cm.ListCRs(context.Background(), provider.ListCROptions{Owner: "o", Repo: "r", State: model.CRStateOpened}); err != nil {
		t.Fatalf("ListCRs: %v", err)
	}

	if len(got) != 2 {
		t.Fatalf("expected 2 requests, got %v", got)
	}
	if got[0] != "all" {
		t.Errorf("零值 State 必须显式发 state=all(=全部),实际 state=%q", got[0])
	}
	if got[1] != "open" {
		t.Errorf("opened 必须映射成 open,实际 state=%q", got[1])
	}
}

// TestGitCode_GetFileContent_DecodesBase64 文件内容必须按 Encoding 解码。
//
// 回归背景(P1):GitCode 的内容端点返回 base64,后端原样返回 ⇒ 调用方拿到的是
// base64 串(按 GitHub 直觉读文件全错)。
//
// 这条用例是**反向验证**:去掉解码,本用例会变红。
func TestGitCode_GetFileContent_DecodesBase64(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// GitCode 的内容端点返回 JSON,content 是 base64
		_, _ = w.Write([]byte(`{"type":"file","encoding":"base64","content":"aGVsbG8K","name":"a.txt","path":"a.txt"}`))
	}))
	defer srv.Close()

	p, err := provider.NewProvider(provider.Config{Platform: model.PlatformGitCode, BaseURL: srv.URL, Token: "t"})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	fm := p.(provider.FileManager)

	got, err := fm.GetFileContent(context.Background(), "o", "r", "a.txt", "main")
	if err != nil {
		t.Fatalf("GetFileContent: %v", err)
	}
	if got != "hello\n" {
		t.Errorf("base64 内容必须解码,实际=%q", got)
	}
}

// TestGitCode_ListCRs_MergedPostFilterExact（issue #59）：State=merged 映射成
// closed 过滤后 SDK 还会返回 closed∪merged 超集；后端按 PullRequest.Merged
// 后过滤出**纯 merged 集**——gitcode 是四家退化后端里唯一可以精确的（审计
// 补充：其余三家 wire 无等价字段，只能登记 mapping 近似）。
//
// 反向验证：去掉 pr.Merged 后过滤，本用例变红（混入的 closed-but-unmerged
// 行会被原样返回）。
func TestGitCode_ListCRs_MergedPostFilterExact(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("state") != "closed" {
			t.Errorf("merged 必须经 closed 过滤取超集, got state=%q", r.URL.Query().Get("state"))
		}
		_, _ = w.Write([]byte(`[
			{"id":1,"number":1,"title":"merged pr","state":"closed","merged":true,"head":{"ref":"a","sha":"aaa"},"base":{"ref":"main","sha":"bbb"}},
			{"id":2,"number":2,"title":"closed-not-merged pr","state":"closed","merged":false,"head":{"ref":"b","sha":"ccc"},"base":{"ref":"main","sha":"bbb"}}
		]`))
	}))
	defer srv.Close()

	p, err := provider.NewProvider(provider.Config{Platform: model.PlatformGitCode, BaseURL: srv.URL, Token: "t"})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	cm := p.(provider.ChangeRequestManager)

	crs, total, err := cm.ListCRs(context.Background(), provider.ListCROptions{Owner: "o", Repo: "r", State: model.CRStateMerged})
	if err != nil {
		t.Fatalf("ListCRs(merged): %v", err)
	}
	if len(crs) != 1 {
		t.Fatalf("State=merged 必须返回纯 merged 集（1 条）, got %d 条: %+v", len(crs), crs)
	}
	if crs[0].Number != "1" || crs[0].State != model.CRStateMerged {
		t.Errorf("返回的 merged CR = %s/%s, want 1/merged", crs[0].Number, crs[0].State)
	}
	if total != nil {
		t.Errorf("total 应保持不上报（nil）, got %d", *total)
	}
}

// TestGitCode_ListCRs_MergedPagingFillsPage pins the merged-page contract:
// the closed superset can contain whole pages of non-merged rows, so a plain
// post-filter returns a short/empty page while later source pages still hold
// merged rows — callers stop on short pages and silently lose data. The
// backend must fill the requested merged page from the filtered stream.
func TestGitCode_ListCRs_MergedPagingFillsPage(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		if r.URL.Query().Get("state") != "closed" {
			t.Errorf("merged scan must use state=closed, got %q", r.URL.Query().Get("state"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch page {
		case "1":
			rows := make([]map[string]any, 0, 100)
			for i := 1; i <= 100; i++ {
				rows = append(rows, map[string]any{
					"id": i, "number": i, "title": "closed", "state": "closed", "merged": false,
					"head": map[string]any{"ref": "a", "sha": "aaa"},
					"base": map[string]any{"ref": "main", "sha": "bbb"},
				})
			}
			_ = json.NewEncoder(w).Encode(rows)
		case "2":
			_, _ = w.Write([]byte(`[{"id":101,"number":101,"title":"merged","state":"closed","merged":true,"head":{"ref":"b","sha":"ccc"},"base":{"ref":"main","sha":"bbb"}}]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()

	p, err := provider.NewProvider(provider.Config{Platform: model.PlatformGitCode, BaseURL: srv.URL, Token: "t"})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	cm := p.(provider.ChangeRequestManager)

	crs, _, err := cm.ListCRs(context.Background(), provider.ListCROptions{
		Owner: "o", Repo: "r", State: model.CRStateMerged, Page: 1, PerPage: 1,
	})
	if err != nil {
		t.Fatalf("ListCRs(merged page 1): %v", err)
	}
	if len(crs) != 1 || crs[0].Number != "101" {
		t.Fatalf("page 1 of merged stream = %+v, want CR 101 (pages=%v)", crs, pages)
	}
	if len(pages) != 2 {
		t.Fatalf("source pages scanned = %v, want [1 2]", pages)
	}
}
