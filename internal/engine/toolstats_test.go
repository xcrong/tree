package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.etcd.io/bbolt"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

func TestClassifyToolError(t *testing.T) {
	var handlerErr = errors.New("rpc transport broke")
	cases := []struct {
		name   string
		tool   string
		output string
		err    error
		want   string
	}{
		{"cmd 参数缺失", "exec", "", errors.New("cmd needs a string, missing"), "bad_args"},
		{"edit 输入非法", "edit", "Edit tool input is invalid: missing field", nil, "bad_args"},
		{"edits 空串", "edit", "edits[0].oldText must not be empty", nil, "bad_args"},
		{"edits 匹配不上", "edit", "Could not find edits[1] in /tmp/a.txt", nil, "bad_args"},
		{"path not found", "read", "Path not found: /tmp/nope.txt", nil, "not_found"},
		{"lstat 不存在", "read", "lstat /tmp/nope.txt: no such file or directory", nil, "not_found"},
		{"exec 非零退出", "exec", "[exit 1] $ exit 1", nil, "exec_nonzero"},
		{"exit status", "exec", "signal: exit status 3", nil, "exec_nonzero"},
		{"fork/exec 错误", "exec", "[error: fork/exec /bin/sh: no such file or directory]", nil, "exec_nonzero"},
		{"超时", "exec", "command timed out after 1s", nil, "timeout"},
		{"context deadline", "mcp_x", "context deadline exceeded", nil, "timeout"},
		{"explorer 只读拒绝", "write", "explorer SubThreads may only call read-only MCP tools", nil, "denied"},
		{"denied", "edit", "access denied", nil, "denied"},
		{"未知工具", "foo", "", errors.New("Unknown tool foo"), "unknown_tool"},
		{"hard error 兜底", "mcp_x", "", handlerErr, "handler_err"},
		{"普通 IsErr 兜底", "read", "read failed unexpectedly", nil, "other"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyToolError(tc.tool, tc.output, tc.err); got != tc.want {
				t.Fatalf("classifyToolError(%q, %q, %v) = %q, want %q", tc.tool, tc.output, tc.err, got, tc.want)
			}
		})
	}
}

func TestToolUseContextAndSanitize(t *testing.T) {
	ctx := withToolOrigin(context.Background(), "call_cm_outer")
	origin, parent := toolCallOriginFromCtx(ctx)
	if origin != "codemode" || parent != "call_cm_outer" {
		t.Fatalf("origin/parent = %q/%q", origin, parent)
	}
	origin, parent = toolCallOriginFromCtx(context.Background())
	if origin != "top" || parent != "" {
		t.Fatalf("顶层 origin/parent = %q/%q", origin, parent)
	}
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if got := sanitizeToolErrMsg(home + "/Code/tree/file.go: no such file\nsecond line"); got != "~/Code/tree/file.go: no such file" {
			t.Fatalf("家目录前缀脱敏不符: %q", got)
		}
	}
	if got := sanitizeToolErrMsg("$HOME/Code/tree: permission denied\nmore"); got != "~/Code/tree: permission denied" {
		t.Fatalf("$HOME 前缀脱敏不符: %q", got)
	}
	if got := sanitizeToolErrMsg(strings.Repeat("长", 300) + "\nnext"); len([]rune(got)) != 200 {
		t.Fatalf("错误首行应 ≤200 字，实际 %d", len([]rune(got)))
	}
	if got := toolExitCode("exec", "out\n[exit 7] $ false"); got != 7 {
		t.Fatalf("exitCode = %d, want 7", got)
	}
	if got := toolExitCode("read", "[exit 7]"); got != -1 {
		t.Fatalf("非 exec 工具 exitCode 应为 -1，实际 %d", got)
	}
}

