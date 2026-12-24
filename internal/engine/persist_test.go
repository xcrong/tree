package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// 旧盘 scout 读盘归一为 explorer：LoadThreads 后 Sync 不得把 scout 写回磁盘
// （否则每次退出都会抹掉历史数据修正，前端继续按非法 thread.kind 丢弃该线程）。
func TestLoadThreadsMigratesLegacyScoutKind(t *testing.T) {
	dir := t.TempDir()
	if err := domain.SaveSubThreadMeta(dir, domain.SubThread{
		ID: "th_1", ParentThreadID: "th_parent", BranchID: "b1",
		Kind: domain.LegacyKindScout, Title: "旧只读", Status: domain.StatusArchived,
	}); err != nil {
		t.Fatalf("造旧盘 scout meta 失败: %v", err)
	}
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	if err := e.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	sub, ok := e.GetSubThread("th_1")
	if !ok || sub.Kind != domain.KindExplorer {
		t.Fatalf("旧盘 scout 应按 explorer 载入，实际 ok=%v kind=%q", ok, sub.Kind)
	}
	if err := e.Sync(); err != nil {
		t.Fatalf("Sync 失败: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "th_1", "meta.json"))
	if err != nil {
		t.Fatalf("读回 meta 失败: %v", err)
	}
	if strings.Contains(string(raw), `"Kind":"scout"`) || !strings.Contains(string(raw), `"Kind":"explorer"`) {
		t.Fatalf("Sync 后 meta 应写 explorer 而非 scout: %s", raw)
	}
}

// 新 Engine 裸建：storeDir 为空时落盘 no-op，照常跑。
// Create→Sync→新 Engine→Load：Thread全在，idSeq 不回绕，running 按 interrupted 恢复待续跑。
func TestPersistRoundTripAndIDSeq(t *testing.T) {
	dir := t.TempDir()
	e1 := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	m := e1.CreateThread(context.Background(), "main", []domain.Workspace{{Path: dir}})
	c, _, err := e1.SpawnSubThread(context.Background(), m.ID, "子", "做点事", domain.KindWorker)
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	// 子自动启动并唤醒父：等两侧终态落定后再复位父 Thread（避免与父新 turn 竞态）。
	// wait 只看 Status，runLoop 的 running 标记 / Thread 锁在 return/defer 才清，
	// 故须轮询至 running 清除（原 Revert 生产入口已按死代码删除，此处直接复位引擎内状态）。
	waitSub(t, e1, c.ID, domain.StatusSucceeded, 10*time.Second)
	waitThread(t, e1, m.ID, domain.StatusSucceeded, 10*time.Second)
	dead := time.Now().Add(10 * time.Second)
	for {
		e1.mu.Lock()
		if !e1.running[m.ID] {
			th := e1.threads[m.ID]
			th.Messages = nil
			th.Diff = nil
			th.PendingSteer = nil
			e1.saveThreadLocked(th)
			e1.mu.Unlock()
			break
		}
		e1.mu.Unlock()
		if time.Now().After(dead) {
			t.Fatal("等父 Thread 收尾超时")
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

	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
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
	e3 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(dir)
	if err := e3.LoadThreads(true); err != nil {
		t.Fatalf("坏文件不应崩恢复: %v", err)
	}
	if got := len(e3.ListThreads(true)) + len(e3.ListSubThreads(true)); got != 3 { // th_1,th_2 + 上面新建的 th_3
		t.Fatalf("坏目录应跳过，Thread数应为 3，实际 %d", got)
	}
}

// 归档 Thread 的 Branch 关联不因 LoadThreads(false) 剪枝而写丢：剪枝基准是全量盘上存在集，
// Sync 回写 Branch 时归档 Thread 的 ThreadIDs 必须保留。
func TestLoadThreadsFalseKeepsArchivedBranchLink(t *testing.T) {
	dir := t.TempDir()
	e1 := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "归档关联", []domain.Workspace{{Path: dir}})
	b, err := e1.CreateBranch(context.Background(), "br", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e1.AttachThread(b.ID, th.ID); err != nil {
		t.Fatal(err)
	}
	if err := e1.ArchiveThread(th.ID, true); err != nil {
		t.Fatal(err)
	}
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(false); err != nil {
		t.Fatal(err)
	}
	if _, ok := e2.GetThread(th.ID); ok {
		t.Fatal("LoadThreads(false) 不应载入归档 Thread")
	}
	got, ok := e2.GetBranch(b.ID)
	if !ok || len(got.ThreadIDs) != 1 || got.ThreadIDs[0] != th.ID {
		t.Fatalf("归档 Thread 的 Branch 关联应在内存视图保留，实际 %+v ok=%v", got, ok)
	}
	if err := e2.Sync(); err != nil {
		t.Fatal(err)
	}
	e3 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(dir)
	if err := e3.LoadThreads(true); err != nil {
		t.Fatal(err)
	}
	b3, ok := e3.GetBranch(b.ID)
	if !ok || len(b3.ThreadIDs) != 1 || b3.ThreadIDs[0] != th.ID {
		t.Fatalf("Sync 回写后盘上 Branch 关联不得丢失，实际 %+v ok=%v", b3, ok)
	}
}
