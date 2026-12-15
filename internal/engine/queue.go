package engine

import (
	"context"
	"log/slog"

	"github.com/xcrong/tree/internal/domain"
)

// queue.go：SubThread 终态回调的持久化 FIFO 出队（唯一入口）。
// 一条队列项 = 一个独立 turn：父当前 turn 跑完（或空闲时入队）才逐条 pop 起新 turn，
// done 永不插进父跑流（steer 的 pendingSteer 只服务手动转向，与本队列无关）。

// startQueuedLocked 尝试从父 Thread 的 WakeQueue 消费队首并起一个新 turn（调用方须持 e.mu）：
// Thread 存在、未归档、非 running、非 restarting 且队列非空才 pop；满足时队首落成
// 一条单 done 块 user 消息、Status=running 并登记 turn，落盘由本函数收口。
// 回 (ctx, taskID, true) 时调用方须在解锁后 go runLoop；队列保留/不满足回 false 不动队列。
// 归档时清空队列防取消归档后旧回调复活，并记 Warn。
func (e *Engine) startQueuedLocked(threadID string) (context.Context, string, bool) {
	t, ok := e.threads[threadID]
	if !ok {
		return nil, "", false
	}
	if t.Status == domain.StatusArchived {
		if len(t.WakeQueue) > 0 {
			n := len(t.WakeQueue)
			t.WakeQueue = nil
			e.saveThreadLocked(t)
			slog.Warn("唤醒队列已清空：父已归档", "thread", threadID, "blocks", n)
		}
		return nil, "", false
	}
	if e.running[threadID] || e.restarting.Load() || len(t.WakeQueue) == 0 {
		return nil, "", false
	}
	blk := t.WakeQueue[0]
	// 拷尾防 pop 后底层数组继续被已落盘队列与新 append 共享。
	t.WakeQueue = append([]domain.Block(nil), t.WakeQueue[1:]...)
	t.Messages = append(t.Messages, stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{blk}}))
	t.Status = domain.StatusRunning
	runCtx, taskID := e.startTurnLocked(context.Background(), threadID)
	e.saveThreadLocked(t)
	return runCtx, taskID, true
}
