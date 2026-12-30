package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

func registerTestMCPTool(reg *tools.Registry, name, desc, nsName string, handler func(context.Context, string) (tools.Result, error)) {
	ns := tools.ToolNamespace{Name: nsName, Aliases: []string{strings.TrimPrefix(nsName, "mcp_")}, Description: "GitHub issue tools", Instructions: "Use for repository issues"}
	reg.Register(tools.ToolDef{
		Name:        name,
		Description: desc,
		Parameters:  map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}},
		Handler:     handler,
		Exposure:    tools.ExposureDeferred,
		Namespace:   &ns,
	})
}

func toolsSectionAndCodemode(t *testing.T, req *providers.ChatReq) (string, string) {
	t.Helper()
	if req == nil || len(req.Messages) == 0 || len(req.Messages[0].Blocks) == 0 {
		t.Fatal("buildReq 缺首条 system 消息")
	}
	sys := req.Messages[0].Blocks[0].Text
	idx := strings.Index(sys, "<codemode>")
	if idx < 0 {
		return sys, ""
	}
	return sys[:idx], sys[idx:]
}

// 暴露模型：deferred MCP 工具不进 provider Tools/<tools>，
// <codemode> 按 namespace 折叠成一行，ALL_TOOLS 全量名单不进 prompt。
func TestCodemodeExposureAndNamespaceSection(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	registerTestMCPTool(e.registry, "mcp_github_search_issues", "Search GitHub issues", "mcp_github", nil)
	registerTestMCPTool(e.registry, "mcp_github_get_issue", "Get a GitHub issue", "mcp_github", nil)
	registerTestMCPTool(e.registry, "mcp_docs_search", "Search docs", "mcp_docs", nil)

	req := e.buildReq(th.ID)
	toolNames := map[string]bool{}
	for _, td := range req.Tools {
		toolNames[td.Name] = true
	}
	for _, n := range []string{"read", "write", "codemode", "spawn"} {
		if !toolNames[n] {
			t.Fatalf("direct/model-only 工具 %s 应进 provider Tools", n)
		}
	}
	if toolNames["mcp_github_search_issues"] || toolNames["mcp_docs_search"] {
		t.Fatalf("deferred MCP 工具不应进 provider Tools: %v", req.Tools)
	}
	toolsSec, cmSec := toolsSectionAndCodemode(t, req)
	if strings.Contains(toolsSec, "mcp_github") || strings.Contains(toolsSec, "mcp_docs") {
		t.Fatalf("<tools> 不应含 deferred MCP 工具: %s", toolsSec)
	}
	// namespace 行只列名字：工具数与连接态留给脚本侧 describeNamespace/api，
	// 免得 MCP 就绪前后 system 前缀漂移打断 prompt 缓存。
	if !strings.Contains(cmSec, "- mcp_github\n") || !strings.Contains(cmSec, "- mcp_docs\n") {
		t.Fatalf("<codemode> 应按 namespace 折叠: %s", cmSec)
	}
	if strings.Contains(cmSec, "(2 tools)") || strings.Contains(cmSec, "(1 tools)") || strings.Contains(cmSec, "connecting;") {
		t.Fatalf("<codemode> namespace 行不得含工具数/连接态: %s", cmSec)
	}
	if strings.Contains(cmSec, "mcp_github_search_issues") || strings.Contains(cmSec, `"mcp_github_get_issue"`) {
		t.Fatalf("<codemode> 不应堆全量工具名: %s", cmSec)
	}
	if !strings.Contains(cmSec, "declare const ALL_TOOLS: readonly string[];") {
		t.Fatalf("<codemode> 应只声明 ALL_TOOLS 类型（名单留在脚本里）")
	}
}

