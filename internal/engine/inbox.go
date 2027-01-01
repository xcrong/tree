package engine

import (
	"fmt"
	"sort"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
)

// clearUnreadLocked 清顶层 Thread 未读标记（调用方须持 e.mu）：
// 新 turn 起点调用，随调用方已有的 save 落盘，不额外 bump rev、不发事件。
func (e *Engine) clearUnreadLocked(threadID string) {
	if t, ok := e.threads[threadID]; ok {
		t.Unread = false
	}
}

// markTerminalUnreadLocked 在顶层 Thread 落终态时记完成时刻并按需标未读（调用方须持 e.mu）。
// Super 派发出去的 Thread 不标未读：它的终态结果（含 failed/needsUser）已由 done 块回传 Super，
// 归总管处置；人的注意力面（收件箱、侧栏未读点、标题/托盘计数）只留自己派的活与 Super 产出的事项。
// SubThread 无独立收件箱条目（完成回父的 WakeQueue），DoneAt 也不记。
func (e *Engine) markTerminalUnreadLocked(threadID string, isSub bool) {
	if isSub {
		return
	}
	t, ok := e.threads[threadID]
	if !ok {
		return
	}
	t.DoneAt = time.Now().UTC()
	if t.DispatchedBySuper != "" {
		return
	}
	t.Unread = true
}

// markThreadSeenStateLocked 只改内存并标脏（调用方须持 e.mu）：
// 单条路径随后发 thread.seen；批量路径在 withTxLocked 内调用并收齐变更，提交后再发包。
func (e *Engine) markThreadSeenStateLocked(t *domain.Thread) (base, rev uint64) {
	t.Unread = false
	base, rev = e.bumpRevLocked(t.ID)
	e.saveThreadLocked(t)
	return base, rev
}

// markThreadSeenLocked 把未读顶层 Thread 置已读：bump rev → 落盘 meta → 发 thread.seen（调用方须持 e.mu）。
// 返回变更前的 rev 与新 rev；未读本就为 false 时不调用，确保 no-op 不动 rev 也不发事件。
func (e *Engine) markThreadSeenLocked(t *domain.Thread) (base, rev uint64) {
	base, rev = e.markThreadSeenStateLocked(t)
	e.bus.Publish(events.Event{
		Type:     events.EventThreadSeen,
		ThreadID: t.ID,
		BranchID: t.BranchID,
		Rev:      rev,
		BaseRev:  base,
	})
	return base, rev
}

// MarkThreadSeen 把顶层 Thread 标为已读（用户看到终态结果）。
// 不存在回 ErrNotFound（与 ArchiveThread 同口径）；未读本就 false 回 (false,nil) 不发事件；
// 否则清 Unread → bump rev → 落盘 meta → 发 thread.seen → (true,nil)。SubThread 按不存在处理。
func (e *Engine) MarkThreadSeen(threadID string) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.threads[threadID]
	if !ok {
		return false, fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	if !t.Unread {
		return false, nil
	}
	e.markThreadSeenLocked(t)
	return true, nil
}

// MarkAllThreadsSeen 清掉全部未读顶层 Thread：整批合成单个状态库事务提交，
// 提交成功后再逐条发 thread.seen，回清掉的条数。
func (e *Engine) MarkAllThreadsSeen() (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	ids := make([]string, 0)
	for id, t := range e.threads {
		if t.Unread && t.Status != domain.StatusArchived {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return domain.CompareThreadID(ids[i], ids[j]) < 0 })
	type seenChange struct {
		t    *domain.Thread
		base uint64
		rev  uint64
	}
	changed := make([]seenChange, 0, len(ids))
	if err := e.withTxLocked(func() error {
		for _, id := range ids {
			th := e.threads[id]
			base, rev := e.markThreadSeenStateLocked(th)
			changed = append(changed, seenChange{t: th, base: base, rev: rev})
		}
		return nil
	}); err != nil {
		return 0, err
	}
	for _, c := range changed {
		e.bus.Publish(events.Event{
			Type:     events.EventThreadSeen,
			ThreadID: c.t.ID,
			BranchID: c.t.BranchID,
			Rev:      c.rev,
			BaseRev:  c.base,
		})
	}
	return len(ids), nil
}

// ListInbox 返回需要用户处理的顶层 Thread：等你决策（PendingAsk）排最前，
// 其后未读终态结果按 DoneAt 倒序（同一时刻 CompareThreadID 兜底）。
// 注意力分级：等决策 > 失败/完成未读——问题不答，活就停在那儿。
// Super 派发出去的 Thread（DispatchedBySuper 非空）整体不进本列表：它们的结果与待答都已
// 经 done 块回传 Super（见 notifySuper*），是总管的工作面，不是人的收件箱；Super 自身产出的事项照旧在内。
func (e *Engine) ListInbox() []domain.Thread {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]domain.Thread, 0)
	for _, t := range e.threads {
		if t.DispatchedBySuper != "" {
			continue
		}
		if (t.Unread || t.NeedsUser()) && t.Status != domain.StatusArchived {
			out = append(out, *t)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].NeedsUser() != out[j].NeedsUser() {
			return out[i].NeedsUser()
		}
		if out[i].NeedsUser() && out[j].NeedsUser() {
			// 都在等决策：先问的排前（等得最久的最急）。
			return out[i].PendingAsk.CreatedAt.Before(out[j].PendingAsk.CreatedAt)
		}
		if !out[i].DoneAt.Equal(out[j].DoneAt) {
			return out[i].DoneAt.After(out[j].DoneAt)
		}
		// DoneAt 同刻（含零值）：ID 大的（较新的 Thread）在前。
		return domain.CompareThreadID(out[j].ID, out[i].ID) < 0
	})
	return out
}
