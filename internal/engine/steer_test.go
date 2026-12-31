package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// gapProvider 首轮阻塞在 gate 上（ctx 取消会立刻返回 ctx.Err，供区分硬打断与空挡插入）；
// 放行回「第一答」；后续轮回显请求里最后一条 user 文本，证明空挡插入已被下一轮带上。
type gapProvider struct {
	gate    chan struct{}
	entered chan struct{} // 首轮进 Stream 即信号，测试不等 sleep 猜
	calls   atomic.Int64
}

func (g *gapProvider) Kind() string      { return "stub" }
func (g *gapProvider) ModelName() string { return "stub" }
func (g *gapProvider) Stream(ctx context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if g.calls.Add(1) == 1 {
		if g.entered != nil {
			select {
			case g.entered <- struct{}{}:
			default:
			}
		}
		select {
		case <-ctx.Done():
			return providers.Message{}, ctx.Err()
		case <-g.gate:
		}
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "第一答"}}}, nil
	}
	last := ""
	for _, m := range req.Messages {
		if m.Role == "user" {
			last = m.Text()
		}
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "收到转向：" + last}}}, nil
}

// 空闲 steer 同 prompt 路径：受理返 taskId，新 user 消息落盘，turn 成功收尾。
func TestSteerIdleStartsTurn(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "空闲转向", []domain.Workspace{{Path: t.TempDir()}})
	taskID, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "转向"}})
	if err != nil {
		t.Fatalf("空闲 steer 应受理: %v", err)
	}
	if taskID == "" {
		t.Fatal("空闲 steer 应返 taskId")
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	if len(done.Messages) != 2 { // user + assistant
		t.Fatalf("steer 后应为 user+assistant 两条消息，实际 %d 条", len(done.Messages))
	}
	if got := done.Messages[0].Blocks[0].Text; got != "转向" {
		t.Fatalf("首条应为 steer 文本，实际 %q", got)
	}
}

// 跑中 steer 空挡插入：不 cancel 当前 turn（阻塞中的 Stream 不因 ctx 取消返回、不发 interrupted、
// 不起新 task），只追加 user 消息；放行后 loop 在迭代边界续跑并把 steer 带进下一请求。
func TestSteerWhileRunningGapInsert(t *testing.T) {
	gate := &gapProvider{gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	bus := events.NewEventBus()
	e := New(gate, bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "跑中转向", []domain.Workspace{{Path: t.TempDir()}})
	sub := subscribeEvents(t, bus)
	oldTask, err := e.Prompt(context.Background(), th.ID, "开始")
	if err != nil {
		t.Fatalf("首个 prompt 应受理: %v", err)
	}
	<-gate.entered // 旧 loop 已进 Stream 并阻塞在 gate 上（事件等待）

	for _, txt := range []string{"转向一", "转向二"} {
		taskID, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: txt}})
		if err != nil {
			t.Fatalf("跑中 steer %q 应受理: %v", txt, err)
		}
		if taskID != "" {
			t.Fatalf("空挡插入不应起新 task，实际 taskID=%q（旧=%s）", taskID, oldTask)
		}
	}
	time.Sleep(300 * time.Millisecond) // 负向观察窗：gate 未放，若被硬打断此刻早已 interrupted 并换轮

	// 阻塞期间：仍是同一轮在跑，无 interrupted，只有一条 turn_started。
	if got, _ := e.GetThread(th.ID); got.Status != domain.StatusRunning {
		t.Fatalf("空挡插入期间应保持 running，实际 %s", got.Status)
	}
	var interrupted, started []string
