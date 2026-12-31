package prompt

import (
	"fmt"
	"sort"
	"strings"

	"github.com/xcrong/tree/internal/tools"
)

// CodemodeMode 控制 direct 声明在 prompt 里的呈现：on=正常声明，only=隐藏 direct
// 声明、强制经 codemode 脚本调用（codemode 自身仍声明）。
const (
	CodemodeModeOn   = "on"
	CodemodeModeOnly = "only"
)

// CodemodeSectionOpts 是 <codemode> section 的输入：所有声明由注册表 schema 渲染，
// deferred 工具按 namespace 折叠成一行，避免把全量工具名堆进每次请求。
type CodemodeSectionOpts struct {
	Callable     []tools.ToolDef           // tools.* 显式可调工具（内置 direct 集）
	Namespaces   []tools.ToolNamespace     // 已注册工具的命名空间
	Pending      []*tools.PendingNamespace // 连接中的命名空间
	Mode         string                    // on | only
	InlineBudget int                       // 估算 token 预算，0 表示只列名字不内联声明
	ListedDirect []tools.ToolDef           // mode=only 时被隐藏的 direct 工具声明，须在 section 内联
	ReadOnlyOnly bool                      // explorer 等只读场景：文案不承诺写能力
}

const charsPerToken = 4

// CodemodeSection renders the codemode JS surface from the actual registry
// schemas, so the declarations handed to the model cannot drift from the
// parameters the nested calls really accept. ALL_TOOLS 名单不进 prompt（脚本内
// 仍提供该全局以兼容既有脚本），deferred 工具按 namespace 折叠展示。
func CodemodeSection(opts CodemodeSectionOpts) string {
	if len(opts.Callable) == 0 && len(opts.Namespaces) == 0 && len(opts.Pending) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<codemode>\n")
	names := make([]string, 0, len(opts.Callable))
	for _, t := range opts.Callable {
		names = append(names, "tools."+t.Name)
	}
	hasWrite, hasSpawn := false, false
	for _, t := range opts.Callable {
		if !t.ReadOnly {
			hasWrite = true
		}
		if t.Name == "spawn" {
			hasSpawn = true
		}
	}
	if len(names) > 0 {
		fmt.Fprintf(&b, "Reachable in JS: %s (each returns Promise<string>). Combine many calls in one codemode snippet instead of one tool round trip per call; nested results stay inside the snippet and only text()/console/return output comes back. Only the codemode call itself requires description as its first argument (before code): one short sentence (aim ≤20 chars) saying what the snippet does and the expected result — never a paragraph. Nested tools.* calls may omit description (the top-level sentence covers the snippet); add one only when a nested call needs its own intent recorded.\n", strings.Join(names, ", "))
	} else {
		b.WriteString("Tools reachable in JS are listed by namespace below; call them via api(...) or after describeTool(...).\n")
	}
	unavailable := "and codemode/spawn are unavailable inside"
	if hasSpawn {
		unavailable = "and codemode is unavailable inside"
	}
	if hasWrite && !opts.ReadOnlyOnly {
		fmt.Fprintf(&b, "code runs as a JS async function body: top-level await and return are allowed; there is no fs/network/timers/event loop, %s. write/edit/exec are callable: every nested write is audited (Diff) and repo-locked individually. Throw an Error to fail the snippet, call exit(value) to stop early with value as output. If the script emits no text()/console/return output, the nested tool results are joined and returned instead.\n", unavailable)
		if hasSpawn {
			b.WriteString("tools.spawn is fire-and-forget: it returns immediately with {subthreadId, title, taskId}; child results are queued and arrive after this turn finishes as done blocks, one done per turn — they never interrupt the current turn, so do not poll or wait for them. A parent Thread can have at most 4 running SubThreads, extra calls are rejected (try/catch each call in the script). Control spawned children with tools.sub_list / tools.sub_steer / tools.sub_interrupt / tools.sub_btw.\n")
		}
	} else {
		b.WriteString("code runs as a JS async function body: top-level await and return are allowed; there is no fs/network/timers/event loop, and codemode/spawn plus any write tool are unavailable inside (read-only SubThread). Throw an Error to fail the snippet, call exit(value) to stop early with value as output. If the script emits no text()/console/return output, the nested tool results are joined and returned instead.\n")
	}
	// mode=only 时 direct 声明已从 provider Tools 移除，section 内联其 TS 签名，
	// 模型才能知道脚本里该怎么传参（pi 的 inline 集合同口径）。
	inline := map[string]bool{}
	for _, t := range opts.ListedDirect {
		inline[t.Name] = true
	}
	inlineNames := make([]string, 0, len(inline))
	for n := range inline {
		inlineNames = append(inlineNames, n)
	}
	sort.Strings(inlineNames)
	if len(inlineNames) > 0 {
		b.WriteString("declare const tools: {\n")
		for _, n := range inlineNames {
			for _, t := range opts.ListedDirect {
				if t.Name == n {
					fmt.Fprintf(&b, "  %s\n", ToolSignature(t))
				}
			}
		}
		b.WriteString("};\n")
	} else if len(opts.Callable) > 0 {
		// 无声明时不输出空 declare 块：上文已列出 tools.* 可达名，
		// 具体签名由 describeTool 按需查询。
		decls := selectDeclarations(opts.Callable, opts.InlineBudget)
		if len(decls) > 0 {
			b.WriteString("declare const tools: {\n")
			for _, entry := range decls {
				fmt.Fprintf(&b, "  %s\n", entry)
			}
			b.WriteString("};\n")
		}
	}
	b.WriteString("declare function text(...parts: unknown[]): void;\n")
	b.WriteString("declare const console: { log(...parts: unknown[]): void; info(...parts: unknown[]): void; warn(...parts: unknown[]): void; error(...parts: unknown[]): void; debug(...parts: unknown[]): void };\n")
	b.WriteString("declare function store(key: string, value: unknown): void;\n")
	b.WriteString("declare function load(key: string): any;\n")
	b.WriteString("declare function exit(value?: unknown): never;\n")
	b.WriteString("Quoting: JS template literals cannot contain unescaped backticks (common in Go struct tags): escape each inner backtick as \\` or prefer a single direct edit/write call for such content.\n")

	// namespace 只列名字（排序稳定）：工具数、连接态、server 描述都是连接完成前后会变的，
	// 写进 prompt 会让 system 前缀随 MCP 就绪漂移、打掉 provider 的 prompt 缓存。
	// 要靠内容判断 namespace 时走脚本内 searchTools（BM25 覆盖 namespace 与工具描述）
	// 或 describeNamespace(ns)；连接中的 namespace 同名等待，api 最多等 60s。
	nset := map[string]bool{}
	for _, ns := range opts.Namespaces {
		if ns.Name != "" {
			nset[ns.Name] = true
		}
	}
	for _, p := range opts.Pending {
		if p != nil && p.Namespace.Name != "" {
			nset[p.Namespace.Name] = true
		}
	}
	nsNames := make([]string, 0, len(nset))
	for n := range nset {
		nsNames = append(nsNames, n)
	}
	sort.Strings(nsNames)
	if len(nsNames) > 0 {
		b.WriteString("Namespaces of deferred tools scripts can call (details via describeNamespace(ns) or api(\"<namespace>\"); a connecting namespace answers calls once ready, waiting up to 60s):\n")
		for _, n := range nsNames {
			fmt.Fprintf(&b, "- %s\n", n)
		}
	}

	// 全量名单只作脚本内运行时全局（见 engine 注入），prompt 里仅给类型，
	// 兼容 ALL_TOOLS 写法但不付每次请求的 token。
	b.WriteString("declare const ALL_TOOLS: readonly string[];\n")
	b.WriteString("interface ToolInfo { name: string; description: string; readOnly: boolean; namespace?: string; signature: string; parameters?: Record<string, unknown> }\n")
	b.WriteString("interface NamespaceInfo { name: string; description?: string; instructions?: string; tools: string[] }\n")
	b.WriteString("declare function api(tool: string, args?: Record<string, unknown>): Promise<string>;\n")
	b.WriteString("declare function api(opts: { query: string; namespace?: string; limit?: number } | { namespace: string } | { tool: string; args?: Record<string, unknown> }): Promise<string>;\n")
	b.WriteString("declare function searchTools(query: string, options?: { limit?: number; namespace?: string }): ToolInfo[];\n")
	b.WriteString("declare function describeTool(name: string): ToolInfo | undefined;\n")
	b.WriteString("declare function describeNamespace(namespace: string): NamespaceInfo | undefined;\n")
	b.WriteString("Discovery: searchTools(query) ranks by BM25 over name/description/parameters/namespace (default limit 8; empty query returns all); describeTool(name) returns a compact TS signature and raw parameters schema with description/readOnly/namespace; describeNamespace(ns) returns {name, description?, instructions?, tools}; api(tool,args)/api({tool,args}) and tools.<name>(args) both dispatch any callable tool by name (built-ins and deferred/MCP tools alike), api({query})/api({namespace}) resolve to the matching ToolInfo list as JSON, api(\"<namespace>\") waits up to 60s while connecting.\n")
	b.WriteString("</codemode>")
	return b.String()
}

