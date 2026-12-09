package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// TestDeleteBranch 删单分支：map 摘除 + 落盘文件删 + 父 Children 摘除；
// 子分支保留（孤儿，不级联删数据）；Depth0/不存在报错；文件幂等。
func TestDeleteBranch(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	m := e.CreateBranch(ctx, "main", []session.Workspace{{Path: dir}})
	c, _, err := e.Spawn(ctx, m.ID, "子", "做点事", session.KindWorker)
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	// 子自动启动：等终态后再删（跑中禁删与 Prompt 同口径）。
	waitStatus(t, e, c.ID, session.StatusSucceeded, 10*time.Second)
	if _, err := os.Stat(filepath.Join(dir, c.ID+".jsonl")); err != nil {
		t.Fatalf("子分支应已落盘: %v", err)
	}
	if err := e.DeleteBranch(c.ID); err != nil {
		t.Fatalf("删叶子失败: %v", err)
	}
	if _, ok := e.GetBranch(c.ID); ok {
		t.Fatal("map 里应没了")
	}
	if _, err := os.Stat(filepath.Join(dir, c.ID+".jsonl")); !os.IsNotExist(err) {
		t.Fatalf("文件应没了: %v", err)
	}
	pm, _ := e.GetBranch(m.ID)
	for _, cid := range pm.Children {
		if cid == c.ID {
			t.Fatalf("父 Children 应摘除: %+v", pm.Children)
		}
	}
	if err := e.DeleteBranch("br_404"); err == nil {
		t.Fatal("删不存在应报错")
	}
	e.branches["root"] = &session.Branch{ID: "root", Depth: 0}
	if err := e.DeleteBranch("root"); err == nil {
		t.Fatal("Depth0 根筐不可删")
	}
}

