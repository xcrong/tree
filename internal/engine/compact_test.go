package engine

import (
	"context"
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// 报告事故回归：预算落点落在 turn 中间时，切分必须回到 turn（user）起点，
// 否则压缩后的模型窗口以孤儿 toolresult 开头（UI 旧版显示为 `$ tool`，严格网关 400）。
func TestFindCompactSplitTurnAligned(t *testing.T) {
	msgs := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "c1", Name: "read", Args: "{}"}}},
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "c1", Text: "out"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "ok"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
	}
	// 旧口径从尾部累加到 m1 越界，切在 m2（toolresult）；新口径回退到第二轮 user（3）。
	if got := findCompactSplit(msgs, 0, 60); got != 3 {
		t.Fatalf("应切在第二轮 user（3），实际 %d", got)
	}
	if got := findCompactSplit(msgs, 0, 10000); got != 0 {
		t.Fatalf("全窗口在预算内应返回 0，实际 %d", got)
	}
	// 仅最后一个 turn 可留时，切在最后一条 user，绝不切进当前 turn。
	if got := findCompactSplit(msgs, 0, 10); got != 5 {
		t.Fatalf("仅末 turn 可留时应切在 5，实际 %d", got)
	}
	for budget := 1; budget <= 200; budget++ {
		if got := findCompactSplit(msgs, 0, budget); got > 0 && msgs[got].Role != "user" {
			t.Fatalf("budget=%d 切点 %d 不是 user（%s）", budget, got, msgs[got].Role)
		}
	}
}

// wakeParent 等路径会在工具批次执行中插入 user(done)：切点不得落在它上面，
// 否则尾部以 done + 孤儿 toolresult 开头。
func TestFindCompactSplitSkipsMidBatchUser(t *testing.T) {
	msgs := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "c1", Name: "spawn", Args: "{}"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "done", Name: "th_2", Text: "子任务完成"}}},
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "c1", Text: "out"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "ok"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q2"}}},
	}
	for budget := 1; budget <= 400; budget++ {
		got := findCompactSplit(msgs, 0, budget)
		if got == 2 {
			t.Fatalf("budget=%d 切在批次内的 done(user) 上", budget)
		}
		if got > 0 && (msgs[got].Role != "user" || !callResultSplit(msgs, got)) {
			t.Fatalf("budget=%d 切点 %d 不合法", budget, got)
		}
	}
	if got := findCompactSplit(msgs, 0, 30); got != 5 {
		t.Fatalf("预算只够末 turn 时应切在 5，实际 %d", got)
	}
}

// 已有压缩头块时切点必须越过它并总结至少一条真实消息，否则只总结头块自身（条数不减、反复压缩）。
func TestFindCompactSplitAfterCompactHead(t *testing.T) {
	head := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact", Text: "s"}}}
	msgs := []domain.Message{
		head,
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "ok"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "ok"}}},
	}
	for budget := 1; budget <= 40; budget++ {
		if got := findCompactSplit(msgs, 0, budget); got != 3 {
			t.Fatalf("budget=%d 应切在真实 turn 起点 3（前缀含真实消息），实际 %d", budget, got)
		}
	}
	// 头块后只有一个 turn：不能只压头块，也不切当前 turn → 0。
	oneTurn := msgs[:3]
	if got := findCompactSplit(oneTurn, 0, 10); got != 0 {
		t.Fatalf("头块+单 turn 不应切分，实际 %d", got)
	}
}

// 按轮重置的 ToolID（textcall-N）会跨轮重复：位置配对不得把后轮配对误判成跨侧（否则永不压缩）。
func TestFindCompactSplitRepeatedToolIDs(t *testing.T) {
	msgs := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "textcall-1", Name: "read", Args: "{}"}}},
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "textcall-1", Text: "out"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "textcall-1", Name: "read", Args: "{}"}}},
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "textcall-1", Text: "out"}}},
	}
	// 仍可切在第二轮 user（3），不被同 ID 前缀误伤。
	if got := findCompactSplit(msgs, 0, 20); got != 3 {
		t.Fatalf("重复 ToolID 不应阻断切分，应切在 3，实际 %d", got)
	}
	// 切在第二轮 toolcall 与 result 之间（批次内 done）仍须拒绝。
	mid := []domain.Message{msgs[0], msgs[1], {Role: "user", Blocks: []domain.Block{{Kind: "done", Text: "x"}}}, msgs[2], msgs[3], msgs[4]}
	if callResultSplit(mid, 2) {
		t.Fatal("批次内的 user 消息应判为非法切点")
	}
}

// 切分算法失效时宁可不落盘：非 turn 边界切点被 applyCompactLocked 拒绝；合法切点正常插入头块。
func TestApplyCompactRejectsNonTurnInsert(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "切点校验", []domain.Workspace{{Path: t.TempDir()}})
	head := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact", Text: "summary"}}}
	snap := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "c1", Name: "read"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "done", Text: "x"}}},
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "c1", Text: "out"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q2"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "ok"}}},
	}
	e.mu.Lock()
	thr := e.threads[th.ID]
	thr.Messages = append([]domain.Message(nil), snap...)
	e.mu.Unlock()

	for _, insert := range []int{0, 1, 2, 3, len(snap)} {
		e.mu.Lock()
		_, _, err := e.applyCompactLocked(th.ID, snap, insert, head)
		e.mu.Unlock()
		if err == nil {
			t.Fatalf("insert=%d 应被拒", insert)
		}
		e.mu.Lock()
		if len(thr.Messages) != len(snap) {
			e.mu.Unlock()
			t.Fatalf("insert=%d 拒绝后不得改消息流", insert)
		}
		e.mu.Unlock()
	}

	// 正向对照：合法切点（最后一个 user，批次全在前缀）正常插入头块并收缩窗口。
	e.mu.Lock()
	before, after, err := e.applyCompactLocked(th.ID, snap, 4, head)
	got := append([]domain.Message(nil), thr.Messages...)
	e.mu.Unlock()
	if err != nil {
		t.Fatalf("合法切点应成功: %v", err)
	}
	if before != len(snap) || after != 3 {
		t.Fatalf("窗口条数应为 %d→3，实际 %d→%d", len(snap), before, after)
	}
	if len(got) != len(snap)+1 || !isCompactOnly(got[4]) {
		t.Fatalf("头块应插在切点前（下标 4），实际 %+v", got)
	}
}
