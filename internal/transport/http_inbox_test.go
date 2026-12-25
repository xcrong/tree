package transport

import (
	"fmt"
	"sort"

	"github.com/xcrong/tree/internal/domain"
)

// 收件箱三个 ThreadStore 方法的 fakeStore 桩单独成文件：http_test.go 已近 1000 行红线
// （internal/guard TestFileLineLimit），按职责拆出，口径同 http_test.go 的 fakeStore。

// MarkThreadSeen/MarkAllThreadsSeen/ListInbox 是 fakeStore 满足 ThreadStore 的最小桩：
// 仿 Engine 口径（不存在 404、已读 no-op 不发事件），供 HTTP 层收件箱契约测试。
func (f *fakeStore) MarkThreadSeen(threadID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.threads[threadID]
	if !ok {
		return false, fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
	}
	if !t.Unread {
		return false, nil
	}
	t.Unread = false
	base, rev := t.Rev, t.Rev+1
	t.Rev = rev
	f.bus.Publish(Event{Type: EventThreadSeen, ThreadID: threadID, BranchID: t.BranchID, Rev: rev, BaseRev: base})
	return true, nil
}

func (f *fakeStore) MarkAllThreadsSeen() (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, t := range f.threads {
		if !t.Unread || t.Status == domain.StatusArchived {
			continue
		}
		t.Unread = false
		base, rev := t.Rev, t.Rev+1
		t.Rev = rev
		f.bus.Publish(Event{Type: EventThreadSeen, ThreadID: t.ID, BranchID: t.BranchID, Rev: rev, BaseRev: base})
		count++
	}
	return count, nil
}

func (f *fakeStore) ListInbox() []domain.Thread {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []domain.Thread{}
	for _, t := range f.threads {
		if t.Unread && t.Status != domain.StatusArchived {
			out = append(out, *t)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].DoneAt.Equal(out[j].DoneAt) {
			return out[i].DoneAt.After(out[j].DoneAt)
		}
		return domain.CompareThreadID(out[j].ID, out[i].ID) < 0
	})
	return out
}
