package engine

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
)

// SteerBlocks 空挡插入转向：不打断正在跑的 turn。
// 空闲时同 PromptBlocks（追加消息 + 起新 loop 返新 taskID）；跑中时不 cancel、taskID 回空，
// 当前 loop 在下一迭代边界（本轮 LLM 回复与其工具批次都完成后、拼下一次请求前）经 buildReq 自然消费；
// 工具批次执行中则先入队（见 pendingSteer），批次收口后由 runLoop 补成 user 消息，保证 call/result 不被切开。
// 无工具调用的收尾迭代由 runLoop 成功收尾处的新消息检查同理继续消费（原子判定，见 loop.go）。
// 硬停仍走 Interrupt（cancelDFS），steer 不碰它。
//
// 校验同 PromptBlocks：空/块非法（附件、引用块）→400 中文错；归档→409；不存在→404；无 Workspace→400。
// 校验在追加前做，输入非法不落盘、不影响跑中 turn。
// 跑中可连发：工具批次执行中先入队（不插进 call/result 之间），批次收口后由 runLoop 一并补成一条
// user 消息；turn 取消/重启等终态退出时也会落盘（不丢），退回/删除则丢弃。其余时机直接追加，
// 在下一迭代边界一并被下一请求带上。
func (e *Engine) SteerBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error) {
	if e.restarting.Load() {
		return "", fmt.Errorf("服务正在更新重启，请稍后重试")
	}
	textLen := inputsTextLen(inputs)

	e.mu.Lock()
	if t, ok := e.threads[threadID]; ok {
		// running 仍为真但状态已终态时（失败/取消落盘到 defer 清 running 的窗口），
		// 当前 loop 已过新消息检查，空挡插入会成孤儿，须走起新 turn 分支；
		// 入队守卫仍按 running 判定，避免批次未闭合时把 user 插进 call/result 之间。
		deferInBatch := e.running[threadID]
		inTurn := deferInBatch && !isTurnTerminal(t.Status)
		if err := e.prepareTurnLocked("steer", threadID, false, t.Workspaces, inputs, t.Status == domain.StatusArchived, deferInBatch, &t.Messages, &t.Draft); err != nil {
			e.mu.Unlock()
			return "", err
		}
		if inTurn {
			// 跑中：追加或入队都不惊动当前 loop，下一迭代边界的 buildReq 会带上（入队的在那个边界前补落盘）。
			e.saveThreadLocked(t)
			e.mu.Unlock()
			slog.Info("steer 已插入（空挡消费）", "thread", threadID, "textLen", textLen)
			return "", nil
		}
		t.Status = domain.StatusRunning
		runCtx, taskID := e.startTurnLocked(ctx, threadID)
		e.saveThreadLocked(t)
		e.mu.Unlock()

		slog.Info("steer 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
		go e.runLoop(runCtx, threadID, taskID)
		return taskID, nil
	}
	if s, ok := e.subThreads[threadID]; ok {
		deferInBatch := e.running[threadID]
		inTurn := deferInBatch && !isTurnTerminal(s.Status)
		if err := e.prepareTurnLocked("steer", threadID, true, s.Workspaces, inputs, s.Status == domain.StatusArchived, deferInBatch, &s.Messages, &s.Draft); err != nil {
			e.mu.Unlock()
			return "", err
		}
		if inTurn {
			e.saveSubThreadLocked(s)
			e.mu.Unlock()
			slog.Info("steer 已插入（空挡消费）", "thread", threadID, "textLen", textLen)
			return "", nil
		}
		s.Status = domain.StatusRunning
		runCtx, taskID := e.startTurnLocked(ctx, threadID)
		e.saveSubThreadLocked(s)
		e.mu.Unlock()

		slog.Info("steer 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
		go e.runLoop(runCtx, threadID, taskID)
		return taskID, nil
	}
	e.mu.Unlock()
	slog.Warn("steer 拒绝：Thread不存在", "thread", threadID, "known", len(e.threads)+len(e.subThreads))
	return "", fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
}

// flushPendingSteerLocked 把延后的 user 块（仅 steer；done 走 WakeQueue 不经此）补成一条 user 消息（调用方须持 e.mu）。
// 追加成功才出队；Thread 已删或已归档则丢弃并记日志，不静默吞块。
func (e *Engine) flushPendingSteerLocked(threadID string) bool {
	blocks := e.pendingSteer[threadID]
	if len(blocks) == 0 {
		return false
	}
	h, ok := e.convLocked(threadID)
	if !ok {
		delete(e.pendingSteer, threadID)
		slog.Warn("延后消息丢弃：Thread不存在", "thread", threadID, "blocks", len(blocks))
		return false
	}
	if !e.appendMessageLocked(h, domain.Message{Role: "user", Blocks: blocks}) {
		delete(e.pendingSteer, threadID)
		slog.Warn("延后消息丢弃：Thread不可写", "thread", threadID, "blocks", len(blocks))
		return false
	}
	delete(e.pendingSteer, threadID)
	return true
}

// flushPendingSteer 迭代边界用（runLoop）：批次收口后把延后的 steer 落成 user 消息供 buildReq 带上；
// 批次仍未闭合（异常收尾）则保持入队，防 call/result 被 user 消息切开。
func (e *Engine) flushPendingSteer(threadID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if h, ok := e.convLocked(threadID); !ok || hasOpenToolBatch(*h.msgs) {
		return
	}
	e.flushPendingSteerLocked(threadID)
}

// flushPendingSteerOnExit 是 runLoop 退出收尾用：turn 已结束，入队的 steer 直接落盘防丢
// （取消/重启都走这里），归档或已删则丢弃。与迭代边界同一守卫：批次仍未闭合（异常收尾，
// 如归档封存拒写结果）时不插进 call/result 之间，块留在 pendingSteer 内存表，
// 下一 turn 迭代边界（或下次退出收尾）批次闭合后再 flush。
func (e *Engine) flushPendingSteerOnExit(threadID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if h, ok := e.convLocked(threadID); ok && hasOpenToolBatch(*h.msgs) {
		return
	}
	e.flushPendingSteerLocked(threadID)
}

// isTurnTerminal 判终态；running 仍为真但状态已终态时（终态落盘到 defer 清 running 的窗口），
// 当前 loop 已过新消息检查，空挡插入会成孤儿，须走起新 turn 分支。
func isTurnTerminal(s domain.Status) bool {
	switch s {
	case domain.StatusSucceeded, domain.StatusFailed, domain.StatusCancelled, domain.StatusInterrupted:
		return true
	}
	return false
}

// hasUnconsumedSteer 判 base 之后是否存在尚未被 assistant 回复的 steer user 消息：
// 只认带 text/image 块的 user 消息（quote 落成 text），压缩头块（user+compact）不算。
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
			if b.Kind == "text" || b.Kind == "image" {
				return true
			}
		}
	}
	return false
}

// continueSteerOnTerminalLocked 是取消/失败出口与成功收尾 finishDecisionLocked 同口径的
// 「新消息再消费」判定（调用方须持 e.mu）：先按退出守卫补落 pendingSteer，再以 turnBaseMsgs
// 为基线找尚未被 assistant 回复的 steer user 消息；有则清本 turn 登记并起新 turn 消费，
// 回 (ctx, taskID, true)。调用方返回 true 时须直接收尾，不得再落终态/发终态事件/唤醒父，
// 避免假终态与重复 wakeParent；新 turn 的基线包含这批消息，故后续再失败不会无限续跑。
func (e *Engine) continueSteerOnTerminalLocked(threadID, taskID string, turnBaseMsgs int) (context.Context, string, bool) {
	if taskID == "" || e.turnTask[threadID] != taskID || e.restarting.Load() || e.bgClosed.Load() {
		return nil, "", false
	}
	h, ok := e.convLocked(threadID)
	if !ok || *h.status == domain.StatusArchived {
		return nil, "", false
	}
	if !hasOpenToolBatch(*h.msgs) {
		e.flushPendingSteerLocked(threadID)
	}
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
