package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/tools"
)

// 文本回捞锁死测试（删不得，见 textcalls.go 头注）：
// pipe 系是部分网关把结构化 toolcall 降级成正文的形态，
// 零触发是常态（正常走结构化），触发即关键调用，丢了就是静默成功。
// 此处只锁最小形态：显式名、直参推断、坏块丢弃与截断上限。

func pipeArgs(t *testing.T, argsJSON string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &m); err != nil {
		t.Fatalf("Args 非 JSON: %v", err)
	}
	return m
}

// pipe 系基本形态：ID 段只是内部 id（fn_ 前缀与否都兼容），工具名从 JSON 显式名取。
func TestParsePipeExplicitName(t *testing.T) {
	reg := tools.NewRegistry()
	text := `来跑一下 <|close|>tool<|sep|>fn_fc8e5e00bc85<|tool|><|sep|>{"name":"exec","arguments":{"cmd":"echo ok"}}`
	got := ParseTextToolCalls(text, reg)
	if len(got) != 1 {
		t.Fatalf("应回捞 1 个，实际 %+v", got)
	}
	if got[0].Kind != "toolcall" || got[0].Name != "exec" {
		t.Fatalf("工具形态错误: %+v", got[0])
	}
	if got[0].ToolID == "" || !strings.HasPrefix(got[0].ToolID, "fn_fc8e5e00bc85-") {
		t.Fatalf("内部 id 应做可读前缀+随机后缀，实际 %q", got[0].ToolID)
	}
	if m := pipeArgs(t, got[0].Args); m["cmd"] != "echo ok" {
		t.Fatalf("参数错误: %v", m)
	}
}

// ID 段任意串都兼容：去掉 fn_ 前缀、换成别的内部串仍应解析。
func TestParsePipeAnyIDCompatible(t *testing.T) {
	reg := tools.NewRegistry()
	text := `xxx <|close|>tool<|sep|>whatever-123_abc<|tool|><|sep|>{"tool":"read","args":{"path":"a.txt"}}`
	got := ParseTextToolCalls(text, reg)
	if len(got) != 1 || got[0].Name != "read" {
		t.Fatalf("任意 ID 应兼容，实际 %+v", got)
	}
}

// 直参推断：{"code":...} 即 codemode（首个现场样本），无显式名也不丢。
func TestParsePipeDirectCode(t *testing.T) {
	reg := tools.NewRegistry()
	text := `<|close|>tool<|sep|>fn_xxx<|tool|><|sep|>{"code":"await tools.exec({cmd:\"echo hi\"})"}`
	got := ParseTextToolCalls(text, reg)
	if len(got) != 1 || got[0].Name != "codemode" {
		t.Fatalf("code 直参应推断 codemode，实际 %+v", got)
	}
}

// 坏块丢弃：未知工具与坏 JSON 整块跳过；超量截断不断行。
func TestParsePipeSkipsBadAndCaps(t *testing.T) {
	reg := tools.NewRegistry()
	bad := `<|close|>tool<|sep|>fn_1<|tool|><|sep|>{"name":"nope","arguments":{}}` +
		`<|close|>tool<|sep|>fn_2<|tool|><|sep|>{not-json}`
	if got := ParseTextToolCalls(bad, reg); len(got) != 0 {
		t.Fatalf("未知/坏块应全跳过，实际 %+v", got)
	}
	var sb strings.Builder
	for i := 0; i < 10; i++ {
		sb.WriteString(`<|close|>tool<|sep|>fn_` + string(rune('a'+i)) + `<|tool|><|sep|>{"name":"read","arguments":{"path":"a"}}`)
	}
	if got := ParseTextToolCalls(sb.String(), reg); len(got) != maxTextCalls {
		t.Fatalf("应截断为 %d 个，实际 %d", maxTextCalls, len(got))
	}
}

// atem 系 invoke 名是 fn_ 内部 id 时按 code 独占推断 codemode（现场截图形态），
// id 透传做 ToolID，方便与 to= 目标对上。
func TestParseAtemFnIDInferCode(t *testing.T) {
	reg := tools.NewRegistry()
	closeInvoke := "</atem:invoke" + ">"
	closeParam := "</atem:parameter" + ">"
	closeCalls := "</atem:function_calls" + ">"
	text := "先冒烟。" +
		"<atem:function_calls>" +
		"<atem:invoke" + ` name="fn_fc8e5e00bc85">` +
		"<atem:parameter" + ` name="code">` + `text(1);` + closeParam + closeInvoke + closeCalls
	got := ParseTextToolCalls(text, reg)
	if len(got) != 1 || got[0].Name != "codemode" {
		t.Fatalf("fn_ id + code 应推断 codemode，实际 %+v", got)
	}
	if got[0].ToolID == "" || !strings.HasPrefix(got[0].ToolID, "fn_fc8e5e00bc85-") {
		t.Fatalf("内部 id 应做可读前缀+随机后缀，实际 %q", got[0].ToolID)
	}
	if m := pipeArgs(t, got[0].Args); m["code"] != "text(1);" {
		t.Fatalf("参数错误: %v", m)
	}
}

// 清洗：回捞/原生并存时原文标记删掉只留自然语言，空块丢弃。
func TestScrubKeepsProseDropsMarkup(t *testing.T) {
	closeInvoke := "</atem:invoke" + ">"
	closeParam := "</atem:parameter" + ">"
	closeCalls := "</atem:function_calls" + ">"
	atem := "<atem:function_calls>" +
		"<atem:invoke" + ` name="fn_abc">` +
		"<atem:parameter" + ` name="code">` + `text(1);` + closeParam + closeInvoke + closeCalls
	text := "构建全绿。再做一次冒烟。 to=fn_abc " + atem + " 尾巴留着。" +
		` <|close|>tool<|sep|>fn_x<|tool|><|sep|>{"name":"exec","arguments":{"cmd":"echo ok"}}`
	cleaned := ScrubTextToolCalls(text)
	if strings.Contains(cleaned, "<atem:") || strings.Contains(cleaned, "</atem:") {
		t.Fatalf("atem 标记应清掉，实际 %q", cleaned)
	}
	if strings.Contains(cleaned, "<|close|>") || strings.Contains(cleaned, "<|tool|>") {
		t.Fatalf("pipe 标记应清掉，实际 %q", cleaned)
	}
	if !strings.Contains(cleaned, "构建全绿") || !strings.Contains(cleaned, "尾巴留着") {
		t.Fatalf("自然语言应保留，实际 %q", cleaned)
	}
}

// 回归：同文本两轮回捞 ID 必须全局互异（th_415 textcall-1 跨轮复用致网关 400）。
func TestTextCallIDsUniqueAcrossParses(t *testing.T) {
	reg := tools.NewRegistry()
	text := `来跑一下 <|close|>tool<|sep|>fn_dup<|tool|><|sep|>{"name":"exec","arguments":{"cmd":"echo ok"}}`
	a := ParseTextToolCalls(text, reg)
	b := ParseTextToolCalls(text, reg)
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("两轮应各回捞 1 个，实际 %d/%d", len(a), len(b))
	}
	if a[0].ToolID == "" || b[0].ToolID == "" {
		t.Fatalf("ToolID 不得为空")
	}
	if a[0].ToolID == b[0].ToolID {
		t.Fatalf("跨轮 ToolID 复用，实际 %q", a[0].ToolID)
	}
	if !strings.HasPrefix(a[0].ToolID, "fn_dup-") || !strings.HasPrefix(b[0].ToolID, "fn_dup-") {
		t.Fatalf("hint 前缀应保留，实际 %q/%q", a[0].ToolID, b[0].ToolID)
	}
}