func TestToolUseRecorderAndReport(t *testing.T) {
	// 无状态库时记录/flush/查询都不 panic。
	headless := New(nil, nil, tools.NewRegistry())
	headless.recordToolUse(domain.ToolUse{Tool: "read", Thread: "th_1"})
	headless.FlushToolUsage()
	rep0, err := headless.ToolUsageReport(7)
	if err != nil || len(rep0.Tools) != 0 || rep0.Tools == nil {
		t.Fatalf("无库应返回空报告: %+v %v", rep0, err)
	}

	e := New(nil, nil, tools.NewRegistry())
	e.SetStoreDir(t.TempDir())
	defer e.CloseStateStore()
	th := e.CreateThread(context.Background(), "stats", []domain.Workspace{{Path: t.TempDir()}})
	e.mu.Lock()
	e.threads[th.ID].Model = "m-snapshot"
	e.mu.Unlock()

	// 攒够 64 条自动 flush。
	for i := 0; i < toolStatsFlushSize; i++ {
		e.recordToolUse(domain.ToolUse{Tool: "read", Thread: th.ID, Status: "ok", ArgsBytes: 10, OutBytes: 20})
	}
	e.toolStatsMu.Lock()
	bufLen := len(e.toolStatsBuf)
	e.toolStatsMu.Unlock()
	if bufLen != 0 {
		t.Fatalf("达到阈值后缓冲应已 flush，实际 %d 条", bufLen)
	}
	// 非满批由 FlushToolUsage 落盘。
	e.recordToolUse(domain.ToolUse{
		Tool: "exec", Thread: th.ID, Origin: "codemode", Parent: "call_cm_parent",
		Status: "err", ErrKind: "exec_nonzero", ErrMsg: "[exit 2] $ exit 2\nmore",
		ArgsBytes: 8, OutBytes: 12, ExitCode: 2, Bg: true,
	})
	e.FlushToolUsage()
	e.toolStatsMu.Lock()
	bufLen = len(e.toolStatsBuf)
	e.toolStatsMu.Unlock()
	if bufLen != 0 {
		t.Fatalf("FlushToolUsage 后缓冲应为空，实际 %d", bufLen)
	}
	rep, err := e.ToolUsageReport(7)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, a := range rep.Tools {
		total += a.Calls
	}
	if total != toolStatsFlushSize+1 {
		t.Fatalf("调用总数不符: %d", total)
	}
	for _, a := range rep.Tools {
		if a.Tool == "exec" && (a.Errs != 1 || a.ErrKinds["exec_nonzero"] != 1 || a.Origins["codemode"] != 1) {
			t.Fatalf("exec 统计不符: %+v", a)
		}
	}
	if len(rep.Threads) != 1 || rep.Threads[0].Thread != th.ID {
		t.Fatalf("top 线程不符: %+v", rep.Threads)
	}
	// 未满 64 条但距上次 flush 超 2s 也自动落盘。
	e.toolStatsMu.Lock()
	e.toolStatsLastFlush = time.Now().Add(-3 * time.Second)
	e.toolStatsMu.Unlock()
	e.recordToolUse(domain.ToolUse{Tool: "ls", Thread: th.ID})
	e.toolStatsMu.Lock()
	bufLen = len(e.toolStatsBuf)
	e.toolStatsMu.Unlock()
	if bufLen != 0 {
		t.Fatalf("超时自动 flush 未触发，缓冲 %d 条", bufLen)
	}
}

