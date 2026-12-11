package engine

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/xcrong/tree/internal/session"
)

// SteerBlocks 空挡插入转向：不打断正在跑的 turn。
// 空闲时同 PromptBlocks（追加消息 + 起新 loop 返新 taskID）；跑中时只追加一条
// user 消息落盘就返回（不 cancel、taskID 回空），当前 loop 在下一迭代边界
// （本轮 LLM 回复与其工具批次都完成后、拼下一次请求前）经 buildReq 自然消费；
// 无工具调用的收尾迭代由 runLoop 成功收尾处的新消息检查同理继续消费（原子判定，见 loop.go）。
// 硬停仍走 Interrupt（cancelDFS），steer 不碰它。
//
// 校验同 PromptBlocks：空/附件非法→400 中文错（含空/附件）；归档→409；不存在→404；无 Workspace→400。
// 校验在追加前做，输入非法不落盘、不影响跑中 turn。
// 跑中可连发：多条 steer 各自追加，在同一迭代边界一并被下一请求带上。
func (e *Engine) SteerBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error) {
	textLen := 0
	for _, in := range inputs {
		if in.Kind == "text" {
			textLen += len(in.Text)
		}
	}

	e.mu.Lock()
	if t, ok := e.threads[threadID]; ok {
		if t.Status == session.StatusArchived {
			e.mu.Unlock()
			slog.Warn("steer 拒绝：已归档", "thread", threadID)
			return "", fmt.Errorf("Thread %s 已归档，取消归档后可发", threadID)
		}
		if len(t.Workspaces) == 0 {
			e.mu.Unlock()
			slog.Warn("steer 拒绝：未绑定工作区", "thread", threadID)
			return "", fmt.Errorf("会话未绑定工作区，请先绑定后再发")
		}
		inputs, err := e.expandSlashInputs(t.Workspaces, inputs)
		if err != nil {
			e.mu.Unlock()
			slog.Warn("steer 拒绝：未知斜杠命令", "thread", threadID, "err", err.Error())
			return "", err
		}
		blocks, err := e.buildOrderedBlocksLocked(threadID, inputs)
		if err != nil {
			e.mu.Unlock()
			slog.Warn("steer 拒绝：附件非法", "thread", threadID, "err", err.Error())
			return "", err
		}
		t.Messages = append(t.Messages, session.Message{
			Role:   "user",
			Blocks: blocks,
		})
		// 发送即清草稿：与消息落盘同一次 save，前端清编辑器后不被补拉复活。
		t.Draft = ""
		if e.running[threadID] {
			// 跑中：只落盘不惊动当前 loop，下一迭代边界的 buildReq 会带上它。
			e.saveThreadLocked(t)
			e.mu.Unlock()
			slog.Info("steer 已插入（空挡消费）", "thread", threadID, "textLen", textLen)
			return "", nil
		}
		t.Status = session.StatusRunning
		taskID := fmt.Sprintf("task_%d", e.taskSeq.Add(1))
		// 生命周期同 Prompt：剥离调用方取消，但保留 values/deadline。
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		e.cancels[threadID] = cancel
		e.running[threadID] = true
		e.saveThreadLocked(t)
		e.mu.Unlock()

		slog.Info("steer 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
		go e.runLoop(runCtx, threadID, taskID)
		return taskID, nil
	}
	if s, ok := e.subThreads[threadID]; ok {
		if s.Status == session.StatusArchived {
			e.mu.Unlock()
			slog.Warn("steer 拒绝：子会话已归档", "thread", threadID)
			return "", fmt.Errorf("子会话 %s 已归档，取消归档后可发", threadID)
		}
		if len(s.Workspaces) == 0 {
			e.mu.Unlock()
			slog.Warn("steer 拒绝：子会话未绑定工作区", "thread", threadID)
			return "", fmt.Errorf("会话未绑定工作区，请先绑定后再发")
		}
		inputs, err := e.expandSlashInputs(s.Workspaces, inputs)
		if err != nil {
			e.mu.Unlock()
			slog.Warn("steer 拒绝：未知斜杠命令", "thread", threadID, "err", err.Error())
			return "", err
		}
		blocks, err := e.buildOrderedBlocksLocked(threadID, inputs)
		if err != nil {
			e.mu.Unlock()
			slog.Warn("steer 拒绝：附件非法", "thread", threadID, "err", err.Error())
			return "", err
		}
		s.Messages = append(s.Messages, session.Message{
			Role:   "user",
			Blocks: blocks,
		})
		// 发送即清草稿：同主分支。
		s.Draft = ""
		if e.running[threadID] {
			e.saveSubThreadLocked(s)
			e.mu.Unlock()
			slog.Info("steer 已插入（空挡消费）", "thread", threadID, "textLen", textLen)
			return "", nil
		}
		s.Status = session.StatusRunning
		taskID := fmt.Sprintf("task_%d", e.taskSeq.Add(1))
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		e.cancels[threadID] = cancel
		e.running[threadID] = true
		e.saveSubThreadLocked(s)
		e.mu.Unlock()

		slog.Info("steer 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
		go e.runLoop(runCtx, threadID, taskID)
		return taskID, nil
	}
	e.mu.Unlock()
	slog.Warn("steer 拒绝：会话不存在", "thread", threadID, "known", len(e.threads)+len(e.subThreads))
	return "", fmt.Errorf("Thread %s 不存在", threadID)
}
