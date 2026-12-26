package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// 删除顺序：必须先提交状态库删除、成功后才删盘。DB 删除失败时盘不删、内存回滚、错误返回调用方；
// 否则留下「盘已删、库行还在」的幽灵线程（重启后线程还在但消息全空）。
// 修复前（先删盘）本用例必挂：DeleteThread 返回 nil（flush 错被 warn 吞掉）、盘已删、内存已摘除。
func TestDeleteThreadKeepsDiskAndRollsBackWhenStateCommitFails(t *testing.T) {
	dir := t.TempDir()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	ws := t.TempDir()
	th := e.CreateThread(ctx, "t", []domain.Workspace{{Path: ws}})
	// 令状态库写失败：直接关掉底层 bbolt 句柄（e.state 仍指向已关库，Apply 必报错）。
	e.mu.Lock()
	st := e.state
	e.mu.Unlock()
	if err := st.Close(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}

	if err := e.DeleteThread(th.ID); err == nil {
		t.Fatal("状态库提交失败时 DeleteThread 应返回错误")
	}
	if _, ok := e.GetThread(th.ID); !ok {
		t.Fatal("DB 删除失败后应回滚内存：GetThread 应仍能查到")
	}
	e.mu.Lock()
	_, threadLeft := e.threads[th.ID]
	_, lockLeft := e.locks[th.ID]
	deletedFlag := e.deletedThreads[th.ID]
	e.mu.Unlock()
	if !threadLeft || !lockLeft || deletedFlag {
		t.Fatalf("回滚不全：thread=%v lock=%v deletedFlag=%v", threadLeft, lockLeft, deletedFlag)
	}
	if _, err := os.Stat(filepath.Join(dir, th.ID, "thread.jsonl")); err != nil {
		t.Fatalf("DB 删除失败时不得删盘，thread.jsonl 应仍在: %v", err)
	}

	// 重启后该线程仍在：DB 行没删，盘面也还在。
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	t.Cleanup(func() { _ = e2.CloseStateStore() })
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("重启 LoadThreads 失败: %v", err)
	}
	if _, ok := e2.GetThread(th.ID); !ok {
		t.Fatal("DB 删除失败后重启，该线程应仍在（库行没删）")
	}
}

// DeleteBranch 同口径：DB 删除提交失败时 Branch/Thread 盘面与 legacy br_N.json 都不删，
// 内存（branches/threads/deletedBranches）完整回滚，错误返回调用方。
func TestDeleteBranchKeepsDiskAndRollsBackWhenStateCommitFails(t *testing.T) {
	dir := t.TempDir()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	ws := t.TempDir()
	b, err := e.CreateBranch(ctx, "b", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch 失败: %v", err)
	}
	th := e.CreateThread(ctx, "t", []domain.Workspace{{Path: ws}})
	if err := e.AttachThread(b.ID, th.ID); err != nil {
		t.Fatalf("AttachThread 失败: %v", err)
	}
	// 造一份 legacy Branch 文件：DeleteBranchFile 也必须挪到 DB 提交成功之后。
	legacy := filepath.Join(dir, b.ID+".json")
	if err := os.WriteFile(legacy, []byte(`{"id":"`+b.ID+`","title":"b"}`), 0o600); err != nil {
		t.Fatalf("写 legacy Branch 文件失败: %v", err)
	}
	e.mu.Lock()
	st := e.state
	e.mu.Unlock()
	if err := st.Close(); err != nil {
		t.Fatalf("关状态库失败: %v", err)
	}

	if err := e.DeleteBranch(b.ID); err == nil {
		t.Fatal("状态库提交失败时 DeleteBranch 应返回错误")
	}
	if _, ok := e.GetBranch(b.ID); !ok {
		t.Fatal("DB 删除失败后应回滚内存：GetBranch 应仍能查到")
	}
	if _, ok := e.GetThread(th.ID); !ok {
		t.Fatal("DB 删除失败后应回滚内存：Thread 应仍能查到")
	}
	if _, err := os.Stat(filepath.Join(dir, th.ID, "thread.jsonl")); err != nil {
		t.Fatalf("DB 删除失败时不得删 Thread 盘面: %v", err)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("DB 删除失败时不得删 legacy Branch 文件: %v", err)
	}
	e.mu.Lock()
	_, deletedFlag := e.deletedBranches[b.ID]
	_, branchLeft := e.branches[b.ID]
	_, threadLeft := e.threads[th.ID]
	e.mu.Unlock()
	if !branchLeft || !threadLeft || deletedFlag {
		t.Fatalf("回滚不全：branch=%v thread=%v deletedFlag=%v", branchLeft, threadLeft, deletedFlag)
	}

	// 重启后 Branch 与 Thread 仍在。
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	t.Cleanup(func() { _ = e2.CloseStateStore() })
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("重启 LoadThreads 失败: %v", err)
	}
	if _, ok := e2.GetBranch(b.ID); !ok {
		t.Fatal("DB 删除失败后重启，Branch 应仍在")
	}
	if _, ok := e2.GetThread(th.ID); !ok {
		t.Fatal("DB 删除失败后重启，Thread 应仍在")
	}
}

