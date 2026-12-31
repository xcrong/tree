package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// ask.go：ask_user 工具——模型需要用户决策时挂起当前 turn 等回答，答案作 toolresult 回模型。
//
// 状态机（业务真相后端落盘，见 domain.Thread.PendingAsk）：
//   - 挂起：工具执行先把 PendingAsk 落盘（轻头）+ bump Rev + 发 thread.ask_changed，
//     再阻塞等回答通道；turn 不结束、不空转模型轮次，Thread 标 needsUser（等你决策）。
//   - 回答：AnswerAsk 校验 askId 后清 PendingAsk 落盘+发事件，投递等待者；
//     无等待者（暂停/重启后 loop 未在等）则当场落 toolresult 并起新 turn 续跑。
//   - 作废：用户不点卡片直接发新消息（steer/prompt）→ 问题作废，toolresult 标 void，
//     新消息照常进流，模型以新消息为准。
//   - 中断：Interrupt/归档/删除掐 ctx → 清 PendingAsk，toolresult 标 interrupted（或归档封存不落）。
//   - 暂停/系统暂停：协作式暂停不掐 ctx，等待者靠 pauseWake 广播醒来，退出 loop 落
//     paused/suspended 但保留 PendingAsk；ResumeThread/重启 ResumeInterrupted 起 loop 后
//     在 prepareIteration 重新进入等待（waitPendingAsk），卡片刷新/重启后原样可答。
//
// 只下发顶层 Thread：SubThread 的决策归口父 Thread（子在 Summary 里报、父用 ask_user 问），
// 用户注意力只有一个入口，问题归属与回答路由不分叉。codemode 内禁用（脚本不能挂起等用户）。

// askAnswer 是投递给等待者的回答（AnswerAsk/作废共用通道）。
type askAnswer struct {
	optionIndex int    // 点选的选项下标；-1=自由输入/作废
	label       string // 点选标签原文
	freeText    string // 自由输入原文
	void        bool   // 用户发新消息作废
}

// askOutcome 是等待结束的分类：answered=拿到答案落 toolresult；
// suspended=暂停/系统暂停退出 loop、保留 PendingAsk 待恢复再等；
// interrupted=硬中断，清问题落合成结果。
type askOutcome int

const (
	askAnswered askOutcome = iota
	askSuspended
	askInterrupted
)

// askVoidToolResultText 是问题被用户新消息作废时的 toolresult（非 IsErr：这是正常转向）。
const askVoidToolResultText = `{"void":true,"note":"The user did not answer this question and sent a new message instead; the question is void. Follow the user's new message."}`

// askInterruptedToolResultText 是问题被中断时的 toolresult（IsErr，与合成中断口径一致）。
const askInterruptedToolResultText = "[用户中断：ask_user 问题被中断，用户未作答。不要默认任何选项；如仍需决策，重新提问或按用户后续消息办。]"

// parseAskArgs 校验 ask_user 参数：问题非空、2-4 个互斥选项（标签非空不重名）、长度设上限防滥用。
func parseAskArgs(argsJSON string) (question string, options []domain.AskOption, allowFreeText bool, err error) {
	var raw struct {
		Question string `json:"question"`
		Options  []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
		AllowFreeText bool `json:"allowFreeText"`
	}
	if m, e := tools.ParseArgsMap(argsJSON); e == nil && m != nil {
		tools.NormalizeArgs("ask_user", m)
		if b, e2 := json.Marshal(m); e2 == nil {
			argsJSON = string(b)
		}
	}
	if e := json.Unmarshal([]byte(argsJSON), &raw); e != nil {
		return "", nil, false, fmt.Errorf("ask_user args are not valid JSON: %v", e)
	}
	question = strings.TrimSpace(raw.Question)
	if question == "" {
		return "", nil, false, fmt.Errorf("ask_user requires a non-empty question")
	}
	if len([]rune(question)) > 1000 {
		return "", nil, false, fmt.Errorf("ask_user question is too long (max 1000 chars); keep it to one or two sentences")
	}
	if len(raw.Options) < 2 || len(raw.Options) > 4 {
		return "", nil, false, fmt.Errorf("ask_user requires 2-4 options, got %d", len(raw.Options))
	}
	seen := map[string]bool{}
	for _, o := range raw.Options {
		label := strings.TrimSpace(o.Label)
		if label == "" {
			return "", nil, false, fmt.Errorf("ask_user options must have non-empty labels")
		}
		if len([]rune(label)) > 120 {
			return "", nil, false, fmt.Errorf("ask_user option label too long (max 120 chars): %q", label)
		}
		if seen[label] {
			return "", nil, false, fmt.Errorf("ask_user options must be mutually exclusive; duplicate label %q", label)
		}
		seen[label] = true
		options = append(options, domain.AskOption{
			Label:       label,
			Description: strings.TrimSpace(o.Description),
		})
	}
	return question, options, raw.AllowFreeText, nil
}