// BM25 发现面：searchTools/describeTool/describeNamespace/api({query}) + 按名分发。
func TestCodemodeDiscoveryGlobals(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	called := ""
	registerTestMCPTool(e.registry, "mcp_github_search_issues", "Search issues and pull requests in a GitHub repository", "mcp_github",
		func(_ context.Context, argsJSON string) (tools.Result, error) {
			called = argsJSON
			return tools.Result{Output: "issue#42"}, nil
		})
	registerTestMCPTool(e.registry, "mcp_docs_read_guide", "Read the documentation guide", "mcp_docs", nil)

	code := `
const hits = searchTools("github issue");
if (hits[0].name !== "mcp_github_search_issues") throw new Error("BM25 top=" + hits[0].name);
if (!hits[0].signature.includes("Promise<string>") || hits[0].namespace !== "mcp_github" || hits[0].readOnly !== false) throw new Error("ToolInfo=" + JSON.stringify(hits[0]));
const info = describeTool("tools.read");
if (!info || info.name !== "read" || !info.signature.includes("tools.read(")) throw new Error("describeTool=" + JSON.stringify(info));
const ns = describeNamespace("github");
if (!ns || ns.name !== "mcp_github" || !ns.tools.includes("mcp_github_search_issues") || !ns.instructions.includes("issues")) throw new Error("describeNamespace=" + JSON.stringify(ns));
const q = JSON.parse(await api({query: "github issue"}));
if (q[0].name !== "mcp_github_search_issues") throw new Error("api query=" + JSON.stringify(q));
if (!ALL_TOOLS.includes("mcp_github_search_issues")) throw new Error("ALL_TOOLS missing MCP tool");
const r = await api("tools.read", {path:"a.txt"});
if (!r.includes("hello alpha")) throw new Error("api tools.read=" + r);
const m = await api("mcp_github_search_issues", {q:"tree"});
if (m !== "issue#42") throw new Error("api MCP=" + m);
// deferred MCP 工具也挂在 tools 上（pi 的 ctx.tools 口径），不必只靠 api() 分发。
const d = await tools.mcp_github_search_issues({q:"direct"});
if (d !== "issue#42") throw new Error("tools.<mcp>=" + d);
text("discovery-ok");
`
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, code))
	if res.IsErr {
		t.Fatalf("发现面脚本应成功: %q", res.Output)
	}
	if res.Output != "discovery-ok" {
		t.Fatalf("输出不符: %q", res.Output)
	}
	if called != `{"q":"direct"}` {
		t.Fatalf("MCP Handler 未按最后一次调用参数执行，实际 %s", called)
	}
}

// pending namespace：等待工具到齐后按名解析，等待期间不阻塞脚本其它逻辑。
func TestCodemodePendingNamespaceWait(t *testing.T) {
	e, th, dir := codemodeSetup(t)
	oldWait := codemodePendingWait
	codemodePendingWait = 2 * time.Second
	defer func() { codemodePendingWait = oldWait }()

	p := e.registry.RegisterPending(tools.ToolNamespace{Name: "mcp_docs", Aliases: []string{"docs", "mcp__docs"}})
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(60 * time.Millisecond)
		registerTestMCPTool(e.registry, "mcp_docs_search", "Search docs", "mcp_docs",
			func(_ context.Context, _ string) (tools.Result, error) { return tools.Result{Output: "doc:ok"}, nil })
		e.registry.ResolvePending(p, nil)
	}()

	start := time.Now()
	code := `
const slow = api("docs.search", {q:"hello"});
const fast = await tools.read({path:"a.txt"});
text("fast=" + fast.trim() + ";slow=" + await slow);
`
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, code))
	<-done
	elapsed := time.Since(start)
	if res.IsErr {
		t.Fatalf("pending 解析后调用应成功（耗时 %s）: %q", elapsed, res.Output)
	}
	if !strings.Contains(res.Output, "fast=hello alpha") || !strings.Contains(res.Output, "slow=doc:ok") {
		t.Fatalf("应同时含非阻塞 fast 结果与等待后 slow 结果: %q", res.Output)
	}
	if elapsed < 50*time.Millisecond {
		t.Fatalf("应真等到 namespace settled，耗时仅 %s", elapsed)
	}
	_ = dir
}

