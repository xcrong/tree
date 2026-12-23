package engine

import (
	"context"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// branchThreadCreator 是 HTTP 建 Thread 期望的「先挂 Branch 再发 thread.created」能力。
// 修复前 Engine 未实现，测试走旧两步路径锁定缺陷；修复后走这一步到位路径。
type branchThreadCreator interface {
	CreateBranchThread(branchID, title string, ws []domain.Workspace, providerID, model, thinkingEffort string) (domain.Thread, error)
}

// thread.created 事件发出时 Thread 已挂到 Branch：首快照与随后全量一致（对齐 ForkThread 样板）。
func TestCreateThreadEventHasBranchAfterAttach(t *testing.T) {
	dir := t.TempDir()
	bus := events.NewEventBus()
	e := New(&stubText{text: "ok"}, bus, tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	br, err := e.CreateBranch(ctx, "b", nil)
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	sub, _ := bus.SubscribeSince(bus.Head())
	var th domain.Thread
	if creator, ok := any(e).(branchThreadCreator); ok {
		th, err = creator.CreateBranchThread(br.ID, "t", nil, "", "", "")
		if err != nil {
			t.Fatalf("CreateBranchThread 失败: %v", err)
		}
	} else {
		th = e.CreateThreadWithProviderEffort(ctx, "t", nil, "", "", "")
		if err := e.AttachThread(br.ID, th.ID); err != nil {
			t.Fatalf("AttachThread 失败: %v", err)
		}
	}
	ev, gap, ok := sub.Next(ctxTimeout(t, 2*time.Second))
	if !ok || gap || ev.Type != events.EventThreadCreated || ev.ThreadID != th.ID {
		t.Fatalf("首条 thread.created 不对: ev=%+v gap=%v ok=%v", ev, gap, ok)
	}
	if ev.BranchID != br.ID {
		t.Fatalf("thread.created 的 BranchID 应=%q，实际=%q（首快照会无 Branch）", br.ID, ev.BranchID)
	}
	gotBr, ok := e.GetBranch(br.ID)
	if !ok || len(gotBr.ThreadIDs) != 1 || gotBr.ThreadIDs[0] != th.ID {
		t.Fatalf("Branch.ThreadIDs 未含新 Thread: %+v", gotBr)
	}
	gotTh, ok := e.GetThread(th.ID)
	if !ok || gotTh.BranchID != br.ID {
		t.Fatalf("Thread.BranchID 应=%q，实际=%+v", br.ID, gotTh)
	}
}
