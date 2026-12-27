package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
	"go.etcd.io/bbolt"
)

// TestArchiveOwnershipPersistsAcrossRestart 归档归属随轻头落盘：子单独归档后父级联归档再取消归档，
// 重启后子仍 archived、父按 PreArchiveStatus 还原，归属不丢。
func TestArchiveOwnershipPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	parent := e1.CreateThread(context.Background(), "父", []domain.Workspace{{Path: dir}})
	const childID = "th_child"
	e1.mu.Lock()
	e1.threads[parent.ID].Status = domain.StatusSucceeded
	e1.subThreads[childID] = &domain.SubThread{
		ID: childID, ParentThreadID: parent.ID, BranchID: parent.BranchID,
		Kind: domain.KindWorker, Title: "子", Status: domain.StatusFailed,
	}
	e1.threads[parent.ID].Children = append(e1.threads[parent.ID].Children, childID)
	e1.saveSubThreadLocked(e1.subThreads[childID])
	e1.saveThreadLocked(e1.threads[parent.ID])
	e1.mu.Unlock()

	if err := e1.ArchiveSubThread(childID, true); err != nil {
		t.Fatalf("单独归档子失败: %v", err)
	}
	if err := e1.ArchiveThread(parent.ID, true); err != nil {
		t.Fatalf("归档父失败: %v", err)
	}
	if err := e1.ArchiveThread(parent.ID, false); err != nil {
		t.Fatalf("取消归档父失败: %v", err)
	}
	if err := e1.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}

	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("重开 LoadThreads 失败: %v", err)
	}
	gotParent, ok := e2.GetThread(parent.ID)
	if !ok || gotParent.Status != domain.StatusSucceeded || gotParent.ArchiveID != "" {
		t.Fatalf("重启后父应还原 succeeded 且归属已清空，实际 ok=%v status=%s archiveID=%q", ok, gotParent.Status, gotParent.ArchiveID)
	}
	gotChild, ok := e2.GetSubThread(childID)
	if !ok || gotChild.Status != domain.StatusArchived || gotChild.ArchiveID != childID {
		t.Fatalf("重启后子应保持 archived 且归属=%q，实际 ok=%v status=%s archiveID=%q", childID, ok, gotChild.Status, gotChild.ArchiveID)
	}
	// 单独取消子归档仍按自己的归属解封。
	if err := e2.ArchiveSubThread(childID, false); err != nil {
		t.Fatalf("单独取消子归档失败: %v", err)
	}
	if gotChild, _ := e2.GetSubThread(childID); gotChild.Status != domain.StatusFailed {
		t.Fatalf("单独取消子归档应还原 failed，实际 %s", gotChild.Status)
	}
}

// TestArchiveOwnershipLegacyEmptyStamp 旧盘兼容：旧库归档行无 ArchiveID（空归属），
// 解封空归属根时按空==空一并解封旧盘同批归档的后代；解封非空归属根时不误伤空归属后代。
func TestArchiveOwnershipLegacyEmptyStamp(t *testing.T) {
	dir := t.TempDir()
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	parent := e1.CreateThread(context.Background(), "旧盘父", []domain.Workspace{{Path: dir}})
	const childID = "th_legacy_child"
	e1.mu.Lock()
	e1.threads[parent.ID].Status = domain.StatusSucceeded
	e1.subThreads[childID] = &domain.SubThread{
		ID: childID, ParentThreadID: parent.ID, BranchID: parent.BranchID,
		Kind: domain.KindWorker, Title: "旧盘子", Status: domain.StatusFailed,
	}
	e1.threads[parent.ID].Children = append(e1.threads[parent.ID].Children, childID)
	// 模拟旧盘：归档态但无 ArchiveID。
	e1.threads[parent.ID].Status = domain.StatusArchived
	e1.threads[parent.ID].PreArchiveStatus = domain.StatusSucceeded
	e1.threads[parent.ID].ArchiveID = ""
	e1.subThreads[childID].Status = domain.StatusArchived
	e1.subThreads[childID].PreArchiveStatus = domain.StatusFailed
	e1.subThreads[childID].ArchiveID = ""
	e1.saveSubThreadLocked(e1.subThreads[childID])
	e1.saveThreadLocked(e1.threads[parent.ID])
	e1.mu.Unlock()
	if err := e1.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}

	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("重开 LoadThreads 失败: %v", err)
	}
	if err := e2.ArchiveThread(parent.ID, false); err != nil {
		t.Fatalf("旧盘取消归档失败: %v", err)
	}
	if got, _ := e2.GetThread(parent.ID); got.Status != domain.StatusSucceeded {
		t.Fatalf("旧盘父应还原 succeeded，实际 %s", got.Status)
	}
	if got, _ := e2.GetSubThread(childID); got.Status != domain.StatusFailed {
		t.Fatalf("旧盘空归属后代应随父一起解封，实际 %s", got.Status)
	}

	// 混合场景：旧盘已单独归档的子（空归属）+ 新代码归档父（非空归属）→ 取消父不得误伤子。
	if err := e2.ArchiveSubThread(childID, true); err != nil {
		t.Fatalf("单独归档旧盘子失败: %v", err)
	}
	if err := e2.ArchiveThread(parent.ID, true); err != nil {
		t.Fatalf("归档父失败: %v", err)
	}
	if err := e2.ArchiveThread(parent.ID, false); err != nil {
		t.Fatalf("取消父归档失败: %v", err)
	}
	if got, _ := e2.GetThread(parent.ID); got.Status != domain.StatusSucceeded {
		t.Fatalf("父应还原 succeeded，实际 %s", got.Status)
	}
	if got, _ := e2.GetSubThread(childID); got.Status != domain.StatusArchived {
		t.Fatalf("新归属父解封不得误伤空归属子，实际 %s", got.Status)
	}
}

