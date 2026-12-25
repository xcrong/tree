package engine

import (
	"context"
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// AttachThread 跨 Branch 改挂：旧 Branch 的 ThreadIDs 必须同步摘除，内存与盘上口径一致。
func TestAttachThreadMovesBetweenBranches(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	b1, err := e.CreateBranch(ctx, "b1", nil)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := e.CreateBranch(ctx, "b2", nil)
	if err != nil {
		t.Fatal(err)
	}
	th := e.CreateThread(ctx, "t", nil)
	if err := e.AttachThread(b1.ID, th.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.AttachThread(b2.ID, th.ID); err != nil {
		t.Fatal(err)
	}
	got1, _ := e.GetBranch(b1.ID)
	got2, _ := e.GetBranch(b2.ID)
	if len(got1.ThreadIDs) != 0 {
		t.Fatalf("旧 Branch 仍残留已迁走的 Thread: %v", got1.ThreadIDs)
	}
	if len(got2.ThreadIDs) != 1 || got2.ThreadIDs[0] != th.ID {
		t.Fatalf("新 Branch 未挂上 Thread: %v", got2.ThreadIDs)
	}
	brs, err := e.StateStore().LoadBranches(nil, nil)
	if err != nil || len(brs) != 2 {
		t.Fatalf("Branch 状态库记录不全: %+v err=%v", brs, err)
	}
	for _, b := range brs {
		if b.ID == b1.ID && len(b.ThreadIDs) != 0 {
			t.Fatalf("旧 Branch 盘上仍残留已迁走的 Thread: %v", b.ThreadIDs)
		}
		if b.ID == b2.ID && (len(b.ThreadIDs) != 1 || b.ThreadIDs[0] != th.ID) {
			t.Fatalf("新 Branch 盘上未挂上 Thread: %v", b.ThreadIDs)
		}
	}
}

// 即使盘上旧 Branch 残留已迁走的 ThreadID（历史脏数据/并发写窗口），
// LoadThreads 恢复时也须按 Thread.BranchID 归属剪枝，不能重启后永久残留。
func TestLoadBranchesPrunesMovedThreadByOwner(t *testing.T) {
	dir := t.TempDir()
	bus := events.NewEventBus()
	e := New(&stubText{text: "ok"}, bus, tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	b1, _ := e.CreateBranch(ctx, "b1", nil)
	b2, _ := e.CreateBranch(ctx, "b2", nil)
	th := e.CreateThread(ctx, "t", nil)
	if err := e.AttachThread(b1.ID, th.ID); err != nil {
		t.Fatal(err)
	}
	// 手工制造历史脏盘数据：旧 Branch 行仍列着已迁走的 Thread（Thread 本体已归属 b2）。
	stale := domain.Branch{ID: b1.ID, Title: b1.Title, ThreadIDs: []string{th.ID}, Workspaces: b1.Workspaces}
	if err := e.StateStore().Apply(domain.StateDelta{Branches: []domain.Branch{stale}}); err != nil {
		t.Fatal(err)
	}
	if err := e.AttachThread(b2.ID, th.ID); err != nil {
		t.Fatal(err)
	}
	// 再写一次脏盘，模拟旧 Branch 残留边在重启前仍在盘上。
	if err := e.StateStore().Apply(domain.StateDelta{Branches: []domain.Branch{stale}}); err != nil {
		t.Fatal(err)
	}

	e2 := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatal(err)
	}
	got1, _ := e2.GetBranch(b1.ID)
	got2, _ := e2.GetBranch(b2.ID)
	if len(got1.ThreadIDs) != 0 {
		t.Fatalf("重启后旧 Branch 仍残留已迁走的 Thread: %v", got1.ThreadIDs)
	}
	if len(got2.ThreadIDs) != 1 || got2.ThreadIDs[0] != th.ID {
		t.Fatalf("重启后新 Branch 未挂上 Thread: %v", got2.ThreadIDs)
	}
}