// selectDeclarations 按估算 token 轮流从每个工具取最便宜的声明，直到预算耗尽，
// 让短签名的工具先出现，而不是被头部几个长 schema 吃光。
func selectDeclarations(defs []tools.ToolDef, budget int) []string {
	if budget <= 0 {
		return nil
	}
	type entry struct {
		text string
		cost int
	}
	queues := make([][]entry, 0, len(defs))
	for _, d := range defs {
		text := ToolSignature(d)
		queues = append(queues, []entry{{text: text, cost: (len(text) + charsPerToken - 1) / charsPerToken}})
	}
	sort.Slice(queues, func(i, j int) bool { return queues[i][0].cost < queues[j][0].cost })
	var shown []string
	remaining := budget
	active := queues
	for len(active) > 0 {
		next := active[:0]
		for _, q := range active {
			if q[0].cost > remaining {
				continue
			}
			remaining -= q[0].cost
			shown = append(shown, q[0].text)
			q = q[1:]
			if len(q) > 0 {
				next = append(next, q)
			}
		}
		active = next
	}
	sort.Strings(shown)
	return shown
}

// ToolSignature renders one compact TS declaration for a tool, shared by the
// prompt section and describeTool()/api() so the two cannot drift.
func ToolSignature(d tools.ToolDef) string {
	props, _ := tsProps(d.Parameters)
	optional := ""
	if !hasRequired(d.Parameters) {
		optional = "?"
	}
	return fmt.Sprintf("tools.%s(args%s: %s): Promise<string>;", d.Name, optional, props)
}

