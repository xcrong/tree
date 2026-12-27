package engine

import (
	"context"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// MarkAllThreadsSeen 把整批未读合成一个状态库事务提交（N 次 → 1 次），事务成功后
// 每条恰好发一次 thread.seen 且 Rev/BaseRev 与盘上一致；单条 MarkThreadSeen 行为不变。
// 修前必红依据：旧实现循环里逐条 markThreadSeenLocked 真提交，commits 增量 == N（应为 1）。
func TestMarkAllThreadsSeenCommitsOnceAndPublishesAll(t *testing.T) {
	dir := t.TempDir()
	bus := events.NewEventBus()
	e := New(nil, bus, tools.NewRegistry())
	e.SetStoreDir(dir)
	t.Cleanup(func() { _ = e.CloseStateStore() })
	ctx := context.Background()
	ws := t.TempDir()

	const batch = 5
	ids := make([]string, 0, batch+1)
	for i := 0; i <= batch; i++ {
		th := e.CreateThread(ctx, "未读", []domain.Workspace{{Path: ws}})
		ids = append(ids, th.ID)
	}
	base := make(map[string]uint64, len(ids))
	e.mu.Lock()
	for _, id := range ids {
		th := e.threads[id]
		th.Unread = true
		th.Status = domain.StatusSucceeded
		base[id] = th.Rev
		e.saveThreadLocked(th)
	}
	e.mu.Unlock()

	sub := subscribeEvents(t, bus)
	drainSeen := func() []events.Event {
		t.Helper()
		var seen []events.Event
		timeout := time.After(2 * time.Second)
		for {
			select {
			case ev := <-sub:
				if ev.Type == events.EventThreadSeen {
					seen = append(seen, ev)
				}
			case <-timeout:
				return seen
			}
		}
	}
	commits := func() int {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.stateCommits
	}

	// 单条路径：1 次提交、恰好 1 条 thread.seen，rev 链正确。
	before := commits()
	ok, err := e.MarkThreadSeen(ids[0])
	if err != nil || !ok {
		t.Fatalf("MarkThreadSeen 应成功标已读，实际 ok=%v err=%v", ok, err)
	}
	if got := commits() - before; got != 1 {
		t.Fatalf("单条 MarkThreadSeen 应 1 次提交，实际 %d", got)
	}
	seen := drainSeen()
	if len(seen) != 1 || seen[0].ThreadID != ids[0] ||
		seen[0].BaseRev != base[ids[0]] || seen[0].Rev != base[ids[0]]+1 {
		t.Fatalf("单条路径应恰好发一条 thread.seen 且 rev 链正确，实际 %+v", seen)
	}

	// 批量路径：5 条未读只提交 1 次，5 条事件不漏不重。
	before = commits()
	n, err := e.MarkAllThreadsSeen()
	if err != nil || n != batch {
		t.Fatalf("MarkAllThreadsSeen 应清掉 %d 条，实际 %d err=%v", batch, n, err)
	}
	if got := commits() - before; got != 1 {
		t.Fatalf("批量清未读应只提交 1 次状态库事务（修前 %d 次），实际 %d 次", batch, got)
	}
	seen = drainSeen()
	if len(seen) != batch {
		t.Fatalf("批量应恰好发 %d 条 thread.seen，实际 %d 条", batch, len(seen))
	}
	gotSeen := make(map[string]events.Event, len(seen))
	for _, ev := range seen {
		if _, dup := gotSeen[ev.ThreadID]; dup {
			t.Fatalf("thread.seen 重复发布：%s", ev.ThreadID)
		}
		gotSeen[ev.ThreadID] = ev
	}
	for _, id := range ids[1:] {
		ev, ok := gotSeen[id]
		if !ok {
			t.Fatalf("缺少 %s 的 thread.seen 事件", id)
		}
		if ev.BaseRev != base[id] || ev.Rev != base[id]+1 || ev.BranchID != "" {
			t.Fatalf("%s 的 thread.seen rev/branch 不对：%+v", id, ev)
		}
	}

	// 事件发出前 rev 已落盘；重复调用 no-op（不再提交、不再发事件）。
	rows, _, err := e.state.LoadAllMeta()
	if err != nil || len(rows) != len(ids) {
		t.Fatalf("读盘上轻头行失败：%d 行 err=%v", len(rows), err)
	}
	for _, r := range rows {
		if r.Unread || r.Rev != base[r.ID]+1 {
			t.Fatalf("盘上 %s 应为已读且 rev=%d，实际 %+v", r.ID, base[r.ID]+1, r)
		}
	}
	before = commits()
	if n, err := e.MarkAllThreadsSeen(); err != nil || n != 0 {
		t.Fatalf("重复清未读应 no-op，实际 %d err=%v", n, err)
	}
	if got := commits() - before; got != 0 {
		t.Fatalf("重复清未读不得提交，实际 %d 次", got)
	}
	if extra := drainSeen(); len(extra) != 0 {
		t.Fatalf("重复清未读不得发事件，实际 %+v", extra)
	}
}
