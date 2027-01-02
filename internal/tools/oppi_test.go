package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// 别名归一：正式名优先、别名填空、嵌套 edits/options 一层归一。
func TestNormalizeArgsAliases(t *testing.T) {
	args := map[string]any{"command": "echo hi", "timeoutSeconds": float64(5), "workdir": "/tmp"}
	NormalizeArgs("exec", args)
	if args["cmd"] != "echo hi" || args["timeout"] != float64(5) || args["cwd"] != "/tmp" {
		t.Fatalf("exec 别名未归一: %v", args)
	}
	args = map[string]any{"cmd": "formal", "command": "alias"}
	NormalizeArgs("exec", args)
	if args["cmd"] != "formal" {
		t.Fatalf("正式名应优先: %v", args)
	}
	args = map[string]any{"file_path": "a.txt", "edits": []any{map[string]any{"old_string": "x", "new_string": "y"}}}
	NormalizeArgs("edit", args)
	item := args["edits"].([]any)[0].(map[string]any)
	if args["path"] != "a.txt" || item["oldText"] != "x" || item["newText"] != "y" {
		t.Fatalf("edit 别名未归一: %v", args)
	}
	args = map[string]any{"prompt": "q?", "choices": []any{map[string]any{"text": "A"}, map[string]any{"value": "B", "detail": "why"}}}
	NormalizeArgs("ask_user", args)
	opts := args["options"].([]any)
	if args["question"] != "q?" || opts[0].(map[string]any)["label"] != "A" || opts[1].(map[string]any)["description"] != "why" {
		t.Fatalf("ask_user 别名未归一: %v", args)
	}
}

// 原生 dispatch 路径吃别名：exec command、read file_path 直接可用。
func TestDispatchAcceptsAliases(t *testing.T) {
	th := testThread(t, domain.KindWorker)
	r, err := Execute(context.Background(), th, "exec", `{"command":"echo alias-ok"}`)
	if err != nil || !strings.Contains(r.Output, "alias-ok") {
		t.Fatalf("exec command 别名失败: %v %q", err, r.Output)
	}
	r, err = Execute(context.Background(), th, "read", `{"file_path":"a.txt"}`)
	if err != nil || r.Output != "hello" {
		t.Fatalf("read file_path 别名失败: %v %q", err, r.Output)
	}
}

// exec 传 codemode 的 code 是实测高频串扰（截图：{"description":"…","code":"sed -n …"}
// 报 cmd missing 整轮空转）：code/script/shell 等都应归一成 cmd 直接执行，
// 正式名非空优先、多别名同到场按表序（command > code）、空占位不挡别名。
func TestExecCodeAlias(t *testing.T) {
	th := testThread(t, domain.KindWorker)
	for _, argsJSON := range []string{
		`{"description":"读文件","code":"echo code-ok"}`,
		`{"description":"读文件","script":"echo code-ok"}`,
		`{"description":"读文件","shell_command":"echo code-ok"}`,
		`{"description":"读文件","cmd":"","code":"echo code-ok"}`,
		`{"description":"读文件","Cmd":"echo code-ok"}`,
	} {
		r, err := Execute(context.Background(), th, "exec", argsJSON)
		if err != nil || r.IsErr || !strings.Contains(r.Output, "code-ok") {
			t.Fatalf("exec %s 应归一执行: err=%v IsErr=%v out=%q", argsJSON, err, r.IsErr, r.Output)
		}
	}
	args := map[string]any{"code": "from-code", "command": "from-command", "script": "from-script"}
	NormalizeArgs("exec", args)
	if args["cmd"] != "from-command" {
		t.Fatalf("多别名应按表序 command 优先: %v", args)
	}
	args = map[string]any{"cmd": "formal", "code": "alias"}
	NormalizeArgs("exec", args)
	if args["cmd"] != "formal" {
		t.Fatalf("正式名应优先于 code: %v", args)
	}
	// 后台 exec 同口径：code + async 归一后受理为后台单条。
	spec, err := ParseBackgroundExec(`{"description":"跑构建","code":"echo bg-ok","async":true}`)
	if err != nil || !spec.Background || spec.Cmd != "echo bg-ok" {
		t.Fatalf("后台 exec code/async 别名失败: spec=%+v err=%v", spec, err)
	}
}

// 宽松键与各工具常见误写：大小写/下划线变体、Super 工具 id/name/prompt、
// edit 嵌套 old/new、codemode js；description 与 confirmed 不设别名（口径不放宽）。
func TestNormalizeArgsLooseAndSuper(t *testing.T) {
	args := map[string]any{"branch_id": "br_1", "name": "标题", "prompt": "做事"}
	NormalizeArgs("tree_create_thread", args)
	if args["branchId"] != "br_1" || args["title"] != "标题" || args["task"] != "做事" {
		t.Fatalf("tree_create_thread 别名未归一: %v", args)
	}
	args = map[string]any{"id": "th_1", "text": "继续"}
	NormalizeArgs("tree_send", args)
	if args["threadId"] != "th_1" || args["message"] != "继续" {
		t.Fatalf("tree_send 别名未归一: %v", args)
	}
	args = map[string]any{"Pattern": "foo", "ignore_case": true, "context-lines": float64(2)}
	NormalizeArgs("grep", args)
	if args["pattern"] != "foo" || args["ignoreCase"] != true || args["context"] != float64(2) {
		t.Fatalf("grep 宽松键未归一: %v", args)
	}
	args = map[string]any{"file": "a.txt", "changes": []any{map[string]any{"old": "x", "new": "y"}}}
	NormalizeArgs("edit", args)
	item := args["edits"].([]any)[0].(map[string]any)
	if args["path"] != "a.txt" || item["oldText"] != "x" || item["newText"] != "y" {
		t.Fatalf("edit changes/old/new 未归一: %v", args)
	}
	args = map[string]any{"js": "return 1"}
	NormalizeArgs("codemode", args)
	if args["code"] != "return 1" {
		t.Fatalf("codemode js 别名未归一: %v", args)
	}
	// description/confirmed 不放宽：desc/confirm 不能冒充正式字段。
	args = map[string]any{"desc": "一句话", "code": "echo hi"}
	NormalizeArgs("exec", args)
	if _, ok := args["description"]; ok {
		t.Fatalf("desc 不应归一成 description: %v", args)
	}
	args = map[string]any{"id": "th_1", "confirm": true}
	NormalizeArgs("tree_delete_thread", args)
	if _, ok := args["confirmed"]; ok {
		t.Fatalf("confirm 不应归一成 confirmed: %v", args)
	}
}

