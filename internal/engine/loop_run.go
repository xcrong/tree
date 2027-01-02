package engine

import (
	"context"
	"log/slog"
	"strings"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
)

// runLoop 核心循环：provider→toolcall→exec→toolresult，直到无工具调用成功、provider 失败或取消。
// 未完工续跑（同 turn 直接再迭代，不注入用户消息，上一轮 assistant 已落盘，下一轮 buildReq 自然带上）：
//  1. 冒号快车道：正文以 :/：结尾视为未完工，零成本直接续跑；
//  2. 截断直通：provider 报长度截断（Message.Truncated）即输出被砍半，不经二判直接续跑；
//  3. 实验性 LLM 二判（默认关，[defaults].llm_judge_continue 打开才跑）：非冒号、非截断、
//     零工具调用时用本 turn 同款模型判是否烂尾（见 loop_judge.go，fail-open）。
//
// 任一轮真正调工具即清零，连续 maxContStrikes 次封顶防空转。
//  4. 空正文直通：零工具调用且正文经 TrimSpace 为空（纯思考/空回复）视为未完工，
//     不经二判直接续跑（判官无正文可判，recentTranscript 也不收思考，调了也白调）。
//  5. 未知工具直通：零工具调用但正文为网关代偿的未知工具提示
//     （如 "(The model asked for a tool this Thread doesn't have.)"），
//     说明本轮调用被网关吞掉、未落成 toolcall/toolresult，不经二判直接续跑
//     让模型用本Thread实有工具重试。
const maxContStrikes = 3

// isLazyColonEnding 判偷懒收尾：TrimSpace 后以半角冒号或全角冒号结尾。
func isLazyColonEnding(s string) bool {
	trimmed := strings.TrimSpace(s)
	return strings.HasSuffix(trimmed, ":") || strings.HasSuffix(trimmed, "：")
}

// isUnknownToolText 判网关代偿的未知工具提示：模型要调了本Thread没有下发的工具，
// 调用被网关吞掉后只剩一句英文代偿正文、零 toolcall。若按正常文本走 LLM 二判，
// 判官会因“无具体任务”判 DONE 直接罢工，故须走直通续跑。
func isUnknownToolText(s string) bool {
	ls := strings.ToLower(s)
	return strings.Contains(ls, "asked for a tool")
}

func (e *Engine) runLoop(ctx context.Context, threadID, taskID string) {
	s := newTurnState(e, ctx, threadID, taskID)
	l := e.threadLock(threadID)
	l.Lock()
	defer l.Unlock()
	defer s.finalize()

	slog.Info("runLoop 开始", "thread", threadID, "task", taskID)
	if !s.setup() {
		return
	}
	for ; ; s.iter++ {
		req, baseMsgs, prep := s.prepareIteration()
		if prep == prepExit {
			return
		}
		streak, canceled := s.streamWithRetry(req)
		if canceled {
			return
		}
		if streak.err != nil {
			if nextReq, retry := s.handleProviderFailure(req, streak); retry {
				req = nextReq
				continue
			}
			return
		}
		msg := streak.msg
		// usage 真值记一轮：下一迭代的压缩阈值以此为准（触发只认上一轮 usage 真值，无真值不压）。
		if streak.lastUsage.InputTokens > 0 {
			s.lastInput = streak.lastUsage.InputTokens
		}
		calls := s.acceptAssistant(msg)
		if len(calls) == 0 {
			if s.handleNoToolsOutcome(req, baseMsgs, msg, streak.lastUsage) == noToolsContinue {
				continue
			}
			return
		}
		// assistant 已落盘 toolcall 但工具还没开跑就收到暂停：整批补合成结果闭合后落暂停态，
		// 绝不执行这批工具（副作用未知），恢复时从已闭合的批次后重放。
		if pause := e.pauseStatus(threadID); pause != "" {
			e.fillInterruptedToolCalls(threadID, calls, pause)
			e.finishCancelWithSteer(threadID, taskID, s.turnBaseMsgs)
			return
		}
		if !s.handoffTools(calls) {
			return
		}
	}
}

