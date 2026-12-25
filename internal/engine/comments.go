package engine

import (
	"fmt"
	"log/slog"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
)

// 边注评论：独立于消息流与 meta.json 的展示/批注对象，集中落在 bbolt 状态库 comments 桶。
// 评论变更不 bump Thread.Rev、不写轻头；读-改-写全程在 e.mu 下串行，
// 落盘成功后发 thread.comment_* 事件经既有 SSE 同步其它标签页。

func (e *Engine) commentBranchLocked(threadID string) string {
	if t, ok := e.threads[threadID]; ok {
		return t.BranchID
	}
	if s, ok := e.subThreads[threadID]; ok {
		return s.BranchID
	}
	return ""
}

func (e *Engine) checkCommentThreadLocked(threadID string) error {
	if _, ok := e.threads[threadID]; ok {
		return nil
	}
	if _, ok := e.subThreads[threadID]; ok {
		return nil
	}
	return fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
}

// loadCommentsLocked 读状态库（展示路径用）；读失败记日志按空处理（不阻断 Thread 展示）。
// 调用方须持 e.mu。
func (e *Engine) loadCommentsLocked(threadID string) []domain.Comment {
	if e.state == nil {
		return nil
	}
	comments, err := e.state.LoadComments(threadID)
	if err != nil {
		slog.Warn("Thread 评论读失败，按空处理", "thread", threadID, "err", err.Error())
		return nil
	}
	return comments
}

// loadCommentsStrictLocked 读状态库（变更路径用）：读失败/数据损坏一律返回 error，
// 绝不按空继续写——否则一次 Create/Update/Delete 会把既有评论静默覆盖掉。
// 调用方须持 e.mu。
func (e *Engine) loadCommentsStrictLocked(threadID string) ([]domain.Comment, error) {
	if e.state == nil {
		return nil, fmt.Errorf("Thread %s 评论存储未启用", threadID)
	}
	return e.state.LoadComments(threadID)
}

// saveCommentsLocked 标脏评论并同步 flush；保存失败必须回 error 给调用方（不静默）。
// 调用方须持 e.mu。
func (e *Engine) saveCommentsLocked(threadID string, list []domain.Comment) error {
	if e.state == nil {
		return fmt.Errorf("Thread %s 评论存储未启用", threadID)
	}
	delete(e.deletedThreads, threadID)
	e.dirtyComments[threadID] = list
	return e.flushStateLocked()
}

// ListComments 返回该 Thread（Thread/SubThread 共用 th_ 目录）的全部评论；不存在回 ErrNotFound。
func (e *Engine) ListComments(threadID string) ([]domain.Comment, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkCommentThreadLocked(threadID); err != nil {
		return nil, err
	}
	out := e.loadCommentsLocked(threadID)
	if out == nil {
		out = []domain.Comment{}
	}
	return out, nil
}

// CreateComment 校验并追加一条边注评论，原子落盘后发 thread.comment_created。
func (e *Engine) CreateComment(threadID string, in domain.CommentInput) (domain.Comment, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkCommentThreadLocked(threadID); err != nil {
		return domain.Comment{}, err
	}
	c, err := domain.NewComment(threadID, in)
	if err != nil {
		return domain.Comment{}, err
	}
	prev, err := e.loadCommentsStrictLocked(threadID)
	if err != nil {
		return domain.Comment{}, err
	}
	list := append(prev, c)
	if err := e.saveCommentsLocked(threadID, list); err != nil {
		return domain.Comment{}, err
	}
	e.bus.Publish(events.Event{
		Type:     events.EventThreadCommentCreated,
		ThreadID: threadID,
		BranchID: e.commentBranchLocked(threadID),
		Payload:  c,
	})
	return c, nil
}

// UpdateComment 按 ID 改正文/状态，原子落盘后发 thread.comment_updated；评论不存在回 ErrNotFound。
func (e *Engine) UpdateComment(threadID, commentID string, patch domain.CommentPatch) (domain.Comment, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkCommentThreadLocked(threadID); err != nil {
		return domain.Comment{}, err
	}
	list, err := e.loadCommentsStrictLocked(threadID)
	if err != nil {
		return domain.Comment{}, err
	}
	idx := -1
	for i := range list {
		if list[i].ID == commentID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return domain.Comment{}, fmt.Errorf("评论 %s 不存在%w", commentID, apicontract.ErrNotFound)
	}
	updated, err := domain.ApplyCommentPatch(list[idx], patch)
	if err != nil {
		return domain.Comment{}, err
	}
	list[idx] = updated
	if err := e.saveCommentsLocked(threadID, list); err != nil {
		return domain.Comment{}, err
	}
	e.bus.Publish(events.Event{
		Type:     events.EventThreadCommentUpdated,
		ThreadID: threadID,
		BranchID: e.commentBranchLocked(threadID),
		Payload:  updated,
	})
	return updated, nil
}

// DeleteComment 按 ID 删除评论，原子落盘后发 thread.comment_deleted（Payload 为评论 ID）；评论不存在回 ErrNotFound。
func (e *Engine) DeleteComment(threadID, commentID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkCommentThreadLocked(threadID); err != nil {
		return err
	}
	list, err := e.loadCommentsStrictLocked(threadID)
	if err != nil {
		return err
	}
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
		return fmt.Errorf("评论 %s 不存在%w", commentID, apicontract.ErrNotFound)
	}
	if err := e.saveCommentsLocked(threadID, kept); err != nil {
		return err
	}
	e.bus.Publish(events.Event{
		Type:     events.EventThreadCommentDeleted,
		ThreadID: threadID,
		BranchID: e.commentBranchLocked(threadID),
		Payload:  commentID,
	})
	return nil
}
