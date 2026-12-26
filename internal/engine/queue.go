package engine

import (
	"context"
	"log/slog"

	"github.com/xcrong/tree/internal/domain"
)

// queue.go：SubThread 终态回调的持久化 FIFO 出队（唯一入口）。
// 一条队列项 = 一个独立 turn：父当前 turn 跑完（或空闲时入队）才逐条 pop 起新 turn，
// 子 done 永不插进父跑流（后台命令终态与手动转向同走 steer 的 PendingSteer，与本队列无关）。

// wakeStart 是 done 块入队落盘后解锁要执行的父侧收口：started 时调用方须 go e.runLoop(runCtx, parentID, taskID)。
type wakeStart struct {
	parentID string
	runCtx   context.Context
	taskID   string
	started  bool
}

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
	if !e.appendWakeLocked(threadID, blk) {
		e.mu.Unlock()
		return false
	}
	// 独立入队路径没有「子终态」要合并，这里自己把队列条目落盘：先提交入队再出队起 turn，
	// 崩溃窗口里至少保住这条回调（启动尾扫会续跑），不因随后的 pop 一起丢。
	if err := e.flushStateLocked(); err != nil {
		e.saveConvLocked(threadID, err, "Thread")
	}
	ws := e.finishWakeLocked(threadID, blk.Name, startTurn)
	e.mu.Unlock()
	if ws.started {
		go e.runLoop(ws.runCtx, ws.parentID, ws.taskID)
	}
	return true
}

// appendWakeLocked 校验父可投递（存在/未归档/工种非空）后把 done 块追加进父 WakeQueue 并标脏，
// 但不 flush（调用方须持 e.mu）：落盘由调用方合并进自己的那一次 flushStateLocked——终态路径借它
// 让「子终态」与「父队列有 done」落进同一个 StateDelta/同一 bbolt 事务（见 commitTerminalLocked）。
// 回 false 表示已丢弃并记 warn，调用方不得再假定已唤醒。
func (e *Engine) appendWakeLocked(parentID string, blk domain.Block) bool {
	p, ok := e.threads[parentID]
	if !ok {
		slog.Warn("enqueueWake 丢弃：Thread 不存在", "thread", parentID, "name", blk.Name)
		return false
	}
	if p.Status == domain.StatusArchived {
		slog.Warn("enqueueWake 丢弃：Thread 已归档", "thread", parentID, "name", blk.Name)
		return false
	}
	if p.Kind == "" {
		slog.Warn("enqueueWake 丢弃：Thread 工种为空", "thread", parentID, "name", blk.Name)
		return false
	}
	// 队列明细在 thread_big：未载入时数组是 nil，直接 append 只会改到内存、且 flush 不回写
	// （dirtyBig 只认 bigLoaded），回调就丢了。故先载入；读盘失败按丢弃处理（已记 warn），
	// 宁可不入队也不把盘上队列写坏。
	if !e.ensureBigLocked(parentID) {
		slog.Warn("enqueueWake 丢弃：队列明细读取失败", "thread", parentID, "name", blk.Name)
		return false
	}
	p.WakeQueue = append(p.WakeQueue, blk)
	e.markBigDirtyLocked(parentID)
	if err := e.persistThreadLocked(p); err != nil {
		e.saveConvLocked(parentID, err, "Thread")
	}
	return true
}

// finishWakeLocked 是 done 块已入队并落盘后的统一收口（调用方须持 e.mu）：
// 父空闲（未暂停/未系统收尾/未停机门）则当场出队起新 turn，返回解锁后要起的 loop；
// 无论启没启 turn 都补一次 inflight_changed（bump 版本 + 落盘 + 事件），让前端看到队列/运行态变化。
// 入队与标脏本身由调用方在上一次同事务落盘里完成，本函数只管落盘之后的收尾。
func (e *Engine) finishWakeLocked(parentID, name string, startTurn bool) wakeStart {
	ws := wakeStart{parentID: parentID}
	p, ok := e.threads[parentID]
	if !ok {
		return ws
	}
	startNow := startTurn && !e.bgClosed.Load() && p.Status != domain.StatusPaused && p.Status != domain.StatusSuspended
	if startNow {
		// 入队后当场出队（起 turn）是同一临界区里的两次改动：合并成一次 bump 一条事件落盘，
		// 免得一次入队连发两条事件、rev 多跳一格（随后 thread.turn_started 自会再 bump 一次）。
		ws.runCtx, ws.taskID, ws.started = e.startQueuedLocked(parentID)
	}
	e.inflightChangedLocked(parentID)
	queued, _, _ := e.inflightSnapshotLocked(parentID)
	switch {
	case ws.started:
		slog.Info("enqueueWake 已唤醒 Thread", "thread", parentID, "name", name, "task", ws.taskID)
	case !startNow:
		slog.Info("enqueueWake 已入队（不启 turn）", "thread", parentID, "name", name, "queued", queued)
	default:
		slog.Info("enqueueWake 已入队", "thread", parentID, "name", name, "queued", queued)
	}
	return ws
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
	// 判空、出队与归档清空都要动明细数组：先载入（读失败就不动队列，留待下次重试），
	// 未载入时数组是 nil，len 会误判成「无队列」而把待消费的回调跳过。
	if !e.ensureBigLocked(threadID) {
		slog.Warn("唤醒队列读取失败，暂不出队", "thread", threadID)
		return nil, "", false
	}
	if t.Status == domain.StatusArchived {
		if len(t.WakeQueue) > 0 {
			n := len(t.WakeQueue)
			t.WakeQueue = nil
			e.markBigDirtyLocked(threadID)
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
		e.warnConvLoadFailureLocked(threadID, "唤醒队列出队")
		return nil, "", false
	}
	blk := t.WakeQueue[0]
	// 拷尾防 pop 后底层数组继续被已落盘队列与新 append 共享。
	t.WakeQueue = append([]domain.Block(nil), t.WakeQueue[1:]...)
	e.markBigDirtyLocked(threadID)
	t.Messages = append(t.Messages, stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{blk}}))
	t.Status = domain.StatusRunning
	runCtx, taskID := e.startTurnLocked(context.Background(), threadID)
	e.saveThreadLocked(t)
	return runCtx, taskID, true
}
