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

// wakeQueueProvider 首个主 turn 阻塞在 gate 上（供父跑中入队断言），放行回「第一答」；
// 后续主 turn 记录请求快照回「收到回调」；判官请求（正文含 judge 标记）直接回 DONE 不记录。
type wakeQueueProvider struct {
	gate    chan struct{}
	entered chan struct{}
	mu      sync.Mutex
	main    [][]providers.Message
}

func (w *wakeQueueProvider) Kind() string      { return "stub" }
func (w *wakeQueueProvider) ModelName() string { return "stub" }
func (w *wakeQueueProvider) Stream(ctx context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if isRecapReq(req) {
		return providers.Message{Role: "assistant"}, nil
	}
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, "loop-termination judge") {
				return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "DONE"}}}, nil
			}
		}
	}
	snap := make([]providers.Message, len(req.Messages))
	for i, m := range req.Messages {
		snap[i] = providers.Message{Role: m.Role, Blocks: append([]providers.Block(nil), m.Blocks...)}
	}
	w.mu.Lock()
	idx := len(w.main)
	w.main = append(w.main, snap)
	w.mu.Unlock()
	if idx == 0 {
		select {
		case w.entered <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return providers.Message{}, ctx.Err()
		case <-w.gate:
		}
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "第一答"}}}, nil
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "收到回调"}}}, nil
}

func (w *wakeQueueProvider) mainCalls() [][]providers.Message {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([][]providers.Message(nil), w.main...)
}

func reqHasDone(msgs []providers.Message, childID string) bool {
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Kind == "done" && b.Name == childID {
				return true
			}
		}
	}
	return false
}

// newParentAndRunningSub 造一对「父在跑 + 子在跑」的最小持久化现场（子 running 已落盘，父 WakeQueue 空）：
// 父在跑故子终态的 done 不会当场出队，留在 WakeQueue 供直接观察。
func newParentAndRunningSub(t *testing.T, dir string, e *Engine) (parentID, childID string) {
	t.Helper()
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: dir}})
	e.mu.Lock()
	defer e.mu.Unlock()
	e.threads[parent.ID].Status = domain.StatusRunning
	e.running[parent.ID] = true
	childID = e.nextThreadID()
	e.subThreads[childID] = &domain.SubThread{
		ID:             childID,
		ParentThreadID: parent.ID,
		BranchID:       e.threads[parent.ID].BranchID,
		Kind:           domain.KindWorker,
		Title:          "子",
		Status:         domain.StatusRunning,
		Messages:       []domain.Message{stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "dispatch", Text: "做事"}}})},
	}
	e.registerNewConvLocked(childID)
	e.threads[parent.ID].Children = append(e.threads[parent.ID].Children, childID)
	e.saveSubThreadLocked(e.subThreads[childID])
	e.saveThreadLocked(e.threads[parent.ID])
	return parent.ID, childID
}

// reopenFromDisk 模拟进程被换掉后重开：新建 Engine 重新打开同一状态库并 LoadThreads。
// 不关旧引擎的状态库：同目录共享句柄（bbolt 独占 flock，程序内引用计数共享），
// 读到的仍是已提交落盘的数据。
func reopenFromDisk(t *testing.T, dir string) *Engine {
	t.Helper()
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("重开 LoadThreads 失败: %v", err)
	}
	t.Cleanup(func() { _ = e2.CloseStateStore() })
	return e2
}

