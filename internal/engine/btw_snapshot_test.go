package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// TestBtwReqClosesOpenToolBatch 主线程工具执行中（function_call 已落盘、tool output 未回）
// 发起旁路提问：快照须在副本尾部补占位 toolresult 闭合批次，
// 否则 responses API 以 "No tool output found for function call" 拒请求；真历史不得被改。
func TestBtwReqClosesOpenToolBatch(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "主任务", []domain.Workspace{{Path: t.TempDir()}})
	e.mu.Lock()
	e.threads[th.ID].Messages = []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "跑两个工具"}}},
		{Role: "assistant", Blocks: []domain.Block{
			{Kind: "toolcall", ToolID: "call_a", Name: "exec", Args: `{"cmd":"make"}`},
			{Kind: "toolcall", ToolID: "call_b", Name: "exec", Args: `{"cmd":"test"}`},
		}},
		// 批次中途：call_a 结果已落盘，call_b 还在跑。
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "call_a", Text: "done"}}},
	}
	e.mu.Unlock()

	req, _, err := e.buildBtwReq(th.ID)
	if err != nil || req == nil {
		t.Fatalf("buildBtwReq 失败: req=%v err=%v", req, err)
	}
	calls, results := map[string]int{}, map[string]int{}
	placeholder := false
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			switch b.Kind {
			case "toolcall":
				calls[b.ToolID]++
			case "toolresult":
				results[b.ToolID]++
				if b.ToolID == "call_b" && strings.Contains(b.Text, "still running") {
					placeholder = true
				}
			}
		}
	}
	for id, n := range calls {
		if results[id] != n {
			t.Fatalf("btw 快照里 %s 有 %d 个 call 却只有 %d 个 output（悬空 function_call）", id, n, results[id])
		}
	}
	if !placeholder {
		t.Fatal("未闭合的 call_b 应补 still-running 占位 toolresult")
	}
	// 真历史不被侧问改动：仍是 3 条、无占位结果。
	got, _ := e.GetThread(th.ID)
	if len(got.Messages) != 3 {
		t.Fatalf("btw 不得写真历史，实际 %d 条", len(got.Messages))
	}
}

// TestCloseOpenToolBatchSnapshotNoop 批次已闭合/无工具时快照原样返回，不补占位。
func TestCloseOpenToolBatchSnapshotNoop(t *testing.T) {
	closed := []domain.Message{
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "c1", Name: "read"}}},
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "c1", Text: "x"}}},
	}
	if out := closeOpenToolBatchSnapshot(closed); len(out) != 2 {
		t.Fatalf("已闭合批次不应补占位，实际 %d 条", len(out))
	}
	plain := []domain.Message{{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "hi"}}}}
	if out := closeOpenToolBatchSnapshot(plain); len(out) != 1 {
		t.Fatalf("无工具历史不应改动，实际 %d 条", len(out))
	}
}
