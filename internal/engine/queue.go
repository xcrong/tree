package engine

import (
	"context"
	"log/slog"

	"github.com/xcrong/tree/internal/domain"
)

// queue.go：SubThread 终态回调的持久化 FIFO 出队（唯一入口）。
// 一条队列项 = 一个独立 turn：父当前 turn 跑完（或空闲时入队）才逐条 pop 起新 turn，
// 子 done 永不插进父跑流（后台命令终态与手动转向同走 steer 的 PendingSteer，与本队列无关）。

// enqueueWake 把一条 done 块持久化入 WakeQueue 并视空闲程度当场起新 turn：
// 持 e.mu 校验父存在且未归档（工种为空同样丢弃，与 wakeParent 原口径一致）、append、save、startQueuedLocked，
// 解锁后按 started 起 go runLoop。回 false 表示已丢弃（不存在/归档/工种空），调用方不得再假定已唤醒。
func (e *Engine) enqueueWake(threadID string, blk domain.Block) bool {
	return e.enqueueWakeMode(threadID, blk, true)
}

// enqueueWakeMode 是 enqueueWake 的核心；startTurn=false 时只入队落盘不启 turn，
// 供程序停止路径用（退出/重启收尾在即，done 块留盘待下次启动尾扫消费）。
func (e *Engine) enqueueWakeMode(threadID string, blk domain.Block, startTurn bool) bool {
	e.mu.Lock()
	p, ok := e.threads[threadID]
	if !ok {
		e.mu.Unlock()
		slog.Warn("enqueueWake 丢弃：Thread 不存在", "thread", threadID, "name", blk.Name)
		return false
	}
	if p.Status == domain.StatusArchived {
		e.mu.Unlock()
		slog.Warn("enqueueWake 丢弃：Thread 已归档", "thread", threadID, "name", blk.Name)
		return false
	}
	if p.Kind == "" {
		e.mu.Unlock()
		slog.Warn("enqueueWake 丢弃：Thread 工种为空", "thread", threadID, "name", blk.Name)
		return false
	}
	p.WakeQueue = append(p.WakeQueue, blk)
	// 先把入队落盘再出队：崩溃窗口里至少保住这条回调（启动尾扫会续跑），不因随后的 pop 一起丢。
	e.saveThreadLocked(p)
	startNow := startTurn && !e.bgClosed.Load() && p.Status != domain.StatusPaused && p.Status != domain.StatusSuspended
	var runCtx context.Context
	var taskID string
	started := false
	if startNow {
		// 入队后当场出队（起 turn）是同一临界区里的两次改动：合并成一次 bump 一条事件落盘，
		// 免得一次入队连发两条事件、rev 多跳一格（随后 thread.turn_started 自会再 bump 一次）。
		runCtx, taskID, started = e.startQueuedLocked(threadID)
	}
	e.inflightChangedLocked(threadID)
	queued := len(p.WakeQueue)
	e.mu.Unlock()
	switch {
	case started:
		slog.Info("enqueueWake 已唤醒 Thread", "thread", threadID, "name", blk.Name, "task", taskID)
		go e.runLoop(runCtx, threadID, taskID)
	case !startNow:
		slog.Info("enqueueWake 已入队（不启 turn）", "thread", threadID, "name", blk.Name, "queued", queued)
	default:
		slog.Info("enqueueWake 已入队", "thread", threadID, "name", blk.Name, "queued", queued)
	}
	return true
}

// startQueuedLocked 尝试从父 Thread 的 WakeQueue 消费队首并起一个新 turn（调用方须持 e.mu）：
// Thread 存在、未归档、非 running、非暂停/系统暂停、非 restarting 且队列非空才 pop；
// 满足时队首落成一条单 done 块 user 消息、Status=running 并登记 turn，落盘由本函数收口。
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
	// paused 只能由用户恢复，suspended 在重启收尾期也不得被 done 顶起来
	// （重启后先由 ResumeInterrupted 被 resume，再在正常 turn 收尾消费队列）。
	if e.running[threadID] || e.restarting.Load() || len(t.WakeQueue) == 0 ||
		t.Status == domain.StatusPaused || t.Status == domain.StatusSuspended {
		return nil, "", false
	}
	if !e.ensureMsgsLocked(threadID) {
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
