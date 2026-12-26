package engine

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// 轻头 save 不得重写 thread_big：status/rev/unread 这类小改动曾无条件标 dirtyBig，
// 每次 save 都要重 marshal 整块 Summary/Diff/Draft（大 Summary、大 Diff、大 Draft TipTap JSON）。
// 锁两层：脏集合里不标 big + 盘上 thread_big 原始行一字未变；同时大字段真变仍要落盘。
func TestLightSaveDoesNotRewriteThreadBig(t *testing.T) {
	dir := t.TempDir()
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "主", []domain.Workspace{{Path: dir}})
	if err := e1.SetDraft(th.ID, `{"type":"doc","content":[]}`); err != nil {
		t.Fatalf("建草稿失败: %v", err)
	}
	if err := e1.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	rawBefore := rawThreadBigRow(t, dir, th.ID)
	if len(rawBefore) == 0 {
		t.Fatal("SetDraft 后 thread_big 行应已落盘")
	}

	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	// 先按需载入大字段（GetThread→ensureMsgsLocked→ensureBigLocked）：此后 bigLoaded 为真，
	// 正是老代码把每次轻头 save 都标成大字段脏的状态。
	if _, ok := e2.GetThread(th.ID); !ok {
		t.Fatal("GetThread 未命中")
	}
	e2.mu.Lock()
	bigLoaded := e2.bigLoaded[th.ID]
	// 只标脏不 flush，直接看脏集合里有没有 big（轻头落盘本身仍是必须的）。
	if err := e2.persistThreadLocked(e2.threads[th.ID]); err != nil {
		e2.mu.Unlock()
		t.Fatalf("persistThreadLocked 失败: %v", err)
	}
	dirtyBig := len(e2.dirtyBig)
	dirtyHead := len(e2.dirtyThreads)
	e2.mu.Unlock()
	if !bigLoaded {
		t.Fatal("GetThread 后 bigLoaded 应为真（否则本用例测不到已载入路径）")
	}
	if dirtyBig != 0 {
		t.Fatalf("轻头 save 不得标 thread_big 脏，实际 dirtyBig=%d", dirtyBig)
	}
	if dirtyHead == 0 {
		t.Fatal("轻头 save 仍须标轻头脏")
	}

	// 真实轻头变异点：setStatus 只 bump rev + 落盘轻头。
	e2.setStatus(th.ID, domain.StatusSucceeded)
	stored, _, err := e2.StateStore().LoadAllMeta()
	if err != nil {
		t.Fatalf("读轻头行失败: %v", err)
	}
	found := false
	for _, st := range stored {
		if st.ID == th.ID {
			found = st.Status == domain.StatusSucceeded
		}
	}
	if !found {
		t.Fatal("轻头行应已带新状态落盘")
	}
	if err := e2.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	if got := rawThreadBigRow(t, dir, th.ID); !bytes.Equal(got, rawBefore) {
		t.Fatalf("纯轻头 save 改写了 thread_big 行：前 %s 后 %s", rawBefore, got)
	}

	// 大字段真变（SetDraft）仍必须落盘回 thread_big。
	e3 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(dir)
	if err := e3.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	const draft2 = `{"type":"doc","content":[{"type":"paragraph"}]}`
	if err := e3.SetDraft(th.ID, draft2); err != nil {
		t.Fatalf("SetDraft 失败: %v", err)
	}
	big, err := e3.StateStore().LoadBig(th.ID)
	if err != nil {
		t.Fatalf("读 thread_big 失败: %v", err)
	}
	if big.Draft != draft2 {
		t.Fatalf("大字段真变时应写回 thread_big，实际草稿 %q", big.Draft)
	}
}

