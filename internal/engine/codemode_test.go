package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// codemodeSetup builds a bare engine on a temp workspace with two readable
// files and one many-match file, no provider loop started.
func codemodeSetup(t *testing.T) (*Engine, domain.Thread, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("hello beta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var big strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&big, "needle %d\n", i)
	}
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(big.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "cm", []domain.Workspace{{Path: dir}})
	return e, th, dir
}

func codemodeArgs(t *testing.T, code string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"description": "片段执行，期望完成", "code": code})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestCodemodeParallelAggregate: Promise.all reads aggregate in one snippet,
// and through runTools exactly one toolresult (the aggregate) is appended —
// nested read/list plaintext never becomes its own message.
func TestCodemodeParallelAggregate(t *testing.T) {
	e, th, _ := codemodeSetup(t)

	// buildReq 下发 codemode 且 schema 带必填 code。
	req := e.buildReq(th.ID)
	if req == nil {
		t.Fatal("buildReq 返回 nil")
	}
	var cmDef *providers.ToolDef
	for i := range req.Tools {
		if req.Tools[i].Name == "codemode" {
			cmDef = &req.Tools[i]
		}
	}
	if cmDef == nil {
		t.Fatal("buildReq 缺 codemode 工具")
	}
	if reqDef, _ := cmDef.Parameters["required"].([]string); len(reqDef) != 2 || reqDef[0] != "description" || reqDef[1] != "code" {
		t.Fatalf("codemode required = %v, want [description code]", cmDef.Parameters["required"])
	}

	code := `const parts = await Promise.all([tools.read({path:"a.txt"}), tools.read({path:"b.txt"})]); text(parts.join("|"));`
	calls := []providers.Block{{Kind: "toolcall", ToolID: "call_cm1", Name: "codemode", Args: codemodeArgs(t, code)}}
	if ok := e.runTools(context.Background(), th.ID, "task_cm", calls); !ok {
		t.Fatal("codemode 应继续 loop")
	}
	got, _ := e.GetThread(th.ID)
	toolResults := 0
	for _, m := range got.Messages {
		for _, blk := range m.Blocks {
			if blk.Kind == "toolresult" {
				toolResults++
				if blk.IsErr {
					t.Fatalf("codemode 不应报错: %q", blk.Text)
				}
				if !strings.Contains(blk.Text, "hello alpha") || !strings.Contains(blk.Text, "hello beta") {
					t.Fatalf("聚合输出缺嵌套内容: %q", blk.Text)
				}
			}
		}
	}
	if toolResults != 1 {
		t.Fatalf("应恰一条 codemode toolresult（嵌套不单独落消息），实际 %d 条，消息=%+v", toolResults, got.Messages)
	}

	// 裸 await 聚合（无 text/return）回退为嵌套结果拼接。
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `await Promise.all([tools.read({path:"a.txt"}), tools.ls({path:"."})])`))
	if res.IsErr {
		t.Fatalf("裸聚合不应报错: %q", res.Output)
	}
	if !strings.Contains(res.Output, "hello alpha") || !strings.Contains(res.Output, "a.txt") || !strings.Contains(res.Output, "big.txt") {
		t.Fatalf("裸聚合应含 read 与 ls 结果: %q", res.Output)
	}
}

// TestCodemodeGrepFiltersToSmallOutput: a large grep result stays inside
// the snippet; only the small derived output reaches the toolresult.
func TestCodemodeGrepFiltersToSmallOutput(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	code := `const out = await tools.grep({pattern:"needle", path:"big.txt", limit:200}); const lines = out.split("\n").filter(Boolean); text("matches=" + lines.length);`
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, code))
	if res.IsErr {
		t.Fatalf("grep 聚合不应报错: %q", res.Output)
	}
	if res.Output != "matches=100" {
		t.Fatalf("只应回小结果 matches=100，实际 %q", res.Output)
	}
	if strings.Contains(res.Output, "needle 42") {
		t.Fatalf("嵌套 grep 明文不应进输出: %q", res.Output)
	}
}