// askChangedLocked 发 thread.ask_changed（调用方须持 e.mu 且已落盘：客户端 rev 不得大于盘上 rev）。
func (e *Engine) askChangedLocked(threadID string, pending *domain.PendingAsk, base, rev uint64) {
	if rev == 0 {
		return
	}
	e.bus.Publish(events.Event{
		Type: events.EventThreadAskChanged, ThreadID: threadID, Rev: rev, BaseRev: base,
		Payload: events.AskPayload{PendingAsk: events.PendingAskToPayload(pending)},
	})
}

// setPendingAskLocked 落盘挂起问题并广播（调用方须持 e.mu）。
func (e *Engine) setPendingAskLocked(t *domain.Thread, pending *domain.PendingAsk) {
	t.PendingAsk = pending
	base, rev := e.bumpRevLocked(t.ID)
	e.saveThreadLocked(t)
	e.askChangedLocked(t.ID, pending, base, rev)
}

// clearPendingAskLocked 清挂起问题并广播（调用方须持 e.mu）；本无问题回 false 不动 rev。
func (e *Engine) clearPendingAskLocked(threadID string) bool {
	t, ok := e.threads[threadID]
	if !ok || t.PendingAsk == nil {
		return false
	}
	t.PendingAsk = nil
	base, rev := e.bumpRevLocked(threadID)
	e.saveThreadLocked(t)
	e.askChangedLocked(threadID, nil, base, rev)
	return true
}

// registerAskWaiterLocked 登记回答通道（调用方须持 e.mu）：同 Thread 已有等待者回 nil。
func (e *Engine) registerAskWaiterLocked(threadID string) chan askAnswer {
	if e.askWaiters == nil {
		e.askWaiters = map[string]chan askAnswer{}
	}
	if _, exists := e.askWaiters[threadID]; exists {
		return nil
	}
	ch := make(chan askAnswer, 1)
	e.askWaiters[threadID] = ch
	return ch
}

func (e *Engine) unregisterAskWaiter(threadID string, ch chan askAnswer) {
	e.mu.Lock()
	if e.askWaiters[threadID] == ch {
		delete(e.askWaiters, threadID)
	}
	e.mu.Unlock()
}

// waitForAnswer 阻塞等回答/中断/暂停广播。暂停命中回 askSuspended（保留 PendingAsk）；
// ctx 取消回 askInterrupted（调用方清问题）；拿到答案回 askAnswered。
// 等待期间不持任何锁、不占模型轮次；pauseWake 广播后复查本 Thread 暂停态（别人的暂停不误伤）。
func (e *Engine) waitForAnswer(ctx context.Context, threadID string, ch chan askAnswer) (askAnswer, askOutcome) {
	for {
		e.mu.Lock()
		wake := e.pauseWake
		paused := e.pauseStatusLocked(threadID) != ""
		e.mu.Unlock()
		if paused {
			return askAnswer{}, askSuspended
		}
		select {
		case ans := <-ch:
			return ans, askAnswered
		case <-ctx.Done():
			return askAnswer{}, askInterrupted
		case <-wake:
			// 某 Thread 请求了暂停：回头复查是不是本 Thread。
		}
	}
}