// putRawThreadHeadRow 修改 tree.db 里 threads 桶该行的派生计数字段（造盘上计数≠明细用）。
func putRawThreadHeadRow(t *testing.T, dir, id string, counts map[string]int) {
	t.Helper()
	db, err := bbolt.Open(filepath.Join(dir, "tree.db"), 0o600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	defer db.Close()
	if err := db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte("threads"))
		raw := b.Get([]byte(id))
		if raw == nil {
			t.Fatalf("轻头行 %s 不存在", id)
		}
		var row map[string]any
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatalf("轻头行解码失败: %v", err)
		}
		for k, v := range counts {
			row[k] = v
		}
		next, err := json.Marshal(row)
		if err != nil {
			return err
		}
		return b.Put([]byte(id), next)
	}); err != nil {
		t.Fatalf("写轻头原始行失败: %v", err)
	}
}

// readThreadHeadCounts 读盘上轻头行的计数字段，用于核对自愈落盘。
func readThreadHeadCounts(t *testing.T, dir, id string) map[string]float64 {
	t.Helper()
	db, err := bbolt.Open(filepath.Join(dir, "tree.db"), 0o600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("打开状态库失败: %v", err)
	}
	defer db.Close()
	out := map[string]float64{}
	if err := db.View(func(tx *bbolt.Tx) error {
		raw := tx.Bucket([]byte("threads")).Get([]byte(id))
		if raw == nil {
			t.Fatalf("轻头行 %s 不存在", id)
		}
		var row map[string]any
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatalf("轻头行解码失败: %v", err)
		}
		for _, k := range []string{"WakeQueueCount", "RunningBgJobs", "PendingSteerCount", "MessageCount"} {
			if v, ok := row[k].(float64); ok {
				out[k] = v
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("读轻头原始行失败: %v", err)
	}
	return out
}

// TestDerivedCountsSelfHealOnRead 读侧自愈：盘上轻头派生计数与明细不符时，
// 首次载入明细（GetThread→ensureBigLocked/ensureMsgsLocked）即按明细重算并落盘，
// 且 LoadThreads 本身不得提前载入 thread_big。
func TestDerivedCountsSelfHealOnRead(t *testing.T) {
	dir := t.TempDir()
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "自愈", []domain.Workspace{{Path: dir}})
	if !e1.enqueueWakeMode(th.ID, domain.Block{Kind: "done", Name: "th_9", Text: "排队回调"}, false) {
		t.Fatal("入队失败")
	}
	e1.mu.Lock()
	tt := e1.threads[th.ID]
	tt.PendingSteer = append(tt.PendingSteer, domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "待注入"}}})
	tt.BgJobs = append(tt.BgJobs, domain.BackgroundJob{
		ID: "bg_1", ToolCallID: "c1", Cmd: "echo hi", Status: domain.BgJobStatusRunning,
		StartedAt: time.Now().UTC(), TimeoutSec: 60,
	})
	tt.Messages = []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "一"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "二"}}},
	}
	e1.saveThreadLocked(tt)
	e1.mu.Unlock()
	if err := e1.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}

	// 造盘上计数≠明细：三个队列计数抬高、MessageCount 压低。
	putRawThreadHeadRow(t, dir, th.ID, map[string]int{
		"WakeQueueCount": 7, "RunningBgJobs": 3, "PendingSteerCount": 5, "MessageCount": 0,
	})

	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("重开 LoadThreads 失败: %v", err)
	}
	e2.mu.Lock()
	bigLoadedAfterLoad := e2.bigLoaded[th.ID]
	e2.mu.Unlock()
	if bigLoadedAfterLoad {
		t.Fatal("LoadThreads 不得提前载入 thread_big（保持轻头设计）")
	}
	got, ok := e2.GetThread(th.ID)
	if !ok {
		t.Fatal("GetThread 未命中")
	}
	if got.WakeQueueCount != 1 || got.RunningBgJobs != 1 || got.PendingSteerCount != 1 || got.MessageCount != 2 {
		t.Fatalf("载入后内存计数应按明细重算为 1/1/1/2，实际 %d/%d/%d/%d",
			got.WakeQueueCount, got.RunningBgJobs, got.PendingSteerCount, got.MessageCount)
	}
	// 自愈必须落盘（先关 e2 释放 bbolt flock，再直接读盘确认）。
	if err := e2.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	counts := readThreadHeadCounts(t, dir, th.ID)
	if counts["WakeQueueCount"] != 1 || counts["RunningBgJobs"] != 1 || counts["PendingSteerCount"] != 1 || counts["MessageCount"] != 2 {
		t.Fatalf("盘上轻头计数应按明细自愈为 1/1/1/2，实际 %+v", counts)
	}
}
