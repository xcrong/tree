package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// 新 Engine 裸建：storeDir 为空时落盘 no-op，照常跑。
func TestNoStoreDirIsNoop(t *testing.T) {
	e := New(nil, transport.NewEventBus(), tools.NewRegistry())
	b := e.CreateBranch(context.Background(), "main", nil)
	if b.ID != "br_1" {
		t.Fatalf("首分支应为 br_1，实际 %s", b.ID)
	}
	if err := e.Sync(); err != nil {
		t.Fatalf("无 storeDir 的 Sync 应为 nil: %v", err)
	}
	if err := e.LoadBranches(true); err != nil {
		t.Fatalf("无 storeDir 的 Load 应为 nil: %v", err)
	}
}

// Create→Sync→新 Engine→Load：分支全在，idSeq 不回绕，running 按 pending 恢复。
func TestPersistRoundTripAndIDSeq(t *testing.T) {
	dir := t.TempDir()
	e1 := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	m := e1.CreateBranch(context.Background(), "main", []session.Workspace{{Path: dir}})
	c, _, err := e1.Spawn(context.Background(), m.ID, "子", "做点事", session.KindWorker)
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	// 子自动启动并唤醒父：等两侧终态落定后再 Revert，避免与父新 turn 竞态。
	// waitStatus 只看 Status，runLoop 的 running/分支锁在 return/defer 才清，
	// 故 Revert 须重试至锁释放（跑中禁 Revert 与 Prompt 同口径）。
	waitStatus(t, e1, c.ID, session.StatusSucceeded, 10*time.Second)
	waitStatus(t, e1, m.ID, session.StatusSucceeded, 10*time.Second)
	dead := time.Now().Add(10 * time.Second)
	for {
		if err := e1.Revert(m.ID, 0); err == nil {
			break
		} else if time.Now().After(dead) {
			t.Fatalf("revert 失败: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	e1.setStatus(m.ID, session.StatusRunning) // 模拟崩溃前跑中
	if err := e1.Sync(); err != nil {
		t.Fatalf("Sync 失败: %v", err)
	}
	for _, id := range []string{"br_1.jsonl", "br_2.jsonl"} {
		if _, err := os.Stat(filepath.Join(dir, id)); err != nil {
			t.Fatalf("%s 应已落盘: %v", id, err)
		}
	}

	e2 := New(nil, transport.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadBranches(true); err != nil {
		t.Fatalf("LoadBranches 失败: %v", err)
	}
	all := e2.ListBranches(true)
	if len(all) != 2 || all[0].ID != "br_1" || all[1].ID != "br_2" {
		t.Fatalf("恢复数量/排序错误: %+v", all)
	}
	if all[0].Status != session.StatusPending {
		t.Fatalf("running 重启后应按 pending 恢复，实际 %s", all[0].Status)
	}
	if _, ok := e2.GetBranch(c.ID); !ok {
		t.Fatalf("GetBranch(%s) 应命中（复用现有接口恢复）", c.ID)
	}
	// 关键：新分支 ID 递增，不回绕到 br_1。
	next := e2.CreateBranch(context.Background(), "再来", nil)
	if next.ID != "br_3" {
		t.Fatalf("恢复后新分支应为 br_3，实际 %s", next.ID)
	}
	// 坏行不崩恢复（整行损坏的文件整文件跳过）。
	if err := os.WriteFile(filepath.Join(dir, "bad.jsonl"), []byte("{boom\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e3 := New(nil, transport.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(dir)
	if err := e3.LoadBranches(true); err != nil {
		t.Fatalf("坏文件不应崩恢复: %v", err)
	}
	if got := len(e3.ListBranches(true)); got != 3 { // br_1,br_2 + 上面新建的 br_3
		t.Fatalf("坏文件应跳过，分支数应为 3，实际 %d", got)
	}
}
