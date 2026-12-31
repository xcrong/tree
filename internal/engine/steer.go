package engine

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/xcrong/tree/internal/domain"
)

// SteerBlocks 跑中转向：不打断正在跑的 turn。
// running 且 turn 未终态时一律入队到持久化的 PendingSteer（每项=一条已盖章 At 的 user 消息），
// 清草稿、save、bump Rev 并发 thread.inflight_changed；当前 loop 只在消息流尾部稳定的空隙
// （drainPendingSteerLocked）逐项落盘，绝不直写 Messages，故 steer 不会显示在正在流式的思考上方、
// 也不会排在本轮 assistant 之前。空闲/终态窗则先 drain 残余队列，再直接追加本消息起新 turn。
// 硬停仍走 Interrupt（cancelDFS），steer 不碰它。
//
// 校验同 PromptBlocks：空/块非法（附件、引用块）→400 中文错；归档→409；不存在→404；无 Workspace→400。
// 校验在入队/追加前做，输入非法不落盘、不影响跑中 turn。
// turn 取消/重启等终态退出时也会 drain（不丢），退回/删除则丢弃。
// 后台 exec 的 done 块也走本队列（见 bgjobs.go finishBgJobOnce）：它是本 turn 已发起工作的
// 迟到结果，与手动转向同样在最近空隙进同一 turn 的下一迭代，不另起 turn。
func (e *Engine) SteerBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error) {
	if e.restarting.Load() {
		return "", fmt.Errorf("服务正在更新重启，请稍后重试")
	}
	textLen := inputsTextLen(inputs)

	e.mu.Lock()
	h, ok := e.convLocked(threadID)
	if !ok {
		err := e.convUnreachableErrLocked(threadID)
		e.mu.Unlock()
		slog.Warn("steer 拒绝：Thread不可访问", "thread", threadID, "known", len(e.threads)+len(e.subThreads))
		return "", err
	}
	// running 仍为真但状态已终态时（失败/取消落盘到 defer 清 running 的窗口），
	// 当前 loop 已过新消息检查，入队会成孤儿，须走起新 turn 分支。
	inTurn := e.running[threadID] && !isTurnTerminal(*h.status)
	if !inTurn {
		// 空闲/终态窗的 steer 会当场起新 turn；子单恢复发言同样要先占一个父下 running 位
		// （铁律：同父 ≤4），满员即拒、文案与 spawn 同口径，校验在 prepareTurnLocked 之前（拒后不落后任何变更）。
		if err := e.checkParentRunningSlotLocked(threadID); err != nil {
			e.mu.Unlock()
			slog.Warn("steer 拒绝：同父 running SubThread 已满员", "thread", threadID, "textLen", textLen, "err", err.Error())
			return "", err
		}
	}
	if err := e.prepareTurnLocked("steer", h, inputs, inTurn); err != nil {
		e.mu.Unlock()
		return "", err
	}
	if inTurn {
		// 跑中：入队不惊动当前 loop，后续在稳定空隙 drain 并经 buildReq/新消息检查消费。
		e.mu.Unlock()
		// 用户不点卡片直接发新消息：待答问题作废，唤醒挂起的 ask_user 以 void 结果收尾，
		// 本条 steer 随后在迭代边界 drain 进流，模型以新消息为准。
		e.voidPendingAsk(threadID)
		slog.Info("steer 已入队（等待空隙落盘）", "thread", threadID, "textLen", textLen)
		return "", nil
	}
	*h.status = domain.StatusRunning
	runCtx, taskID := e.startTurnLocked(ctx, threadID)
	h.save()
	e.mu.Unlock()

	slog.Info("steer 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
	go e.runLoop(runCtx, threadID, taskID)
	return taskID, nil
}

// drainPendingSteerLocked 把 PendingSteer 逐项落成独立 user 消息（保留入队时的 At，不合并成一条多块消息），
// 清空队列、save、bump Rev + 发 thread.inflight_changed（调用方须持 e.mu）。
// 守卫 hasOpenToolBatch：工具批次未闭合时返回不落盘，防 user 消息插进 call/result 之间；
// Thread 已删/已归档（appendMessageLocked 返回 false）按现有口径丢弃并 slog.Warn。
// 所有往 Messages 的 steer 写入都只能经本函数或空闲直写路径，running 期间绝不直写。
func (e *Engine) drainPendingSteerLocked(h convHandle) bool {
	if len(*h.pending) == 0 || hasOpenToolBatch(*h.msgs) {
		return false
	}
	queued := *h.pending
	*h.pending = nil
	// 待注入队列住 thread_big：出队要标 big 脏才回写（计数也会随之归零）。
	e.markBigDirtyLocked(h.id)
	added := 0
	for _, m := range queued {
		if !e.appendMessageLocked(h, m) {
			slog.Warn("排队 steer 丢弃：Thread不可写", "thread", h.id, "blocks", len(queued)-added)
			break
		}
		added++
	}
	// 出队（或丢弃）是可观察的持久变更：一并 bump Rev + 落盘 + 发 thread.inflight_changed（pendingSteerCount 归零）。
	e.inflightChangedLocked(h.id)
	return added > 0
}

// drainPendingSteer 是未持 e.mu 的 drain 入口（迭代边界/退出收尾用）；
// 守卫与落盘逻辑收敛在 drainPendingSteerLocked 一处。
func (e *Engine) drainPendingSteer(threadID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	h, ok := e.convLocked(threadID)
	if !ok {
		e.warnConvLoadFailureLocked(threadID, "落盘待注入 steer")
		return false
	}
	return e.drainPendingSteerLocked(h)
}

// startSteerTurnLocked 在空闲/终态窗把 PendingSteer 当场 drain 成正式 user 消息并起新 turn
// （bg 完成唤醒与重启尾扫共用；调用方须持 e.mu，回 true 时须解锁后 go runLoop）。
// 守卫同 startQueuedLocked 口径：存在、未归档、队列非空、非 restarting/程序停止、非暂停/系统暂停；
// 跑中（running 且 turn 未终态）留给当前 loop 在稳定空隙 drain，此处不抢跑、不动队列。
func (e *Engine) startSteerTurnLocked(threadID string) (context.Context, string, bool) {
	// 这里的「不自动起 turn」口径与 spawn/Resume 同源：子单满员时把待注入队列留在 PendingSteer
	// 不动（无新变更要回滚），等父下有空位或用户显式恢复/发消息再消费。
	if err := e.checkParentRunningSlotLocked(threadID); err != nil {
		slog.Warn("待注入 steer 不起新 turn：同父 running SubThread 已满员", "thread", threadID, "err", err.Error())
		return nil, "", false
	}
	t, ok := e.threads[threadID]
	if !ok || t == nil || t.Status == domain.StatusArchived {
		return nil, "", false
	}
	// 判空用计数口径：big 未载入时 PendingSteer 是 nil，数数组会把待注入队列误判成空。
	if _, _, pendingSteer := e.inflightSnapshotLocked(threadID); pendingSteer == 0 {
		return nil, "", false
	}
	if e.running[threadID] && !isTurnTerminal(t.Status) {
		return nil, "", false
	}
	if e.restarting.Load() || e.bgClosed.Load() || t.Status == domain.StatusPaused || t.Status == domain.StatusSuspended {
		return nil, "", false
	}
	h, ok := e.convLocked(threadID)
	if !ok {
		e.warnConvLoadFailureLocked(threadID, "待注入 steer 起新 turn")
		return nil, "", false
	}
	// drain 的 hasOpenToolBatch 守卫会拒绝未闭合批次：空闲位上残留的悬空 toolcall 按发请求前的
	// 同口径先补合成错误结果闭合，否则入队的 done 会滞留队列无人消费。
	if missing := e.excludePendingAskLocked(threadID, danglingToolCalls(*h.msgs)); len(missing) > 0 {
		slog.Warn("待注入 steer 前补悬空工具结果", "thread", threadID, "missing", missing)
		e.appendSyntheticToolResultsLocked(h, missing, syntheticUserInterruptToolResultText)
	}
	if !e.drainPendingSteerLocked(h) {
		return nil, "", false
	}
	*h.status = domain.StatusRunning
	runCtx, taskID := e.startTurnLocked(context.Background(), threadID)
	h.save()
	return runCtx, taskID, true
}

// isTurnTerminal 判终态；running 仍为真但状态已终态时（终态落盘到 defer 清 running 的窗口），
// 当前 loop 已过新消息检查，空挡插入会成孤儿，须走起新 turn 分支。
func isTurnTerminal(s domain.Status) bool {
	switch s {
	case domain.StatusSucceeded, domain.StatusFailed, domain.StatusCancelled, domain.StatusInterrupted,
		domain.StatusPaused, domain.StatusSuspended:
		return true
	}
	return false
}

// hasUnconsumedSteer 判 base 之后是否存在尚未被 assistant 回复的 steer user 消息：
// 只认带 text/image/done 块的 user 消息（quote 落成 text；done 是后台命令终态块，同属待模型回应的输入），
// 压缩头块（user+compact）不算。
// steer 之后还没有 assistant 即说明本 turn 未消费它，须另起新 turn 续跑。
func hasUnconsumedSteer(msgs []domain.Message, base int) bool {
	if base < 0 {
		base = 0
	}
	if base > len(msgs) {
		base = len(msgs)
	}
	lastAssistant := -1
	for i := base; i < len(msgs); i++ {
		if msgs[i].Role == "assistant" {
			lastAssistant = i
		}
	}
	for i := base; i < len(msgs); i++ {
		m := msgs[i]
		if m.Role != "user" || i <= lastAssistant || isCompactOnly(m) {
			continue
		}
		for _, b := range m.Blocks {
			if b.Kind == "text" || b.Kind == "image" || b.Kind == "done" {
				return true
			}
		}
	}
	return false
}

// continueSteerOnTerminalLocked 是取消/失败出口与成功收尾 finishDecisionLocked 同口径的
// 「新消息再消费」判定（调用方须持 e.mu）：先按守卫 drain PendingSteer，再以 turnBaseMsgs
// 为基线找尚未被 assistant 回复的 steer user 消息；有则清本 turn 登记并起新 turn 消费，
// 回 (ctx, taskID, true)。调用方返回 true 时须直接收尾，不得再落终态/发终态事件/唤醒父，
// 避免假终态与重复 wakeParent；新 turn 的基线包含这批消息，故后续再失败不会无限续跑。
func (e *Engine) continueSteerOnTerminalLocked(threadID, taskID string, turnBaseMsgs int) (context.Context, string, bool) {
	// 暂停态线程绝不被未消费 steer/杀出口重新顶起来：只能经 ResumeThread 或系统重启续跑。
	// 读走 pauseStatusLocked（内存快路径 + 落盘字段），与 requestPauseLocked 的写入口径一致。
	paused := e.pauseStatusLocked(threadID) != ""
	if taskID == "" || e.turnTask[threadID] != taskID || e.restarting.Load() || e.bgClosed.Load() || paused {
		return nil, "", false
	}
	h, ok := e.convLocked(threadID)
	if !ok || *h.status == domain.StatusArchived {
		if !ok {
			e.warnConvLoadFailureLocked(threadID, "终态续跑未消费 steer")
		}
		return nil, "", false
	}
	e.drainPendingSteerLocked(h)
	if !hasUnconsumedSteer(*h.msgs, turnBaseMsgs) {
		return nil, "", false
	}
	if cancel, ok := e.cancels[threadID]; ok {
		cancel()
	}
	delete(e.running, threadID)
	delete(e.cancels, threadID)
	delete(e.turnTask, threadID)
	runCtx, nextTask := e.startTurnLocked(context.Background(), threadID)
	h.save()
	return runCtx, nextTask, true
}