// persistConvByIDLocked 按 ID 落盘 Thread/SubThread（消息尾部追加 + 标脏），但不 flush（调用方须持 e.mu）。
// 与 save*Locked / h.save() 只差最后那一次 flushStateLocked：终态路径要把子尾态与父 WakeQueue
// 的脏集合合成同一个 StateDelta，flush 交给调用方统一做（见 commitTerminalLocked）。
func (e *Engine) persistConvByIDLocked(id string) error {
	if t, ok := e.threads[id]; ok {
		return e.persistThreadLocked(t)
	}
	if s, ok := e.subThreads[id]; ok {
		return e.persistSubThreadLocked(s)
	}
	return nil
}

// commitTerminalLocked 用一次 flushStateLocked 提交「子终态 + 父 WakeQueue 入队」这批脏集合（调用方须持 e.mu）：
// persistChild 时先落子（消息尾追加 + 标脏），父入队已由 wakeParentLocked 标脏，两侧合进同一个 StateDelta /
// 同一个 bbolt 事务——落盘前两者都不可见、落盘后同时可见（写盘失败则脏集合保留待下次 Sync 重试）。
// 拆成两次提交就会留下「子已终态而父队列为空」的窗口：那一瞬硬崩或更新重启换掉进程，
// 新进程只续跑 interrupted/suspended，已终态的子不会被重扫，done 永久丢失、父再不被唤醒。
func (e *Engine) commitTerminalLocked(childID string, persistChild bool) {
	var err error
	if persistChild {
		err = e.persistConvByIDLocked(childID)
	}
	if ferr := e.flushStateLocked(); ferr != nil && err == nil {
		err = ferr
	}
	if err != nil {
		label := "Thread"
		if _, isSub := e.subThreads[childID]; isSub {
			label = "SubThread"
		}
		e.saveConvLocked(childID, err, label)
	}
}

// finishDecisionLocked 是零工具调用收尾的统一判定（调用方须持有 e.mu）：
// 回写 Summary，按新消息>截断直通>空正文直通>未知工具直通>冒号续跑>LLM 二判续跑>成功收尾的优先序落盘并清 running，
// 返回动作字串、判定时刻的消息条数（日志用）、版本前后与父侧收口（wakeStart，解锁后起父 loop）；Thread不存在回 "gone"。
// 成功收尾只清 running/cancels 不清 turnTask：归属标记留给 runLoop defer 在同一临界区核对后清。
// 版本只在本轮真的收尾（done）时推进，且与成功尾态 meta、父 WakeQueue 入队同一次落盘（单个 StateDelta）：
// 子终态与父唤醒条目必须原子提交，否则两者之间的崩溃/更新重启会永久丢掉父的唤醒。
// wakeSummary 须是调用方在锁外 trimWakeSummary 过的回报全文（大回报落盘 IO 不进这把锁）。
func (e *Engine) finishDecisionLocked(threadID string, baseMsgs int, lazy, truncated, empty, unknownTool, judgeCont bool, contStrikes int, text, wakeSummary string) (string, int, uint64, uint64, wakeStart) {
	h, ok := e.convLocked(threadID)
	if !ok {
		e.warnConvLoadFailureLocked(threadID, "零工具收尾")
		return "gone", 0, 0, 0, wakeStart{}
	}
	// 零工具收尾是稳定空隙：先 drain 排队 steer（否则 continue-new 探测看不到队列里的转向）。
	e.drainPendingSteerLocked(h)
	*h.summary = text
	// Summary 住 thread_big：标 big 脏，随下面 h.save()/commitTerminalLocked 的 flush 落盘。
	e.markBigDirtyLocked(threadID)
	curLen := len(*h.msgs)
	switch {
	case curLen > baseMsgs+1:
		h.save()
		return "continue-new", curLen, 0, 0, wakeStart{}
	case truncated && contStrikes < maxContStrikes:
		h.save()
		return "continue-truncated", curLen, 0, 0, wakeStart{}
	case empty && contStrikes < maxContStrikes:
		h.save()
		return "continue-empty", curLen, 0, 0, wakeStart{}
	case unknownTool && contStrikes < maxContStrikes:
		h.save()
		return "continue-unknown-tool", curLen, 0, 0, wakeStart{}
	case lazy && contStrikes < maxContStrikes:
		h.save()
		return "continue-lazy", curLen, 0, 0, wakeStart{}
	case judgeCont && contStrikes < maxContStrikes:
		h.save()
		return "continue-judge", curLen, 0, 0, wakeStart{}
	}
	if *h.status != domain.StatusArchived {
		*h.status = domain.StatusSucceeded
		// 顶层 Thread 终态成功即标未读（与 rev bump/父入队同一次 flush 落盘）；
		// SubThread 的完成由父的 WakeQueue 消费、Super 派发的归总管，两者都不标未读。
		e.markTerminalUnreadLocked(threadID, h.isSub)
	}
	// 零工具正常收尾优先：在途暂停请求作废，不遗留到 finalize（内存与落盘字段一起清，
	// 随下面 commitTerminalLocked 的同一次 flush 提交）。
	e.clearPauseRequestLocked(threadID)
	delete(e.running, threadID)
	delete(e.cancels, threadID)
	// 子抢在叫停生效前成功收尾：completed 回报是真相，清掉 sub_interrupt 登记防陈旧误发。
	e.takeSubInterruptWakeLocked(threadID)
	base, rev := e.bumpRevLocked(threadID)
	// 子尾态与父 done 入队只各自标脏，下面一次 flushStateLocked 把它们合成单事务提交。
	parentID, queued := e.wakeParentLocked(threadID, true, wakeSummary)
	e.commitTerminalLocked(threadID, true)
	var ws wakeStart
	if queued {
		ws = e.finishWakeLocked(parentID, threadID, true)
	}
	return "done", curLen, base, rev, ws
}

