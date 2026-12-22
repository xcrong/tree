package prompt

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/tools"
)

func TestCodemodeSectionFoldsNamespaces(t *testing.T) {
	reg := tools.NewRegistry()
	all := reg.List()
	var callable []tools.ToolDef
	for _, d := range all {
		if d.Name != "codemode" && d.Name != "spawn" {
			callable = append(callable, d)
		}
	}
	nsGitHub := tools.ToolNamespace{Name: "mcp_github", Description: "GitHub issues and repositories"}
	nsDocs := tools.ToolNamespace{Name: "mcp_docs", Description: "Documentation search"}
	withTools := all
	for i := 0; i < 30; i++ {
		withTools = append(withTools, tools.ToolDef{
			Name:      fmt.Sprintf("mcp_github_tool_%02d", i),
			Exposure:  tools.ExposureDeferred,
			Namespace: &nsGitHub,
		}, tools.ToolDef{
			Name:      fmt.Sprintf("mcp_docs_tool_%02d", i),
			Exposure:  tools.ExposureDeferred,
			Namespace: &nsDocs,
		})
	}
	got := CodemodeSection(CodemodeSectionOpts{Callable: callable, Namespaces: []tools.ToolNamespace{nsGitHub, nsDocs}})
	for _, want := range []string{"- mcp_github\n", "- mcp_docs\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("section 缺 namespace 行 %q", want)
		}
	}
	if strings.Contains(got, "mcp_github_tool_") || strings.Contains(got, "mcp_docs_tool_") {
		t.Fatal("section 不应堆全量 deferred 工具名")
	}
	if strings.Contains(got, `"read", "ls"`) {
		t.Fatal("section 不应内联 ALL_TOOLS 全量名单")
	}
	// namespace 行只留名字：工具数/连接态/server 描述在连接完成前后会变，
	// 写进 prompt 会让 system 前缀漂移、打掉 provider 的 prompt 缓存。
	if strings.Contains(got, "(30 tools)") || strings.Contains(got, "(0 tools)") || strings.Contains(got, "connecting;") {
		t.Fatalf("namespace 行不得含工具数或连接态: %q", got)
	}
	if strings.Contains(got, "GitHub issues and repositories") || strings.Contains(got, "Documentation search") {
		t.Fatalf("namespace 描述不进 prompt（走 describeNamespace/searchTools）: %q", got)
	}

	// 连接中（pending）与连接完成（工具已注册、描述/instructions 到位）的 section 必须逐字节一致：
	// 只要 namespace 名字集合不变，system 前缀就稳定，缓存不被 MCP 就绪打断。
	pending := &tools.PendingNamespace{Namespace: tools.ToolNamespace{Name: "mcp_docs"}}
	before := CodemodeSection(CodemodeSectionOpts{
		Callable:   callable,
		Namespaces: []tools.ToolNamespace{nsGitHub},
		Pending:    []*tools.PendingNamespace{pending},
	})
	if before != got {
		t.Fatalf("连接前后 section 应逐字节一致（前缀缓存稳定）:\nbefore=%q\nafter=%q", before, got)
	}

	// 对照旧口径：ALL_TOOLS 名单含全部 60 个 MCP 名字、无 namespace 折叠行。
	oldNames := make([]string, 0, len(withTools))
	for _, d := range withTools {
		oldNames = append(oldNames, fmt.Sprintf("%q", d.Name))
	}
	oldAllLine := fmt.Sprintf("declare const ALL_TOOLS: readonly [%s];\n", strings.Join(oldNames, ", "))
	newAllLine := "declare const ALL_TOOLS: readonly string[];\n"
	if len(newAllLine) >= len(oldAllLine) {
		t.Fatal("旧 ALL_TOOLS 名单口径应比现在更长")
	}
	t.Logf("60 MCP tools: folded section ~%d tokens; removed ALL_TOOLS list ~%d chars",
		len(got)/4, len(oldAllLine)-len(newAllLine))
	// 真实成本还包括 provider Tools/<tools>：此前每个 MCP 工具都会带完整描述与 schema 下发。
	mcpDef := tools.ToolDef{
		Name:        "mcp_github_search_issues",
		Description: "Search issues and pull requests in a GitHub repository by query, state and labels. Returns matching issues with title, number, body and URL.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"q":     map[string]any{"type": "string", "description": "GitHub search query"},
				"state": map[string]any{"type": "string", "description": "open or closed"},
				"limit": map[string]any{"type": "number", "description": "Maximum number of results"},
			},
			"required": []string{"q"},
		},
	}
	b, _ := json.Marshal(map[string]any{"name": mcpDef.Name, "description": mcpDef.Description, "parameters": mcpDef.Parameters})
	perToolTokens := len(b) / 4
	t.Logf("per MCP tool provider declaration ~%d tokens; 60 tools ~%d tokens removed from Tools/<tools>",
		perToolTokens, perToolTokens*60)
}
