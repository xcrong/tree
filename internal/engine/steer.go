package engine

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/xcrong/tree/internal/domain"
)

// SteerBlocks 空挡插入转向：不打断正在跑的 turn。
// 空闲时同 PromptBlocks（追加消息 + 起新 loop 返新 taskID）；跑中时不 cancel、taskID 回空，
// 当前 loop 在下一迭代边界（本轮 LLM 回复与其工具批次都完成后、拼下一次请求前）经 buildReq 自然消费；
// 工具批次执行中则先入队（见 pendingSteer），批次收口后由 runLoop 补成 user 消息，保证 call/result 不被切开。
// 无工具调用的收尾迭代由 runLoop 成功收尾处的新消息检查同理继续消费（原子判定，见 loop.go）。
// 硬停仍走 Interrupt（cancelDFS），steer 不碰它。
//
// 校验同 PromptBlocks：空/附件非法→400 中文错（含空/附件）；归档→409；不存在→404；无 Workspace→400。
// 校验在追加前做，输入非法不落盘、不影响跑中 turn。
// 跑中可连发：工具批次执行中先入队（不插进 call/result 之间），批次收口后由 runLoop 一并补成一条
// user 消息；turn 取消/重启等终态退出时也会落盘（不丢），退回/删除则丢弃。其余时机直接追加，
// 在下一迭代边界一并被下一请求带上。
func (e *Engine) SteerBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error) {
	if e.restarting.Load() {
		return "", fmt.Errorf("服务正在更新重启，请稍后重试")
	}
	textLen := 0
	for _, in := range inputs {
		if in.Kind == "text" {
			textLen += len(in.Text)
		}
	}

	e.mu.Lock()
	if t, ok := e.threads[threadID]; ok {
		if err := e.prepareTurnLocked("steer", threadID, false, t.Workspaces, inputs, t.Status == domain.StatusArchived, e.running[threadID], &t.Messages, &t.Draft); err != nil {
			e.mu.Unlock()
			return "", err
		}
		if e.running[threadID] {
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
		if err := e.prepareTurnLocked("steer", threadID, true, s.Workspaces, inputs, s.Status == domain.StatusArchived, e.running[threadID], &s.Messages, &s.Draft); err != nil {
			e.mu.Unlock()
			return "", err
		}
		if e.running[threadID] {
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
	return "", fmt.Errorf("Thread %s 不存在", threadID)
}

// hasOpenToolBatch 判消息流尾部是否停在未闭合的工具批次：最后一条 assistant 的 toolcall
// 尚有未配对 toolresult（工具正在跑）。loop 不会在批次收口前追加下一条 assistant，
// 故只需看最后一条；按 ID 计数配对：空 ID（网关缺 id）与同批重复 ID 都不能提前判闭合。
func hasOpenToolBatch(msgs []domain.Message) bool {
	idx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	pending := make(map[string]int)
	for _, b := range msgs[idx].Blocks {
		if b.Kind == "toolcall" {
			pending[b.ToolID]++
		}
	}
	if len(pending) == 0 {
		return false
	}
	for _, m := range msgs[idx+1:] {
		for _, b := range m.Blocks {
			if b.Kind != "toolresult" {
				continue
			}
			if n := pending[b.ToolID]; n > 1 {
				pending[b.ToolID] = n - 1
			} else if n == 1 {
				delete(pending, b.ToolID)
			}
		}
	}
	return len(pending) > 0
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

// flushPendingSteerOnExit 是 runLoop 退出收尾用：turn 已结束，不再有批次闭合时机，
// 入队的 steer 直接落盘防丢（取消/重启都走这里），归档或已删则丢弃。
func (e *Engine) flushPendingSteerOnExit(threadID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.flushPendingSteerLocked(threadID)
}