// finishPausedLocked 在持 e.mu 时落协作式暂停态（paused/suspended），返回待发布的事件
// （调用方 Unlock 后再 Publish）。判定（takePauseDecisionLocked）与落态同一临界区：
// 旧实现先判定解锁、再重锁落态，中间缝隙别的 flush 可能写出「暂停请求已清、状态仍 running」，
// 重启就丢用户暂停意图。不置 Unread/DoneAt、不唤醒父、不发完成/失败事件，只发 thread.interrupted
// 并带暂停态字符串；rev bump + save 与终态同口径。
func (e *Engine) finishPausedLocked(threadID string, status domain.Status) events.Event {
	// 暂停请求与暂停态同一次 save 清/落：takePauseLocked 只清了内存，盘字段还挂着；
	// 状态已是 paused/suspended 而请求还在，下次重启会把它误判成待暂停/待续跑。
	e.clearPauseRequestLocked(threadID)
	baseRev, rev := e.setStatusLocked(threadID, status)
	return events.Event{Type: events.EventThreadInterrupted, ThreadID: threadID, Payload: string(status), Rev: rev, BaseRev: baseRev}
}

// takePauseDecisionLocked 在 e.mu 内原子判定暂停出口（调用方须持 e.mu）：
// 有 pauseReq 则消费并返回其目标状态；重启收尾而无 pauseReq 则落 suspended。
func (e *Engine) takePauseDecisionLocked(threadID string) (domain.Status, bool) {
	if status, ok := e.takePauseLocked(threadID); ok {
		return status, true
	}
	if e.restarting.Load() {
		return domain.StatusSuspended, true
	}
	return "", false
}

