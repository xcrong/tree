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
