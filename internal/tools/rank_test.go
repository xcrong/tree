package tools

import (
	"strings"
	"testing"
)

func TestRankDocumentsBM25Weights(t *testing.T) {
	docs := []SearchDocument{
		{Name: "mcp_github_search_issues", Text: "Search issues and pull requests in a GitHub repository", NamespaceText: "github issue tracking"},
		{Name: "mcp_docs_get_guide", Text: "Read the GitHub issues guide documentation", NamespaceText: "docs"},
		{Name: "mcp_jira_list_issues", Text: "List all issues in a Jira project", NamespaceText: "jira issue tracker"},
		{Name: "grep", Text: "Search file contents for a pattern", NamespaceText: ""},
		{Name: "ls", Text: "List directory contents", NamespaceText: ""},
	}
	got := RankDocuments("github issue", docs, 8)
	t.Logf("query %q rank=%v", "github issue", got)
	if len(got) < 2 {
		t.Fatalf("应命中多个候选，实际 %v", got)
	}
	if got[0] != "mcp_github_search_issues" {
		t.Fatalf("github issue 应把 mcp_github_search_issues 排第一（名字权重3 + 局部名 bonus），实际 %v", got)
	}
	// name 权重 = 3（单次正文最高约 K1+1=2.2），故正文多次提及 github 不应盖过名字命中。
	if got[1] != "mcp_docs_get_guide" && got[1] != "mcp_jira_list_issues" {
		t.Fatalf("次优应为同时命中两词的另一工具，实际 %v", got)
	}
	// 覆盖度优先于分数：两个词都命中的工具排在只命中高频词的工具前。
	exact := RankDocuments("grep", docs, 8)
	if len(exact) == 0 || exact[0] != "grep" {
		t.Fatalf("精确名查询 grep 应置顶，实际 %v", exact)
	}
	if none := RankDocuments("zzzz not_a_term", docs, 8); len(none) != 0 {
		t.Fatalf("无匹配应返回空，实际 %v", none)
	}
	if limit := RankDocuments("issue", docs, 2); len(limit) != 2 {
		t.Fatalf("limit=2 应返回 2 条，实际 %v", limit)
	}
}

func TestToolSearchTextAndTokenize(t *testing.T) {
	d := ToolDef{
		Name:        "mcp_peekaboo__screenshot",
		Description: "Take a screenshot of the app window",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"windowTitle": map[string]any{"type": "string", "description": "Window title to capture"},
				"nested":      map[string]any{"$ref": "#/$defs/opts"},
			},
			"$defs": map[string]any{
				"opts": map[string]any{"properties": map[string]any{"scaleFactor": map[string]any{"type": "number"}}},
			},
		},
	}
	text := ToolSearchText(d)
	for _, want := range []string{"windowTitle", "Window title to capture", "scaleFactor"} {
		if !strings.Contains(text, want) {
			t.Fatalf("ToolSearchText 缺 %q: %s", want, text)
		}
	}
	// camelCase 与复数归一：issues→issue、windowTitle→window/title。
	terms := tokenize("searchIssues windowTitle")
	joined := " " + strings.Join(terms, " ") + " "
	for _, want := range []string{" search ", " issue ", " window ", " title "} {
		if !strings.Contains(joined, want) {
			t.Fatalf("tokenize(%q)=%v 缺 %q", "searchIssues windowTitle", terms, want)
		}
	}
	cjk := tokenize("搜索问题")
	if len(cjk) < 4 {
		t.Fatalf("中文应切单字与双字，实际 %v", cjk)
	}
}

func TestRankDocumentsNamespaceWeight(t *testing.T) {
	docs := []SearchDocument{
		{Name: "mcp_billing_invoice", Text: "Get an invoice", NamespaceText: "billing payments"},
		{Name: "mcp_docs_read", Text: "Read documentation", NamespaceText: "docs"},
	}
	got := RankDocuments("billing", docs, 2)
	if got[0] != "mcp_billing_invoice" {
		t.Fatalf("namespace 文本权重 0.5 应让 billing 命中排首，实际 %v", got)
	}
}
