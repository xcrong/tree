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

// blockingMCPServer 阻塞首个 POST（initialize），让测试在 Start 的连接窗口内确定性地调用 Close。
func blockingMCPServer(t *testing.T, arrived chan struct{}, release chan struct{}, deletes *atomic.Int32) string {
	t.Helper()
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test-mcp", Version: "1"}, nil)
	srv.AddTool(&sdkmcp.Tool{Name: "ping", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, _ *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		return &sdkmcp.CallToolResult{}, nil
	})
	handler := sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return srv }, nil)
	var once sync.Once
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes.Add(1)
		}
		if r.Method == http.MethodPost {
			once.Do(func() { close(arrived) })
			<-release
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

// Close 发生在 Start 的连接窗口内时，连接返回后不得装入 m.conns、不得复活 status，
// 且新建立的 session 必须立即关闭（否则泄漏）。
func TestCloseDuringConnectDoesNotResurrectConnection(t *testing.T) {
	arrived := make(chan struct{})
	release := make(chan struct{})
	var deletes atomic.Int32
	url := blockingMCPServer(t, arrived, release, &deletes)
	m := NewManager()
	cfg := ServerConfig{ID: "s", URL: url, Enabled: true}

	done := make(chan struct{})
	go func() {
		defer close(done)
		m.Start(context.Background(), []ServerConfig{cfg}, nil)
	}()
	<-arrived
	m.Close()
	close(release)
	<-done

	if got := m.ListServerStatuses(); len(got) != 0 {
		t.Fatalf("Close 后 Start 不应复活状态，实际 %+v", got)
	}
	m.mu.RLock()
	_, left := m.conns["s"]
	m.mu.RUnlock()
	if left {
		t.Fatal("Close 后 Start 不应装入连接")
	}
	if got := deletes.Load(); got == 0 {
		t.Fatal("Close 后新建的 session 必须立即关闭（服务端未收到 DELETE）")
	}
}

// installConn/appendStatusIfActive 的代次判定：Close 后旧代次不得安装，Close 幂等，新 Start 可恢复。
func TestInstallConnGenerationGuard(t *testing.T) {
	m := NewManager()
	cfg := ServerConfig{ID: "s"}
	conn := newServerConn(cfg, nil)
	st := ServerStatus{ID: "s", Connected: true}

	gen := m.beginStart()
	m.Close()
	if _, ok := m.installConn(gen, cfg, conn, st); ok {
		t.Fatal("Close 后旧代次不得装入连接")
	}
	m.appendStatusIfActive(gen, st)
	if len(m.conns) != 0 || len(m.ListServerStatuses()) != 0 {
		t.Fatal("代次失效时不应写入连接或状态")
	}

	// Close 幂等，且不妨碍再次 Start。
	m.Close()
	gen2 := m.beginStart()
	if _, ok := m.installConn(gen2, cfg, conn, st); !ok {
		t.Fatal("Close 后新代次应允许装入连接")
	}
	if got := m.ListServerStatuses(); len(got) != 1 || !got[0].Connected {
		t.Fatalf("新代次状态应写入，实际 %+v", got)
	}

	// 后续 Start 取代旧代次，旧代次的延迟安装与状态追加均须被拒。
	gen3 := m.beginStart()
	if _, ok := m.installConn(gen2, cfg, conn, st); ok {
		t.Fatal("被新 Start 取代的代次不得再装入连接")
	}
	m.appendStatusIfActive(gen2, ServerStatus{ID: "stale"})
	if _, ok := m.installConn(gen3, cfg, conn, st); !ok {
		t.Fatal("当前代次应允许装入连接")
	}
	if got := m.ListServerStatuses(); len(got) != 2 || !got[1].Connected {
		t.Fatalf("过期代次不应混入状态，实际 %+v", got)
	}
}
