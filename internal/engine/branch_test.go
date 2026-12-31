package engine

import (
	"context"
	"fmt"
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
	// 等子 runLoop 落终态再归档：否则尾态与归档竞态覆盖（曾抖动）。
	waitFor(t, "子落终态", 10*time.Second, func() bool {
		sub, ok := e.GetSubThread(subID)
		return ok && sub.Status != domain.StatusRunning && sub.Status != domain.StatusPending
	})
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
	// 子的 runLoop 是异步的（裸 Engine 无 provider 会落 failed）：等它退出后把状态钉成 pending，
	// 让本用例只验「级联归档/解封」本身（归档前状态的还原见 TestArchiveRestoresPreArchiveStatus）。
	deadline := time.Now().Add(5 * time.Second)
	for {
		e.mu.Lock()
		running := e.running[subID]
		if !running {
			e.subThreads[subID].Status = domain.StatusPending
			e.mu.Unlock()
			break
		}
		e.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("子 runLoop 未退出")
		}
		time.Sleep(10 * time.Millisecond)
	}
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

// TestArchiveRestoresPreArchiveStatus 锁定「归档前状态落盘、取消归档按它还原」：
// 修复前后端取消归档一律回 pending，前端只能靠内存 Map 记忆终态（刷新/跨端即丢），
// 违反「业务状态以后端为唯一真相」。终态与 pending 可还原；running/paused/suspended 无 loop 可续，
// 回落 pending（不制造幽灵 running/已暂停）。
func TestArchiveRestoresPreArchiveStatus(t *testing.T) {
	ctx := context.Background()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	setStatus := func(id string, st domain.Status) {
		t.Helper()
		e.mu.Lock()
		defer e.mu.Unlock()
		if tt, ok := e.threads[id]; ok {
			tt.Status = st
			return
		}
		if ss, ok := e.subThreads[id]; ok {
			ss.Status = st
			return
		}
		t.Fatalf("找不到 %s", id)
	}
	cases := []struct{ before, want domain.Status }{
		{domain.StatusSucceeded, domain.StatusSucceeded},
		{domain.StatusFailed, domain.StatusFailed},
		{domain.StatusCancelled, domain.StatusCancelled},
		{domain.StatusInterrupted, domain.StatusInterrupted},
		{domain.StatusPending, domain.StatusPending},
		{domain.StatusRunning, domain.StatusPending},
		{domain.StatusPaused, domain.StatusPending},
		{domain.StatusSuspended, domain.StatusPending},
	}
	for i, c := range cases {
		th := e.CreateThread(ctx, fmt.Sprintf("t%d", i), []domain.Workspace{{Path: t.TempDir()}})
		setStatus(th.ID, c.before)
		if err := e.ArchiveThread(th.ID, true); err != nil {
			t.Fatalf("归档失败: %v", err)
		}
		if got, _ := e.GetThread(th.ID); got.Status != domain.StatusArchived {
			t.Fatalf("归档后应为 archived，实际 %s", got.Status)
		}
		if err := e.ArchiveThread(th.ID, false); err != nil {
			t.Fatalf("取消归档失败: %v", err)
		}
		got, _ := e.GetThread(th.ID)
		if got.Status != c.want {
			t.Fatalf("Thread 归档前 %s：取消归档应回 %s，实际 %s", c.before, c.want, got.Status)
		}
		if got.PreArchiveStatus != "" {
			t.Fatalf("取消归档后应清空 PreArchiveStatus，实际 %q", got.PreArchiveStatus)
		}
	}

	// SubThread 同口径。
	for i, c := range cases {
		id := fmt.Sprintf("th_sub_%d", i)
		e.mu.Lock()
		e.subThreads[id] = &domain.SubThread{ID: id, Kind: domain.KindWorker, Title: "子", Status: c.before}
		e.mu.Unlock()
		if err := e.ArchiveSubThread(id, true); err != nil {
			t.Fatalf("归档SubThread失败: %v", err)
		}
		if err := e.ArchiveSubThread(id, false); err != nil {
			t.Fatalf("取消归档SubThread失败: %v", err)
		}
		got, _ := e.GetSubThread(id)
		if got.Status != c.want {
			t.Fatalf("SubThread 归档前 %s：取消归档应回 %s，实际 %s", c.before, c.want, got.Status)
		}
		if got.PreArchiveStatus != "" {
			t.Fatalf("SubThread 取消归档后应清空 PreArchiveStatus，实际 %q", got.PreArchiveStatus)
		}
	}
}

