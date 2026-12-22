package mcp

import (
	"context"
	"strings"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/xcrong/tree/internal/tools"
)

// MCP 工具注册名不变，但默认 deferred + 命名空间归属，pending 在连接前登记、连接后 settled。
func TestRegisterToolsDeferredNamespaceAndPending(t *testing.T) {
	reg := tools.NewRegistry()
	m := NewManager()
	cfg := ServerConfig{ID: "docs", URL: "https://example.invalid/mcp", Enabled: true}
	m.RegisterPendingNamespaces([]ServerConfig{cfg}, reg)

	pending := reg.PendingNamespaces()
	if len(pending) != 1 || pending[0].Namespace.Name != "mcp_docs" {
		t.Fatalf("应登记 pending namespace mcp_docs，实际 %+v", pending)
	}
	select {
	case <-pending[0].Ready():
		t.Fatal("连接前 pending 不应 settled")
	default:
	}

	remote := []*sdkmcp.Tool{{Name: "search", Description: "Search docs", Annotations: &sdkmcp.ToolAnnotations{ReadOnlyHint: true}}}
	got := m.registerTools(cfg, newServerConn(cfg, nil), remote, reg, namespaceOf(cfg, nil))
	if len(got) != 1 || got[0].RegisteredName != "mcp_docs_search" {
		t.Fatalf("注册名应保持 mcp_<server>_<tool>: %+v", got)
	}
	def, ok := reg.Get("mcp_docs_search")
	if !ok {
		t.Fatal("注册表缺 mcp_docs_search")
	}
	if def.Exposure != tools.ExposureDeferred {
		t.Fatalf("MCP 工具默认 deferred，实际 %q", def.Exposure)
	}
	if def.Namespace == nil || def.Namespace.Name != "mcp_docs" || !def.ReadOnly {
		t.Fatalf("namespace/readOnly 不符: %+v", def.Namespace)
	}

	// 通过 Handler 调用仍走原 callTool 路径（此处仅验证参数校验先于网络）。
	if _, err := def.Handler(context.Background(), "not-json"); err == nil {
		t.Fatal("非法参数应经 Handler 报错")
	}

	reg.ResolvePending(pending[0], nil)
	select {
	case <-pending[0].Ready():
	default:
		t.Fatal("ResolvePending 后应 settled")
	}
	if len(reg.PendingNamespaces()) != 0 {
		t.Fatal("settled 后不应再出现在 pending 列表")
	}
}

func TestNamespaceOfAndServerSummary(t *testing.T) {
	cfg := ServerConfig{ID: "my-docs"}
	ns := namespaceOf(cfg, nil)
	if ns.Name != "mcp_my_docs" {
		t.Fatalf("namespace 名不符: %s", ns.Name)
	}
	found := false
	for _, a := range ns.Aliases {
		if a == "my-docs" {
			found = true
		}
	}
	if !found {
		t.Fatalf("alias 应含原始 server id: %v", ns.Aliases)
	}
	s := serverSummary("GitHub MCP Server usage rules:\nSearch issues and PRs.\nMore details", nil)
	if s != "Search issues and PRs." {
		t.Fatalf("serverSummary 应跳过标题行，实际 %q", s)
	}
	if !strings.Contains(namespaceOf(ServerConfig{ID: "docs"}, nil).Description, "docs") {
		t.Fatal("无 instructions 时应以 server id 作摘要")
	}
}
