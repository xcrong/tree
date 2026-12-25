package engine

import (
	"context"
	"log/slog"
	"strings"
	"time"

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
		if !s.handoffTools(calls) {
			return
		}
	}
}

// finishDecisionLocked 是零工具调用收尾的统一判定（调用方须持有 e.mu）：
// 回写 Summary，按新消息>截断直通>空正文直通>未知工具直通>冒号续跑>LLM 二判续跑>成功收尾的优先序落盘并清 running，
// 返回动作字串与判定时刻的消息条数（日志用）；Thread不存在回 "gone"。
// 成功收尾只清 running/cancels 不清 turnTask：归属标记留给 runLoop defer 在同一临界区核对后清。
// finishDecisionLocked 完成判定与成功收尾（调用方须持 e.mu）：返回 (动作, 当前消息数, 版本前, 版本后)。
// 版本只在本轮真的收尾（done）时推进，且与成功尾态的 meta 同一次落盘——
// 再单独补一次 save 就会在「状态已可观察」之后再写盘。
func (e *Engine) finishDecisionLocked(threadID string, baseMsgs int, lazy, truncated, empty, unknownTool, judgeCont bool, contStrikes int, text string) (string, int, uint64, uint64) {
	h, ok := e.convLocked(threadID)
	if !ok {
		return "gone", 0, 0, 0
	}
	// 零工具收尾是稳定空隙：先 drain 排队 steer（否则 continue-new 探测看不到队列里的转向）。
	e.drainPendingSteerLocked(h)
	*h.summary = text
	curLen := len(*h.msgs)
	switch {
	case curLen > baseMsgs+1:
		h.save()
		return "continue-new", curLen, 0, 0
	case truncated && contStrikes < maxContStrikes:
		h.save()
		return "continue-truncated", curLen, 0, 0
	case empty && contStrikes < maxContStrikes:
		h.save()
		return "continue-empty", curLen, 0, 0
	case unknownTool && contStrikes < maxContStrikes:
		h.save()
		return "continue-unknown-tool", curLen, 0, 0
	case lazy && contStrikes < maxContStrikes:
		h.save()
		return "continue-lazy", curLen, 0, 0
	case judgeCont && contStrikes < maxContStrikes:
		h.save()
		return "continue-judge", curLen, 0, 0
	}
	if *h.status != domain.StatusArchived {
		*h.status = domain.StatusSucceeded
		// 顶层 Thread 终态成功即标未读（与 rev bump 同一次 h.save 落盘）；
		// SubThread 的完成由父的 WakeQueue 消费，不单独进收件箱。
		if !h.isSub {
			if t, ok := e.threads[threadID]; ok {
				t.Unread = true
				t.DoneAt = time.Now().UTC()
			}
		}
	}
	delete(e.running, threadID)
	delete(e.cancels, threadID)
	base, rev := e.bumpRevLocked(threadID)
	h.save()
	return "done", curLen, base, rev
}

// finishCancel 落终态并发 thread.interrupted：Payload 带真实终态字符串（cancelled|interrupted，
// 与 domain.Status 值一致），前端据此区分用户取消与重启中断，不再一律乐观成 cancelled。
func (e *Engine) finishCancel(threadID string) {
	// 重启收尾取消不是用户取消：落 interrupted 待新进程续跑，不落 cancelled（语义：没做完，非放弃）。
	if e.restarting.Load() {
		slog.Info("runLoop 重启收尾中断", "thread", threadID)
		baseRev, rev := e.setStatus(threadID, domain.StatusInterrupted)
		e.bus.Publish(events.Event{Type: events.EventThreadInterrupted, ThreadID: threadID, Payload: string(domain.StatusInterrupted), Rev: rev, BaseRev: baseRev})
		return
	}
	slog.Warn("runLoop Thread取消", "thread", threadID)
	baseRev, rev := e.setStatus(threadID, domain.StatusCancelled)
	e.bus.Publish(events.Event{Type: events.EventThreadInterrupted, ThreadID: threadID, Payload: string(domain.StatusCancelled), Rev: rev, BaseRev: baseRev})
}

// finishFailWithSteer 与 finishCancelWithSteer 是取消/失败出口的统一终态收口：
// 判定「未消费 steer」与落终态在同一 e.mu 临界区内原子完成，杜绝 steer 抢在两者之间落盘成孤儿；
// 若发现未消费 steer，则按 continue-new 起新 turn 消费并返回 true，调用方须直接 return，
// 不再发终态事件或 wakeParent（避免假终态与父收到重复 done）。
func (e *Engine) finishFailWithSteer(threadID, taskID string, turnBaseMsgs int, payload, wakeText string) bool {
	e.mu.Lock()
	if runCtx, nextTask, ok := e.continueSteerOnTerminalLocked(threadID, taskID, turnBaseMsgs); ok {
		e.mu.Unlock()
		slog.Info("runLoop 失败后发现未消费 steer，起新 turn 续跑", "thread", threadID, "task", taskID, "next", nextTask)
		go e.runLoop(runCtx, threadID, nextTask)
		return true
	}
	// 与 setStatus 同口径：归档封存不动状态也不动版本。
	var base, rev uint64
	if h, ok := e.convLocked(threadID); ok && *h.status != domain.StatusArchived {
		*h.status = domain.StatusFailed
		if !h.isSub {
			if t, ok := e.threads[threadID]; ok {
				t.Unread = true
				t.DoneAt = time.Now().UTC()
			}
		}
		base, rev = e.bumpRevLocked(threadID)
		h.save()
	}
	e.mu.Unlock()
	e.bus.Publish(events.Event{Type: events.EventThreadFailed, ThreadID: threadID, TaskID: taskID, Payload: payload, Rev: rev, BaseRev: base})
	e.wakeParent(threadID, false, wakeText)
	return false
}

func (e *Engine) finishCancelWithSteer(threadID, taskID string, turnBaseMsgs int) bool {
	if e.restarting.Load() {
		// 重启收尾：留 interrupted 与新盘面消息给新进程恢复，不在退出前起新 turn。
		e.drainPendingSteer(threadID)
		e.finishCancel(threadID)
		return false
	}
	e.mu.Lock()
	if runCtx, nextTask, ok := e.continueSteerOnTerminalLocked(threadID, taskID, turnBaseMsgs); ok {
		e.mu.Unlock()
		slog.Info("runLoop 取消后发现未消费 steer，起新 turn 续跑", "thread", threadID, "task", taskID, "next", nextTask)
		go e.runLoop(runCtx, threadID, nextTask)
		return true
	}
	var base, rev uint64
	if h, ok := e.convLocked(threadID); ok && *h.status != domain.StatusArchived {
		*h.status = domain.StatusCancelled
		base, rev = e.bumpRevLocked(threadID)
		h.save()
	}
	e.mu.Unlock()
	e.bus.Publish(events.Event{Type: events.EventThreadInterrupted, ThreadID: threadID, Payload: string(domain.StatusCancelled), Rev: rev, BaseRev: base})
	return false
}

// buildReq 把Thread历史转统一请求；丢失归档产物时 warn 并返回 nil（兼容只读/测试调用）。