drain:
	for {
		select {
		case ev := <-sub:
			switch ev.Type {
			case events.EventThreadInterrupted:
				interrupted = append(interrupted, ev.TaskID)
			case events.EventTurnStarted:
				started = append(started, ev.TaskID)
			}
		default:
			break drain
		}
	}
	if len(interrupted) != 0 || len(started) != 1 || started[0] != oldTask {
		t.Fatalf("阻塞期间不应打断/另起轮次：interrupted=%v started=%v", interrupted, started)
	}
	// 流式未收尾时 steer 绝不直写消息流，两条各自独立入 PendingSteer（否则展示错位且顺序倒置）。
	blocked, _ := e.GetThread(th.ID)
	if len(blocked.Messages) != 1 || blocked.Messages[0].Blocks[0].Text != "开始" {
		t.Fatalf("Stream 期间消息流不得含 steer，实际 %+v", blocked.Messages)
	}
	if len(blocked.PendingSteer) != 2 {
		t.Fatalf("Stream 期间应排队两条独立 steer，实际 %d 条", len(blocked.PendingSteer))
	}

	close(gate.gate) // 放行首轮 Stream；空挡检查应发现两条 steer 并续跑第二轮
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	if done.Status != domain.StatusSucceeded {
		t.Fatalf("末轮应成功收尾，实际 %s", done.Status)
	}
	// 落盘顺序必须是线性时间流：本轮 assistant 先落，随后两条独立 steer 各自成 user 消息，最后回显。
	type turnMsg struct{ role, text string }
	var seq []turnMsg
	for _, m := range done.Messages {
		if len(m.Blocks) == 0 || m.Blocks[0].Kind != "text" {
			continue
		}
		seq = append(seq, turnMsg{m.Role, m.Blocks[0].Text})
	}
	want := []turnMsg{
		{"user", "开始"},
		{"assistant", "第一答"},
		{"user", "转向一"},
		{"user", "转向二"},
		{"assistant", "收到转向：转向二"},
	}
	if len(seq) != len(want) {
		t.Fatalf("消息交错顺序不符：want %+v, got %+v", want, seq)
	}
	for i := range want {
		if seq[i] != want[i] {
			t.Fatalf("消息交错顺序不符：want %+v, got %+v", want, seq)
		}
	}
	// 全程无 interrupted、只一条 turn_started。
drainAll:
	for {
		select {
		case ev := <-sub:
			switch ev.Type {
			case events.EventThreadInterrupted:
				interrupted = append(interrupted, ev.TaskID)
			case events.EventTurnStarted:
				started = append(started, ev.TaskID)
			}
		default:
			break drainAll
		}
	}
	if len(interrupted) != 0 || len(started) != 1 {
		t.Fatalf("空挡插入全程不应打断/另起轮次：interrupted=%v started=%v", interrupted, started)
	}
}

// steer 拒绝口径：归档 409（含已归档）、空块 400（含空）、不存在 404。
func TestSteerRejects(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "拒绝", []domain.Workspace{{Path: t.TempDir()}})
	if err := e.ArchiveThread(th.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "x"}}); err == nil {
		t.Fatalf("归档 steer 应拒，实际 err=%v", err)
	}
	if err := e.ArchiveThread(th.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SteerBlocks(context.Background(), th.ID, nil); err == nil {
		t.Fatalf("空 blocks steer 应拒，实际 err=%v", err)
	}
	if _, err := e.SteerBlocks(context.Background(), "th_404", []BlockInput{{Kind: "text", Text: "x"}}); err == nil {
		t.Fatalf("不存在 steer 应拒，实际 err=%v", err)
	}
	got, _ := e.GetThread(th.ID)
	if len(got.Messages) != 0 {
		t.Fatalf("拒绝后不应追加消息，实际 %d 条", len(got.Messages))
	}
}