// TestDeleteBranchCascade 删父级联删整棵子树：子 map/文件都不在（先子后父各发一条 deleted）；
// Depth0/不存在仍报错；文件幂等（不存在视为已删）。
func TestDeleteBranchCascade(t *testing.T) {
	dir := t.TempDir()
	bus := transport.NewEventBus()
	e := New(&stubText{text: "ok"}, bus, tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	m := e.CreateBranch(ctx, "main", nil)
	c, _, err := e.Spawn(ctx, m.ID, "子", "做点事", session.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	// 子自动启动：等终态后再删（跑中整单拒，与 Prompt 同口径）。
	// 子成功后 wakeParent 会唤醒父跑新 turn，需等父也终态，否则父 running 导致整单拒。
	waitStatus(t, e, c.ID, session.StatusSucceeded, 10*time.Second)
	waitStatus(t, e, m.ID, session.StatusSucceeded, 10*time.Second)
	// runLoop 先置 succeeded 再放锁/清 running，需等闲置再删，否则 TryLock flake。
	dead := time.Now().Add(10 * time.Second)
	for {
		e.mu.Lock()
		r1 := e.running[m.ID]
		r2 := e.running[c.ID]
		e.mu.Unlock()
		pl := e.branchLock(m.ID)
		if !r1 && !r2 && pl.TryLock() {
			pl.Unlock()
			break
		}
		if time.Now().After(dead) {
			t.Fatalf("父子未闲置，无法删")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(dir, m.ID+".jsonl")); err != nil {
		t.Fatalf("父分支应已落盘: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, c.ID+".jsonl")); err != nil {
		t.Fatalf("子分支应已落盘: %v", err)
	}
	sub := bus.Subscribe()
	if err := e.DeleteBranch(m.ID); err != nil {
		t.Fatalf("删父失败: %v", err)
	}
	if _, ok := e.GetBranch(m.ID); ok {
		t.Fatal("父 map 里应没了（级联）")
	}
	if _, ok := e.GetBranch(c.ID); ok {
		t.Fatal("子 map 里应没了（级联）")
	}
	if _, err := os.Stat(filepath.Join(dir, m.ID+".jsonl")); !os.IsNotExist(err) {
		t.Fatalf("父文件应没了: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, c.ID+".jsonl")); !os.IsNotExist(err) {
		t.Fatalf("子文件应没了: %v", err)
	}
	// 文件幂等：不存在视为已删。
	if err := session.DeleteBranchFile(dir, c.ID); err != nil {
		t.Fatalf("文件幂等应 nil: %v", err)
	}
	// 事件先子后父。
	var got []transport.Event
	timeout := time.After(2 * time.Second)
	for len(got) < 2 {
		select {
		case ev := <-sub:
			if ev.Type == transport.EventBranchDeleted {
				got = append(got, ev)
			}
		case <-timeout:
			t.Fatalf("应收到 2 条 deleted（先子后父），实际 %d", len(got))
		}
	}
	if got[0].BranchID != c.ID || got[1].BranchID != m.ID {
		t.Fatalf("事件顺序应先子后父，实际 %+v", got)
	}
	if err := e.DeleteBranch("br_404"); err == nil {
		t.Fatal("删不存在应报错")
	}
	e.branches["root"] = &session.Branch{ID: "root", Depth: 0}
	if err := e.DeleteBranch("root"); err == nil {
		t.Fatal("Depth0 根筐不可删")
	}
}

// TestDeleteBranchRejectsWhenSubtreeRunning 子树中有 running 分支时整单拒绝（直接置标记构造，不起真 runLoop）；父子都在。
func TestDeleteBranchRejectsWhenSubtreeRunning(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	m := e.CreateBranch(ctx, "main", nil)
	c, _, err := e.Spawn(ctx, m.ID, "子", "做点事", session.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, e, c.ID, session.StatusSucceeded, 10*time.Second)
	// 子成功后 wakeParent 会唤醒父，需等父终态且闲置后再构造子树 running，否则父自带 running/持锁干扰断言。
	waitStatus(t, e, m.ID, session.StatusSucceeded, 10*time.Second)
	dead := time.Now().Add(10 * time.Second)
	for {
		e.mu.Lock()
		r1 := e.running[m.ID]
		r2 := e.running[c.ID]
		e.mu.Unlock()
		pl := e.branchLock(m.ID)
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
	err = e.DeleteBranch(m.ID)
	if err == nil || !strings.Contains(err.Error(), "正在跑") {
		t.Fatalf("子树 running 应整单拒“正在跑”，实际 err=%v", err)
	}
	if _, ok := e.GetBranch(m.ID); !ok {
		t.Fatal("拒绝后父应在")
	}
	if _, ok := e.GetBranch(c.ID); !ok {
		t.Fatal("拒绝后子应在")
	}
	e.mu.Lock()
	delete(e.running, c.ID)
	e.mu.Unlock()
	if err := e.DeleteBranch(m.ID); err != nil {
		t.Fatalf("清标记后级联删应成功: %v", err)
	}
	if _, ok := e.GetBranch(m.ID); ok {
		t.Fatal("级联后父应没了")
	}
	if _, ok := e.GetBranch(c.ID); ok {
		t.Fatal("级联后子应没了")
	}
}

// TestArchiveBranch 归档/取消：状态翻转落盘，默认隐藏、带参查全量；
// 归档禁 Prompt/禁 spawn/禁 Revert；Depth0/不存在报错；重复标幂等。
func TestArchiveBranch(t *testing.T) {
	dir := t.TempDir()
	e := New(nil, transport.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	_ = e.CreateBranch(ctx, "main", []session.Workspace{{Path: dir}})
	b := e.CreateBranch(ctx, "b", nil)
	if err := e.ArchiveBranch(b.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	got, _ := e.GetBranch(b.ID)
	if got.Status != session.StatusArchived {
		t.Fatalf("状态应为 archived，实际 %s", got.Status)
	}
	if _, err := os.Stat(filepath.Join(dir, b.ID+".jsonl")); err != nil {
		t.Fatalf("归档文件应留盘: %v", err)
	}
	if _, err := e.Prompt(ctx, b.ID, "再来"); err == nil || !strings.Contains(err.Error(), "归档") {
		t.Fatalf("归档后 Prompt 应禁，实际 err=%v", err)
	}
	if _, _, err := e.Spawn(ctx, b.ID, "子", "做点事", session.KindWorker); err == nil {
		t.Fatal("归档后 Spawn 应禁")
	}
	if err := e.Revert(b.ID, 0); err == nil {
		t.Fatal("归档后 Revert 应禁")
	}
	if err := e.ArchiveBranch(b.ID, true); err != nil {
		t.Fatalf("重复归档应幂等 nil: %v", err)
	}
	if err := e.ArchiveBranch(b.ID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	if got, _ := e.GetBranch(b.ID); got.Status != session.StatusPending {
		t.Fatalf("取消后应回 pending，实际 %s", got.Status)
	}
	if err := e.ArchiveBranch("br_404", true); err == nil {
		t.Fatal("归档不存在应报错")
	}
	e.branches["root"] = &session.Branch{ID: "root", Depth: 0}
	if err := e.ArchiveBranch("root", true); err == nil {
		t.Fatal("Depth0 根筐不可归档")
	}
	// Load/List 带参：false 默认隐藏，true 查全量（重新归档后再验）。
	if err := e.ArchiveBranch(b.ID, true); err != nil {
		t.Fatal(err)
	}
	e2 := New(nil, transport.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadBranches(false); err != nil {
		t.Fatal(err)
	}
	for _, x := range e2.ListBranches(false) {
		if x.ID == b.ID {
			t.Fatalf("默认应隐藏 archived %s", b.ID)
		}
	}
	if _, ok := e2.GetBranch(b.ID); ok {
		t.Fatal("默认 map 里也不应有 archived")
	}
	e3 := New(nil, transport.NewEventBus(), tools.NewRegistry())
	e3.SetStoreDir(dir)
	if err := e3.LoadBranches(true); err != nil {
		t.Fatal(err)
	}
	got3, ok := e3.GetBranch(b.ID)
	if !ok || got3.Status != session.StatusArchived {
		t.Fatalf("全量应含 archived %s: %+v %v", b.ID, got3, ok)
	}
	if n := len(e3.ListBranches(true)); n < len(e2.ListBranches(false))+1 {
		t.Fatalf("全量应比默认多，默认 %d 全量 %d", len(e2.ListBranches(false)), n)
	}
}

// TestArchiveKeepsArchivedAfterRun 归档封存：跑中分支被归档后，
// runLoop 尾态（cancelled）不得覆盖 archived。
func TestArchiveKeepsArchivedAfterRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		w.WriteHeader(200)
	}))
	defer srv.Close()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), transport.NewEventBus(), tools.NewRegistry())
	b := e.CreateBranch(context.Background(), "慢任务", []session.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), b.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := e.ArchiveBranch(b.ID, true); err != nil {
		t.Fatal(err)
	}
	dead := time.Now().Add(10 * time.Second)
	for {
		got, _ := e.GetBranch(b.ID)
		e.mu.Lock()
		running := e.running[b.ID]
		e.mu.Unlock()
		if !running {
			if got.Status != session.StatusArchived {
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

// TestSetWorkspaces 事后绑定：替换+落盘 roundtrip（经 store 读回断言）；
// 非法路径整单拒绝、原值不动；跑中快拒、放行后可改。
func TestSetWorkspaces(t *testing.T) {
	dir := t.TempDir()
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	b := e.CreateBranch(ctx, "main", nil)
	ws := []session.Workspace{{Path: dir, Scope: []string{"a"}}}
	if err := e.SetWorkspaces(b.ID, ws); err != nil {
		t.Fatalf("绑定失败: %v", err)
	}
	got, _ := e.GetBranch(b.ID)
	if len(got.Workspaces) != 1 || got.Workspaces[0].Path != dir {
		t.Fatalf("内存未替换: %+v", got.Workspaces)
	}
	all, err := session.LoadAll(dir)
	if err != nil {
		t.Fatalf("LoadAll 失败: %v", err)
	}
	if len(all) != 1 || len(all[0].Workspaces) != 1 || all[0].Workspaces[0].Path != dir || len(all[0].Workspaces[0].Scope) != 1 {
		t.Fatalf("落盘回读不对: %+v", all)
	}
	if err := e.SetWorkspaces(b.ID, []session.Workspace{{Path: "rel/path"}}); err == nil || !strings.Contains(err.Error(), "绝对路径") {
		t.Fatalf("相对路径应拒，实际 err=%v", err)
	}
	if err := e.SetWorkspaces(b.ID, []session.Workspace{{Path: ""}}); err == nil {
		t.Fatal("空 Path 应拒")
	}
	got, _ = e.GetBranch(b.ID)
	if len(got.Workspaces) != 1 {
		t.Fatalf("拒绝后原值应不动: %+v", got.Workspaces)
	}
	if err := e.SetWorkspaces("br_404", ws); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("不存在应报错，实际 err=%v", err)
	}
	e.branches["root"] = &session.Branch{ID: "root", Depth: 0}
	if err := e.SetWorkspaces("root", ws); err == nil {
		t.Fatal("Depth0 根筐不可改")
	}
	l := e.branchLock(b.ID)
	l.Lock()
	if err := e.SetWorkspaces(b.ID, ws); err == nil || !strings.Contains(err.Error(), "正在跑") {
		l.Unlock()
		t.Fatalf("跑中应快拒，实际 err=%v", err)
	}
	l.Unlock()
	ws2 := []session.Workspace{{Path: dir, Repo: "r", ReadOnly: true}}
	if err := e.SetWorkspaces(b.ID, ws2); err != nil {
		t.Fatalf("放行后应可改: %v", err)
	}
	got, _ = e.GetBranch(b.ID)
	if len(got.Workspaces) != 1 || got.Workspaces[0].Repo != "r" || !got.Workspaces[0].ReadOnly {
		t.Fatalf("改后值不对: %+v", got.Workspaces)
	}
}