// 最小复现（P0）：子成功终态与父 done 入队必须同一次落盘。
// 直调 finishDecisionLocked 到终态落盘点（不等后续发事件/起父 turn），立即重开引擎：
// 修复前这里子已 succeeded 而父 WakeQueue 仍是空（旧代码的 done 是 finishDecisionLocked 返回后
// 单独一次 wakeParent 写盘的），那道缝隙被更新重启/硬崩插进去就永久丢掉 done、父再不被唤醒。
func TestSubTerminalAndParentWakeSameCommit(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	parentID, kid := newParentAndRunningSub(t, dir, e)

	// 锁外 trim 是终态临界区的前置（跟真路径一样），入队与子尾态在同一次 flush 里提交。
	wakeSummary := e.trimWakeSummary(kid, "子结果")
	e.mu.Lock()
	action, _, _, _, ws := e.finishDecisionLocked(kid, 1, false, false, false, false, false, 0, "子结果", wakeSummary)
	e.mu.Unlock()
	if action != "done" {
		t.Fatalf("子应成功收尾，实际动作 %q", action)
	}
	if ws.started {
		t.Fatal("父在跑，不应当场起父 turn")
	}

	e2 := reopenFromDisk(t, dir)
	sub, ok := e2.GetSubThreadMeta(kid)
	if !ok || sub.Status != domain.StatusSucceeded {
		t.Fatalf("重开后子应为 succeeded，实际 ok=%v status=%s", ok, sub.Status)
	}
	// 队列明细住 thread_big：读明细走 GetThread（按需载入 big），GetThreadMeta 只给计数。
	p, ok := e2.GetThread(parentID)
	if !ok {
		t.Fatal("重开后父 Thread 丢失")
	}
	if len(p.WakeQueue) != 1 || p.WakeQueue[0].Kind != "done" || p.WakeQueue[0].Name != kid {
		t.Fatalf("重开后父 WakeQueue 应含 1 条子 done 块（与子终态同一次落盘），实际 %+v", p.WakeQueue)
	}
	if !strings.Contains(p.WakeQueue[0].Text, "子结果") {
		t.Fatalf("done 块应带子回报全文，实际 %q", p.WakeQueue[0].Text)
	}
}

// 最小复现（P0）：失败终态同形——子 failed 尾态与父 done 入队必须同一次落盘。
// 置空事件总线让落盘后的第一个 Publish 处 panic，就地截断流程模拟「终态已提交、还没发事件也没唤醒父」
// 那一瞬进程被换掉（e 弃用，不再碰它的锁）；修复前旧代码只会提交子 failed，父队列在盘上是空的。
func TestSubFailTerminalAndParentWakeSameCommit(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	parentID, kid := newParentAndRunningSub(t, dir, e)
	e.bus = nil // 第一个 Publish 处 nil deref panic，截出「终态提交后、后续副作用前」的档
	func() {
		defer func() { _ = recover() }()
		e.finishFailWithSteer(kid, "", 1, "boom", "boom")
	}()

	e2 := reopenFromDisk(t, dir)
	sub, ok := e2.GetSubThreadMeta(kid)
	if !ok || sub.Status != domain.StatusFailed {
		t.Fatalf("重开后子应为 failed，实际 ok=%v status=%s", ok, sub.Status)
	}
	p, ok := e2.GetThread(parentID) // 队列明细住 thread_big：读明细走 GetThread，GetThreadMeta 只给计数
	if !ok {
		t.Fatal("重开后父 Thread 丢失")
	}
	if len(p.WakeQueue) != 1 || p.WakeQueue[0].Kind != "done" || p.WakeQueue[0].Name != kid {
		t.Fatalf("重开后父 WakeQueue 应含 1 条子失败 done 块（与子终态同一次落盘），实际 %+v", p.WakeQueue)
	}
	if !strings.Contains(p.WakeQueue[0].Text, "failed") || !strings.Contains(p.WakeQueue[0].Text, "boom") {
		t.Fatalf("done 块应标明 failed 且带错误正文，实际 %q", p.WakeQueue[0].Text)
	}
}

