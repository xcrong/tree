package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
)

// ForkTitlePrefix 是分叉出的新 Thread 标题前缀：🌿 紧贴源 Thread 原标题，
// 侧栏一眼能看出它是从哪条分叉出来的；非占位标题，首轮不再自动改名。
const ForkTitlePrefix = "🌿"

// cloneMessagePrefix 深拷消息前缀（含各 Block 与 Compact/Quote 指针），
// 新 Thread 与源 Thread 不共享任何消息/块指针，后续改动互不影响。
func cloneMessagePrefix(msgs []domain.Message) []domain.Message {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]domain.Message, len(msgs))
	for i, m := range msgs {
		out[i] = domain.Message{Role: m.Role, At: m.At}
		if m.Blocks == nil {
			continue
		}
		out[i].Blocks = make([]domain.Block, len(m.Blocks))
		for j, b := range m.Blocks {
			cb := b
			if b.Compact != nil {
				cc := *b.Compact
				cb.Compact = &cc
			}
			if b.Quote != nil {
				cq := *b.Quote
				cb.Quote = &cq
			}
			out[i].Blocks[j] = cb
		}
	}
	return out
}

// ForkThread 从源主 Thread 的第 messageIndex 条消息分叉出新的主 Thread：
// 新 Thread 继承 [0, messageIndex) 的消息前缀（不含该条 user 消息，也不继承其后的助手回答/消息），
// 该条 user 消息内容转成输入草稿（Draft）预填进编辑器，供用户改完再发，
// 以及源 Thread 的 Branch、工作区、provider/model/thinkingEffort 绑定。
// 当前不支持从 SubThread 分叉（返回清晰 400）；源 Thread 不存在 404；下标越界或非 user 消息 400。
// 新 Thread 与 Branch 关联同锁落盘，发 thread.created（带 BranchID 与 Rev/BaseRev），
// 与常规新建 Thread 共用事件/快照契约；不自动发送，等待用户继续输入。
func (e *Engine) ForkThread(_ context.Context, threadID string, messageIndex int) (domain.Thread, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.threads[threadID]; !ok {
		if _, isSub := e.subThreads[threadID]; isSub {
			return domain.Thread{}, fmt.Errorf("不支持从 SubThread 分叉，请从主 Thread 分叉")
		}
		return domain.Thread{}, fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	if e.threads[threadID].IsSuper() {
		return domain.Thread{}, errSuperGuard("分叉")
	}
	if !e.ensureMsgsLocked(threadID) {
		return domain.Thread{}, e.convUnreachableErrLocked(threadID)
	}
	src := e.threads[threadID]
	if messageIndex < 0 || messageIndex >= len(src.Messages) {
		return domain.Thread{}, fmt.Errorf("分叉点非法：消息下标 %d 越界（共 %d 条）", messageIndex, len(src.Messages))
	}
	if src.Messages[messageIndex].Role != "user" {
		return domain.Thread{}, fmt.Errorf("分叉点非法：第 %d 条消息不是 user 消息", messageIndex)
	}
	srcTitle := strings.TrimSpace(src.Title)
	if srcTitle == "" {
		srcTitle = domain.DefaultThreadTitle
	}
	title := ForkTitlePrefix + srcTitle
	t := &domain.Thread{
		ID:             e.nextThreadID(),
		BranchID:       src.BranchID,
		Kind:           domain.KindWorker,
		Title:          title,
		Status:         domain.StatusPending,
		Messages:       cloneMessagePrefix(src.Messages[:messageIndex]),
		Workspaces:     domain.CloneWorkspaces(src.Workspaces),
		ProviderID:     src.ProviderID,
		Model:          src.Model,
		ThinkingEffort: src.ThinkingEffort,
	}
	// 分叉点那条 user 消息既不在历史里，它引用的附件也仍要复制进新 Thread（草稿 image 节点按新 ID 引用）。
	// 只浅拷块值：草稿侧只改写 image.Name（值字段），不碰 Compact/Quote 指针，无需深拷。
	draftBlocks := append([]domain.Block(nil), src.Messages[messageIndex].Blocks...)
	msgs, draftBlocks, err := e.forkArtifactsLocked(threadID, t.ID, t.Messages, draftBlocks)
	if err != nil {
		return domain.Thread{}, err
	}
	t.Messages = msgs
	t.Draft = forkDraftDoc(draftBlocks)
	var base, rev uint64
	// 分叉新 Thread 的 Branch 追加 + 草稿标脏 + 建行合成一个状态库事务：
	// 分两次提交时中途崩会留下「Branch 有 ID 但 Thread 行没写」或草稿丢的半挂状态。
	if err := e.withTxLocked(func() error {
		e.threads[t.ID] = t
		e.registerNewConvLocked(t.ID)
		// 新 Thread 的草稿是 thread_big 内容（registerNewConvLocked 已置 bigLoaded）：
		// 不标 big 脏，首次落盘就只有轻头、重启后草稿丢失。
		e.markBigDirtyLocked(t.ID)
		// Branch 关联与 Thread 同锁落盘：事件发出时前端补拉已能取到 branchId。
		if b, ok := e.branches[src.BranchID]; ok {
			found := false
			for _, id := range b.ThreadIDs {
				if id == t.ID {
					found = true
					break
				}
			}
			if !found {
				b.ThreadIDs = append(b.ThreadIDs, t.ID)
			}
			e.saveBranchLocked(b)
		}
		base, rev = e.bumpRevLocked(t.ID)
		e.saveThreadLocked(t)
		return nil
	}); err != nil {
		e.saveConvLocked(t.ID, err, "Thread")
	}
	e.bus.Publish(events.Event{
		Type:     events.EventThreadCreated,
		ThreadID: t.ID,
		BranchID: t.BranchID,
		Payload:  title,
		Rev:      rev,
		BaseRev:  base,
	})
	snap := *t
	return snap, nil
}
