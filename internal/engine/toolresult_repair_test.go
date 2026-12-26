package engine

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// scriptedCallsStub 首轮回预设 toolcall 批次，后续回文本；记录每次请求供断言。
type scriptedCallsStub struct {
	mu      sync.Mutex
	first   []providers.Block
	text    string
	reqs    [][]providers.Message
	streams int
}

func (s *scriptedCallsStub) Kind() string      { return "stub" }
func (s *scriptedCallsStub) ModelName() string { return "stub" }
func (s *scriptedCallsStub) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, append([]providers.Message(nil), req.Messages...))
	n := s.streams
	s.streams++
	s.mu.Unlock()
	if n == 0 {
		return providers.Message{Role: "assistant", Blocks: append([]providers.Block(nil), s.first...)}, nil
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.text}}}, nil
}

// blockToolRegistry 注册一个阻塞到 ctx 取消的测试工具（模拟工具执行中被 Interrupt / 归档打断）。
func blockToolRegistry(started chan<- struct{}) *tools.Registry {
	var once sync.Once
	reg := tools.NewRegistry()
	reg.Register(tools.ToolDef{
		Name: "blocktool", Description: "block until ctx done", ReadOnly: true,
		Handler: func(ctx context.Context, _ string) (tools.Result, error) {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return tools.Result{Output: "blocked aborted", IsErr: true}, nil
		},
	})
	return reg
}

// assertNoDanglingMsgs 按出现序配对：请求里每个 toolcall 都要有后续配对 toolresult。
func assertNoDanglingMsgs(t *testing.T, msgs []providers.Message) {
	t.Helper()
	pending := map[string]int{}
	for _, m := range msgs {
		for _, b := range m.Blocks {
			switch b.Kind {
			case "toolcall":
				pending[b.ToolID]++
			case "toolresult":
				if pending[b.ToolID] > 0 {
					pending[b.ToolID]--
					if pending[b.ToolID] == 0 {
						delete(pending, b.ToolID)
					}
				}
			}
		}
	}
	if len(pending) > 0 {
		t.Fatalf("请求含悬空 toolcall（无配对 toolresult）: %v，messages=%+v", pending, msgs)
	}
}

func assertNoDanglingReq(t *testing.T, req *providers.ChatReq) {
	t.Helper()
	if req == nil {
		t.Fatal("buildReq 返回 nil")
	}
	assertNoDanglingMsgs(t, req.Messages)
}

