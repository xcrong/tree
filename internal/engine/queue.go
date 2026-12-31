package engine

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/xcrong/tree/internal/apicontract"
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
	ws, ok := e.enqueueWakeLocked(threadID, blk, startTurn)
	e.mu.Unlock()
	if !ok {
		return false
	}
	if ws.started {
		go e.runLoop(ws.runCtx, ws.parentID, ws.taskID)
	}
	return true
}

// enqueueWakeLocked 是入队的持锁核心（调用方须持 e.mu）：校验父可投递 → append → 落盘 → 收口起 turn 判定。
// 落盘先于出队：崩溃窗口里至少保住这条回调（启动尾扫会续跑），不因随后的 pop 一起丢。
// 回 ok=false 表示已丢弃（不存在/归档/工种空/读盘失败），调用方不得再假定已入队。
func (e *Engine) enqueueWakeLocked(threadID string, blk domain.Block, startTurn bool) (wakeStart, bool) {
	if !e.appendWakeLocked(threadID, blk) {
		return wakeStart{}, false
	}
	if err := e.flushStateLocked(); err != nil {
		e.saveConvLocked(threadID, err, "Thread")
	}
	return e.finishWakeLocked(threadID, blk.Name, startTurn), true
}

// QueueBlocks 是 /queue 后端入口：把提示词排进持久化 WakeQueue，当前 turn 终态后自动起新 turn 消费；
// 空闲（非 inTurn）则直接按 prompt 起新 turn，并回 taskID（跑中入队回空 taskID）。
// 为何走 WakeQueue 而非 PendingSteer：steer 会在当前 turn 的迭代边界插进流里（中途转向），
// /queue 语义是等本轮跑完后另起一轮；跑中 startQueuedLocked 因 e.running 直接返回 false，
// 入队天然等本轮终态由 loop_turn 终态路径 / restart 尾扫消费。
// 状态判定（跑中/空闲）以后端为准，避免前端快照过期竞态。
// 校验/归档/不存在/无 Workspace 口径同 PromptBlocks；跑中仅收纯文本块（队列条目落成一条单块 user 消息），
// 引用单块照收，图片或多块引用混排回中文错（未包哨兵 → 400）。
func (e *Engine) QueueBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error) {
	if e.restarting.Load() {
		return "", fmt.Errorf("服务正在更新重启，请稍后重试")
	}
	textLen := inputsTextLen(inputs)

	e.mu.Lock()
	h, ok := e.convLocked(threadID)
	if !ok {
		err := e.convUnreachableErrLocked(threadID)
		e.mu.Unlock()
		slog.Warn("queue 拒绝：Thread不可访问", "thread", threadID, "known", len(e.threads)+len(e.subThreads))
		return "", err
	}
	// running 仍为真但状态已终态时（失败/取消落盘到 defer 清 running 的窗口），
	// 当前 loop 已过新消息检查，入队会成孤儿，须走起新 turn 分支（同 SteerBlocks）。
	inTurn := e.running[threadID] && !isTurnTerminal(*h.status)
	if inTurn {
		// SubThread 没有唤醒队列字段，跑中追加只能 steer 进当前 turn。
		if h.isSub {
			e.mu.Unlock()
			slog.Warn("queue 拒绝：SubThread 跑中无唤醒队列", "thread", threadID)
			return "", fmt.Errorf("SubThread %s 跑中没有唤醒队列，请直接发消息转向", threadID)
		}
		blocks, err := e.validateTurnInputsLocked("queue", h, inputs)
		if err != nil {
			e.mu.Unlock()
			return "", err
		}
		blk, err := wakeBlockFromTexts(threadID, blocks)
		if err != nil {
			e.mu.Unlock()
			slog.Warn("queue 拒绝：跑中仅支持纯文本", "thread", threadID, "err", err.Error())
			return "", err
		}
		*h.draft = ""
		// 队列明细与草稿同住 thread_big：标 big 脏，随 enqueueWakeLocked 里的 flush 一并落盘。
		e.markBigDirtyLocked(h.id)
		ws, ok := e.enqueueWakeLocked(threadID, blk, true)
		e.mu.Unlock()
		if !ok {
			slog.Warn("queue 拒绝：入队失败", "thread", threadID)
			return "", fmt.Errorf("Thread %s 唤醒队列不可用（已归档或工种为空）%w", threadID, apicontract.ErrConflict)
		}
		// 防御：正常跑中 startQueuedLocked 因 e.running 不置 started；真置了也照常起 loop。
		if ws.started {
			go e.runLoop(ws.runCtx, ws.parentID, ws.taskID)
		}
		slog.Info("queue 已入队（等当前 turn 终态后起新 turn）", "thread", threadID, "textLen", textLen)
		return "", nil
	}
	// 空闲/终态窗：同 steer 空闲段，直接起新 turn。
	// 子单空闲窗会当场起新 turn，父下 running 满员即拒，校验在 prepareTurnLocked 之前（拒后不落后任何变更）。
	if err := e.checkParentRunningSlotLocked(threadID); err != nil {
		e.mu.Unlock()
		slog.Warn("queue 拒绝：同父 running SubThread 已满员", "thread", threadID, "textLen", textLen, "err", err.Error())
		return "", err
	}
	if err := e.prepareTurnLocked("queue", h, inputs, false); err != nil {
		e.mu.Unlock()
		return "", err
	}
	e.clearUnreadLocked(threadID)
	*h.status = domain.StatusRunning
	runCtx, taskID := e.startTurnLocked(ctx, threadID)
	h.save()
	e.mu.Unlock()

	slog.Info("queue 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
	go e.runLoop(runCtx, threadID, taskID)
	return taskID, nil
}

// wakeBlockFromTexts 把校验后的块归一成 WakeQueue 的单个 Block：队列条目出队时落成一条单块 user 消息。
// 单 text 块直接沿用（带 Quote 元数据的引用块也算）；多块须全为无 Quote 的纯 text 才用空行拼接；
// 图片或引用块混排回中文错（未包哨兵 → 400）。
func wakeBlockFromTexts(threadID string, blocks []domain.Block) (domain.Block, error) {
	if len(blocks) == 1 && blocks[0].Kind == "text" {
		return blocks[0], nil
	}
	texts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b.Kind != "text" || b.Quote != nil {
			return domain.Block{}, fmt.Errorf("Thread %s /queue 跑中仅支持纯文本提示词（不支持图片或引用块混排）", threadID)
		}
		texts = append(texts, b.Text)
	}
	return domain.Block{Kind: "text", Text: strings.Join(texts, "\n\n")}, nil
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