// finishCancel 落终态并发 thread.interrupted：Payload 带真实终态字符串（cancelled|paused|suspended，
// 与 domain.Status 值一致），前端据此区分用户取消、手动暂停与系统暂停，不再一律乐观成 cancelled。
func (e *Engine) finishCancel(threadID string) {
	e.mu.Lock()
	status, pause := e.takePauseDecisionLocked(threadID)
	if pause {
		// 暂停收尾消费 sub_interrupt 登记：子没被叫停终态，不发 interrupted 回报。
		e.takeSubInterruptWakeLocked(threadID)
		ev := e.finishPausedLocked(threadID, status)
		e.mu.Unlock()
		slog.Info("runLoop Thread暂停", "thread", threadID, "status", status)
		e.bus.Publish(ev)
		return
	}
	e.mu.Unlock()
	slog.Warn("runLoop Thread取消", "thread", threadID)
	baseRev, rev := e.setStatus(threadID, domain.StatusCancelled)
	// 父经 sub_interrupt 叫停的子：取消终态后把 interrupted 回报入父 WakeQueue。
	// 本路径状态已先落盘，入队随后单独 flush（appendWakeLocked 内 persist），
	// 与 finishCancelWithSteer 的同事务口径只差崩溃窗口内可能丢这条回报，可接受。
	e.mu.Lock()
	ws := e.finishInterruptedChildLocked(threadID)
	e.mu.Unlock()
	e.bus.Publish(events.Event{Type: events.EventThreadInterrupted, ThreadID: threadID, Payload: string(domain.StatusCancelled), Rev: rev, BaseRev: baseRev})
	if ws.started {
		go e.runLoop(ws.runCtx, ws.parentID, ws.taskID)
	}
}

// finishFailWithSteer 与 finishCancelWithSteer 是取消/失败出口的统一终态收口：
// 判定「未消费 steer」与落终态在同一 e.mu 临界区内原子完成，杜绝 steer 抢在两者之间落盘成孤儿；
// 若发现未消费 steer，则按 continue-new 起新 turn 消费并返回 true，调用方须直接 return，
// 不再发终态事件或 wakeParent（避免假终态与父收到重复 done）。
// 暂停/系统收尾期间一律不走新 turn：落暂停态，留已落盘消息给恢复后消费。
// wakeText 是失败回报正文：锁外先 trim 过，入队与子失败尾态同一次 flush 提交（见 commitTerminalLocked）。
func (e *Engine) finishFailWithSteer(threadID, taskID string, turnBaseMsgs int, payload, wakeText string) bool {
	wakeSummary := e.trimWakeSummary(threadID, wakeText)
	e.mu.Lock()
	if status, pause := e.takePauseDecisionLocked(threadID); pause {
		e.takeSubInterruptWakeLocked(threadID)
		ev := e.finishPausedLocked(threadID, status)
		e.mu.Unlock()
		e.bus.Publish(ev)
		return false
	}
	// 父经 sub_interrupt 叫停后 provider 以失败收尾：回报按 interrupted 入队（叫停是真相，
	// 不是子自己失败），且未消费 steer 不得把子顶起来续跑。
	parentStopped := e.takeSubInterruptWakeLocked(threadID)
	if !parentStopped {
		if runCtx, nextTask, ok := e.continueSteerOnTerminalLocked(threadID, taskID, turnBaseMsgs); ok {
			e.mu.Unlock()
			slog.Info("runLoop 失败后发现未消费 steer，起新 turn 续跑", "thread", threadID, "task", taskID, "next", nextTask)
			go e.runLoop(runCtx, threadID, nextTask)
			return true
		}
	}
	// 与 setStatus 同口径：归档封存不动状态也不动版本。
	var base, rev uint64
	persistChild := false
	if h, ok := e.convLocked(threadID); ok && *h.status != domain.StatusArchived {
		*h.status = domain.StatusFailed
		e.markTerminalUnreadLocked(threadID, h.isSub)
		base, rev = e.bumpRevLocked(threadID)
		persistChild = true
	} else if !ok {
		e.warnConvLoadFailureLocked(threadID, "失败终态")
	}
	// 子失败尾态与父 done 入队同事务提交（单次 flushStateLocked）。
	var parentID string
	var queued bool
	if parentStopped {
		parentID, queued = e.wakeParentInterruptedLocked(threadID)
	} else {
		parentID, queued = e.wakeParentLocked(threadID, false, wakeSummary)
	}
	e.commitTerminalLocked(threadID, persistChild)
	var ws wakeStart
	if queued {
		ws = e.finishWakeLocked(parentID, threadID, true)
	}
	// 顶层 Thread 终态 failed 已落盘：就绪门槛由 notifySuperThreadTerminal 统一判（selfRunning=true
	// 跳过「自身仍在 running 册」这一项）：子单尚在跑/唤醒队列未消费时本轮只是暂歇，
	// 登记待补发、等真正空闲再发（见 maybeNotifySuperSettled）。
	e.mu.Unlock()
	e.bus.Publish(events.Event{Type: events.EventThreadFailed, ThreadID: threadID, TaskID: taskID, Payload: payload, Rev: rev, BaseRev: base})
	// 顶层 Thread 终态 failed 已落盘：通知 Super 处置（SubThread 失败由父 WakeQueue 消费，不重复通知；
	// 成功完成的通知走 notifySuperThreadSucceeded，只投 Super 派发的 Thread）。
	if persistChild {
		e.notifySuperThreadTerminal(threadID, domain.StatusFailed, rev, payload, true)
	}
	if ws.started {
		go e.runLoop(ws.runCtx, ws.parentID, ws.taskID)
	}
	return false
}