// askResultText 把答案组装成回模型的 toolresult JSON。
func askResultText(ans askAnswer) string {
	if ans.void {
		return askVoidToolResultText
	}
	out := map[string]any{"answer": ans.label}
	if ans.optionIndex >= 0 {
		out["optionIndex"] = ans.optionIndex
	} else {
		out["answer"] = ans.freeText
		out["freeText"] = true
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// runAskUserTool 是 ask_user 的受理点（runTools 特判）：校验 → 落盘挂起 → 阻塞等答。
// 回 (result, outcome)：outcome=askSuspended 时调用方不得落 toolresult（问题保留待恢复），
// 直接退出 loop 落暂停态；其余 outcome 的 result 由调用方按常规落 toolresult。
func (e *Engine) runAskUserTool(ctx context.Context, threadID, callID, argsJSON string) (tools.Result, askOutcome) {
	start := time.Now()
	origin, parent := toolCallOriginFromCtx(ctx)
	defer func() {
		e.recordToolUse(domain.ToolUse{
			Ts: start.UnixMilli(), DurMs: time.Since(start).Milliseconds(),
			Tool: "ask_user", Thread: threadID, Origin: origin, Parent: parent, CallID: callID,
			Status: "ok", ArgsBytes: len(argsJSON), ExitCode: -1,
			Desc: tools.CallDescription(argsJSON),
		})
	}()
	question, options, allowFreeText, perr := parseAskArgs(argsJSON)
	if perr != nil {
		return tools.Result{Output: perr.Error(), IsErr: true}, askAnswered
	}
	e.mu.Lock()
	t, ok := e.threads[threadID]
	if !ok {
		e.mu.Unlock()
		if _, isSub := e.subThreads[threadID]; isSub {
			return tools.Result{Output: "SubThreads cannot ask the user directly; state the decision you need in your Summary and let the parent Thread ask", IsErr: true}, askAnswered
		}
		return tools.Result{Output: fmt.Sprintf("Thread %s not found", threadID), IsErr: true}, askAnswered
	}
	if t.Status == domain.StatusArchived {
		e.mu.Unlock()
		return tools.Result{Output: "Thread is archived; cannot ask the user", IsErr: true}, askAnswered
	}
	if t.PendingAsk != nil {
		e.mu.Unlock()
		return tools.Result{Output: "A question is already waiting for the user; do not ask another until it is answered", IsErr: true}, askAnswered
	}
	ch := e.registerAskWaiterLocked(threadID)
	if ch == nil {
		e.mu.Unlock()
		return tools.Result{Output: "A question is already waiting for the user", IsErr: true}, askAnswered
	}
	pending := &domain.PendingAsk{
		ID:            fmt.Sprintf("ask_%s_%d", threadID, time.Now().UnixNano()),
		ToolCallID:    callID,
		Question:      question,
		Options:       options,
		AllowFreeText: allowFreeText,
		CreatedAt:     time.Now().UTC(),
	}
	e.setPendingAskLocked(t, pending)
	e.mu.Unlock()
	slog.Info("ask_user 挂起等答", "thread", threadID, "ask", pending.ID)
	// needsUser 已落盘：通知 Super（自身提问在 notify 内跳过，同一问题只投一次）。
	e.notifySuperNeedsUser(threadID, pending)
	ans, outcome := e.waitForAnswer(ctx, threadID, ch)
	e.unregisterAskWaiter(threadID, ch)
	switch outcome {
	case askSuspended:
		// 暂停/系统暂停：保留 PendingAsk，loop 退出落暂停态，恢复后重新进入等待。
		slog.Info("ask_user 暂停退出，问题保留", "thread", threadID, "ask", pending.ID)
		return tools.Result{}, askSuspended
	case askInterrupted:
		e.mu.Lock()
		e.clearPendingAskLocked(threadID)
		e.mu.Unlock()
		return tools.Result{Output: askInterruptedToolResultText, IsErr: true}, askInterrupted
	default:
		// AnswerAsk/作废投递前已清 PendingAsk 并广播，此处只组装结果。
		return tools.Result{Output: askResultText(ans)}, askAnswered
	}
}

// waitPendingAsk 是恢复路径的重新等待（prepareIteration 调）：盘上有 PendingAsk 且其
// toolcall 还悬空（无 toolresult）时，阻塞等答后落 toolresult 再继续迭代。
// 回 false 表示 loop 应退出（暂停保留问题 / 中断已收尾），true 表示可继续发请求。
func (e *Engine) waitPendingAsk(ctx context.Context, threadID, taskID string, turnBaseMsgs int) bool {
	e.mu.Lock()
	t, ok := e.threads[threadID]
	if !ok || t.PendingAsk == nil {
		e.mu.Unlock()
		return true
	}
	pending := t.PendingAsk
	// toolcall 已有配对结果（答案已落盘只是 PendingAsk 没清干净的崩溃窗口）：清掉残留继续。
	h, hok := e.convLocked(threadID)
	if !hok {
		e.mu.Unlock()
		return true
	}
	dangling := false
	for _, id := range danglingToolCalls(*h.msgs) {
		if id == pending.ToolCallID {
			dangling = true
		}
	}
	if !dangling {
		e.clearPendingAskLocked(threadID)
		e.mu.Unlock()
		return true
	}
	ch := e.registerAskWaiterLocked(threadID)
	e.mu.Unlock()
	if ch == nil {
		return true
	}
	slog.Info("ask_user 恢复等待", "thread", threadID, "ask", pending.ID)
	ans, outcome := e.waitForAnswer(ctx, threadID, ch)
	e.unregisterAskWaiter(threadID, ch)
	switch outcome {
	case askSuspended:
		e.finishCancelWithSteer(threadID, taskID, turnBaseMsgs)
		return false
	case askInterrupted:
		e.mu.Lock()
		e.clearPendingAskLocked(threadID)
		e.mu.Unlock()
		toolMsg, total, ok := e.appendToolResult(threadID, pending.ToolCallID, "ask_user",
			tools.Result{Output: askInterruptedToolResultText, IsErr: true})
		e.publishToolFinished(threadID, taskID, pending.ToolCallID, toolMsg, total, ok)
		e.finishCancelWithSteer(threadID, taskID, turnBaseMsgs)
		return false
	default:
		toolMsg, total, ok := e.appendToolResult(threadID, pending.ToolCallID, "ask_user",
			tools.Result{Output: askResultText(ans)})
		e.publishToolFinished(threadID, taskID, pending.ToolCallID, toolMsg, total, ok)
		return true
	}
}

// publishToolFinished 发 tool_finished 增量事件（runTools 与恢复等待共用口径）。
func (e *Engine) publishToolFinished(threadID, taskID, callID string, toolMsg domain.Message, total int, ok bool) {
	if !ok {
		e.bus.Publish(events.Event{Type: events.EventToolFinished, ThreadID: threadID, TaskID: taskID, CallID: callID})
		return
	}
	e.mu.Lock()
	baseRev, rev := e.bumpRevSaveLocked(threadID)
	e.mu.Unlock()
	e.bus.Publish(events.Event{Type: events.EventToolFinished, ThreadID: threadID, TaskID: taskID, CallID: callID,
		Payload: events.AppendPayload{Messages: []domain.Message{toolMsg}, Total: total}, Rev: rev, BaseRev: baseRev})
}

// AnswerAsk 受理用户回答：校验 askId 与选项/自由输入，清 PendingAsk 落盘广播后投递等待者；
// 无等待者（暂停中/重启后 loop 未起）则当场落 toolresult 并起新 turn 续跑。
// optionIndex>=0 为点选；optionIndex<0 时 freeText 必须非空且问题允许自由输入。
func (e *Engine) AnswerAsk(threadID, askID string, optionIndex int, freeText string) error {
	freeText = strings.TrimSpace(freeText)
	e.mu.Lock()
	t, ok := e.threads[threadID]
	if !ok {
		e.mu.Unlock()
		return fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	if t.Status == domain.StatusArchived {
		e.mu.Unlock()
		return fmt.Errorf("Thread %s 已归档，不能回答%w", threadID, apicontract.ErrConflict)
	}
	pending := t.PendingAsk
	if pending == nil {
		e.mu.Unlock()
		return fmt.Errorf("Thread %s 没有待答问题%w", threadID, apicontract.ErrConflict)
	}
	if askID != "" && askID != pending.ID {
		e.mu.Unlock()
		return fmt.Errorf("问题已变更（askId 不匹配），请刷新后重试%w", apicontract.ErrConflict)
	}
	ans := askAnswer{optionIndex: -1}
	if optionIndex >= 0 {
		if optionIndex >= len(pending.Options) {
			e.mu.Unlock()
			return fmt.Errorf("选项下标 %d 超出范围（共 %d 个）", optionIndex, len(pending.Options))
		}
		ans.optionIndex = optionIndex
		ans.label = pending.Options[optionIndex].Label
	} else {
		if !pending.AllowFreeText {
			e.mu.Unlock()
			return fmt.Errorf("该问题不允许自由输入，请点选选项")
		}
		if freeText == "" {
			e.mu.Unlock()
			return fmt.Errorf("自由输入不能为空")
		}
		if len([]rune(freeText)) > 2000 {
			e.mu.Unlock()
			return fmt.Errorf("自由输入过长（上限 2000 字）")
		}
		ans.freeText = freeText
	}
	toolCallID := pending.ToolCallID
	e.clearPendingAskLocked(threadID)
	ch := e.askWaiters[threadID]
	e.mu.Unlock()
	if ch != nil {
		ch <- ans
		slog.Info("ask_user 已回答，唤醒等待者", "thread", threadID)
		return nil
	}
	// 无等待者：落 toolresult 并起新 turn（暂停态回答即恢复续跑）。
	toolMsg, total, ok := e.appendToolResult(threadID, toolCallID, "ask_user",
		tools.Result{Output: askResultText(ans)})
	e.publishToolFinished(threadID, "", toolCallID, toolMsg, total, ok)
	e.mu.Lock()
	h, hok := e.convLocked(threadID)
	if !hok || *h.status == domain.StatusArchived || e.running[threadID] {
		e.mu.Unlock()
		return nil
	}
	e.clearPauseRequestLocked(threadID)
	*h.status = domain.StatusRunning
	runCtx, taskID := e.startTurnLocked(context.Background(), threadID)
	h.save()
	e.mu.Unlock()
	slog.Info("ask_user 回答后起新 turn", "thread", threadID, "task", taskID)
	go e.runLoop(runCtx, threadID, taskID)
	return nil
}

// voidPendingAsk 作废挂起问题（用户发新消息）：清 PendingAsk 并投递等待者（若有）。
// 无等待者时只清状态，悬空 toolcall 的合成结果由 prepareTurnLocked 的 void 文案闭合。
func (e *Engine) voidPendingAsk(threadID string) {
	e.mu.Lock()
	if !e.clearPendingAskLocked(threadID) {
		e.mu.Unlock()
		return
	}
	ch := e.askWaiters[threadID]
	e.mu.Unlock()
	if ch != nil {
		ch <- askAnswer{optionIndex: -1, void: true}
	}
	slog.Info("ask_user 问题被新消息作废", "thread", threadID)
}

// excludePendingAskLocked 从悬空修复名单里剔除待答 ask_user 的 toolcall（调用方须持 e.mu）：
// 问题还挂着等答，合成结果会把卡片作废；其余悬空调用照常修复。
func (e *Engine) excludePendingAskLocked(threadID string, missing []string) []string {
	t, ok := e.threads[threadID]
	if !ok || t.PendingAsk == nil {
		return missing
	}
	out := missing[:0]
	for _, id := range missing {
		if id != t.PendingAsk.ToolCallID {
			out = append(out, id)
		}
	}
	return out
}

// hasPendingAsk 判 Thread 是否有挂起问题（steer/prompt 作废判定用）。
func (e *Engine) hasPendingAsk(threadID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.threads[threadID]
	return ok && t.PendingAsk != nil
}
