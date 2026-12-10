package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// 以下 helper 按 harness 文本格式组装调用样本：起止标签全部拼接，避免与调用层格式冲突。
var tcCloseCalls = "</atem:function_calls" + ">"

func tcInvoke(name, params string) string {
	return "<atem:invoke" + " name=\"" + name + "\">" + params + "</atem:invoke" + ">"
}

func tcParam(name, val string) string {
	return "<atem:parameter" + " name=\"" + name + "\">" + val + "</atem:parameter" + ">"
}

func tcCalls(body string) string {
	return "<atem:function_calls>" + body + tcCloseCalls
}

func tcArgs(t *testing.T, argsJSON string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &m); err != nil {
		t.Fatalf("Args 非 JSON: %v", err)
	}
	return m
}

// 锁定粘贴现场：list/exec/grep 三连文本调用必须解析成可执行块，limit 强转 number。
func TestParseTextToolCallsPastedFormat(t *testing.T) {
	reg := tools.NewRegistry()
	text := "我验收一下删除结果。\n" +
		"assistant to=default.list\n" + tcCalls(tcInvoke("default.list", tcParam("path", "/tmp"))) + "\n" +
		"assistant to=default.exec\n" + tcCalls(tcInvoke("default.exec", tcParam("cmd", "git status --short"))) + "\n" +
		"assistant to=default.grep\n" + tcCalls(tcInvoke("default.grep",
		tcParam("pattern", "CONCEPTS")+tcParam("path", "/tmp")+tcParam("limit", "20")))
	got := ParseTextToolCalls(text, reg)
	if len(got) != 3 {
		t.Fatalf("应回捞 3 个调用，实际 %d: %+v", len(got), got)
	}
	if got[0].Name != "list" || got[1].Name != "exec" || got[2].Name != "grep" {
		t.Fatalf("工具名映射错误: %+v", got)
	}
	for i, b := range got {
		if b.Kind != "toolcall" || b.ToolID == "" {
			t.Fatalf("第 %d 块形态错误: %+v", i, b)
		}
	}
	if m := tcArgs(t, got[0].Args); m["path"] != "/tmp" {
		t.Fatalf("list 参数错误: %v", m)
	}
	if m := tcArgs(t, got[2].Args); m["limit"] != float64(20) {
		t.Fatalf("grep limit 应强转为 number，实际: %v", m)
	}
	if got[0].ToolID == got[1].ToolID {
		t.Fatalf("ToolID 必须唯一: %+v", got)
	}
}

// harness 私有工具（question/skill/subagent）不在注册表，必须跳过不执行。
func TestParseTextToolCallsSkipsUnknown(t *testing.T) {
	text := tcCalls(tcInvoke("default.question", tcParam("questions", "选哪个"))) +
		tcCalls(tcInvoke("default.subagent", tcParam("agent", "explore")))
	if got := ParseTextToolCalls(text, tools.NewRegistry()); len(got) != 0 {
		t.Fatalf("未知工具应全跳过，实际: %+v", got)
	}
}

// 类型强转失败的块整块丢弃，不猜。
func TestParseTextToolCallsBadIntDropped(t *testing.T) {
	text := tcCalls(tcInvoke("default.grep", tcParam("pattern", "x")+tcParam("limit", "xx")))
	if got := ParseTextToolCalls(text, tools.NewRegistry()); len(got) != 0 {
		t.Fatalf("坏 limit 应丢弃整块，实际: %+v", got)
	}
}

// shell/command/workdir 按别名映射到 exec/cmd/cwd。
func TestParseTextToolCallsShellAlias(t *testing.T) {
	text := tcCalls(tcInvoke("default.shell", tcParam("command", "echo ok")+tcParam("workdir", "/tmp")))
	got := ParseTextToolCalls(text, tools.NewRegistry())
	if len(got) != 1 || got[0].Name != "exec" {
		t.Fatalf("shell 应映射为 exec，实际: %+v", got)
	}
	m := tcArgs(t, got[0].Args)
	if m["cmd"] != "echo ok" || m["cwd"] != "/tmp" {
		t.Fatalf("参数别名映射错误: %v", m)
	}
}

// 无标记回 nil；超量截断不断行。
func TestParseTextToolCallsCapAndNoMarker(t *testing.T) {
	if got := ParseTextToolCalls("纯文本回复，无调用", tools.NewRegistry()); got != nil {
		t.Fatalf("无标记应回 nil，实际: %+v", got)
	}
	var sb strings.Builder
	sb.WriteString("<atem:function_calls>")
	for i := 0; i < 10; i++ {
		sb.WriteString(tcInvoke("list", tcParam("path", "/tmp")))
	}
	sb.WriteString(tcCloseCalls)
	if got := ParseTextToolCalls(sb.String(), tools.NewRegistry()); len(got) != maxTextCalls {
		t.Fatalf("应截断为 %d 个，实际 %d", maxTextCalls, len(got))
	}
}

// 端到端锁定：模型只回文本格式调用时，engine 必须真执行而不是静默成功。
func TestTextCallsFallbackExecutes(t *testing.T) {
	textResp := "我来跑一下\n" + tcCalls(tcInvoke("default.exec", tcParam("cmd", "echo ok")))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		content := textResp
		if strings.Contains(string(body), `"role":"tool"`) {
			content = "执行完毕"
		}
		p, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": content}}}})
		_, _ = w.Write([]byte("data: " + string(p) + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	bus := transport.NewEventBus()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), bus, tools.NewRegistry())
	dir := t.TempDir()
	th := e.CreateThread(context.Background(), "跑命令", []session.Workspace{{Path: dir}})
	if _, err := e.Prompt(context.Background(), th.ID, "跑一下"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	done := waitThread(t, e, th.ID, session.StatusSucceeded, 10*time.Second)
	foundCall, foundResult := false, false
	for _, m := range done.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "toolcall" && b.Name == "exec" {
				foundCall = true
			}
			if m.Role == "tool" && strings.Contains(b.Text, "ok") && !b.IsErr {
				foundResult = true
			}
		}
	}
	if !foundCall || !foundResult {
		t.Fatalf("文本调用未被执行(call=%v result=%v)，消息: %+v", foundCall, foundResult, done.Messages)
	}
}