// TestCodemodeTimeoutInterrupt: an infinite loop is killed by the watchdog
// (short parent deadline here stands in for the 60s production bound).
func TestCodemodeTimeoutInterrupt(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	res := e.runCodemode(ctx, th.ID, codemodeArgs(t, `while (true) {}`))
	elapsed := time.Since(start)
	if !res.IsErr {
		t.Fatalf("死循环应被中断报错，实际成功: %q", res.Output)
	}
	if !strings.Contains(strings.ToLower(res.Output), "interrupt") && !strings.Contains(strings.ToLower(res.Output), "timed out") {
		t.Fatalf("输出应说明中断/超时，实际 %q", res.Output)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("中断不应等满生产超时，实际耗时 %v", elapsed)
	}
}

// TestCodemodeSpawnAndNestedCodemode: 顶层 Thread 片段内 spawn 建出 SubThread，
// SubThread 侧仍被 SpawnSubThread 拒开子；codemode 自身仍禁嵌套。
func TestCodemodeSpawnAndNestedCodemode(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `const r = await tools.spawn({title:"t", task:"做点事"}); text(r);`))
	if res.IsErr || !strings.Contains(res.Output, "subthreadId") {
		t.Fatalf("顶层 Thread 片段内 spawn 应成功并回 subthreadId，实际 IsErr=%v Output=%q", res.IsErr, res.Output)
	}
	var spawned map[string]any
	if err := json.Unmarshal([]byte(res.Output), &spawned); err != nil {
		t.Fatalf("spawn 输出应是 JSON: %q (%v)", res.Output, err)
	}
	childID, _ := spawned["subthreadId"].(string)
	if childID == "" {
		t.Fatalf("spawn 输出缺 subthreadId: %q", res.Output)
	}
	got, _ := e.GetThread(th.ID)
	if len(got.Children) != 1 || got.Children[0] != childID {
		t.Fatalf("父 Thread Children 应含新子 %s，实际 %v", childID, got.Children)
	}
	if _, ok := e.GetSubThread(childID); !ok {
		t.Fatalf("SubThread %s 应存在于 e", childID)
	}
	waitSub(t, e, childID, domain.StatusSucceeded, 10*time.Second)

	childRes := e.runCodemode(context.Background(), childID, codemodeArgs(t, `await tools.spawn({task:"x"});`))
	if !childRes.IsErr || !strings.Contains(childRes.Output, "cannot spawn children") {
		t.Fatalf("SubThread 片段内 spawn 应被拒并说明禁开子，实际 IsErr=%v Output=%q", childRes.IsErr, childRes.Output)
	}

	res = e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `await tools.codemode({code:"1"});`))
	if !res.IsErr || !strings.Contains(res.Output, "tools.codemode") || !strings.Contains(res.Output, "unavailable") {
		t.Fatalf("tools.codemode 应被拒并点名不可用，实际 IsErr=%v Output=%q", res.IsErr, res.Output)
	}
}

// TestCodemodeNestedWriteAudited: 嵌套 write 真落盘且 Diff 留写审计行。
func TestCodemodeNestedWriteAudited(t *testing.T) {
	e, th, dir := codemodeSetup(t)
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `await tools.write({path:"nested.txt", content:"made in codemode"}); text("done");`))
	if res.IsErr {
		t.Fatalf("嵌套 write 不应报错: %q", res.Output)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "nested.txt"))
	if err != nil {
		t.Fatalf("嵌套 write 应落盘: %v", err)
	}
	if string(raw) != "made in codemode" {
		t.Fatalf("落盘内容不符: %q", raw)
	}
	got, _ := e.GetThread(th.ID)
	if !strings.Contains(string(got.Diff), `"name":"write"`) || !strings.Contains(string(got.Diff), `"call_id":"codemode-write-`) {
		t.Fatalf("Diff 应含嵌套 write 审计行，实际 %q", got.Diff)
	}
}

