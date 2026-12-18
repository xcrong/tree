package engine

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
)

// restart.go 是线上 bin 自更新重启的进行中工作交接（本地开发仓无稳锚点，不走这条）：
//
//	旧进程: PrepareRestart 收尾 → syscall.Exec 换新 bin（cmd/tree/updater.go ScheduleRestart 调）
//	新进程: LoadThreads（running→interrupted）→ ResumeInterrupted 按尾部形状修复后续跑（main.go 调）
//
// 为什么需要：Exec 是整进程换镜像，内存里的 runLoop goroutine、provider 流、
// 工具子进程全死。每步变异已即时落盘（AppendThreadMessages 带 Sync），
// 故盘面尾部形状即检查点，足够无损或近无损续跑——除工具执行中那一格：
// toolcall 已落盘、toolresult 未回，副作用是否已生效未知，禁止重放，
// 改补合成错误 toolresult 让模型先核实工作区（见 danglingToolCalls）。

const restartDrainTimeout = 8 * time.Second

// syntheticRestartToolResultText 补给悬空 toolcall 的合成结果（IsErr）：
// 模型据此先核实再重试，不默认已成功、也不默认未执行（write/exec 无幂等保证）。
const syntheticRestartToolResultText = "[进程重启中断：该工具调用在重启时未返回结果，是否已执行未知（可能已生效）。不要默认成功或失败，请先核实工作区现状再决定是否重试。]"

// syntheticUserInterruptToolResultText 补给被用户中断（Interrupt/归档打断）的批次的合成结果（IsErr）：
// 与重启文案分开，模型才不会把用户叫停误读成进程重启。
const syntheticUserInterruptToolResultText = "[用户中断：该工具调用被中断，未返回结果，是否已执行未知（可能已生效）。不要默认成功或失败，请先核实工作区现状再决定是否重试。]"

