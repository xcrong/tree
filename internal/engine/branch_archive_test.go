package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// seedBranchTree 造一棵测试用 Branch 子树（直接写内存/轻头，不起 runLoop，避免假 provider 噪声）：
// root1(succeeded, unread, 带 WakeQueue) + 其子 sub1(failed)，root2(failed)，root3(先前已单独归档)。
// 返回 root1 / root2 / root3 / sub1 的 ID。
func seedBranchTree(t *testing.T, e *Engine, branchID string, ws []domain.Workspace) (root1, root2, root3, subID string) {
	t.Helper()
	mk := func(title string, st domain.Status) string {
		th, err := e.CreateBranchThread(branchID, title, ws, "", "", "")
		if err != nil {
			t.Fatalf("CreateBranchThread(%s) 失败: %v", title, err)
		}
		e.mu.Lock()
		e.threads[th.ID].Status = st
		e.mu.Unlock()
		return th.ID
	}
	root1 = mk("根一", domain.StatusSucceeded)
	root2 = mk("根二", domain.StatusFailed)
	root3 = mk("先前已归档", domain.StatusArchived)
	const sid = "th_sub_branch_archive"
	subID = sid
	e.mu.Lock()
	e.threads[root1].Unread = true
	e.threads[root1].WakeQueue = []domain.Block{{Kind: "text", Text: "待消费回调"}}
	e.subThreads[subID] = &domain.SubThread{
		ID: subID, ParentThreadID: root1, BranchID: branchID,
		Kind: domain.KindWorker, Title: "子一", Status: domain.StatusFailed,
	}
	e.threads[root1].Children = append(e.threads[root1].Children, subID)
	// root3 模拟「归档 Branch 之前已单独归档」：保留自己的归档前状态与归属（= 自己 ID）。
	e.threads[root3].PreArchiveStatus = domain.StatusSucceeded
	e.threads[root3].ArchiveID = root3
	e.saveSubThreadLocked(e.subThreads[subID])
	e.saveThreadLocked(e.threads[root1])
	e.saveThreadLocked(e.threads[root3])
	// 刚改的 root2 status 也落盘（saveThreadLocked 走轻头 dirty）。
	e.saveThreadLocked(e.threads[root2])
	e.mu.Unlock()
	return root1, root2, root3, subID
}