func hasRequired(params map[string]any) bool {
	if params == nil {
		return false
	}
	switch req := params["required"].(type) {
	case []string:
		return len(req) > 0
	case []any:
		return len(req) > 0
	}
	return false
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
	// description 恒排签名首位：模型写 JS 调用时先写一句话意图再填其余参数（反思在前）；
	// 其 schema 说明不进签名注释（section 已统一交代，省预算）。
	for i, k := range keys {
		if k == tools.CallDescriptionField && i > 0 {
			copy(keys[1:i+1], keys[:i])
			keys[0] = k
			break
		}
	}
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		mark := "?"
		// codemode 嵌套调用 description 可选（顶层一句覆盖整段），签名标 ? 不误导模型逐句写。
		if required[k] && k != tools.CallDescriptionField {
			mark = ""
		}
		comment := tsFieldComment(props[k])
		if k == tools.CallDescriptionField {
			comment = ""
		}
		parts = append(parts, fmt.Sprintf("%s%s: %s%s", tsIdent(k), mark, tsType(props[k]), comment))
	}
	return "{ " + strings.Join(parts, "; ") + " }", required
}

// tsFieldComment 把 schema 里的字段说明单行化后作为 TS 行内注释渲染：
// 延迟工具不下发 schema，模型对参数含义全靠签名里的这段注释；无说明时保持原签名不变。
func tsFieldComment(schema any) string {
	m, ok := schema.(map[string]any)
	if !ok {
		return ""
	}
	desc, ok := m["description"].(string)
	if !ok {
		return ""
	}
	desc = strings.Join(strings.Fields(desc), " ")
	desc = strings.ReplaceAll(desc, "*/", "* /")
	if desc == "" {
		return ""
	}
	return " /* " + desc + " */"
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