func TestCodemodeToolUsageStats(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	storeDir := t.TempDir()
	e.SetStoreDir(storeDir)
	defer e.CloseStateStore()
	// SetStoreDir 后重建一次内存线程快照（codemodeSetup 已建好 th，Model 显式设置用于验快照）。
	e.mu.Lock()
	e.threads[th.ID].Model = "m-codemode"
	e.mu.Unlock()

	code := `const a = await tools.read({path:"a.txt"}); const b = await tools.read({path:"b.txt"}); text(a + b);`
	calls := []providers.Block{{Kind: "toolcall", ToolID: "call_cm_stats", Name: "codemode", Args: codemodeArgs(t, code)}}
	if ok := e.runTools(context.Background(), th.ID, "task_stats", calls); !ok {
		t.Fatal("codemode 应继续 loop")
	}
	rep, err := e.ToolUsageReport(7)
	if err != nil {
		t.Fatal(err)
	}
	byTool := map[string]domain.ToolUseAgg{}
	for _, a := range rep.Tools {
		byTool[a.Tool] = a
	}
	if byTool["codemode"].Calls != 1 || byTool["codemode"].Origins["top"] != 1 {
		t.Fatalf("codemode 外层统计不符: %+v", byTool["codemode"])
	}
	if byTool["read"].Calls != 2 || byTool["read"].Origins["codemode"] != 2 {
		t.Fatalf("片段内嵌套 read 未计入 codemode origin: %+v", byTool["read"])
	}
	if byTool["read"].ArgsBytes == 0 || byTool["read"].OutBytes == 0 {
		t.Fatalf("嵌套 read 应记长度: %+v", byTool["read"])
	}
	// 关库后直读原始行，确认 Parent 取外层 codemode 的 call_id，Model 为调用当时快照。
	if err := e.CloseStateStore(); err != nil {
		t.Fatal(err)
	}
	db, err := bbolt.Open(filepath.Join(storeDir, "tree.db"), 0o600, &bbolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	nested, outer := 0, 0
	err = db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket([]byte("tool_use")).ForEach(func(_, v []byte) error {
			var row struct {
				Tool   string `json:"tool"`
				Origin string `json:"origin"`
				Parent string `json:"parent"`
				Model  string `json:"model"`
			}
			if err := json.Unmarshal(v, &row); err != nil {
				return err
			}
			if row.Model != "m-codemode" {
				t.Fatalf("Model 快照不符: %+v", row)
			}
			switch row.Tool {
			case "codemode":
				outer++
				if row.Origin != "top" || row.Parent != "" {
					t.Fatalf("外层 codemode origin/parent 不符: %+v", row)
				}
			case "read":
				nested++
				if row.Origin != "codemode" || row.Parent != "call_cm_stats" {
					t.Fatalf("嵌套 read origin/parent 不符: %+v", row)
				}
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if outer != 1 || nested != 2 {
		t.Fatalf("原始行数量不符: outer=%d nested=%d", outer, nested)
	}
}

func TestToolUsageFlushOnSync(t *testing.T) {
	e := New(nil, nil, tools.NewRegistry())
	e.SetStoreDir(t.TempDir())
	defer e.CloseStateStore()
	th := e.CreateThread(context.Background(), "sync", []domain.Workspace{{Path: t.TempDir()}})
	e.recordToolUse(domain.ToolUse{Tool: "grep", Thread: th.ID, Status: "ok"})
	if err := e.Sync(); err != nil {
		t.Fatal(err)
	}
	rep, err := e.ToolUsageReport(7)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Tools) != 1 || rep.Tools[0].Tool != "grep" || rep.Tools[0].Calls != 1 {
		t.Fatalf("Sync 应先 flush 统计: %+v", rep.Tools)
	}
}

// TestToolUsageRollupWired 钉住「折叠真的会跑」：早于 30 天的原始行在下次 flush 后
// 被折叠进日聚合并从原始桶删除（否则 tool_use 桶只增不减）。
func TestToolUsageRollupWired(t *testing.T) {
	e := New(nil, nil, tools.NewRegistry())
	e.SetStoreDir(t.TempDir())
	defer e.CloseStateStore()
	th := e.CreateThread(context.Background(), "rollup", []domain.Workspace{{Path: t.TempDir()}})
	old := time.Now().AddDate(0, 0, -40).UnixMilli()
	if err := e.StateStore().AppendToolUse([]domain.ToolUse{{Ts: old, Tool: "read", Thread: th.ID, Status: "ok", ExitCode: -1}}); err != nil {
		t.Fatal(err)
	}
	e.toolStatsMu.Lock()
	e.toolStatsLastRollup = time.Time{}
	e.toolStatsMu.Unlock()
	e.recordToolUse(domain.ToolUse{Tool: "ls", Thread: th.ID, Status: "ok"})
	e.FlushToolUsage()
	rep45, err := e.ToolUsageReport(45)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, a := range rep45.Tools {
		total += a.Calls
	}
	if total != 2 {
		t.Fatalf("45 天窗口应同时看到折叠行与原始行: total=%d %+v", total, rep45.Tools)
	}
	rep7, err := e.ToolUsageReport(7)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep7.Tools) != 1 || rep7.Tools[0].Tool != "ls" || rep7.Tools[0].Calls != 1 {
		t.Fatalf("40 天前的行应已被折叠: %+v", rep7.Tools)
	}
}

// description 进统计原始行：顶层 exec 与 codemode 嵌套调用都记 desc；
// 旧行（无 desc 键）照常解码，免迁移。
func TestToolUseDescRecorded(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	storeDir := t.TempDir()
	e.SetStoreDir(storeDir)
	defer e.CloseStateStore()
	calls := []providers.Block{
		{Kind: "toolcall", ToolID: "call_desc_exec", Name: "exec", Args: `{"description":"打招呼，期望输出 hi","cmd":"echo hi"}`},
		{Kind: "toolcall", ToolID: "call_desc_cm", Name: "codemode", Args: codemodeArgs(t, `const a = await tools.read({description:"读 a.txt 看内容", path:"a.txt"}); text(a);`)},
	}
	// codemode 本身也带 description（外层行同样记）。
	var cmArgs map[string]any
	if err := json.Unmarshal([]byte(calls[1].Args), &cmArgs); err != nil {
		t.Fatal(err)
	}
	cmArgs["description"] = "片段读文件，期望拿到内容"
	b, _ := json.Marshal(cmArgs)
	calls[1].Args = string(b)
	if ok := e.runTools(context.Background(), th.ID, "task_desc", calls); !ok {
		t.Fatal("runTools 应继续 loop")
	}
	e.FlushToolUsage()
	if err := e.CloseStateStore(); err != nil {
		t.Fatal(err)
	}
	db, err := bbolt.Open(filepath.Join(storeDir, "tree.db"), 0o600, &bbolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	descs := map[string]string{}
	err = db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket([]byte("tool_use")).ForEach(func(_, v []byte) error {
			var row domain.ToolUse
			if err := json.Unmarshal(v, &row); err != nil {
				return err
			}
			descs[row.Tool] = row.Desc
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if descs["exec"] != "打招呼，期望输出 hi" || descs["read"] != "读 a.txt 看内容" || descs["codemode"] != "片段读文件，期望拿到内容" {
		t.Fatalf("desc 落库不符: %v", descs)
	}
	// 旧行无 desc 键：解码不报错、Desc 为空。
	var old domain.ToolUse
	if err := json.Unmarshal([]byte(`{"ts":1,"tool":"read","thread":"th_1","exitcode":-1}`), &old); err != nil || old.Desc != "" {
		t.Fatalf("旧行应兼容解码: %+v %v", old, err)
	}
}

// 统计行带 call_id：顶层行 = thread.jsonl 的 ToolID，codemode 嵌套行 = 片段内审计 id
// 且 Parent 指外层；原始行查询能按 callId 回原文定位。
func TestToolUseCallIDRecorded(t *testing.T) {
	e, th, _ := codemodeSetup(t)
	e.SetStoreDir(t.TempDir())
	defer e.CloseStateStore()
	calls := []providers.Block{
		{Kind: "toolcall", ToolID: "call_top_exec", Name: "exec", Args: `{"description":"打招呼","cmd":"echo hi"}`},
		{Kind: "toolcall", ToolID: "call_top_cm", Name: "codemode", Args: codemodeArgs(t, `const a = await tools.read({description:"读 a.txt", path:"a.txt"}); text(a);`)},
	}
	if ok := e.runTools(context.Background(), th.ID, "task_callid", calls); !ok {
		t.Fatal("runTools 应继续 loop")
	}
	page, err := e.ToolUseRows(domain.ToolUseRowsQuery{Thread: th.ID, Days: 7, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	byTool := map[string]domain.ToolUse{}
	for _, row := range page.Rows {
		byTool[row.Tool] = row
	}
	if byTool["exec"].CallID != "call_top_exec" {
		t.Fatalf("顶层 exec callId 不符: %+v", byTool["exec"])
	}
	if byTool["codemode"].CallID != "call_top_cm" {
		t.Fatalf("外层 codemode callId 不符: %+v", byTool["codemode"])
	}
	nested := byTool["read"]
	if nested.Parent != "call_top_cm" || !strings.HasPrefix(nested.CallID, "codemode-read-") {
		t.Fatalf("嵌套 read callId/parent 不符: %+v", nested)
	}
}

// turn 记录行：成功 turn 落一条带模型/版本/usage/迭代数的行；失败 turn 带 errKind。
func TestTurnUseRecorded(t *testing.T) {
	prov := &funcProvider{fn: func(_ context.Context, req providers.ChatReq, cb func(providers.StreamEvent)) (providers.Message, error) {
		for _, m := range req.Messages {
			for _, b := range m.Blocks {
				if strings.Contains(b.Text, "失败任务") {
					return providers.Message{}, errors.New("provider boom 400")
				}
			}
		}
		cb(providers.StreamEvent{Type: "usage", Usage: providers.Usage{InputTokens: 111, OutputTokens: 22, CachedTokens: 33}})
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "完成了"}}}, nil
	}}
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(t.TempDir())
	defer e.CloseStateStore()
	th := e.CreateThread(context.Background(), "turn 记录", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "做个任务"); err != nil {
		t.Fatal(err)
	}
	waitThread(t, e, th.ID, domain.StatusSucceeded, 5*time.Second)
	// 终态可见早于 runLoop 收尾（defer finalize 清 running / 放 Thread 串行锁）：
	// 不等闲置就二次 Prompt 会撞「正在跑，单 Thread 串行」的 409。
	waitThreadIdle(t, e, th.ID)
	if _, err := e.Prompt(context.Background(), th.ID, "失败任务"); err != nil {
		t.Fatal(err)
	}
	waitThread(t, e, th.ID, domain.StatusFailed, 5*time.Second)
	// finalize 落行可能略滞后于终态可见，轮询到两条为止。
	var page domain.TurnUseRowsPage
	deadline := time.Now().Add(5 * time.Second)
	for {
		var err error
		page, err = e.TurnUseRows(domain.TurnUseRowsQuery{Thread: th.ID, Days: 7})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Rows) >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(page.Rows) != 2 {
		t.Fatalf("应有 2 条 turn 记录，实际 %d: %+v", len(page.Rows), page.Rows)
	}
	failed, succeeded := page.Rows[0], page.Rows[1]
	if failed.Status != "failed" || failed.ErrKind != "provider_error" {
		t.Fatalf("失败 turn 行不符: %+v", failed)
	}
	if succeeded.Status != "succeeded" || succeeded.Iterations != 1 ||
		succeeded.UsageIn != 111 || succeeded.UsageOut != 22 || succeeded.UsageCached != 33 {
		t.Fatalf("成功 turn 行不符: %+v", succeeded)
	}
	if succeeded.TreeVersion == "" || succeeded.Task == "" {
		t.Fatalf("turn 行应带版本与 task: %+v", succeeded)
	}
}
