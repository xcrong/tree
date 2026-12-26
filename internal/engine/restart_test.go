package engine

import (
	"context"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// SuspendAll 超时兜底（无视 ctx 的残留 running 会话）必须与 finishPausedLocked 同口径：
// bumpRev + 同一次落盘 + 解锁后发 thread.interrupted。绕过它盘上 rev 不动、客户端 revVerdict
// 以为本地已最新而收敛不上，SSE 订阅者也收不到状态变化（审计 P1）。
// 同时守住 W12 守卫：用户手动暂停请求字段（paused）超时强标后照旧保留，系统暂停请求字段清掉。
func TestSuspendAllTimeoutBumpsRevAndPublishes(t *testing.T) {
	old := suspendDrainTimeout
	suspendDrainTimeout = 50 * time.Millisecond
	t.Cleanup(func() { suspendDrainTimeout = old })

	dir := t.TempDir()
	bus := events.NewEventBus()
	e := New(&stubText{text: "x"}, bus, tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "超时兜底", []domain.Workspace{{Path: dir}})
	child := createIdleSubThread(t, e, th, "超时子单")
	// 模拟无视 ctx 的残留：running 且在 e.running 在册，没有真 loop 会退出边界。
	markCrashedRunning(t, e, th.ID)
	markCrashedRunning(t, e, child.ID)
	// 父挂用户手动暂停请求（PauseRequested=paused）：超时强标不得清掉它（W12 守卫）。
	if err := e.PauseThread(th.ID); err != nil {
		t.Fatalf("PauseThread 失败: %v", err)
	}
	beforeTh, _ := e.GetThread(th.ID)
	beforeSub, _ := e.GetSubThread(child.ID)
	evCh := subscribeEvents(t, bus)

	e.SuspendAll()

	gotTh, _ := e.GetThread(th.ID)
	gotSub, _ := e.GetSubThread(child.ID)
	if gotTh.Status != domain.StatusSuspended || gotSub.Status != domain.StatusSuspended {
		t.Fatalf("超时兜底应强标 suspended，实际 thread=%s sub=%s", gotTh.Status, gotSub.Status)
	}
	if gotTh.Rev != beforeTh.Rev+1 {
		t.Fatalf("Thread 超时兜底应 bumpRev：%d → %d", beforeTh.Rev, gotTh.Rev)
	}
	if gotSub.Rev != beforeSub.Rev+1 {
		t.Fatalf("SubThread 超时兜底应 bumpRev：%d → %d", beforeSub.Rev, gotSub.Rev)
	}
	if gotTh.PauseRequested != domain.StatusPaused {
		t.Fatalf("W12 守卫回归：用户暂停请求字段不得被清，实际 %q", gotTh.PauseRequested)
	}
	if gotSub.PauseRequested != "" {
		t.Fatalf("系统暂停请求字段不得残留，实际 %q", gotSub.PauseRequested)
	}

	// 事件口径：Thread 与 SubThread 各收一条 thread.interrupted/suspended，Rev/BaseRev 与 bump 一致。
	wantEvents := map[string]events.Event{
		th.ID:    {Type: events.EventThreadInterrupted, ThreadID: th.ID, Payload: string(domain.StatusSuspended), Rev: gotTh.Rev, BaseRev: beforeTh.Rev},
		child.ID: {Type: events.EventThreadInterrupted, ThreadID: child.ID, Payload: string(domain.StatusSuspended), Rev: gotSub.Rev, BaseRev: beforeSub.Rev},
	}
	for len(wantEvents) > 0 {
		select {
		case ev := <-evCh:
			if ev.Type != events.EventThreadInterrupted {
				t.Fatalf("超时兜底不得发其它事件: %s", ev.Type)
			}
			want, ok := wantEvents[ev.ThreadID]
			if !ok {
				t.Fatalf("收到意外的 thread.interrupted: %+v", ev)
			}
			if ev.Payload != want.Payload || ev.Rev != want.Rev || ev.BaseRev != want.BaseRev {
				t.Fatalf("事件口径不符 %s：payload=%v rev=%d base=%d，期望 payload=%v rev=%d base=%d",
					ev.ThreadID, ev.Payload, ev.Rev, ev.BaseRev, want.Payload, want.Rev, want.BaseRev)
			}
			delete(wantEvents, ev.ThreadID)
		case <-time.After(2 * time.Second):
			t.Fatalf("未收到 thread.interrupted/suspended，剩余 %v", wantEvents)
		}
	}

	// 落盘已含 bump：重开状态库后 Status/Rev 与内存一致。
	e2 := New(&stubText{text: "x"}, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	reTh, _ := e2.GetThread(th.ID)
	reSub, _ := e2.GetSubThread(child.ID)
	if reTh.Status != gotTh.Status || reTh.Rev != gotTh.Rev {
		t.Fatalf("盘上 Thread 与内存不一致：status=%s rev=%d，期望 status=%s rev=%d",
			reTh.Status, reTh.Rev, gotTh.Status, gotTh.Rev)
	}
	if reSub.Status != gotSub.Status || reSub.Rev != gotSub.Rev {
		t.Fatalf("盘上 SubThread 与内存不一致：status=%s rev=%d，期望 status=%s rev=%d",
			reSub.Status, reSub.Rev, gotSub.Status, gotSub.Rev)
	}
	if reTh.PauseRequested != domain.StatusPaused {
		t.Fatalf("盘上应保留用户暂停请求字段，实际 %q", reTh.PauseRequested)
	}
}

// 用户暂停意图的持久真相是落盘字段 PauseRequested=paused，内存 pauseReq 只是快路径。
// 崩溃重启后半途恢复（或内存登记缺失）时 SuspendAll 不得只认内存表而用系统暂停覆盖用户的
// paused 请求：超时兜底后字段仍是 paused，换新进程 ResumeInterrupted 落 paused、零 provider 调用。
func TestSuspendAllRespectsPersistedUserPauseWithoutMemorizedRequest(t *testing.T) {
	old := suspendDrainTimeout
	suspendDrainTimeout = 50 * time.Millisecond
	t.Cleanup(func() { suspendDrainTimeout = old })

	dir := t.TempDir()
	e := New(&restartCountStub{text: "不该跑"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	th := e.CreateThread(context.Background(), "落盘暂停请求", []domain.Workspace{{Path: dir}})
	// 模拟盘上已有用户暂停请求（PauseThread 受理后崩溃），但当前内存 pauseReq 无登记、盘上状态仍 running。
	e.mu.Lock()
	cur := e.threads[th.ID]
	cur.Status = domain.StatusRunning
	cur.PauseRequested = domain.StatusPaused
	cur.Messages = []domain.Message{stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "做活"}}})}
	e.running[th.ID] = true
	e.saveThreadLocked(cur)
	e.mu.Unlock()

	e.SuspendAll()

	got, _ := e.GetThread(th.ID)
	if got.PauseRequested != domain.StatusPaused {
		t.Fatalf("SuspendAll 不得用系统暂停覆盖用户落盘暂停请求：PauseRequested=%q", got.PauseRequested)
	}

	stub := &restartCountStub{text: "不该跑"}
	e2 := New(stub, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	e2.ensureTestSnapshotBinding()
	e2.ResumeInterrupted()
	after, _ := e2.GetThread(th.ID)
	if after.Status != domain.StatusPaused {
		t.Fatalf("重启恢复应尊重用户暂停落 paused，实际 %s（PauseRequested=%q）", after.Status, after.PauseRequested)
	}
	if stub.calls.Load() != 0 {
		t.Fatalf("用户暂停不得自动续跑 provider，实际调用 %d 次", stub.calls.Load())
	}
}
