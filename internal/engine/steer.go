package engine

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/xcrong/tree/internal/session"
)

// SteerBlocks 跑中转向：cancel 旧 loop → 等锁放（旧 runLoop 退出）→ 追加新 user 消息 → 起新 runLoop。
// 空闲时行为同 PromptBlocks（cancel 幂等无害、锁立即可拿）。
//
// 串行保证：旧 runLoop 全程持会话锁，尾部 defer 先清 running/cancels 再解会话锁（LIFO），
// 故等到锁即视为旧 loop 已清场；锁空但 running 仍 true 说明新 loop 刚起（Prompt 刚受理 goroutine 未跑），
// 按串行口径快拒“正在跑”（调用方稍后重试，与 Prompt/Revert 双重口径一致）。
//
// 校验同 PromptBlocks：buildOrderedBlocksLocked 空/附件非法→400 中文错（含空/附件）；
// 归档→409；不存在→404；无 Workspace→400。预检在 cancel 之前做，输入非法不误杀跑中 turn。
// 等待最长 5s（50ms 轮询，ctx.Done 可提前退）；超时返 409（文案含“正在跑”走 statusFor 409）。
func (e *Engine) SteerBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error) {
	textLen := 0
	for _, in := range inputs {
		if in.Kind == "text" {
			textLen += len(in.Text)
		}
	}
	l := e.threadLock(threadID)

	// 预检：只读快照 + 块校验，不持会话锁，不误杀跑中 turn。
	e.mu.Lock()
	_, isSub := e.subThreads[threadID]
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
	} else if s, ok := e.subThreads[threadID]; ok {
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
	} else {
		e.mu.Unlock()
		slog.Warn("steer 拒绝：会话不存在", "thread", threadID)
		return "", fmt.Errorf("Thread %s 不存在", threadID)
	}
	if _, err := e.buildOrderedBlocksLocked(threadID, inputs); err != nil {
		e.mu.Unlock()
		slog.Warn("steer 拒绝：附件非法", "thread", threadID, "err", err.Error())
		return "", err
	}
	// 快照存在：幂等 cancelDFS（空闲也调无害，Interrupt 同语义）。
	e.cancelDFS(threadID)
	e.mu.Unlock()

	// 等旧 runLoop 退出：旧 loop 持锁跑，退出时先清 running 再解锁。
	deadline := time.Now().Add(5 * time.Second)
	for {
		if l.TryLock() {
			break
		}
		if time.Now().After(deadline) {
			slog.Warn("steer 拒绝：停止超时", "thread", threadID, "textLen", textLen)
			if isSub {
				return "", fmt.Errorf("子会话 %s 正在跑，停止超时稍后重试", threadID)
			}
			return "", fmt.Errorf("Thread %s 正在跑，停止超时稍后重试", threadID)
		}
		select {
		case <-ctx.Done():
			slog.Warn("steer 取消", "thread", threadID)
			return "", fmt.Errorf("转向已取消：%v", ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
	defer l.Unlock()

	// 拿到锁后复查 + 追加 + 起新 loop：与 PromptBlocks 双分支同序列。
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
		if e.running[threadID] {
			e.mu.Unlock()
			slog.Warn("steer 拒绝：会话串行中", "thread", threadID, "textLen", textLen)
			return "", fmt.Errorf("Thread %s 正在跑，单 Thread 串行", threadID)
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
		if e.running[threadID] {
			e.mu.Unlock()
			slog.Warn("steer 拒绝：子会话串行中", "thread", threadID, "textLen", textLen)
			return "", fmt.Errorf("子会话 %s 正在跑，单 Thread 串行", threadID)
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
