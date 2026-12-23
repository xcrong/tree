package mcp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/xcrong/tree/internal/tools"
)

// sessionTracker 记录服务端已收到的 DELETE 会话 ID，用于断言旧连接确实被关闭。
type sessionTracker struct {
	mu      sync.Mutex
	deleted map[string]bool
	deletes atomic.Int32
}

func (s *sessionTracker) closeSession(id string) {
	s.deletes.Add(1)
	s.mu.Lock()
	if s.deleted == nil {
		s.deleted = map[string]bool{}
	}
	s.deleted[id] = true
	s.mu.Unlock()
}

func (s *sessionTracker) isDeleted(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deleted[id]
}

// sessionedMCPServer 起一个本地 Streamable HTTP MCP 服务：每个客户端 session 有唯一 ID，
// ping 返回所在 session 的 ID，并记录客户端主动 DELETE 的会话。
func sessionedMCPServer(t *testing.T, tr *sessionTracker) string {
	t.Helper()
	var seq atomic.Int32
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server {
		id := fmt.Sprintf("sess-%d", seq.Add(1))
		srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test-mcp", Version: "1"}, &sdkmcp.ServerOptions{
			GetSessionID: func() string { return id },
		})
		srv.AddTool(&sdkmcp.Tool{Name: "ping", InputSchema: map[string]any{"type": "object"}},
			func(_ context.Context, _ *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
				return &sdkmcp.CallToolResult{
					Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: id}},
				}, nil
			})
		return srv
	}, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			tr.closeSession(r.Header.Get("Mcp-Session-Id"))
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

// 重复 Start 后同名工具的 Handler 必须指向新 session：旧 session 已被关闭，
// 若注册名冲突被跳过，调用仍命中旧 session 会失败。
func TestStartReplacesMCPToolHandlers(t *testing.T) {
	tr := &sessionTracker{}
	url := sessionedMCPServer(t, tr)
	reg := tools.NewRegistry()
	m := NewManager()
	cfg := ServerConfig{ID: "s", URL: url, Enabled: true}

	m.Start(context.Background(), []ServerConfig{cfg}, reg)
	def1, ok := reg.Get("mcp_s_ping")
	if !ok || def1.Handler == nil {
		t.Fatal("首次 Start 应注册 mcp_s_ping")
	}
	res1, err := def1.Handler(context.Background(), "{}")
	if err != nil {
		t.Fatalf("首次调用失败: %v", err)
	}
	id1 := res1.Output
	if tr.isDeleted(id1) {
		t.Fatalf("首次调用命中了已关闭的 session %s", id1)
	}

	m.Start(context.Background(), []ServerConfig{cfg}, reg)
	if got := tr.deletes.Load(); got != 1 {
		t.Fatalf("再次 Start 应关闭旧 session，want DELETE=1 got %d", got)
	}
	def2, ok := reg.Get("mcp_s_ping")
	if !ok || def2.Handler == nil {
		t.Fatal("再次 Start 后注册项不能消失")
	}
	res2, err := def2.Handler(context.Background(), "{}")
	if err != nil {
		t.Fatalf("再次 Start 后工具 Handler 调用失败（可能仍指向已关闭的旧 session）: %v", err)
	}
	if res2.Output == id1 || !tr.isDeleted(id1) || tr.isDeleted(res2.Output) {
		t.Fatalf("再次 Start 后 Handler 应指向新 session，old=%s new=%s", id1, res2.Output)
	}
	m.Close()
}

// 配置移除服务器后，旧连接应被关闭、m.conns 与状态清空、注册表中的旧工具一并注销。
func TestStartRemovesStaleServerConnectionsAndTools(t *testing.T) {
	tr := &sessionTracker{}
	url := sessionedMCPServer(t, tr)
	reg := tools.NewRegistry()
	m := NewManager()
	cfg := ServerConfig{ID: "s", URL: url, Enabled: true}

	m.Start(context.Background(), []ServerConfig{cfg}, reg)
	def, ok := reg.Get("mcp_s_ping")
	if !ok || def.Handler == nil {
		t.Fatal("首次 Start 应注册 mcp_s_ping")
	}
	res, err := def.Handler(context.Background(), "{}")
	if err != nil {
		t.Fatalf("首次调用失败: %v", err)
	}
	oldID := res.Output

	m.Start(context.Background(), nil, reg)
	if got := tr.deletes.Load(); got != 1 || !tr.isDeleted(oldID) {
		t.Fatalf("移除配置后应关闭旧连接，want DELETE=1(%s) got %d", oldID, got)
	}
	m.mu.RLock()
	_, connLeft := m.conns["s"]
	m.mu.RUnlock()
	if connLeft {
		t.Fatal("移除配置后 m.conns 不应残留旧条目")
	}
	if got := m.ListServerStatuses(); len(got) != 0 {
		t.Fatalf("移除配置后不应残留状态，实际 %+v", got)
	}
	if _, ok := reg.Get("mcp_s_ping"); ok {
		t.Fatal("移除配置后不应残留指向已关闭连接的工具")
	}
	if _, err := def.Handler(context.Background(), "{}"); err == nil {
		t.Fatal("旧连接的 Handler 调用应失败")
	}
}

// 服务器仍存在但 enabled=false 时同样要清理旧连接与工具，只保留禁用状态。
func TestStartDisablesServerCleansOldConnection(t *testing.T) {
	tr := &sessionTracker{}
	url := sessionedMCPServer(t, tr)
	reg := tools.NewRegistry()
	m := NewManager()
	cfg := ServerConfig{ID: "s", URL: url, Enabled: true}

	m.Start(context.Background(), []ServerConfig{cfg}, reg)
	m.Start(context.Background(), []ServerConfig{{ID: "s", URL: url, Enabled: false}}, reg)
	if got := tr.deletes.Load(); got != 1 {
		t.Fatalf("禁用服务器应关闭旧连接，want DELETE=1 got %d", got)
	}
	m.mu.RLock()
	_, connLeft := m.conns["s"]
	m.mu.RUnlock()
	if connLeft {
		t.Fatal("禁用后 m.conns 不应残留旧条目")
	}
	if _, ok := reg.Get("mcp_s_ping"); ok {
		t.Fatal("禁用后不应残留旧工具")
	}
	got := m.ListServerStatuses()
	if len(got) != 1 || got[0].ID != "s" || got[0].Enabled || got[0].Connected {
		t.Fatalf("禁用后应仅保留禁用状态，实际 %+v", got)
	}
}