// TestArchiveRestoresPreArchiveStatusAcrossLoad 归档前状态必须随轻头落盘：
// 重开引擎（threadHeader 四手写映射任漏一处即静默丢失）后取消归档仍能还原终态；
// 修复前的旧库无该字段（零值）取消归档回落 pending。
func TestArchiveRestoresPreArchiveStatusAcrossLoad(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(ctx, "落盘", []domain.Workspace{{Path: dir}})
	e1.mu.Lock()
	e1.threads[th.ID].Status = domain.StatusSucceeded
	e1.mu.Unlock()
	if err := e1.ArchiveThread(th.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	got, ok := e2.GetThread(th.ID)
	if !ok || got.Status != domain.StatusArchived || got.PreArchiveStatus != domain.StatusSucceeded {
		t.Fatalf("重开后应带归档前状态 succeeded，实际 ok=%v status=%s pre=%q", ok, got.Status, got.PreArchiveStatus)
	}
	if err := e2.ArchiveThread(th.ID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	if got, _ := e2.GetThread(th.ID); got.Status != domain.StatusSucceeded {
		t.Fatalf("重开后取消归档应还原 succeeded，实际 %s", got.Status)
	}

	// SubThread 同口径：headerOfSubThread / subThread 两个手写映射任漏一处都会静默丢该字段，
	// 用 archived + PreArchiveStatus=failed 的落盘重开反锁它们。
	subDir := t.TempDir()
	e5 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e5.SetStoreDir(subDir)
	parent := e5.CreateThread(ctx, "父", []domain.Workspace{{Path: subDir}})
	subID := "th_sub_load"
	e5.mu.Lock()
	e5.subThreads[subID] = &domain.SubThread{
		ID: subID, ParentThreadID: parent.ID, BranchID: parent.BranchID,
		Kind: domain.KindWorker, Title: "子",
		Status: domain.StatusArchived, PreArchiveStatus: domain.StatusFailed,
	}
	e5.saveSubThreadLocked(e5.subThreads[subID])
	e5.mu.Unlock()
	e6 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e6.SetStoreDir(subDir)
	if err := e6.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	gotSub, okSub := e6.GetSubThread(subID)
	if !okSub || gotSub.Status != domain.StatusArchived || gotSub.PreArchiveStatus != domain.StatusFailed {
		t.Fatalf("重开后 SubThread 应带归档前状态 failed，实际 ok=%v status=%s pre=%q", okSub, gotSub.Status, gotSub.PreArchiveStatus)
	}
	if err := e6.ArchiveSubThread(subID, false); err != nil {
		t.Fatalf("取消归档SubThread失败: %v", err)
	}
	if gotSub, _ := e6.GetSubThread(subID); gotSub.Status != domain.StatusFailed {
		t.Fatalf("重开后 SubThread 取消归档应还原 failed，实际 %s", gotSub.Status)
	}

	// 旧库兼容：archived 但无 PreArchiveStatus 记录 → 回落 pending（不得停在 archived）。
	oldDir := t.TempDir()
	e3 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(oldDir)
	th3 := e3.CreateThread(ctx, "旧盘", []domain.Workspace{{Path: oldDir}})
	e3.mu.Lock()
	e3.threads[th3.ID].Status = domain.StatusArchived
	e3.threads[th3.ID].PreArchiveStatus = ""
	e3.saveThreadLocked(e3.threads[th3.ID])
	e3.mu.Unlock()
	e4 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e4.SetStoreDir(oldDir)
	if err := e4.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	if _, ok := e4.GetThread(th3.ID); !ok {
		t.Fatal("旧盘 archived Thread 应载入")
	}
	if err := e4.ArchiveThread(th3.ID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	if got, _ := e4.GetThread(th3.ID); got.Status != domain.StatusPending {
		t.Fatalf("旧盘无归档前记录，取消归档应回落 pending，实际 %s", got.Status)
	}
}

// TestArchiveThreadCascadeRestoresPerItemStatus 级联归档/解归档对整棵子树逐项按各自归档前状态还原。
func TestArchiveThreadCascadeRestoresPerItemStatus(t *testing.T) {
	ctx := context.Background()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(ctx, "父", []domain.Workspace{{Path: t.TempDir()}})
	e.mu.Lock()
	e.threads[parent.ID].Status = domain.StatusSucceeded
	e.subThreads["th_child"] = &domain.SubThread{ID: "th_child", ParentThreadID: parent.ID, Kind: domain.KindWorker, Title: "子", Status: domain.StatusFailed}
	e.threads[parent.ID].Children = []string{"th_child"}
	e.mu.Unlock()
	if err := e.ArchiveThread(parent.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	if got, _ := e.GetSubThread("th_child"); got.Status != domain.StatusArchived {
		t.Fatalf("级联归档后子应为 archived，实际 %s", got.Status)
	}
	if err := e.ArchiveThread(parent.ID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	if got, _ := e.GetThread(parent.ID); got.Status != domain.StatusSucceeded {
		t.Fatalf("父取消归档应还原 succeeded，实际 %s", got.Status)
	}
	if got, _ := e.GetSubThread("th_child"); got.Status != domain.StatusFailed {
		t.Fatalf("子取消归档应还原 failed，实际 %s", got.Status)
	}
}

// TestArchiveUnarchiveIsIdempotent 取消归档幂等：双击归档按钮、archive 路由重试都会重复发 archived=false，
// 第二次必须 no-op——修复前 preArchive 已清空被判为不可还原 → 回落 pending，
// 刚还原的终态被永久压回「待启动」（前端已无本地记忆，无法自愈）。
func TestArchiveUnarchiveIsIdempotent(t *testing.T) {
	ctx := context.Background()
	bus := events.NewEventBus()
	e := New(nil, bus, tools.NewRegistry())
	th := e.CreateThread(ctx, "终态", []domain.Workspace{{Path: t.TempDir()}})
	e.mu.Lock()
	e.threads[th.ID].Status = domain.StatusSucceeded
	e.mu.Unlock()
	if err := e.ArchiveThread(th.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	if err := e.ArchiveThread(th.ID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	if got, _ := e.GetThread(th.ID); got.Status != domain.StatusSucceeded {
		t.Fatalf("首次取消归档应还原 succeeded，实际 %s", got.Status)
	}
	seq := bus.Head().Seq
	if err := e.ArchiveThread(th.ID, false); err != nil {
		t.Fatalf("重复取消归档应幂等 nil: %v", err)
	}
	got, _ := e.GetThread(th.ID)
	if got.Status != domain.StatusSucceeded {
		t.Fatalf("重复取消归档后应仍为 succeeded（不得压回 pending），实际 %s", got.Status)
	}
	if got.PreArchiveStatus != "" {
		t.Fatalf("重复取消归档后 PreArchiveStatus 应为空，实际 %q", got.PreArchiveStatus)
	}
	if bus.Head().Seq != seq {
		t.Fatal("no-op 的取消归档不应发 thread.archived 事件/推进版本")
	}
}

// TestArchiveUnarchiveCascadeSkipsRestoredChild 级联取消归档扫过已单独解封的子项不得把它再压回 pending：
// 父 P 与子 C 一同归档后 C 已单独取消归档并还原成 failed，随后取消归档父时级联循环仍会扫到 C；
// 此时 C 已不在归档态，必须 no-op（修复前 preArchive 已清空 → 回落 pending，把子项压回「待启动」）。
func TestArchiveUnarchiveCascadeSkipsRestoredChild(t *testing.T) {
	ctx := context.Background()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(ctx, "父", []domain.Workspace{{Path: t.TempDir()}})
	e.mu.Lock()
	e.threads[parent.ID].Status = domain.StatusSucceeded
	e.subThreads["th_child"] = &domain.SubThread{ID: "th_child", ParentThreadID: parent.ID, Kind: domain.KindWorker, Title: "子", Status: domain.StatusFailed}
	e.threads[parent.ID].Children = append(e.threads[parent.ID].Children, "th_child")
	e.mu.Unlock()
	if err := e.ArchiveThread(parent.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	if err := e.ArchiveSubThread("th_child", false); err != nil {
		t.Fatalf("单独取消归档子失败: %v", err)
	}
	if got, _ := e.GetSubThread("th_child"); got.Status != domain.StatusFailed {
		t.Fatalf("子单独取消归档应还原 failed，实际 %s", got.Status)
	}
	if err := e.ArchiveThread(parent.ID, false); err != nil {
		t.Fatalf("取消归档父失败: %v", err)
	}
	if got, _ := e.GetThread(parent.ID); got.Status != domain.StatusSucceeded {
		t.Fatalf("父取消归档应还原 succeeded，实际 %s", got.Status)
	}
	if got, _ := e.GetSubThread("th_child"); got.Status != domain.StatusFailed {
		t.Fatalf("级联扫过已解封子项不得改回 pending，实际 %s", got.Status)
	}
}

// TestArchiveKeepsArchivedAfterRun 归档封存：跑中Thread被归档后，
// runLoop 尾态（cancelled）不得覆盖 archived。
func TestArchiveKeepsArchivedAfterRun(t *testing.T) {
	entered := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		time.Sleep(2 * time.Second)
		w.WriteHeader(200)
	}))
	defer srv.Close()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "慢任务", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	<-entered // 确认已在跑再归档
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

// TestArchiveOwnershipKeepsSeparatelyArchivedChild 归档归属：
// 子先单独归档（带上自己的归档标识），随后父归档不得覆盖子已有归属；
// 取消父归档只解封本次父归档带上的行，子必须保持 archived，父按 PreArchiveStatus 还原。
// 修复前 collectSubtreeLocked 逐行解封全部后代，会把子连带解封。
func TestArchiveOwnershipKeepsSeparatelyArchivedChild(t *testing.T) {
	ctx := context.Background()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(ctx, "父", []domain.Workspace{{Path: t.TempDir()}})
	e.mu.Lock()
	e.threads[parent.ID].Status = domain.StatusSucceeded
	e.subThreads["th_child"] = &domain.SubThread{ID: "th_child", ParentThreadID: parent.ID, Kind: domain.KindWorker, Title: "子", Status: domain.StatusFailed}
	e.threads[parent.ID].Children = append(e.threads[parent.ID].Children, "th_child")
	e.mu.Unlock()
	if err := e.ArchiveSubThread("th_child", true); err != nil {
		t.Fatalf("单独归档子失败: %v", err)
	}
	if err := e.ArchiveThread(parent.ID, true); err != nil {
		t.Fatalf("归档父失败: %v", err)
	}
	if err := e.ArchiveThread(parent.ID, false); err != nil {
		t.Fatalf("取消归档父失败: %v", err)
	}
	if got, _ := e.GetThread(parent.ID); got.Status != domain.StatusSucceeded {
		t.Fatalf("父取消归档应按 PreArchiveStatus 还原 succeeded，实际 %s", got.Status)
	}
	if got, _ := e.GetSubThread("th_child"); got.Status != domain.StatusArchived {
		t.Fatalf("单独归档的子不得被父取消归档连带解封，实际 %s", got.Status)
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
