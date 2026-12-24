package forgejo_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

// TestForgejo_CreateCR_ResolvesLabels CreateCR 的标签名必须解析成 ID 并出现在
// 创建体 labels 里（issue #233）：旧实现丢弃 opts.Labels，新 PR 永远无标签。
func TestForgejo_CreateCR_ResolvesLabels(t *testing.T) {
	var createBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/labels"):
			_, _ = w.Write([]byte(`[{"id":7,"name":"bug","color":"#4cc917"}]`))
		case r.Method == http.MethodPost:
			_ = json.NewDecoder(r.Body).Decode(&createBody)
			_, _ = w.Write([]byte(`{"id":1,"number":1,"title":"t","state":"open","head":{"ref":"feature","sha":"a"},"base":{"ref":"main","sha":"b"}}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	p := newTestProvider(t, srv)
	if _, err := p.CreateCR(context.Background(), provider.CreateCROptions{
		Owner: "owner", Repo: "repo",
		Title:        "t",
		SourceBranch: "feature",
		TargetBranch: "main",
		Labels:       []string{"bug"},
	}); err != nil {
		t.Fatalf("CreateCR: %v", err)
	}
	raw, ok := createBody["labels"].([]any)
	if !ok || len(raw) != 1 {
		t.Fatalf("create body labels = %v, want [7]", createBody["labels"])
	}
	if got, ok := raw[0].(float64); !ok || got != 7 {
		t.Fatalf("create body labels[0] = %v, want 7", raw[0])
	}
}