// finishCancelWithSteer 先看 pauseReq/重启收尾：命中则落 paused/suspended 且绝不起新 turn；
// 已入队的 PendingSteer 由 runLoop defer 的 finalize 落盘为普通 user 消息，恢复时 buildReq 自然带上。
func (e *Engine) finishCancelWithSteer(threadID, taskID string, turnBaseMsgs int) bool {
	e.mu.Lock()
	if status, pause := e.takePauseDecisionLocked(threadID); pause {
		e.takeSubInterruptWakeLocked(threadID)
		ev := e.finishPausedLocked(threadID, status)
		e.mu.Unlock()
		e.bus.Publish(ev)
		return false
	}
	// 父经 sub_interrupt 叫停：未消费 steer 不得把子顶起来续跑（叫停意图优先），
	// 直接落取消终态并把 interrupted 回报入父 WakeQueue，与子终态同一次 flush。
	parentStopped := e.subInterruptWake[threadID]
	if !parentStopped {
		if runCtx, nextTask, ok := e.continueSteerOnTerminalLocked(threadID, taskID, turnBaseMsgs); ok {
			e.mu.Unlock()
			slog.Info("runLoop 取消后发现未消费 steer，起新 turn 续跑", "thread", threadID, "task", taskID, "next", nextTask)
			go e.runLoop(runCtx, threadID, nextTask)
			return true
		}
	}
	var base, rev uint64
	persistChild := false
	if h, ok := e.convLocked(threadID); ok && *h.status != domain.StatusArchived {
		*h.status = domain.StatusCancelled
		base, rev = e.bumpRevLocked(threadID)
		persistChild = true
	} else if !ok {
		e.warnConvLoadFailureLocked(threadID, "取消终态")
	}
	// 入队只标脏、与子取消终态同一次 flush（口径同成功/失败终态），落盘后再 finishWake 起父 turn。
	parentID, queued := "", false
	if parentStopped {
		e.takeSubInterruptWakeLocked(threadID)
		parentID, queued = e.wakeParentInterruptedLocked(threadID)
	}
	if persistChild || queued {
		e.commitTerminalLocked(threadID, persistChild)
	}
	var ws wakeStart
	if queued {
		ws = e.finishWakeLocked(parentID, threadID, true)
	}
	e.mu.Unlock()
	e.bus.Publish(events.Event{Type: events.EventThreadInterrupted, ThreadID: threadID, Payload: string(domain.StatusCancelled), Rev: rev, BaseRev: base})
	if ws.started {
		go e.runLoop(ws.runCtx, ws.parentID, ws.taskID)
	}
	return false
}

// buildReq 把Thread历史转统一请求；丢失归档产物时 warn 并返回 nil（兼容只读/测试调用）。