// PrepareRestart 是 Exec 前收尾：关门拒新活（restarting 置位后 Prompt/Steer/Spawn 全拒、
// 子唤醒父只入队不起 loop）、取消全部在跑 loop 并等其在落盘边界退出
// （取消路径经 finishCancel 落 interrupted 而非 cancelled）、
// 超时仍跑的残留Thread直接标 interrupted、最后 Sync 全量落盘。
// 调用方须在 HTTP 200 写完后调（ScheduleRestart 已睡 500ms 让响应出去）；
// 返回 Sync 的首错仅供记日志——收尾已扰动在跑 loop，失败也必须继续重启，
// 停在半路会让Thread卡在 interrupted 无人续跑。
func (e *Engine) PrepareRestart() error {
	e.restarting.Store(true)
	// 后台命令不孤立存活：换镜像前先强制杀全部在途 bg 并落 killed 唤醒块，
	// 新进程只消费已入队的 killed 通知、不收养任何在途进程（防无主进程泄漏）。
	e.ShutdownBgJobs()
	deadline := time.Now().Add(restartDrainTimeout)
	for {
		e.mu.Lock()
		cancels := make([]context.CancelFunc, 0, len(e.cancels))
		for _, c := range e.cancels {
			cancels = append(cancels, c)
		}
		runningCount := len(e.running)
		e.mu.Unlock()
		for _, c := range cancels {
			c()
		}
		if runningCount == 0 {
			break
		}
		if time.Now().After(deadline) {
			slog.Warn("重启收尾超时，仍有Thread未退出直接重启", "running", runningCount)
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	// 超时残留：loop 还没来得及经 finishCancel 落 interrupted，直接按盘面状态标好待续跑标记。
	e.mu.Lock()
	for _, t := range e.threads {
		if t.Status == domain.StatusRunning {
			t.Status = domain.StatusInterrupted
			e.saveThreadLocked(t)
		}
	}
	for _, s := range e.subThreads {
		if s.Status == domain.StatusRunning {
			s.Status = domain.StatusInterrupted
			e.saveSubThreadLocked(s)
		}
	}
	e.mu.Unlock()
	if err := e.Sync(); err != nil {
		slog.Warn("重启收尾同步Thread失败", "err", err)
		return err
	}
	slog.Info("重启收尾完成")
	return nil
}

// ResumeInterrupted 续跑全部 interrupted Thread（新进程启动时、serve 前调一次）。
// 逐Thread按尾部形状分三档（见 resumeOne）：纯文本 assistant 尾＝推定已答完直接收尾，
// 其余（user/tool/空正文尾）＝新起 loop 续跑，悬空 toolcall 先补合成结果。
// 尾部再扫一遍 WakeQueue 非空的 Thread 出队续跑：重启收尾期入队的 done 已落盘在此，
// 父当时空闲未标 interrupted 也靠这遍捡回（见 wakeParent）。
// 顺序无关正确性：父子可并行跑（既有形态），子终态经 wakeParent 入父队列，父空闲才起新 turn。
func (e *Engine) ResumeInterrupted() {
	e.mu.Lock()
	var ids []string
	for _, t := range e.threads {
		if t.Status == domain.StatusInterrupted {
			ids = append(ids, t.ID)
		}
	}
	for _, s := range e.subThreads {
		if s.Status == domain.StatusInterrupted {
			ids = append(ids, s.ID)
		}
	}
	e.mu.Unlock()
	sort.Slice(ids, func(i, j int) bool { return domain.CompareThreadID(ids[i], ids[j]) < 0 })
	for _, id := range ids {
		e.resumeOne(id)
	}
	// 尾部扫描：WakeQueue 非空的 Thread（重启收尾期子 done 入队落盘）逐个出队起独立 turn。
	// resumeOne 已起 loop 的 Thread 此刻 running=true，startQueuedLocked 自然跳过不重复起。
	e.mu.Lock()
	var queuedIDs []string
	for _, t := range e.threads {
		if len(t.WakeQueue) > 0 {
			queuedIDs = append(queuedIDs, t.ID)
		}
	}
	e.mu.Unlock()
	sort.Slice(queuedIDs, func(i, j int) bool { return domain.CompareThreadID(queuedIDs[i], queuedIDs[j]) < 0 })
	for _, id := range queuedIDs {
		e.mu.Lock()
		runCtx, taskID, started := e.startQueuedLocked(id)
		e.mu.Unlock()
		if started {
			slog.Info("恢复续跑：已启动排队唤醒Thread", "thread", id, "task", taskID)
			go e.runLoop(runCtx, id, taskID)
		}
	}
	e.reattachBgJobs()
}

// AbortRestart 是 Exec 失败回滚（进程没换成新 bin、继续以旧代码存活）：
// 清 restarting 拒收标志并立即续跑 PrepareRestart 已中断的Thread，免得服务卡在拒收状态。
// 仅 cmd/tree 在 doRestart 返回后调（unix Exec 失败才返回；windows 直接退出不走）。
func (e *Engine) AbortRestart() {
	e.restarting.Store(false)
	e.bgClosed.Store(false)
	slog.Warn("重启已中止，恢复被收尾中断的Thread")
	e.ResumeInterrupted()
}

// resumeOne 修复并续跑单个 interrupted Thread。非 interrupted（已被 wakeParent 等先行启动）、
// 或仍在 running 表中的（AbortRestart 时超时残留 loop 未退）直接跳过。
func (e *Engine) resumeOne(id string) {
	e.mu.Lock()
	h, ok := e.convLocked(id)
	if !ok || *h.status != domain.StatusInterrupted || e.running[id] {
		e.mu.Unlock()
		return
	}
	// 悬空修复：尾部 assistant 的 toolcall 缺配对 toolresult 者逐个补合成错误结果落盘。
	// 补完尾部变为 tool 消息，与正常 loop「工具批次完成、未进下一迭代」的盘面同形，可安全续跑。
	if missing := danglingToolCalls(*h.msgs); len(missing) > 0 {
		slog.Info("恢复续跑：补悬空工具结果", "thread", id, "missing", missing)
		e.appendSyntheticToolResultsLocked(h, missing, syntheticRestartToolResultText)
	}
	msgs := *h.msgs
	if len(msgs) == 0 {
		*h.status = domain.StatusPending
		h.save()
		e.mu.Unlock()
		return
	}
	last := msgs[len(msgs)-1]
	// 纯文本答复尾：turn 实际已答完，只差收尾落盘（succeeded/唤醒父）被重启掐断。
	// 不重跑 loop（重跑会让模型对着自己的完整答复再答一遍）；直接收尾。
	// 冒号偷懒续跑窗口内重启时会把半句当完工——可接受，用户可再发一条。
	if text, complete := completedTextTail(last); complete {
		*h.status = domain.StatusSucceeded
		*h.summary = text
		baseRev, rev := e.bumpRevLocked(id)
		h.save()
		isSub := h.isSub
		e.mu.Unlock()
		slog.Info("恢复续跑：文本尾推定完成", "thread", id, "isSub", isSub)
		e.bus.Publish(events.Event{Type: events.EventThreadCompleted, ThreadID: id, Payload: text, Rev: rev, BaseRev: baseRev})
		if isSub {
			e.wakeParent(id, true, text)
		}
		return
	}
	// 其余尾部（user/tool/仅思考的 assistant）一律新起 loop：buildReq 从落盘历史重建请求，
	// 跑中 steer 的 user 消息都已在历史里，自然带上；WakeQueue 里的 done 不在此路，
	// 由本 turn 收尾 defer 或 ResumeInterrupted 尾部扫描逐条出队。
	*h.status = domain.StatusRunning
	runCtx, taskID := e.startTurnLocked(context.Background(), id)
	h.save()
	e.mu.Unlock()
	slog.Info("恢复续跑：已启动被打断Thread", "thread", id, "task", taskID, "tailRole", last.Role)
	go e.runLoop(runCtx, id, taskID)
}

// appendSyntheticToolResultsLocked 给缺配对结果的 toolcall 按出现序各补一条合成错误 toolresult
// （调用方须持有 e.mu）。appendMessageLocked 的归档封存守卫原样生效：写不进即停手返回已补条数，
// 不绕过守卫硬写（归档中的批次结果留给解封后发请求前的收口）。
func (e *Engine) appendSyntheticToolResultsLocked(h convHandle, missing []string, text string) int {
	added := 0
	for _, callID := range missing {
		if !e.appendMessageLocked(h, domain.Message{
			Role:   "tool",
			Blocks: []domain.Block{{Kind: "toolresult", ToolID: callID, IsErr: true, Text: text}},
		}) {
			break
		}
		added++
	}
	return added
}

// repairDanglingToolResults 是每次发请求前的统一收口（runLoop 调 buildReq 前调用）：
// 尾部若停在缺配对 toolresult 的 toolcall（用户中断/归档解封/历史遗留等路径漏下的结果），
// 按出现序在流尾补合成错误结果并落盘，保证请求里每个 toolcall 都有配对 toolresult，
// 不插回历史、不挪动既有块。返回补写条数。
func (e *Engine) repairDanglingToolResults(threadID, text string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	h, ok := e.convLocked(threadID)
	if !ok {
		return 0
	}
	missing := danglingToolCalls(*h.msgs)
	if len(missing) == 0 {
		return 0
	}
	added := e.appendSyntheticToolResultsLocked(h, missing, text)
	slog.Warn("发请求前补悬空工具结果", "thread", threadID, "missing", missing, "added", added)
	return added
}

// danglingToolCalls 返回最后一条带 toolcall 的 assistant 中缺配对 toolresult 的调用（按出现序）。
// 只看尾部那条：loop 恒为「一轮 assistant＋其工具批次结果」成组落盘，
// 更早批次若缺结果说明当时已被后续迭代越过（正常路径不会发生），不重复补。
func danglingToolCalls(msgs []domain.Message) []string {
	idx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "assistant" {
			continue
		}
		has := false
		for _, b := range msgs[i].Blocks {
			if b.Kind == "toolcall" {
				has = true
				break
			}
		}
		if has {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	done := map[string]bool{}
	for _, m := range msgs[idx+1:] {
		for _, b := range m.Blocks {
			if b.Kind == "toolresult" {
				done[b.ToolID] = true
			}
		}
	}
	var missing []string
	for _, b := range msgs[idx].Blocks {
		if b.Kind == "toolcall" && !done[b.ToolID] {
			missing = append(missing, b.ToolID)
		}
	}
	return missing
}

// completedTextTail 判尾部消息是否为「纯文本答复」：assistant、无 toolcall、正文非空白。
// 回正文与是否收尾。仅思考尾（text 空）不算——loop 本就该续跑一轮让模型出正文。
func completedTextTail(m domain.Message) (string, bool) {
	if m.Role != "assistant" {
		return "", false
	}
	var sb strings.Builder
	for _, b := range m.Blocks {
		if b.Kind == "toolcall" {
			return "", false
		}
		if b.Kind == "text" {
			sb.WriteString(b.Text)
		}
	}
	text := sb.String()
	if strings.TrimSpace(text) == "" {
		return "", false
	}
	return text, true
}
