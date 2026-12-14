package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// 新 Engine 裸建：storeDir 为空时落盘 no-op，照常跑。
// Create→Sync→新 Engine→Load：Thread全在，idSeq 不回绕，running 按 interrupted 恢复待续跑。
func TestPersistRoundTripAndIDSeq(t *testing.T) {
	dir := t.TempDir()
	e1 := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	m := e1.CreateThread(context.Background(), "main", []domain.Workspace{{Path: dir}})
	c, _, err := e1.SpawnSubThread(context.Background(), m.ID, "子", "做点事", domain.KindWorker)
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	// 子自动启动并唤醒父：等两侧终态落定后再 Revert，避免与父新 turn 竞态。
	// wait 只看 Status，runLoop 的 running/Thread 锁在 return/defer 才清，
	// 故 Revert 须重试至锁释放（跑中禁 Revert 与 Prompt 同口径）。
	waitSub(t, e1, c.ID, domain.StatusSucceeded, 10*time.Second)
	waitThread(t, e1, m.ID, domain.StatusSucceeded, 10*time.Second)
	dead := time.Now().Add(10 * time.Second)
	for {
		if err := e1.Revert(m.ID, 0); err == nil {
			break
		} else if time.Now().After(dead) {
			t.Fatalf("revert 失败: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	e1.setStatus(m.ID, domain.StatusRunning) // 模拟崩溃前跑中
	if err := e1.Sync(); err != nil {
		t.Fatalf("Sync 失败: %v", err)
	}
	for _, id := range []string{"th_1", "th_2"} {
		if _, err := os.Stat(filepath.Join(dir, id, "meta.json")); err != nil {
			t.Fatalf("%s/meta.json 应已落盘: %v", id, err)
		}
		if _, err := os.Stat(filepath.Join(dir, id, "thread.jsonl")); err != nil {
			t.Fatalf("%s/thread.jsonl 应已落盘: %v", id, err)
		}
	}

	e2 := New(nil, transport.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	all := e2.ListThreads(true)
	subs := e2.ListSubThreads(true)
	if len(all) != 1 || all[0].ID != "th_1" {
		t.Fatalf("恢复Thread数量/排序错误: %+v", all)
	}
	if len(subs) != 1 || subs[0].ID != "th_2" {
		t.Fatalf("恢复SubThread数量/排序错误: %+v", subs)
	}
	if all[0].Status != domain.StatusInterrupted {
		t.Fatalf("running 重启后应标 interrupted 待续跑，实际 %s", all[0].Status)
	}
	if _, ok := e2.GetSubThread(c.ID); !ok {
		t.Fatalf("GetSubThread(%s) 应命中（复用现有接口恢复）", c.ID)
	}
	// 关键：新Thread ID 递增，不回绕到 th_1。
	next := e2.CreateThread(context.Background(), "再来", nil)
	if next.ID != "th_3" {
		t.Fatalf("恢复后新Thread应为 th_3，实际 %s", next.ID)
	}
	// 坏目录不崩恢复（元数据损坏的Thread目录整目录跳过）。
	if err := os.MkdirAll(filepath.Join(dir, "th_bad"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "th_bad", "meta.json"), []byte("{boom\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e3 := New(nil, transport.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(dir)
	if err := e3.LoadThreads(true); err != nil {
		t.Fatalf("坏文件不应崩恢复: %v", err)
	}
	if got := len(e3.ListThreads(true)) + len(e3.ListSubThreads(true)); got != 3 { // th_1,th_2 + 上面新建的 th_3
		t.Fatalf("坏目录应跳过，Thread数应为 3，实际 %d", got)
	}
}
