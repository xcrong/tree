package transport

import (
	"fmt"
	"log/slog"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
)

// 边注评论四个 ThreadStore 方法的 fakeStore 桩（与 engine/comments.go 同口径）：
// 供 HTTP 层既有测试满足接口，无装饰性单测。
func (f *fakeStore) checkCommentThreadLocked(threadID string) error {
	if _, ok := f.threads[threadID]; ok {
		return nil
	}
	if _, ok := f.subs[threadID]; ok {
		return nil
	}
	return fmt.Errorf("Thread %s 不存在%w", threadID, ErrNotFound)
}

func (f *fakeStore) loadCommentsLocked(threadID string) []domain.Comment {
	if f.storeDir == "" {
		return nil
	}
	list, err := domain.LoadComments(f.storeDir, threadID)
	if err != nil {
		slog.Warn("Thread 评论读失败，按空处理", "thread", threadID, "err", err.Error())
		return nil
	}
	return list
}

func (f *fakeStore) ListComments(threadID string) ([]domain.Comment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.checkCommentThreadLocked(threadID); err != nil {
		return nil, err
	}
	out := f.loadCommentsLocked(threadID)
	if out == nil {
		out = []domain.Comment{}
	}
	return out, nil
}

func (f *fakeStore) CreateComment(threadID string, in domain.CommentInput) (domain.Comment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.checkCommentThreadLocked(threadID); err != nil {
		return domain.Comment{}, err
	}
	c, err := domain.NewComment(threadID, in)
	if err != nil {
		return domain.Comment{}, err
	}
	if f.storeDir == "" {
		return domain.Comment{}, fmt.Errorf("Thread %s 评论存储未启用", threadID)
	}
	if err := domain.SaveComments(f.storeDir, threadID, append(f.loadCommentsLocked(threadID), c)); err != nil {
		return domain.Comment{}, err
	}
	f.bus.Publish(events.Event{Type: events.EventThreadCommentCreated, ThreadID: threadID, Payload: c})
	return c, nil
}

func (f *fakeStore) UpdateComment(threadID, commentID string, patch domain.CommentPatch) (domain.Comment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.checkCommentThreadLocked(threadID); err != nil {
		return domain.Comment{}, err
	}
	if f.storeDir == "" {
		return domain.Comment{}, fmt.Errorf("Thread %s 评论存储未启用", threadID)
	}
	list := f.loadCommentsLocked(threadID)
	idx := -1
	for i := range list {
		if list[i].ID == commentID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return domain.Comment{}, fmt.Errorf("评论 %s 不存在%w", commentID, ErrNotFound)
	}
	updated, err := domain.ApplyCommentPatch(list[idx], patch)
	if err != nil {
		return domain.Comment{}, err
	}
	list[idx] = updated
	if err := domain.SaveComments(f.storeDir, threadID, list); err != nil {
		return domain.Comment{}, err
	}
	f.bus.Publish(events.Event{Type: events.EventThreadCommentUpdated, ThreadID: threadID, Payload: updated})
	return updated, nil
}

func (f *fakeStore) DeleteComment(threadID, commentID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.checkCommentThreadLocked(threadID); err != nil {
		return err
	}
	if f.storeDir == "" {
		return fmt.Errorf("Thread %s 评论存储未启用", threadID)
	}
	list := f.loadCommentsLocked(threadID)
	kept := make([]domain.Comment, 0, len(list))
	found := false
	for _, c := range list {
		if c.ID == commentID {
			found = true
			continue
		}
		kept = append(kept, c)
	}
	if !found {
		return fmt.Errorf("评论 %s 不存在%w", commentID, ErrNotFound)
	}
	if err := domain.SaveComments(f.storeDir, threadID, kept); err != nil {
		return err
	}
	f.bus.Publish(events.Event{Type: events.EventThreadCommentDeleted, ThreadID: threadID, Payload: commentID})
	return nil
}