// TestArchiveBranchCascadesSubtree 归档 Branch 级联归档其下整棵子树（Thread + SubThread）：
// 记 PreArchiveStatus/ArchiveID（归属=各自顶层 Thread ID）、清 unread/wakeQueue、Branch.Archived=true；
// 已单独归档的 root3 保持自己的归档前状态与归属（幂等不覆盖）；事件先级联 thread.archived 后 branch.archived。
func TestArchiveBranchCascadesSubtree(t *testing.T) {
	ws := t.TempDir()
	bus := events.NewEventBus()
	e := New(nil, bus, tools.NewRegistry())
	e.SetStoreDir(t.TempDir())
	ctx := context.Background()
	b, err := e.CreateBranch(ctx, "b", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	root1, root2, root3, subID := seedBranchTree(t, e, b.ID, nil)
	ch := subscribeEvents(t, bus)

	if err := e.ArchiveBranch(b.ID, true); err != nil {
		t.Fatalf("ArchiveBranch(true) 失败: %v", err)
	}
	gotB, ok := e.GetBranch(b.ID)
	if !ok || !gotB.Archived {
		t.Fatalf("Branch 应置 archived，实际 ok=%v archived=%v", ok, gotB.Archived)
	}
	for _, c := range []struct {
		id, wantPre, wantStamp string
	}{
		{root1, string(domain.StatusSucceeded), root1},
		{root2, string(domain.StatusFailed), root2},
		{subID, string(domain.StatusFailed), root1},
		{root3, string(domain.StatusSucceeded), root3},
	} {
		var st domain.Status
		var pre, stamp string
		if s, ok := e.GetSubThread(c.id); ok {
			st, pre, stamp = s.Status, string(s.PreArchiveStatus), s.ArchiveID
		} else {
			th, ok := e.GetThread(c.id)
			if !ok {
				t.Fatalf("找不到 %s", c.id)
			}
			st, pre, stamp = th.Status, string(th.PreArchiveStatus), th.ArchiveID
		}
		if st != domain.StatusArchived || pre != c.wantPre || stamp != c.wantStamp {
			t.Fatalf("%s 归档后应 archived/pre=%s/stamp=%s，实际 status=%s pre=%s stamp=%s", c.id, c.wantPre, c.wantStamp, st, pre, stamp)
		}
	}
	if th, _ := e.GetThread(root1); th.Unread || len(th.WakeQueue) != 0 {
		t.Fatalf("归档应清 unread/wakeQueue，实际 unread=%v wake=%d", th.Unread, len(th.WakeQueue))
	}

	// 事件：3 条真翻转的 thread.archived（root3 早已归档不算）+ 最后一条 branch.archived(true)。
	var threadIDs []string
	deadline := time.After(2 * time.Second)
	sawBranch := false
	for !sawBranch {
		select {
		case ev := <-ch:
			if ev.Type == events.EventThreadArchived {
				if ev.BranchID != b.ID || ev.Payload != true || ev.Rev == 0 {
					t.Fatalf("thread.archived 载荷不符: %+v", ev)
				}
				threadIDs = append(threadIDs, ev.ThreadID)
				continue
			}
			if ev.Type == events.EventBranchArchived {
				if ev.BranchID != b.ID || ev.Payload != true || ev.ThreadID != "" {
					t.Fatalf("branch.archived 载荷不符: %+v", ev)
				}
				sawBranch = true
			}
		case <-deadline:
			t.Fatalf("未等到 branch.archived（已收 thread 事件 %v）", threadIDs)
		}
	}
	want := map[string]bool{root1: true, root2: true, subID: true}
	if len(threadIDs) != len(want) {
		t.Fatalf("thread.archived 应恰 %d 条（不含已归档的 root3），实际 %v", len(want), threadIDs)
	}
	for _, id := range threadIDs {
		if !want[id] {
			t.Fatalf("thread.archived 含不该出现的 %s: %v", id, threadIDs)
		}
	}
}

// TestArchiveBranchUnarchiveKeepsThreadsArchived 取消归档 Branch 只恢复 Branch 自身：
// threads 保持归档（PreArchiveStatus/归属都还在），随后可逐条按归属解封自己的子树。
func TestArchiveBranchUnarchiveKeepsThreadsArchived(t *testing.T) {
	ws := t.TempDir()
	bus := events.NewEventBus()
	e := New(nil, bus, tools.NewRegistry())
	ctx := context.Background()
	b, err := e.CreateBranch(ctx, "b", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	root1, root2, _, subID := seedBranchTree(t, e, b.ID, nil)
	if err := e.ArchiveBranch(b.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	ch := subscribeEvents(t, bus)
	if err := e.ArchiveBranch(b.ID, false); err != nil {
		t.Fatalf("取消归档 Branch 失败: %v", err)
	}
	gotB, _ := e.GetBranch(b.ID)
	if gotB.Archived {
		t.Fatal("取消归档后 Branch.Archived 应为 false")
	}
	// threads 保持归档（不复活）。
	if th, _ := e.GetThread(root1); th.Status != domain.StatusArchived || th.PreArchiveStatus != domain.StatusSucceeded {
		t.Fatalf("取消归档 Branch 不得动 threads：root1 status=%s pre=%s", th.Status, th.PreArchiveStatus)
	}
	if sub, _ := e.GetSubThread(subID); sub.Status != domain.StatusArchived {
		t.Fatalf("取消归档 Branch 不得动 SubThread：status=%s", sub.Status)
	}
	if th, _ := e.GetThread(root2); th.Status != domain.StatusArchived {
		t.Fatalf("取消归档 Branch 不得动 root2：status=%s", th.Status)
	}
	// 只发一条 branch.archived(false)，不发任何 thread.archived。
	select {
	case ev := <-ch:
		if ev.Type != events.EventBranchArchived || ev.Payload != false || ev.BranchID != b.ID {
			t.Fatalf("取消归档 Branch 应只发 branch.archived(false)，实际 %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 branch.archived(false)")
	}
	// 同端/跨端随后单条取消归档 root1：按归属解封 own 子树（root1 + sub1），root2 仍是归档。
	if err := e.ArchiveThread(root1, false); err != nil {
		t.Fatalf("单条取消归档 root1 失败: %v", err)
	}
	if th, _ := e.GetThread(root1); th.Status != domain.StatusSucceeded {
		t.Fatalf("root1 应还原 succeeded，实际 %s", th.Status)
	}
	if sub, _ := e.GetSubThread(subID); sub.Status != domain.StatusFailed {
		t.Fatalf("sub1 应随 root1 还原 failed，实际 %s", sub.Status)
	}
	if th, _ := e.GetThread(root2); th.Status != domain.StatusArchived {
		t.Fatalf("root2 不属 root1 归属，应保持 archived，实际 %s", th.Status)
	}
}

// TestArchiveBranchIdempotentSingleCommit 幂等 + 原子：一次归档把 Branch 与整棵子树合进单个状态库事务
// （stateCommits 恰 +1）；重复归档/重复取消归档 no-op 且不发事件；不存在报 ErrNotFound。
func TestArchiveBranchIdempotentSingleCommit(t *testing.T) {
	ws := t.TempDir()
	bus := events.NewEventBus()
	e := New(nil, bus, tools.NewRegistry())
	e.SetStoreDir(t.TempDir())
	ctx := context.Background()
	b, err := e.CreateBranch(ctx, "b", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	seedBranchTree(t, e, b.ID, nil)
	commits := func() int {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.stateCommits
	}
	before := commits()
	if err := e.ArchiveBranch(b.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	if got := commits() - before; got != 1 {
		t.Fatalf("Branch 归档 + 整棵子树应合成 1 次事务提交，实际 %d", got)
	}
	ch := subscribeEvents(t, bus)
	if err := e.ArchiveBranch(b.ID, true); err != nil {
		t.Fatalf("重复归档应幂等 nil: %v", err)
	}
	if err := e.ArchiveBranch(b.ID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	if err := e.ArchiveBranch(b.ID, false); err != nil {
		t.Fatalf("重复取消归档应幂等 nil: %v", err)
	}
	// 负向断言（重复归档/重复取消归档不再发事件）：观察窗内应只有那一条 branch.archived(false)。
	deadline := time.After(150 * time.Millisecond)
	for {
		select {
		case ev := <-ch:
			if ev.Type != events.EventBranchArchived || ev.Payload != false {
				t.Fatalf("幂等路径不该发事件，实际 %+v", ev)
			}
		case <-deadline:
			goto done
		}
	}
done:
	if err := e.ArchiveBranch("br_404", true); !errors.Is(err, apicontract.ErrNotFound) {
		t.Fatalf("归档不存在 Branch 应回 ErrNotFound，实际 %v", err)
	}
}

// TestArchiveBranchRunningAllowed 归档 Branch 允许运行中（与 ArchiveThread 同口径：中断语义，不是 Delete 的 409）：
// 调 cancelDFS 中断在途子树，Branch 与 Thread 照样翻归档。
func TestArchiveBranchRunningAllowed(t *testing.T) {
	ws := t.TempDir()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	ctx := context.Background()
	b, err := e.CreateBranch(ctx, "b", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	th, err := e.CreateBranchThread(b.ID, "跑中", nil, "", "", "")
	if err != nil {
		t.Fatalf("CreateBranchThread 失败: %v", err)
	}
	e.mu.Lock()
	e.threads[th.ID].Status = domain.StatusRunning
	e.running[th.ID] = true
	cancelled := false
	e.cancels[th.ID] = func() { cancelled = true }
	e.mu.Unlock()
	if err := e.ArchiveBranch(b.ID, true); err != nil {
		t.Fatalf("运行中 Branch 应可归档（中断语义），实际 err=%v", err)
	}
	if !cancelled {
		t.Fatal("归档运行中 Branch 应 cancelDFS 中断在途")
	}
	if got, _ := e.GetThread(th.ID); got.Status != domain.StatusArchived || got.PreArchiveStatus != domain.StatusRunning {
		t.Fatalf("跑中 Thread 应归档并记下归档前状态 running，实际 status=%s pre=%s", got.Status, got.PreArchiveStatus)
	}
	if gotB, _ := e.GetBranch(b.ID); !gotB.Archived {
		t.Fatal("Branch 应已归档")
	}
}

// TestArchiveBranchPersistsAcrossRestart 归档/取消归档状态随状态库落盘跨重启保留（含 thread 的归档前状态与归属）。
func TestArchiveBranchPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	ws := t.TempDir()
	e1 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	ctx := context.Background()
	b, err := e1.CreateBranch(ctx, "b", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	root1, root2, _, subID := seedBranchTree(t, e1, b.ID, nil)
	if err := e1.ArchiveBranch(b.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	if err := e1.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}

	open := func() *Engine {
		e := New(nil, events.NewEventBus(), tools.NewRegistry())
		e.SetStoreDir(dir)
		if err := e.LoadThreads(true); err != nil {
			t.Fatalf("LoadThreads 失败: %v", err)
		}
		return e
	}
	e2 := open()
	t.Cleanup(func() { _ = e2.CloseStateStore() })
	if got, ok := e2.GetBranch(b.ID); !ok || !got.Archived {
		t.Fatalf("重启后 Branch 应保持 archived，实际 ok=%v archived=%v", ok, got.Archived)
	}
	if got, ok := e2.GetThread(root1); !ok || got.Status != domain.StatusArchived || got.PreArchiveStatus != domain.StatusSucceeded || got.ArchiveID != root1 {
		t.Fatalf("重启后 root1 归档态/归档前状态/归属应保留，实际 ok=%v status=%s pre=%s stamp=%q", ok, got.Status, got.PreArchiveStatus, got.ArchiveID)
	}
	if got, ok := e2.GetSubThread(subID); !ok || got.Status != domain.StatusArchived || got.PreArchiveStatus != domain.StatusFailed || got.ArchiveID != root1 {
		t.Fatalf("重启后 sub1 归档态应保留，实际 ok=%v status=%s pre=%s stamp=%q", ok, got.Status, got.PreArchiveStatus, got.ArchiveID)
	}
	// 重启后取消归档 Branch：Branch 恢复活跃，threads 仍归档。
	if err := e2.ArchiveBranch(b.ID, false); err != nil {
		t.Fatalf("重启后取消归档 Branch 失败: %v", err)
	}
	if got, _ := e2.GetBranch(b.ID); got.Archived {
		t.Fatal("取消归档后 Branch 应恢复活跃")
	}
	if got, _ := e2.GetThread(root2); got.Status != domain.StatusArchived {
		t.Fatalf("取消归档 Branch 后 threads 应保持归档，实际 %s", got.Status)
	}
	if err := e2.CloseStateStore(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}
	e3 := open()
	t.Cleanup(func() { _ = e3.CloseStateStore() })
	if got, ok := e3.GetBranch(b.ID); !ok || got.Archived {
		t.Fatalf("重启后取消归档的 Branch 应保持活跃，实际 ok=%v archived=%v", ok, got.Archived)
	}
	if got, _ := e3.GetThread(root1); got.Status != domain.StatusArchived {
		t.Fatalf("重启后线程仍应归档，实际 %s", got.Status)
	}
}

// TestArchivedBranchRefusesNewThreads 已归档 Branch 拒绝新建/挂载 Thread（409 口径 ErrConflict），
// 取消归档 Branch 后恢复可建；已归档 Branch 仍可硬删（DeleteBranch 语义不变）。
func TestArchivedBranchRefusesNewThreads(t *testing.T) {
	ws := t.TempDir()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	ctx := context.Background()
	b, err := e.CreateBranch(ctx, "b", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	other, err := e.CreateBranch(ctx, "other", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch other 失败: %v", err)
	}
	otherTh, err := e.CreateBranchThread(other.ID, "别处", nil, "", "", "")
	if err != nil {
		t.Fatalf("CreateBranchThread other 失败: %v", err)
	}
	if err := e.ArchiveBranch(b.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	if _, err := e.CreateBranchThread(b.ID, "x", nil, "", "", ""); !errors.Is(err, apicontract.ErrConflict) {
		t.Fatalf("已归档 Branch 新建 Thread 应 409，实际 %v", err)
	}
	if err := e.AttachThread(b.ID, otherTh.ID); !errors.Is(err, apicontract.ErrConflict) {
		t.Fatalf("已归档 Branch 挂载 Thread 应 409，实际 %v", err)
	}
	if err := e.ArchiveBranch(b.ID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	if _, err := e.CreateBranchThread(b.ID, "x", nil, "", "", ""); err != nil {
		t.Fatalf("取消归档 Branch 后应可新建 Thread，实际 %v", err)
	}
}

// TestSuperTreeListExcludesArchivedBranch 归档 Branch 及其下会话退出 tree_list（与归档 Thread 同观感）；
// 取消归档 Branch（threads 仍归档）后 Branch 回到列表、线程仍不出现（归档态未变），
// tree_search 仍能搜到归档 Branch 下的会话。
func TestSuperTreeListExcludesArchivedBranch(t *testing.T) {
	ws := t.TempDir()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	ctx := context.Background()
	b, err := e.CreateBranch(ctx, "已归档分支", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	keep, err := e.CreateBranch(ctx, "活跃分支", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch keep 失败: %v", err)
	}
	root1, _, _, subID := seedBranchTree(t, e, b.ID, nil)
	if err := e.ArchiveBranch(b.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	type listOut struct {
		Branches []map[string]any `json:"branches"`
		Threads  []map[string]any `json:"threads"`
	}
	parse := func() (listOut, map[string]bool) {
		res := e.runTreeListTool()
		if res.IsErr {
			t.Fatalf("tree_list 失败: %s", res.Output)
		}
		var out listOut
		if err := json.Unmarshal([]byte(res.Output), &out); err != nil {
			t.Fatalf("tree_list 非 JSON: %v %s", err, res.Output)
		}
		ids := map[string]bool{}
		for _, th := range out.Threads {
			if id, _ := th["id"].(string); id != "" {
				ids[id] = true
			}
		}
		return out, ids
	}
	out, ids := parse()
	for _, br := range out.Branches {
		if br["id"] == b.ID {
			t.Fatalf("tree_list 不应含已归档 Branch %s: %s", b.ID, res2s(out))
		}
	}
	foundKeep := false
	for _, br := range out.Branches {
		if br["id"] == keep.ID {
			foundKeep = true
		}
	}
	if !foundKeep {
		t.Fatalf("tree_list 应含活跃 Branch %s", keep.ID)
	}
	if ids[root1] || ids[subID] {
		t.Fatalf("tree_list 不应含已归档 Branch 下会话: root1=%v sub=%v", ids[root1], ids[subID])
	}
	// 取消归档 Branch 后 Branch 回到 list，但 threads 保持归档 → 仍不出现在线程行里。
	if err := e.ArchiveBranch(b.ID, false); err != nil {
		t.Fatalf("取消归档 Branch 失败: %v", err)
	}
	out, ids = parse()
	foundB := false
	for _, br := range out.Branches {
		if br["id"] == b.ID {
			foundB = true
			if br["threadCount"] != float64(0) {
				t.Fatalf("取消归档 Branch 后 threadCount 应为 0（threads 仍归档），实际 %v", br["threadCount"])
			}
		}
	}
	if !foundB {
		t.Fatalf("取消归档后 Branch %s 应回到 tree_list", b.ID)
	}
	if ids[root1] {
		t.Fatalf("取消归档 Branch 不应复活其下归档 Thread %s", root1)
	}
	// 归档会话仍可经 tree_search 找到（search 扫描面不按归档过滤）。
	sres := e.runTreeSearchTool(map[string]any{"query": "根一"})
	if sres.IsErr {
		t.Fatalf("tree_search 失败: %s", sres.Output)
	}
	if !strings.Contains(sres.Output, root1) {
		t.Fatalf("tree_search 应命中已归档 Branch 下会话 %s: %s", root1, sres.Output)
	}
}

func res2s(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