// 工具批次执行中 steer 只入队，批次收口后补成一条 user 消息：
// user 消息若插在 assistant toolcall 与 toolresult 之间，下一请求与压缩切点都会出现无主结果块。
func TestSteerDefersUntilToolBatchCloses(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "批次内转向", []domain.Workspace{{Path: t.TempDir()}})

	e.mu.Lock()
	thr := e.threads[th.ID]
	thr.Messages = []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "开始"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "c1", Name: "read", Args: "{}"}}},
	}
	e.running[th.ID] = true
	e.mu.Unlock()

	if _, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "转向"}}); err != nil {
		t.Fatalf("批次内 steer 应受理: %v", err)
	}
	e.mu.Lock()
	if len(thr.Messages) != 2 || len(thr.PendingSteer) != 1 {
		n, q := len(thr.Messages), len(thr.PendingSteer)
		e.mu.Unlock()
		t.Fatalf("批次未闭合应只入队不追加 user 消息，实际 msgs=%d pending=%d", n, q)
	}
	thr.Messages = append(thr.Messages, domain.Message{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "c1", Text: "out"}}})
	e.mu.Unlock()

	e.drainPendingSteer(th.ID)
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(thr.Messages) != 4 || thr.Messages[3].Role != "user" {
		t.Fatalf("批次闭合后应补一条 user 消息，实际 %+v", thr.Messages)
	}
	if got := thr.Messages[3].Blocks[0].Text; got != "转向" {
		t.Fatalf("补落内容应为 steer 文本，实际 %q", got)
	}
	if len(thr.PendingSteer) != 0 {
		t.Fatalf("补落后队列应清空，实际 %d 条", len(thr.PendingSteer))
	}
}

// 退出收尾与迭代边界共用批次守卫：批次未闭合（异常收尾）时退出也不把 steer 插进
// call/result 之间，块留在 pendingSteer（内存表）；批次闭合后再 flush 落盘，内容不丢。
func TestPendingSteerFlushedOnExit(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "终态落盘", []domain.Workspace{{Path: t.TempDir()}})
	e.mu.Lock()
	thr := e.threads[th.ID]
	thr.Messages = []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "开始"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "c1", Name: "read", Args: "{}"}}},
	}
	e.running[th.ID] = true
	e.mu.Unlock()
	if _, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "转向"}}); err != nil {
		t.Fatalf("批次内 steer 应受理: %v", err)
	}
	// 工具被硬停、批次始终未闭合：迭代边界的 drain 应让位。
	e.drainPendingSteer(th.ID)
	e.mu.Lock()
	if len(thr.Messages) != 2 {
		n := len(thr.Messages)
		e.mu.Unlock()
		t.Fatalf("批次未闭合时迭代边界不应插 user，实际 %d 条", n)
	}
	e.mu.Unlock()
	// 退出收尾同守卫：批次仍未闭合则不插 user，队列留在 PendingSteer。
	e.drainPendingSteer(th.ID)
	e.mu.Lock()
	if len(thr.Messages) != 2 {
		n := len(thr.Messages)
		e.mu.Unlock()
		t.Fatalf("批次未闭合时退出收尾不应插 user，实际 %d 条", n)
	}
	if len(thr.PendingSteer) != 1 {
		n := len(thr.PendingSteer)
		e.mu.Unlock()
		t.Fatalf("未 drain 的 steer 应留在 PendingSteer 待下一边界，实际 %d 条", n)
	}
	// 批次闭合后（下一 turn 迭代边界/再退出）补落盘，内容不丢。
	thr.Messages = append(thr.Messages, domain.Message{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "c1", Text: "out"}}})
	e.mu.Unlock()
	e.drainPendingSteer(th.ID)
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(thr.Messages) != 4 || thr.Messages[3].Role != "user" {
		t.Fatalf("批次闭合后应补落一条 user 消息，实际 %+v", thr.Messages)
	}
	if got := thr.Messages[3].Blocks[0].Text; got != "转向" {
		t.Fatalf("补落内容应为 steer 文本，实际 %q", got)
	}
	if len(thr.PendingSteer) != 0 {
		t.Fatalf("补落后队列应清空")
	}
}

