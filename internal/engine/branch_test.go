package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// TestDeleteSubThread 删叶子：map 摘除 + 落盘文件删 + 父 Children 摘除；不存在报错；文件幂等。
func TestDeleteSubThread(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	m := e.CreateThread(ctx, "main", []domain.Workspace{{Path: dir}})
	c, _, err := e.SpawnSubThread(ctx, m.ID, "子", "做点事", domain.KindWorker)
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	// 子自动启动：等终态后再删（跑中禁删与 Prompt 同口径）。
	waitSub(t, e, c.ID, domain.StatusSucceeded, 10*time.Second)
	// 成功态先于 runLoop 返回（wakeParent 与 running 清理在 return/defer 才做）：
	// 等SubThread完全闲置再删，否则 TryLock/running 双检 flake（见 TestDeleteThreadCascade 同口径）。
	deadIdle := time.Now().Add(10 * time.Second)
	for {
		e.mu.Lock()
		r := e.running[c.ID]
		e.mu.Unlock()
		pl := e.threadLock(c.ID)
		if !r && pl.TryLock() {
			pl.Unlock()
			break
		}
		if time.Now().After(deadIdle) {
			t.Fatalf("SubThread未闲置，无法删")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(dir, c.ID, "thread.jsonl")); err != nil {
		t.Fatalf("SubThread应已落盘: %v", err)
	}
	if err := e.DeleteSubThread(c.ID); err != nil {
		t.Fatalf("删叶子失败: %v", err)
	}
	if _, ok := e.GetSubThread(c.ID); ok {
		t.Fatal("map 里应没了")
	}
	if _, err := os.Stat(filepath.Join(dir, c.ID, "thread.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("文件应没了: %v", err)
	}
	pm, _ := e.GetThread(m.ID)
	for _, cid := range pm.Children {
		if cid == c.ID {
			t.Fatalf("父 Children 应摘除: %+v", pm.Children)
		}
	}
	if err := e.DeleteSubThread("th_404"); err == nil {
		t.Fatal("删不存在应报错")
	}
	// 子成功会 wakeParent 唤起父的新 turn：等父也终态再返回，
	// 否则后台落盘与 TempDir 清理竞态（cleanup unlinkat flake）。
	waitThread(t, e, m.ID, domain.StatusSucceeded, 10*time.Second)
}

// TestDeleteThreadCascade 删父级联删整棵：子 map/文件都不在（先子后父各发一条 deleted）；
// 不存在仍报错；文件幂等（不存在视为已删）。
func TestDeleteThreadCascade(t *testing.T) {
	dir := t.TempDir()
	bus := events.NewEventBus()
	e := New(&stubText{text: "ok"}, bus, tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	m := e.CreateThread(ctx, "main", nil)
	c, _, err := e.SpawnSubThread(ctx, m.ID, "子", "做点事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	// 子自动启动：等终态后再删（跑中整单拒，与 Prompt 同口径）。
	// 子成功后 wakeParent 会唤醒父跑新 turn，需等父也终态，否则父 running 导致整单拒。
	waitSub(t, e, c.ID, domain.StatusSucceeded, 10*time.Second)
	waitThread(t, e, m.ID, domain.StatusSucceeded, 10*time.Second)
	// runLoop 先置 succeeded 再放锁/清 running，需等闲置再删，否则 TryLock flake。
	dead := time.Now().Add(10 * time.Second)
	for {
		e.mu.Lock()
		r1 := e.running[m.ID]
		r2 := e.running[c.ID]
		e.mu.Unlock()
		pl := e.threadLock(m.ID)
		if !r1 && !r2 && pl.TryLock() {
			pl.Unlock()
			break
		}
		if time.Now().After(dead) {
			t.Fatalf("父子未闲置，无法删")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(dir, m.ID, "thread.jsonl")); err != nil {
		t.Fatalf("父Thread应已落盘: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, c.ID, "thread.jsonl")); err != nil {
		t.Fatalf("SubThread应已落盘: %v", err)
	}
	sub := subscribeEvents(t, bus)
	if err := e.DeleteThread(m.ID); err != nil {
		t.Fatalf("删父失败: %v", err)
	}
	if _, ok := e.GetThread(m.ID); ok {
		t.Fatal("父 map 里应没了（级联）")
	}
	if _, ok := e.GetSubThread(c.ID); ok {
		t.Fatal("子 map 里应没了（级联）")
	}
	if _, err := os.Stat(filepath.Join(dir, m.ID, "thread.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("父文件应没了: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, c.ID, "thread.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("子文件应没了: %v", err)
	}
	// 文件幂等：不存在视为已删。
	if err := domain.DeleteThreadDir(dir, c.ID); err != nil {
		t.Fatalf("文件幂等应 nil: %v", err)
	}
	// 事件先子后父。
	var got []events.Event
	timeout := time.After(2 * time.Second)
	for len(got) < 2 {
		select {
		case ev := <-sub:
			if ev.Type == events.EventThreadDeleted {
				got = append(got, ev)
			}
		case <-timeout:
			t.Fatalf("应收到 2 条 deleted（先子后父），实际 %d", len(got))
		}
	}
	if got[0].ThreadID != c.ID || got[1].ThreadID != m.ID {
		t.Fatalf("事件顺序应先子后父，实际 %+v", got)
	}
	if err := e.DeleteThread("th_404"); err == nil {
		t.Fatal("删不存在应报错")
	}
}

// TestDeleteThreadRejectsWhenSubtreeRunning 子树中有 running Thread时整单拒绝（直接置标记构造，不起真 runLoop）；父子都在。
func TestDeleteThreadRejectsWhenSubtreeRunning(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	m := e.CreateThread(ctx, "main", nil)
	c, _, err := e.SpawnSubThread(ctx, m.ID, "子", "做点事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	waitSub(t, e, c.ID, domain.StatusSucceeded, 10*time.Second)
	// 子成功后 wakeParent 会唤醒父，需等父终态且闲置后再构造子树 running，否则父自带 running/持锁干扰断言。
	waitThread(t, e, m.ID, domain.StatusSucceeded, 10*time.Second)
	dead := time.Now().Add(10 * time.Second)
	for {
		e.mu.Lock()
		r1 := e.running[m.ID]
		r2 := e.running[c.ID]
		e.mu.Unlock()
		pl := e.threadLock(m.ID)
		if !r1 && !r2 && pl.TryLock() {
			pl.Unlock()
			break
		}
		if time.Now().After(dead) {
			t.Fatalf("父子未闲置，无法构造")
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.mu.Lock()
	e.running[c.ID] = true
	e.mu.Unlock()
	err = e.DeleteThread(m.ID)
	if err == nil || !strings.Contains(err.Error(), "正在跑") {
		t.Fatalf("子树 running 应整单拒“正在跑”，实际 err=%v", err)
	}
	if _, ok := e.GetThread(m.ID); !ok {
		t.Fatal("拒绝后父应在")
	}
	if _, ok := e.GetSubThread(c.ID); !ok {
		t.Fatal("拒绝后子应在")
	}
	e.mu.Lock()
	delete(e.running, c.ID)
	e.mu.Unlock()
	if err := e.DeleteThread(m.ID); err != nil {
		t.Fatalf("清标记后级联删应成功: %v", err)
	}
	if _, ok := e.GetThread(m.ID); ok {
		t.Fatal("级联后父应没了")
	}
	if _, ok := e.GetSubThread(c.ID); ok {
		t.Fatal("级联后子应没了")
	}
}

// TestArchiveThread 归档/取消：状态翻转落盘，默认隐藏、带参查全量；
// 归档禁 Prompt/禁开子/禁替身入口提示；不存在报错；重复标幂等。
func TestArchiveThread(t *testing.T) {
	dir := t.TempDir()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	_ = e.CreateThread(ctx, "main", []domain.Workspace{{Path: dir}})
	th := e.CreateThread(ctx, "b", nil)
	if err := e.ArchiveThread(th.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	got, _ := e.GetThread(th.ID)
	if got.Status != domain.StatusArchived {
		t.Fatalf("状态应为 archived，实际 %s", got.Status)
	}
	if _, err := os.Stat(filepath.Join(dir, th.ID, "thread.jsonl")); err != nil {
		t.Fatalf("归档文件应留盘: %v", err)
	}
	if _, err := e.Prompt(ctx, th.ID, "再来"); err == nil || !strings.Contains(err.Error(), "归档") {
		t.Fatalf("归档后 Prompt 应禁，实际 err=%v", err)
	}
	if _, _, err := e.SpawnSubThread(ctx, th.ID, "子", "做点事", domain.KindWorker); err == nil {
		t.Fatal("归档后开子应禁")
	}
	if err := e.ArchiveThread(th.ID, true); err != nil {
		t.Fatalf("重复归档应幂等 nil: %v", err)
	}
	if err := e.ArchiveThread(th.ID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	if got, _ := e.GetThread(th.ID); got.Status != domain.StatusPending {
		t.Fatalf("取消后应回 pending，实际 %s", got.Status)
	}
	if err := e.ArchiveThread("th_404", true); err == nil {
		t.Fatal("归档不存在应报错")
	}
	// Load/List 带参：false 默认隐藏，true 查全量（重新归档后再验）。
	if err := e.ArchiveThread(th.ID, true); err != nil {
		t.Fatal(err)
	}
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(false); err != nil {
		t.Fatal(err)
	}
	for _, x := range e2.ListThreads(false) {
		if x.ID == th.ID {
			t.Fatalf("默认应隐藏 archived %s", th.ID)
		}
	}
	if _, ok := e2.GetThread(th.ID); ok {
		t.Fatal("默认 map 里也不应有 archived")
	}
	e3 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(dir)
	if err := e3.LoadThreads(true); err != nil {
		t.Fatal(err)
	}
	got3, ok := e3.GetThread(th.ID)
	if !ok || got3.Status != domain.StatusArchived {
		t.Fatalf("全量应含 archived %s: %+v %v", th.ID, got3, ok)
	}
	if n := len(e3.ListThreads(true)); n < len(e2.ListThreads(false))+1 {
		t.Fatalf("全量应比默认多，默认 %d 全量 %d", len(e2.ListThreads(false)), n)
	}
}

// TestArchiveSubThread 归档SubThread：状态翻转，Prompt 禁发，取消后可发。
func TestArchiveSubThread(t *testing.T) {
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	ctx := context.Background()
	m := e.CreateThread(ctx, "main", []domain.Workspace{{Path: t.TempDir()}})
	c, _, err := e.SpawnSubThread(ctx, m.ID, "子", "做点事", domain.KindWorker)
	if err == nil {
		// 裸 Engine 无 provider，子启动即失败终态，建本身应成功。
		_ = c
	}
	// 取真实子 ID（SpawnSubThread 建即入 map，不受 runLoop 失败影响）。
	var subID string
	e.mu.Lock()
	for id := range e.subThreads {
		subID = id
		break
	}
	e.mu.Unlock()
	if subID == "" {
		t.Fatal("SubThread应在 map 中")
	}
	if err := e.ArchiveSubThread(subID, true); err != nil {
		t.Fatalf("归档SubThread失败: %v", err)
	}
	if _, err := e.Prompt(ctx, subID, "再来"); err == nil || !strings.Contains(err.Error(), "归档") {
		t.Fatalf("归档后SubThread Prompt 应禁，实际 err=%v", err)
	}
	if err := e.ArchiveSubThread(subID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	if err := e.ArchiveSubThread("th_404", true); err == nil {
		t.Fatal("归档不存在应报错")
	}
}

// TestArchiveThreadCascadesSubThreads 归档Thread级联归档其SubThread：
// 不级联则父在侧栏隐藏后，SubThread的 parentThreadId 找不到父，会被当顶层孤儿行漏出来。
// 取消归档把子树里 archived 的Thread一并解封回 pending。
func TestArchiveThreadCascadesSubThreads(t *testing.T) {
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	ctx := context.Background()
	m := e.CreateThread(ctx, "main", []domain.Workspace{{Path: t.TempDir()}})
	// 裸 Engine 无 provider，子启动即失败终态；建本身应成功。
	_, _, _ = e.SpawnSubThread(ctx, m.ID, "子", "做点事", domain.KindWorker)
	got, _ := e.GetThread(m.ID)
	if len(got.Children) != 1 {
		t.Fatalf("父应有 1 个SubThread，实际 %v", got.Children)
	}
	subID := got.Children[0]
	if err := e.ArchiveThread(m.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	sub, ok := e.GetSubThread(subID)
	if !ok || sub.Status != domain.StatusArchived {
		t.Fatalf("父归档应级联归档SubThread %s，实际 %+v %v", subID, sub, ok)
	}
	if err := e.ArchiveThread(m.ID, true); err != nil {
		t.Fatalf("重复归档应幂等 nil: %v", err)
	}
	if err := e.ArchiveThread(m.ID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	if sub, _ := e.GetSubThread(subID); sub.Status != domain.StatusPending {
		t.Fatalf("取消归档应级联解封SubThread，实际 %s", sub.Status)
	}
}

// TestArchiveKeepsArchivedAfterRun 归档封存：跑中Thread被归档后，
// runLoop 尾态（cancelled）不得覆盖 archived。
func TestArchiveKeepsArchivedAfterRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		w.WriteHeader(200)
	}))
	defer srv.Close()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "慢任务", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := e.ArchiveThread(th.ID, true); err != nil {
		t.Fatal(err)
	}
	dead := time.Now().Add(10 * time.Second)
	for {
		got, _ := e.GetThread(th.ID)
		e.mu.Lock()
		running := e.running[th.ID]
		e.mu.Unlock()
		if !running {
			if got.Status != domain.StatusArchived {
				t.Fatalf("跑完后状态应仍为 archived，实际 %s", got.Status)
			}
			return
		}
		if time.Now().After(dead) {
			t.Fatal("runLoop 未退出")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestCreateBranchRootPathTitle 锁定根路径标题分歧：filepath.Base("/")=="/"，
// 在线 CreateBranch 与离线 tree open 必须同口径回退 TempBranchTitle。
func TestCreateBranchRootPathTitle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 根路径口径")
	}
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	b, err := e.CreateBranch(context.Background(), "", []domain.Workspace{{Path: "/"}})
	if err != nil {
		t.Fatal(err)
	}
	if b.Title != domain.TempBranchTitle {
		t.Fatalf("根路径标题=%q，应为 %q", b.Title, domain.TempBranchTitle)
	}
}