// TestCodemodeExplorerWriteRejected: explorer SubThread嵌套写被执行点拦截且盘未动。
func TestCodemodeExplorerWriteRejected(t *testing.T) {
	e, th, dir := codemodeSetup(t)
	e.mu.Lock()
	e.subThreads["th_explorercm"] = &domain.SubThread{
		ID:             "th_explorercm",
		ParentThreadID: th.ID,
		Kind:           domain.KindExplorer,
		Status:         domain.StatusRunning,
		Workspaces:     []domain.Workspace{{Path: dir}},
	}
	e.mu.Unlock()
	res := e.runCodemode(context.Background(), "th_explorercm", codemodeArgs(t, `await tools.write({path:"explorer.txt", content:"nope"});`))
	if !res.IsErr {
		t.Fatalf("explorer 嵌套 write 应被拒，实际成功: %q", res.Output)
	}
	if !strings.Contains(res.Output, "explorer") || !strings.Contains(res.Output, "tools.write") {
		t.Fatalf("拒绝信息应点名 explorer 与 tools.write，实际 %q", res.Output)
	}
	if _, err := os.Stat(filepath.Join(dir, "explorer.txt")); !os.IsNotExist(err) {
		t.Fatalf("explorer 被拒的 write 不应落地，stat err=%v", err)
	}
}

// TestCodemodeStoreAcrossCalls: store 跨两次片段可见，且失败片段的写入被丢弃。
func TestCodemodeStoreAcrossCalls(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `store("k", {n: 41}); text("stored");`))
	if res.IsErr {
		t.Fatalf("首次 store 不应报错: %q", res.Output)
	}
	res = e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `const v = load("k"); text("n=" + (v.n + 1));`))
	if res.IsErr || res.Output != "n=42" {
		t.Fatalf("跨调用 load 应见上次 store，实际 IsErr=%v Output=%q", res.IsErr, res.Output)
	}
	res = e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `store("k", {n: 1}); throw new Error("boom");`))
	if !res.IsErr {
		t.Fatalf("抛错片段应失败，实际成功: %q", res.Output)
	}
	res = e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `text("n=" + load("k").n);`))
	if res.IsErr || res.Output != "n=41" {
		t.Fatalf("失败片段写入应被丢弃，实际 IsErr=%v Output=%q", res.IsErr, res.Output)
	}
}

// TestCodemodeBacktickHint: 模板字符串里的裸反引号（Go struct tag 现场）
// 应报 SyntaxError 并带转义/direct-write 指引，而不是裸错让模型反复重试。
func TestCodemodeBacktickHint(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	code := "await tools.edit({path:\"a.txt\", edits:[{oldText:\"x\", newText:`a `json:\"x\"` b`}]});"
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, code))
	if !res.IsErr {
		t.Fatalf("裸反引号模板应报语法错，实际成功: %q", res.Output)
	}
	if !strings.Contains(res.Output, "SyntaxError") {
		t.Fatalf("应保留原始 SyntaxError，实际 %q", res.Output)
	}
	if !strings.Contains(res.Output, "raw backticks") {
		t.Fatalf("语法错应带反引号 hint，实际 %q", res.Output)
	}
}

// TestCodemodeTruncationSpillsToFile: 超限输出被截断且全文落 temp 文件可达。
func TestCodemodeTruncationSpillsToFile(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `text("y".repeat(600000));`))
	if res.IsErr {
		t.Fatalf("大输出片段本身不应报错: %q", res.Output)
	}
	idx := strings.Index(res.Output, "full output: ")
	if idx < 0 {
		t.Fatalf("截断输出应带 full output 尾注，实际 %q", res.Output[:min(len(res.Output), 300)])
	}
	path := strings.TrimSpace(strings.SplitN(res.Output[idx+len("full output: "):], "\n", 2)[0])
	defer os.Remove(path)
	if len(res.Output) >= 600000 {
		t.Fatalf("回主上下文的输出应已被截断，实际长度 %d", len(res.Output))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("full output 文件应存在: %v", err)
	}
	if len(raw) < 600000 || !strings.Contains(string(raw), strings.Repeat("y", 1000)) {
		t.Fatalf("full output 文件应含全文，实际长度 %d", len(raw))
	}
}
