package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// panickingProvider 仅重写 GetRepo 使其 panic，其余面提升自 fakeProvider。
type panickingProvider struct{ fakeProvider }

func (f panickingProvider) GetRepo(ctx context.Context, owner, repo string) (*model.PlatformRepo, error) {
	panic("boom: platform response parser exploded")
}

// TestToolPanicBecomesToolError 锁定工具 handler 的 panic 恢复：MCP SDK
// （go-sdk v1.9.0 internal/jsonrpc2）派发请求的 goroutine 裸起无 recover，
// 一个 handler panic 会崩掉整个 server 进程（streamable HTTP 部署 = 所有
// 会话全灭），net/http 的 per-connection recover 覆盖不到 SDK 内部
// goroutine。仓规「panic 转 item Err，不许崩进程」在 add() 单点收口：
// panic 必须转成模型可读的 IsError 结果（不回显 panic 值本身——可能携带
// 内部结构细节）。没有本收口时，本测试会以进程崩溃（panic 打穿测试进程）
// 的方式失败。
func TestToolPanicBecomesToolError(t *testing.T) {
	p := panickingProvider{fakeProvider{caps: provider.CapabilitySet{}}}
	sess := connect(t, p, Options{})

	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_repo",
		Arguments: map[string]any{"owner": "o", "repo": "r"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v (panic escaped the handler wrap)", err)
	}
	if !res.IsError {
		t.Fatalf("expected IsError tool result after panic, got success-shaped: %v", res.Content)
	}
	text := ""
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	if !strings.Contains(text, "internal error: tool handler panicked") {
		t.Fatalf("expected generic internal-error text, got: %q", text)
	}
	if strings.Contains(text, "boom") {
		t.Fatalf("panic value must not be echoed to the model, got: %q", text)
	}
}