// waitThreadIdle 等 runLoop 完全退出（running 清空且 Thread 串行锁可抢）。
func waitThreadIdle(t *testing.T, e *Engine, id string) {
	t.Helper()
	dead := time.Now().Add(10 * time.Second)
	for {
		e.mu.Lock()
		running := e.running[id]
		e.mu.Unlock()
		if !running {
			if l := e.threadLock(id); l.TryLock() {
				l.Unlock()
				return
			}
		}
		if time.Now().After(dead) {
			t.Fatalf("Thread %s 未闲置", id)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 工具批次执行中被用户 Interrupt 打断：剩余未执行的调用也要各落一条「用户中断」合成结果，
// 历史里每个 toolcall 都有配对 toolresult，buildReq 产出的请求不含悬空 toolcall。
func TestInterruptToolBatchFillsRemainingResults(t *testing.T) {
	started := make(chan struct{})
	stub := &scriptedCallsStub{
		first: []providers.Block{
			{Kind: "toolcall", ToolID: "call_block", Name: "blocktool", Args: "{}"},
			{Kind: "toolcall", ToolID: "call_after", Name: "ls", Args: "{}"},
		},
		text: "收尾",
	}
	e := New(stub, events.NewEventBus(), blockToolRegistry(started))
	th := e.CreateThread(context.Background(), "打断批次", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("Prompt 失败: %v", err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("工具未开始执行")
	}
	if err := e.Interrupt(th.ID); err != nil {
		t.Fatalf("Interrupt 失败: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusCancelled, 10*time.Second)
	results := map[string]domain.Block{}
	for _, m := range done.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "toolresult" {
				results[b.ToolID] = b
			}
		}
	}
	for _, id := range []string{"call_block", "call_after"} {
		if _, ok := results[id]; !ok {
			t.Fatalf("toolcall %s 缺配对 toolresult，历史=%+v", id, done.Messages)
		}
	}
	after := results["call_after"]
	if !after.IsErr || !strings.Contains(after.Text, "用户中断") {
		t.Fatalf("剩余调用应落「用户中断」合成错误结果，实际 %+v", after)
	}
	if strings.Contains(after.Text, "进程重启") {
		t.Fatalf("用户中断文案不得写成进程重启，实际 %q", after.Text)
	}
	assertNoDanglingReq(t, e.buildReq(th.ID))
}

// 工具批次执行中被归档：归档封存守卫拒绝写 toolresult（已执行的那个也不落）；
// 解封后发新消息，发请求前收口应补齐所有缺配对的 toolresult，请求不含悬空 toolcall。
func TestArchiveToolBatchRepairsBeforeNextRequest(t *testing.T) {
	dir := t.TempDir()
	started := make(chan struct{})
	stub := &scriptedCallsStub{
		first: []providers.Block{
			{Kind: "toolcall", ToolID: "call_block", Name: "blocktool", Args: "{}"},
			{Kind: "toolcall", ToolID: "call_after", Name: "ls", Args: "{}"},
		},
		text: "收尾",
	}
	e := New(stub, events.NewEventBus(), blockToolRegistry(started))
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "归档批次", []domain.Workspace{{Path: dir}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("Prompt 失败: %v", err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("工具未开始执行")
	}
	if err := e.ArchiveThread(th.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	waitThreadIdle(t, e, th.ID)
	got, _ := e.GetThread(th.ID)
	if got.Status != domain.StatusArchived {
		t.Fatalf("归档封存状态不应被终态覆盖，实际 %s", got.Status)
	}
	for _, m := range got.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "toolresult" {
				t.Fatalf("归档封存期间不应写入 toolresult，实际 %+v", b)
			}
		}
	}
	if err := e.ArchiveThread(th.ID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	if _, err := e.Prompt(context.Background(), th.ID, "继续"); err != nil {
		t.Fatalf("解封后 Prompt 失败: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	results := map[string]domain.Block{}
	for _, m := range done.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "toolresult" {
				results[b.ToolID] = b
			}
		}
	}
	for _, id := range []string{"call_block", "call_after"} {
		if _, ok := results[id]; !ok {
			t.Fatalf("toolcall %s 缺配对 toolresult，历史=%+v", id, done.Messages)
		}
	}
	assertNoDanglingReq(t, e.buildReq(th.ID))
	stub.mu.Lock()
	reqs := append([][]providers.Message(nil), stub.reqs...)
	stub.mu.Unlock()
	if len(reqs) < 2 {
		t.Fatalf("应至少两次请求（首轮 + 解封后续跑），实际 %d", len(reqs))
	}
	assertNoDanglingMsgs(t, reqs[len(reqs)-1])
}

// 同批重复 ToolID 必须按计数配对：一条 toolresult 不得提前闭合两条 call（否则漏补合成结果，
// 悬空 toolcall 进下一请求被网关 400）；空 ID 同样不豁免。
func TestDanglingToolCallsCountDuplicateIDs(t *testing.T) {
	msgs := []domain.Message{
		{Role: "assistant", Blocks: []domain.Block{
			{Kind: "toolcall", ToolID: "c1", Name: "read"},
			{Kind: "toolcall", ToolID: "c1", Name: "read"},
			{Kind: "toolcall", ToolID: "", Name: "read"},
		}},
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "c1", Text: "one"}}},
	}
	got := danglingToolCalls(msgs)
	if len(got) != 2 || got[0] != "c1" || got[1] != "" {
		t.Fatalf("缺配对应为 [c1 \"\"]（重复 ID 计数、空 ID 不豁免），实际 %q", got)
	}
	if !hasOpenToolBatch(msgs) {
		t.Fatal("仍有缺配对调用应判批次未闭合")
	}
}

// 最小复现：空闲/终态窗残留悬空工具批次（跑中归档时 fillInterruptedToolCalls 的写入被
// 封存守卫拒绝 → 解封后批次仍悬空）时，用户发新消息必须先在流尾闭合批次。
// 修复前 drainPendingSteerLocked 的守卫直接返回 false 而调用方不看返回值，新 user 紧跟 toolcall 落盘，
// 合成结果要到下一次发请求前才补到流尾，成了 [assistant(toolcall)] [user(新)] [tool(合成)]——
// 新消息被插到 call/result 之间，违反线性时间流。
func TestPromptClosesDanglingToolBatchBeforeNewUser(t *testing.T) {
	e := New(&stubText{text: "收尾"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "悬空批次空闲窗", []domain.Workspace{{Path: t.TempDir()}})
	e.mu.Lock()
	thr := e.threads[th.ID]
	thr.Messages = []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "开始"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "c1", Name: "read", Args: "{}"}}},
	}
	thr.PendingSteer = []domain.Message{
		{Role: "user", At: "2024-01-01T00:00:00Z", Blocks: []domain.Block{{Kind: "text", Text: "排队的转向"}}},
	}
	e.mu.Unlock()

	if _, err := e.PromptBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "新问题"}}); err != nil {
		t.Fatalf("悬空批次空闲窗 Prompt 应闭合后受理: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	// 落盘顺序必须是线性时间流：批次先闭合，再是队列里的 steer，最后才是本条新 user 消息。
	type head struct{ role, kind, key string }
	var seq []head
	for _, m := range done.Messages {
		h := head{role: m.Role}
		for _, b := range m.Blocks {
			switch b.Kind {
			case "toolcall", "toolresult":
				h.kind, h.key = b.Kind, b.ToolID
			case "text":
				h.kind, h.key = "text", b.Text
			}
		}
		seq = append(seq, h)
	}
	want := []head{
		{"user", "text", "开始"},
		{"assistant", "toolcall", "c1"},
		{"tool", "toolresult", "c1"},
		{"user", "text", "排队的转向"},
		{"user", "text", "新问题"},
		{"assistant", "text", "收尾"},
	}
	if len(seq) != len(want) {
		t.Fatalf("消息流顺序不符：want %+v, got %+v", want, seq)
	}
	for i := range want {
		if seq[i] != want[i] {
			t.Fatalf("消息流顺序不符（第 %d 条）：want %+v, got %+v", i, want, seq)
		}
	}
	// 新 user 消息之前不得残留未闭合批次（修复前此处必有悬空 c1）。
	newUser := -1
	for i, m := range done.Messages {
		if m.Role == "user" && len(m.Blocks) > 0 && m.Blocks[0].Text == "新问题" {
			newUser = i
			break
		}
	}
	if newUser < 0 {
		t.Fatalf("未找到新 user 消息，实际 %+v", done.Messages)
	}
	if missing := danglingToolCalls(done.Messages[:newUser]); len(missing) > 0 {
		t.Fatalf("新消息前仍有悬空 toolcall %q，历史=%+v", missing, done.Messages)
	}
	// 合成结果必须是「用户中断」口径（与 startSteerTurnLocked / 发请求前收口同 helper 同文案）。
	if txt := done.Messages[newUser-2].Blocks[0].Text; !strings.Contains(txt, "用户中断") {
		t.Fatalf("合成结果应为用户中断文案，实际 %q", txt)
	}
	if len(done.PendingSteer) != 0 {
		t.Fatalf("队列应已落盘清空，实际 %d 条", len(done.PendingSteer))
	}
}