// 新不变量：父跑中两个子回调先后到达 → 父当前 turn 消息流不含 done（只进 WakeQueue）；
// 当前 turn 收尾后按入队顺序一条一个独立 turn 消费（第二个 turn 的请求里没有第三个 done）。
func TestWakeQueueFIFOOneTurnEach(t *testing.T) {
	prov := &wakeQueueProvider{gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	bus := events.NewEventBus()
	e := New(prov, bus, tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父跑中两子回调", []domain.Workspace{{Path: t.TempDir()}})
	sub := subscribeEvents(t, bus)
	if _, err := e.Prompt(context.Background(), parent.ID, "开始"); err != nil {
		t.Fatalf("首个 prompt 应受理: %v", err)
	}
	select {
	case <-prov.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("父首轮 Stream 未进入")
	}

	e.mu.Lock()
	kid1 := e.nextThreadID()
	kid2 := e.nextThreadID()
	e.subThreads[kid1] = &domain.SubThread{ID: kid1, ParentThreadID: parent.ID, Kind: domain.KindWorker, Title: "子一"}
	e.subThreads[kid2] = &domain.SubThread{ID: kid2, ParentThreadID: parent.ID, Kind: domain.KindWorker, Title: "子二"}
	e.threads[parent.ID].Children = append(e.threads[parent.ID].Children, kid1, kid2)
	e.mu.Unlock()

	e.wakeParent(kid1, true, "结果一")
	e.wakeParent(kid2, true, "结果二")

	blocked, _ := e.GetThread(parent.ID)
	if len(blocked.WakeQueue) != 2 || blocked.WakeQueue[0].Name != kid1 || blocked.WakeQueue[1].Name != kid2 {
		t.Fatalf("跑中两回调应按序入 WakeQueue，实际 %+v", blocked.WakeQueue)
	}
	for _, m := range blocked.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "done" {
				t.Fatalf("父当前 turn 消息流不得含 done，实际 %+v", blocked.Messages)
			}
		}
	}
	e.mu.Lock()
	pending := len(e.threads[parent.ID].PendingSteer)
	e.mu.Unlock()
	if pending != 0 {
		t.Fatalf("done 不得进 PendingSteer，实际 %d 条", pending)
	}

	close(prov.gate)

	started := map[string]bool{}
	count := 0
	drain := func() {
		for {
			select {
			case ev := <-sub:
				if ev.Type == events.EventTurnStarted {
					if !started[ev.TaskID] {
						started[ev.TaskID] = true
						count++
					}
				}
			default:
				return
			}
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	var final domain.Thread
	for {
		drain()
		final, _ = e.GetThread(parent.ID)
		if final.Status == domain.StatusSucceeded && len(final.WakeQueue) == 0 && count >= 3 {
			break
		}
		if time.Now().After(deadline) {
			calls := prov.mainCalls()
			t.Fatalf("队列消费超时：status=%s queued=%d started=%d mainCalls=%d", final.Status, len(final.WakeQueue), count, len(calls))
		}
		time.Sleep(20 * time.Millisecond)
	}
	drain()
	if count != 3 {
		t.Fatalf("应恰 3 个独立 turn（首轮 + 两条回调各一），实际 %d", count)
	}

	calls := prov.mainCalls()
	if len(calls) != 3 {
		t.Fatalf("主请求应恰 3 次，实际 %d 次", len(calls))
	}
	if !reqHasDone(calls[1], kid1) || reqHasDone(calls[1], kid2) {
		t.Fatalf("第二个 turn 应只带队首 kid1 的 done，实际 kid1=%v kid2=%v", reqHasDone(calls[1], kid1), reqHasDone(calls[1], kid2))
	}
	if !reqHasDone(calls[2], kid1) || !reqHasDone(calls[2], kid2) {
		t.Fatalf("第三个 turn 应带 kid2 的 done（历史含 kid1），实际 kid1=%v kid2=%v", reqHasDone(calls[2], kid1), reqHasDone(calls[2], kid2))
	}

	var doneOrder []string
	for _, m := range final.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "done" {
				if m.Role != "user" || len(m.Blocks) != 1 {
					t.Fatalf("done 应为单独一条 user 消息的单块，实际 %+v", m)
				}
				doneOrder = append(doneOrder, b.Name)
			}
		}
	}
	if len(doneOrder) != 2 || doneOrder[0] != kid1 || doneOrder[1] != kid2 {
		t.Fatalf("最终消息流 done 顺序应为入队序，实际 %v", doneOrder)
	}
}