// 批量事务：withTxLocked 内单点 save 只标脏不提交（此刻从状态库读到的仍是旧状态），最外层一次提交；
// AttachThread 跨 Branch 改挂（旧 Branch 摘除 + Thread 改挂 + 新 Branch 追加，修复前 3 次 flush）
// 只产生一次提交。
func TestTxDefersCommitToOneTransaction(t *testing.T) {
	dir := t.TempDir()
	e := New(nil, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	ctx := context.Background()
	ws := t.TempDir()
	th := e.CreateThread(ctx, "主", []domain.Workspace{{Path: ws}})
	t.Cleanup(func() { _ = e.CloseStateStore() })

	statusInDB := func(id string) domain.Status {
		rows, _, err := e.state.LoadAllMeta()
		if err != nil {
			t.Fatalf("读轻头行失败: %v", err)
		}
		for _, r := range rows {
			if r.ID == id {
				return r.Status
			}
		}
		return ""
	}
	commits := func() int {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.stateCommits
	}

	before := commits()
	e.mu.Lock()
	var midStatus domain.Status
	if err := e.withTxLocked(func() error {
		e.threads[th.ID].Status = domain.StatusRunning
		e.saveThreadLocked(e.threads[th.ID])
		// tx 内不得提前提交：此刻状态库里还是建 Thread 时的 pending。
		midStatus = statusInDB(th.ID)
		return nil
	}); err != nil {
		e.mu.Unlock()
		t.Fatalf("withTxLocked 失败: %v", err)
	}
	e.mu.Unlock()
	if midStatus != domain.StatusPending {
		t.Fatalf("tx 内 save 不得提前提交：DB 状态应仍为 %q，实际 %q", domain.StatusPending, midStatus)
	}
	if got := commits() - before; got != 1 {
		t.Fatalf("整个 tx 应恰好提交 1 次，实际 %d 次", got)
	}
	if st := statusInDB(th.ID); st != domain.StatusRunning {
		t.Fatalf("tx 结束后盘上应一次性生效，实际 DB 状态 %q", st)
	}

	// 稳态空脏集合早退：不产生提交。
	before = commits()
	e.mu.Lock()
	txErr := e.withTxLocked(func() error { return nil })
	e.mu.Unlock()
	if txErr != nil {
		t.Fatalf("空 tx 失败: %v", txErr)
	}
	if got := commits() - before; got != 0 {
		t.Fatalf("空脏集合应 0 提交，实际 %d 次", got)
	}

	// AttachThread 一次业务多步写（跨 Branch 改挂 = 旧 Branch 摘除 + Thread 改挂 + 新 Branch 追加）
	// 合成一个事务：修复前是 3 次 flushStateLocked（3 次提交）。
	b1, err := e.CreateBranch(ctx, "b1", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch b1 失败: %v", err)
	}
	b2, err := e.CreateBranch(ctx, "b2", []domain.Workspace{{Path: ws}})
	if err != nil {
		t.Fatalf("CreateBranch b2 失败: %v", err)
	}
	if err := e.AttachThread(b2.ID, th.ID); err != nil {
		t.Fatalf("AttachThread b2 失败: %v", err)
	}
	before = commits()
	if err := e.AttachThread(b1.ID, th.ID); err != nil {
		t.Fatalf("AttachThread b1 失败: %v", err)
	}
	if got := commits() - before; got != 1 {
		t.Fatalf("AttachThread（旧 Branch 摘除+改挂+新 Branch 追加）应合成 1 次提交，实际 %d 次", got)
	}
	// 盘面三处变更同时生效：Thread 归属 b1、b1 清单有它、b2 清单已摘除。
	rows, _, err := e.state.LoadAllMeta()
	if err != nil {
		t.Fatalf("读轻头行失败: %v", err)
	}
	owner := ""
	for _, r := range rows {
		if r.ID == th.ID {
			owner = r.BranchID
		}
	}
	if owner != b1.ID {
		t.Fatalf("盘上 Thread 归属应为 %s，实际 %q", b1.ID, owner)
	}
	bs, err := e.state.LoadBranches(map[string]bool{th.ID: true}, nil)
	if err != nil {
		t.Fatalf("读 Branch 行失败: %v", err)
	}
	gotB1, gotB2 := false, false
	for _, bb := range bs {
		for _, id := range bb.ThreadIDs {
			if id != th.ID {
				continue
			}
			if bb.ID == b1.ID {
				gotB1 = true
			}
			if bb.ID == b2.ID {
				gotB2 = true
			}
		}
	}
	if !gotB1 || gotB2 {
		t.Fatalf("盘上 Branch 清单应同时生效（b1 含 th=%v、b2 已摘除=%v）", gotB1, !gotB2)
	}
}