// wakeParent 在父工具批次执行中回报 done：只进持久化 WakeQueue，不插消息流、也不进 PendingSteer。
// 父当前 turn 跑完才由收尾 defer 逐条出队（FIFO 一条一个 turn，见 queue_test 新不变量测试）。
func TestWakeParentDefersDuringToolBatch(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "父跑中回报", []domain.Workspace{{Path: t.TempDir()}})
	e.mu.Lock()
	p := e.threads[th.ID]
	p.Messages = []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "开始"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "c1", Name: "spawn", Args: "{}"}}},
	}
	e.running[p.ID] = true
	kidID := e.nextThreadID()
	e.subThreads[kidID] = &domain.SubThread{ID: kidID, ParentThreadID: p.ID, Kind: domain.KindWorker, Title: "子任务"}
	e.mu.Unlock()

	e.wakeParent(kidID, true, "子任务完成")

	e.mu.Lock()
	defer e.mu.Unlock()
	if len(p.Messages) != 2 {
		t.Fatalf("父跑中 done 不得插进消息流，实际 %d 条", len(p.Messages))
	}
	if len(p.PendingSteer) != 0 {
		t.Fatalf("done 不得进 PendingSteer（那是 steer 专用），实际 %d 条", len(p.PendingSteer))
	}
	if len(p.WakeQueue) != 1 {
		t.Fatalf("done 应入 WakeQueue，实际 %d 项", len(p.WakeQueue))
	}
	blk := p.WakeQueue[0]
	if blk.Kind != "done" || blk.Name != kidID {
		t.Fatalf("队列项应为 done 且 Name=子 ID，实际 %+v", blk)
	}
}

// 空 ID / 同批重复 ID 都不能提前判批次闭合（否则 steer 仍会插进 call/result 之间）。
func TestHasOpenToolBatchEdgeIDs(t *testing.T) {
	asst := func(ids ...string) domain.Message {
		bs := make([]domain.Block, 0, len(ids))
		for _, id := range ids {
			bs = append(bs, domain.Block{Kind: "toolcall", ToolID: id, Name: "read"})
		}
		return domain.Message{Role: "assistant", Blocks: bs}
	}
	res := func(id string) domain.Message {
		return domain.Message{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: id, Text: "x"}}}
	}
	cases := []struct {
		name string
		msgs []domain.Message
		want bool
	}{
		{"空 ID call 无结果未闭合", []domain.Message{asst("")}, true},
		{"空 ID call 被空 ID 结果配对后闭合", []domain.Message{asst(""), res("")}, false},
		{"重复 ID 只有一条结果仍未闭合", []domain.Message{asst("c1", "c1"), res("c1")}, true},
		{"重复 ID 等量结果后闭合", []domain.Message{asst("c1", "c1"), res("c1"), res("c1")}, false},
		{"正常单批闭合", []domain.Message{asst("c1"), res("c1")}, false},
	}
	for _, c := range cases {
		if got := hasOpenToolBatch(c.msgs); got != c.want {
			t.Errorf("%s: 期望 %v，实际 %v", c.name, c.want, got)
		}
	}
}

// 归档封存必须清空 PendingSteer（Thread/SubThread 同口径）：否则解归档后旧 steer 在无主空隙里
// 自然落盘，归档线程上的 drain 还会 bump rev（违反封存不动版本）。
func TestArchiveClearsPendingSteer(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "归档清队", []domain.Workspace{{Path: t.TempDir()}})
	subID := e.nextThreadID()
	queued := []domain.Message{{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "排队"}}}}
	e.mu.Lock()
	e.threads[th.ID].PendingSteer = queued
	e.subThreads[subID] = &domain.SubThread{ID: subID, ParentThreadID: th.ID, Kind: domain.KindWorker, Title: "子", Status: domain.StatusPending, PendingSteer: queued}
	e.mu.Unlock()
	if err := e.ArchiveThread(th.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if n, m := len(e.threads[th.ID].PendingSteer), len(e.subThreads[subID].PendingSteer); n != 0 || m != 0 {
		t.Fatalf("归档后应清空 PendingSteer（父与子同口径），实际 thread=%d sub=%d", n, m)
	}
}
