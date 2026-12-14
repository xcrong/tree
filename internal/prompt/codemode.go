package prompt

import (
	"fmt"
	"sort"
	"strings"

	"github.com/xcrong/tree/internal/tools"
)

// CodemodeSection renders the codemode JS surface from the actual registry
// schemas, so the declarations handed to the model cannot drift from the
// parameters the nested calls really accept. callable 是片段内可经 tools.*
// 直调的工具，all 是注册表全量（含 spawn/codemode 与运行时 MCP 工具），供
// ALL_TOOLS 名单与发现面声明使用——声明以本 section 为唯一真相源，手写副本禁止。
func CodemodeSection(callable, all []tools.ToolDef) string {
	if len(callable) == 0 {
		return ""
	}
	names := make([]string, 0, len(callable))
	hasWrite := false
	for _, t := range callable {
		names = append(names, "tools."+t.Name)
		if !t.ReadOnly {
			hasWrite = true
		}
	}
	var b strings.Builder
	b.WriteString("<codemode>\n")
	fmt.Fprintf(&b, "Reachable in JS: %s (each returns Promise<string>). Combine many calls in one codemode snippet instead of one tool round trip per call; nested results stay inside the snippet and only text()/console/return output comes back.\n", strings.Join(names, ", "))
	if hasWrite {
		b.WriteString("code runs as a JS async function body: top-level await and return are allowed; there is no fs/network/timers/event loop, and codemode/spawn are unavailable inside. write/edit/exec are callable: every nested write is audited (Diff) and repo-locked individually. Throw an Error to fail the snippet, call exit(value) to stop early with value as output. If the script emits no text()/console/return output, the nested tool results are joined and returned instead.\n")
	} else {
		// scout 等只读 SubThread只声明只读工具：文案随声明集走，避免声明说能写而执行点必拒的假承诺。
		b.WriteString("code runs as a JS async function body: top-level await and return are allowed; there is no fs/network/timers/event loop, and codemode/spawn plus any write tool are unavailable inside (this SubThread is read-only). Throw an Error to fail the snippet, call exit(value) to stop early with value as output. If the script emits no text()/console/return output, the nested tool results are joined and returned instead.\n")
	}
	b.WriteString("declare const tools: {\n")
	for _, t := range callable {
		props, required := tsProps(t.Parameters)
		optional := ""
		if len(required) == 0 {
			optional = "?"
		}
		fmt.Fprintf(&b, "  %s(args%s: %s): Promise<string>;\n", t.Name, optional, props)
	}
	b.WriteString("};\n")
	b.WriteString("declare function text(...parts: unknown[]): void;\n")
	b.WriteString("declare const console: { log(...parts: unknown[]): void; info(...parts: unknown[]): void; warn(...parts: unknown[]): void; error(...parts: unknown[]): void; debug(...parts: unknown[]): void };\n")
	b.WriteString("declare function store(key: string, value: unknown): void;\n")
	b.WriteString("declare function load(key: string): any;\n")
	b.WriteString("declare function exit(value?: unknown): never;\n")
	b.WriteString("Quoting: JS template literals cannot contain unescaped backticks (common in Go struct tags): escape each inner backtick as \\` or prefer a single direct edit/write call for such content.\n")
	// 发现面声明：工具（尤其运行时注册的 MCP 工具）不在静态 tools.* 里时靠这组全局自助发现，
	// 匹配只用名字前缀（见 engine 注入处注释）：按名找工具不需要全文排序的不可预测性。
	if len(all) == 0 {
		all = callable
	}
	allNames := make([]string, 0, len(all))
	for _, t := range all {
		allNames = append(allNames, fmt.Sprintf("%q", t.Name))
	}
	fmt.Fprintf(&b, "declare const ALL_TOOLS: readonly [%s];\n", strings.Join(allNames, ", "))
	b.WriteString("interface ToolInfo { name: string; description: string; readOnly: boolean; parameters: Record<string, unknown> }\n")
	b.WriteString("declare function api(tool: string, args?: Record<string, unknown>): Promise<string>;\n")
	b.WriteString("declare function api(opts: { query: string } | { namespace: string } | { tool: string; args?: Record<string, unknown> }): Promise<string>;\n")
	b.WriteString("declare function searchTools(query: string): ToolInfo[];\n")
	b.WriteString("declare function describeTool(name: string): ToolInfo | undefined;\n")
	b.WriteString("declare function describeNamespace(namespace: string): ToolInfo[];\n")
	b.WriteString("Discovery: searchTools(query) matches tool names by case-insensitive prefix (empty returns all); describeTool(name) returns one ToolInfo or undefined; describeNamespace(ns) lists tools named ns, ns_*, or ns.*; api(tool,args) / api({tool,args}) dispatch any callable tool by name (including tools.* aliases and MCP tools), api({query}) and api({namespace}) resolve to the matching ToolInfo list as JSON.\n")
	b.WriteString("</codemode>")
	return b.String()
}

// tsProps renders a JSON-schema object as a TS object type with required
// fields unmarked and the rest optional; unknown shapes degrade to a
// permissive record instead of guessing narrower.
func tsProps(params map[string]any) (string, map[string]bool) {
	required := map[string]bool{}
	if params != nil {
		switch req := params["required"].(type) {
		case []string:
			for _, r := range req {
				required[r] = true
			}
		case []any:
			for _, r := range req {
				if s, ok := r.(string); ok {
					required[s] = true
				}
			}
		}
	}
	props, _ := params["properties"].(map[string]any)
	if len(props) == 0 {
		return "Record<string, unknown>", required
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		mark := "?"
		if required[k] {
			mark = ""
		}
		parts = append(parts, fmt.Sprintf("%s%s: %s", tsIdent(k), mark, tsType(props[k])))
	}
	return "{ " + strings.Join(parts, "; ") + " }", required
}

// tsType maps the small JSON-schema subset our tools use onto TS types.
func tsType(schema any) string {
	m, ok := schema.(map[string]any)
	if !ok {
		return "unknown"
	}
	if anyOf, ok := m["anyOf"].([]any); ok && len(anyOf) > 0 {
		parts := make([]string, 0, len(anyOf))
		for _, sub := range anyOf {
			parts = append(parts, tsType(sub))
		}
		return strings.Join(parts, " | ")
	}
	switch m["type"].(string) {
	case "string":
		return "string"
	case "integer", "number":
		return "number"
	case "boolean":
		return "boolean"
	case "object":
		if _, has := m["properties"]; has {
			t, _ := tsProps(m)
			return t
		}
		return "Record<string, unknown>"
	case "array":
		item := "unknown"
		if _, has := m["items"]; has {
			item = tsType(m["items"])
		}
		if strings.Contains(item, " | ") {
			item = "(" + item + ")"
		}
		return item + "[]"
	default:
		return "unknown"
	}
}

// tsIdent quotes property names that are not bare TS identifiers.
func tsIdent(name string) string {
	for i, r := range name {
		ok := r == '_' || r == '$' || ('A' <= r && r <= 'Z') || ('a' <= r && r <= 'z') || (i > 0 && '0' <= r && r <= '9')
		if !ok {
			return fmt.Sprintf("%q", name)
		}
	}
	if name == "" {
		return `""`
	}
	return name
}