// 队列明细（WakeQueue/BgJobs/PendingSteer）住 thread_big：启动只读轻头（计数 + nil 数组），
// 取计数不为计数载入 big，写明细前先 ensureBig，增删后计数与明细一起落盘（重启仍一致）。
func TestQueueDetailsLiveInThreadBigAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "父", []domain.Workspace{{Path: dir}})
	blk := domain.Block{Kind: "done", Name: "th_9", Args: "spawn", Text: "子回报"}
	if !e1.enqueueWakeMode(th.ID, blk, false) {
		t.Fatal("入队失败")
	}
	if err := e1.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	if raw := rawThreadBigRow(t, dir, th.ID); !bytes.Contains(raw, []byte("子回报")) {
		t.Fatalf("队列明细应随 thread_big 落盘，实际行 %s", raw)
	}

	bus2 := events.NewEventBus()
	e2 := New(nil, bus2, tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("重开 LoadThreads 失败: %v", err)
	}
	m, ok := e2.GetThreadMeta(th.ID)
	if !ok {
		t.Fatal("重开后父 Thread 丢失")
	}
	if m.WakeQueue != nil || m.BgJobs != nil || m.PendingSteer != nil {
		t.Fatalf("未载入线程的队列数组应为 nil，实际 %+v / %+v / %+v", m.WakeQueue, m.BgJobs, m.PendingSteer)
	}
	if m.WakeQueueCount != 1 || m.RunningBgJobs != 0 || m.PendingSteerCount != 0 {
		t.Fatalf("计数应来自轻头（1/0/0），实际 %d/%d/%d", m.WakeQueueCount, m.RunningBgJobs, m.PendingSteerCount)
	}
	e2.mu.Lock()
	loadedAtStart := e2.bigLoaded[th.ID]
	e2.mu.Unlock()
	if loadedAtStart {
		t.Fatal("LoadThreads 不得把 thread_big 载入内存")
	}

	// inflight_changed 载荷取自计数，且绝不为取计数把 big 载入。
	ch := subscribeEvents(t, bus2)
	e2.mu.Lock()
	e2.inflightChangedLocked(th.ID)
	e2.mu.Unlock()
	select {
	case ev := <-ch:
		if ev.Type != events.EventThreadInflight {
			t.Fatalf("事件类型应为 inflight_changed，实际 %s", ev.Type)
		}
		payload, _ := ev.Payload.(map[string]any)
		if payload["wakeQueueCount"] != 1 || payload["runningBgJobs"] != 0 || payload["pendingSteerCount"] != 0 {
			t.Fatalf("inflight 载荷计数应为 1/0/0，实际 %+v", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 thread.inflight_changed")
	}
	e2.mu.Lock()
	loadedAfterCounts := e2.bigLoaded[th.ID]
	e2.mu.Unlock()
	if loadedAfterCounts {
		t.Fatal("取在途计数不得载入 thread_big")
	}

	// 明细写入前必须 ensureBig：载入后数组原样回来（来自盘上 thread_big）。
	e2.mu.Lock()
	okBig := e2.ensureBigLocked(th.ID)
	queued := append([]domain.Block(nil), e2.threads[th.ID].WakeQueue...)
	e2.mu.Unlock()
	if !okBig || len(queued) != 1 || queued[0].Name != "th_9" || !strings.Contains(queued[0].Text, "子回报") {
		t.Fatalf("ensureBig 后应载入盘上的 1 条 done 块，实际 %+v", queued)
	}

	// 再入一条：计数与明细一起落盘，重启后仍一致且保序。
	if !e2.enqueueWakeMode(th.ID, domain.Block{Kind: "done", Name: "th_10", Args: "spawn", Text: "第二回报"}, false) {
		t.Fatal("第二次入队失败")
	}
	if err := e2.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	e3 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(dir)
	if err := e3.LoadThreads(true); err != nil {
		t.Fatalf("再重开 LoadThreads 失败: %v", err)
	}
	m3, ok := e3.GetThreadMeta(th.ID)
	if !ok || m3.WakeQueueCount != 2 {
		t.Fatalf("重启后计数应为 2，实际 ok=%v count=%d", ok, m3.WakeQueueCount)
	}
	full, ok := e3.GetThread(th.ID)
	if !ok || len(full.WakeQueue) != 2 || full.WakeQueue[0].Name != "th_9" || full.WakeQueue[1].Name != "th_10" {
		t.Fatalf("重启后队列明细应为 2 条且保序，实际 %+v", full.WakeQueue)
	}
}

// 归档清空队列后计数必须归零并落盘：明细住 thread_big，清空了不标脏会被下次载入复活。
func TestArchiveClearsQueueDetailsAndCounts(t *testing.T) {
	dir := t.TempDir()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "归档", []domain.Workspace{{Path: dir}})
	if !e.enqueueWakeMode(th.ID, domain.Block{Kind: "done", Name: "th_9", Text: "排队回调"}, false) {
		t.Fatal("入队失败")
	}
	// 待注入 steer 与后台登记各放一条（真实路径要跑中 turn / 起后台进程），
	// 按同一内存模型写入后走 saveThreadLocked 落盘（计数由 flush 的同步补齐并标 big 脏）。
	e.mu.Lock()
	tt := e.threads[th.ID]
	tt.PendingSteer = append(tt.PendingSteer, domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "待注入"}}})
	tt.BgJobs = append(tt.BgJobs, domain.BackgroundJob{
		ID: "bg_1", ToolCallID: "c1", Cmd: "echo hi", Status: domain.BgJobStatusRunning,
		StartedAt: time.Now().UTC(), TimeoutSec: 60,
	})
	e.saveThreadLocked(tt)
	e.mu.Unlock()

	m, _ := e.GetThreadMeta(th.ID)
	if m.WakeQueueCount != 1 || m.RunningBgJobs != 1 || m.PendingSteerCount != 1 {
		t.Fatalf("归档前计数应为 1/1/1，实际 %d/%d/%d", m.WakeQueueCount, m.RunningBgJobs, m.PendingSteerCount)
	}
	if err := e.ArchiveThread(th.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	m2, _ := e.GetThreadMeta(th.ID)
	if m2.WakeQueueCount != 0 || m2.RunningBgJobs != 0 || m2.PendingSteerCount != 0 {
		t.Fatalf("归档后计数应归零，实际 %d/%d/%d", m2.WakeQueueCount, m2.RunningBgJobs, m2.PendingSteerCount)
	}
	big, err := e.StateStore().LoadBig(th.ID)
	if err != nil {
		t.Fatalf("读 thread_big 失败: %v", err)
	}
	if len(big.WakeQueue) != 0 || len(big.BgJobs) != 0 || len(big.PendingSteer) != 0 {
		t.Fatalf("归档后 thread_big 的队列明细应已清空，实际 %+v", big)
	}

	// 重启后仍是清零态（不是只在内存里清了）。
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("重开 LoadThreads 失败: %v", err)
	}
	m3, ok := e2.GetThreadMeta(th.ID)
	if !ok || m3.WakeQueueCount != 0 || m3.RunningBgJobs != 0 || m3.PendingSteerCount != 0 {
		t.Fatalf("重启后计数应仍为 0，实际 ok=%v %d/%d/%d", ok, m3.WakeQueueCount, m3.RunningBgJobs, m3.PendingSteerCount)
	}
	if full, ok := e2.GetThread(th.ID); !ok || len(full.WakeQueue)+len(full.BgJobs)+len(full.PendingSteer) != 0 {
		t.Fatalf("重启后队列明细应为空，实际 %+v", full)
	}
}