// pending 失败与超时均给出明确错误，不静默吞掉。
func TestCodemodePendingFailureAndTimeout(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	oldWait := codemodePendingWait
	codemodePendingWait = 80 * time.Millisecond
	defer func() { codemodePendingWait = oldWait }()

	p := e.registry.RegisterPending(tools.ToolNamespace{Name: "mcp_broken", Aliases: []string{"broken"}})
	go func() {
		time.Sleep(20 * time.Millisecond)
		e.registry.ResolvePending(p, fmt.Errorf("dial tcp: refused"))
	}()
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `text(await api("broken.search", {}));`))
	if !res.IsErr || !strings.Contains(res.Output, "failed to connect") || !strings.Contains(res.Output, "refused") {
		t.Fatalf("pending 失败应报连接原因: %q", res.Output)
	}

	e.registry.RegisterPending(tools.ToolNamespace{Name: "mcp_slow", Aliases: []string{"slow"}})
	res = e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `text(await api({namespace:"slow"}));`))
	if !res.IsErr || !strings.Contains(res.Output, "still connecting") {
		t.Fatalf("pending 超时应报仍在连接: %q", res.Output)
	}
}

// mode=only 隐藏 direct 声明并在 section 内联其签名；inlineBudget 控制预算内联。
func TestCodemodeModeOnlyAndInlineBudget(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	if err := e.SetCodemodeOptions("only", 0); err != nil {
		t.Fatal(err)
	}
	req := e.buildReq(th.ID)
	names := map[string]bool{}
	for _, td := range req.Tools {
		names[td.Name] = true
	}
	if len(names) != 1 || !names["codemode"] {
		t.Fatalf("mode=only 应只声明 codemode，实际 %v", names)
	}
	_, cmSec := toolsSectionAndCodemode(t, req)
	if !strings.Contains(cmSec, "tools.read(args") || !strings.Contains(cmSec, "tools.write(args") {
		t.Fatalf("mode=only 应在 section 内联 direct 工具签名: %s", cmSec)
	}

	// 字段说明进签名后，短签名成本略升；sub_* 三枚短签名加入后预算需同步上调：
	// 预算 260 仍能内联 tools.ls，仍排除较长的 tools.edit。
	if err := e.SetCodemodeOptions("on", 260); err != nil {
		t.Fatal(err)
	}
	req = e.buildReq(th.ID)
	_, cmSec = toolsSectionAndCodemode(t, req)
	if !strings.Contains(cmSec, "tools.ls(args") {
		t.Fatalf("inlineBudget=260 应内联短签名 tools.ls: %s", cmSec)
	}
	if strings.Contains(cmSec, "tools.edit(args") {
		t.Fatalf("预算应排除过长的 tools.edit 声明: %s", cmSec)
	}
	if err := e.SetCodemodeOptions("bogus", 0); err == nil {
		t.Fatal("非法 mode 应报错")
	}
}

// 发现面 ToolInfo 的 JSON 形状保持稳定（供 api({query}) 文本契约）。
func TestCodemodeAPISearchJSONShape(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	registerTestMCPTool(e.registry, "mcp_github_search_issues", "Search issues", "mcp_github", nil)
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `text(await api({query:"github issue"}));`))
	if res.IsErr {
		t.Fatalf("api({query}) 应成功: %q", res.Output)
	}
	var out []map[string]any
	if err := json.Unmarshal([]byte(res.Output), &out); err != nil || len(out) == 0 {
		t.Fatalf("api({query}) 应回 JSON 数组: %q err=%v", res.Output, err)
	}
	if out[0]["name"] != "mcp_github_search_issues" || out[0]["namespace"] != "mcp_github" {
		t.Fatalf("JSON 形状不符: %+v", out[0])
	}
}