// 参数报错附期望形状；运行期错误不附。
func TestArgErrorShapeTail(t *testing.T) {
	th := testThread(t, domain.KindWorker)
	_, err := Execute(context.Background(), th, "read", `{"wrong":1}`)
	if err == nil || !strings.Contains(err.Error(), "Expected read args:") {
		t.Fatalf("缺参应附期望形状: %v", err)
	}
	_, err = Execute(context.Background(), th, "read", `{"path":"no-such-file.txt"}`)
	if err == nil || strings.Contains(err.Error(), "Expected read args:") {
		t.Fatalf("运行期错误不应附形状: %v", err)
	}
}

// write 回报：新建明说新建+字节行数，覆盖回 diff，未变明说未变。
func TestWriteOutputReport(t *testing.T) {
	th := testThread(t, domain.KindWorker)
	r, err := Execute(context.Background(), th, "write", `{"path":"new.txt","content":"line1\nline2\n"}`)
	if err != nil || !strings.Contains(r.Output, "new file") || !strings.Contains(r.Output, "12 bytes") || !strings.Contains(r.Output, "2 lines") {
		t.Fatalf("新建回报不符: %v %q", err, r.Output)
	}
	r, err = Execute(context.Background(), th, "write", `{"path":"new.txt","content":"line1\nchanged\n"}`)
	if err != nil || !strings.Contains(r.Output, "overwrote") || !strings.Contains(r.Output, "Diff:") || !strings.Contains(r.Output, "changed") {
		t.Fatalf("覆盖应回 diff: %v %q", err, r.Output)
	}
	r, err = Execute(context.Background(), th, "write", `{"path":"new.txt","content":"line1\nchanged\n"}`)
	if err != nil || !strings.Contains(r.Output, "unchanged") {
		t.Fatalf("未变应明说: %v %q", err, r.Output)
	}
}

// 进度条折叠：\r 覆盖只留最后一帧，CRLF 正常换行，普通输出不受影响。
func TestProgressBarCollapse(t *testing.T) {
	w := newExecOutputWriter(context.Background())
	_, _ = w.WriteString("downloading 10%\rdownloading 50%\rdownloading 100%\ndone\r\nplain\n")
	out := w.finish()
	if strings.Contains(out, "10%") || strings.Contains(out, "50%") {
		t.Fatalf("进度帧未折叠: %q", out)
	}
	if out != "downloading 100%\ndone\nplain\n" {
		t.Fatalf("折叠结果不符: %q", out)
	}
	// 跨 chunk 的 \r 与 \n 分开到达也要判对。
	w = newExecOutputWriter(context.Background())
	_, _ = w.WriteString("a\rb")
	_, _ = w.WriteString("\rc\n")
	if out := w.finish(); out != "c\n" {
		t.Fatalf("跨 chunk 折叠不符: %q", out)
	}
}

// 头+尾双窗：长输出预览同时含首行与尾行，尾注说明头尾保留与全文路径。
func TestHeadTailPreview(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 3000; i++ {
		fmt.Fprintf(&b, "line-%d %s\n", i, strings.Repeat("x", 40))
	}
	out := TrimToolOutput(t.TempDir(), "call1", "exec", b.String(), false)
	if !strings.Contains(out, "line-0 ") {
		t.Fatalf("预览应含首行: %.200q", out)
	}
	if !strings.Contains(out, "line-2999 ") {
		t.Fatalf("预览应含尾行: %.200q", out[len(out)-400:])
	}
	if !strings.Contains(out, "showing first") || !strings.Contains(out, "lines omitted") || !strings.Contains(out, spillNoteTag) {
		t.Fatalf("尾注应说明头尾与全文路径: %.300q", out[len(out)-300:])
	}
	if len(out) > ToolOutputMaxBytes+1024 {
		t.Fatalf("预览超预算: %d", len(out))
	}
	// writer 流式路径同口径。
	w := newExecOutputWriter(WithSpillTarget(context.Background(), t.TempDir(), "call2"))
	_, _ = w.WriteString(b.String())
	out = w.finish()
	if !strings.Contains(out, "line-0 ") || !strings.Contains(out, "line-2999 ") || !strings.Contains(out, "showing first") {
		t.Fatalf("writer 头尾预览不符: head=%.120q tail=%.300q", out, out[len(out)-300:])
	}
}
