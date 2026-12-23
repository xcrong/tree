package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// SetServerReadOnlyTools 持写锁写 m.readOnlyTools；isReadOnlyTool 必须在同一把锁下读，
// 否则 -race 会报 m.readOnlyTools 的数据竞争（无 Annotations 的工具均走兜底名单）。
func TestIsReadOnlyToolConcurrentWithSetServerReadOnlyTools(t *testing.T) {
	tool := &sdkmcp.Tool{Name: "search"}
	for round := 0; round < 50; round++ {
		m := NewManager()
		start := make(chan struct{})
		var wg sync.WaitGroup

		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < 20; i++ {
				m.SetServerReadOnlyTools("docs", "search")
			}
		}()
		for r := 0; r < 2; r++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for i := 0; i < 20; i++ {
					_ = m.isReadOnlyTool("docs", tool)
				}
			}()
		}
		close(start)
		wg.Wait()
	}
	if NewManager().isReadOnlyTool("docs", &sdkmcp.Tool{Name: "search"}) {
		t.Fatal("无兜底名单时应按写处理")
	}
	last := NewManager()
	last.SetServerReadOnlyTools("docs", "search")
	if !last.isReadOnlyTool("docs", &sdkmcp.Tool{Name: "search"}) {
		t.Fatal("注入后无 Annotations 的工具应判只读")
	}
	if last.isReadOnlyTool("docs", &sdkmcp.Tool{Name: "write"}) {
		t.Fatal("名单外工具应保守按写处理")
	}
	if !last.isReadOnlyTool("docs", &sdkmcp.Tool{
		Name:        "write",
		Annotations: &sdkmcp.ToolAnnotations{ReadOnlyHint: true},
	}) {
		t.Fatal("Annotations 优先于兜底名单")
	}
}

// fakeMCPServer 起一个本地 Streamable HTTP MCP 服务，记录客户端主动 DELETE 会话的次数。
func fakeMCPServer(t *testing.T, deletes *atomic.Int32) string {
	t.Helper()
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test-mcp", Version: "1"}, nil)
	srv.AddTool(&sdkmcp.Tool{Name: "ping", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, _ *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		return &sdkmcp.CallToolResult{}, nil
	})
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return srv }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

// 重复 Start 覆盖 m.conns[cfg.ID] 前必须关闭旧 session，否则连接泄漏（服务端可见旧会话未被 DELETE）。
func TestStartClosesOldSessionBeforeOverwrite(t *testing.T) {
	var deletes atomic.Int32
	url := fakeMCPServer(t, &deletes)
	m := NewManager()
	cfg := ServerConfig{ID: "s", URL: url, Enabled: true}

	m.Start(context.Background(), []ServerConfig{cfg}, nil)
	m.mu.RLock()
	first := m.conns["s"]
	m.mu.RUnlock()
	if first == nil {
		t.Fatal("首次 Start 应建立连接")
	}

	m.Start(context.Background(), []ServerConfig{cfg}, nil)
	m.mu.RLock()
	second := m.conns["s"]
	m.mu.RUnlock()
	if second == nil || second == first {
		t.Fatal("再次 Start 应替换为新连接")
	}
	if got := deletes.Load(); got != 1 {
		t.Fatalf("覆盖前应关闭旧 session（DELETE 次数），want 1 got %d", got)
	}
	m.Close()
}

// Close 必须清空 status，否则重启后对外仍可见 Connected=true 的过期状态。
func TestCloseClearsStatuses(t *testing.T) {
	m := NewManager()
	m.appendStatus(ServerStatus{
		ID: "s", URL: "https://example.invalid/mcp", Enabled: true, Connected: true,
		Tools: []ToolStatus{{RegisteredName: "mcp_s_ping", RemoteName: "ping", ReadOnly: true}},
	})
	m.Close()
	if got := m.ListServerStatuses(); len(got) != 0 {
		t.Fatalf("Close 后不应残留状态，实际 %+v", got)
	}
	m.Start(context.Background(), []ServerConfig{{ID: "s", Enabled: false}}, nil)
	got := m.ListServerStatuses()
	if len(got) != 1 || got[0].Connected || got[0].ID != "s" {
		t.Fatalf("重启后只应有当前状态，实际 %+v", got)
	}
}
