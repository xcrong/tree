package engine

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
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
	ctx = logging.WithThread(ctx, threadID, taskID)
	loopStart := time.Now()
	l := e.threadLock(threadID)
	l.Lock()
	defer l.Unlock()
	defer func() {
		// 终态收尾：批次内入队的 steer 直接落盘防丢（取消/重启/失败都走这里；done 走 WakeQueue 不经此路）。
		e.flushPendingSteerOnExit(threadID)
		e.mu.Lock()
		// 归属守卫：抢跑的新 turn 已把 turnTask 改成自己的 taskID 时，本 defer 无权清其
		// running/cancels（旧行为会把新 turn 的登记抹掉、留下无主 loop），直接退出。
		if e.turnTask[threadID] != taskID {
			e.mu.Unlock()
			return
		}
		delete(e.running, threadID)
		delete(e.cancels, threadID)
		delete(e.turnTask, threadID)
		// 成功/失败终态才自动续跑队首回调；取消/中断/归档保留队列不续跑（归档已由归档入口清队）。
		var runCtx context.Context
		var queuedTask string
		queued := false
		if h, ok := e.convLocked(threadID); ok && (*h.status == domain.StatusSucceeded || *h.status == domain.StatusFailed) {
			runCtx, queuedTask, queued = e.startQueuedLocked(threadID)
		}
		e.mu.Unlock()
		if queued {
			// 新 goroutine 会卡在 threadLock 上，等本 loop 的 defer l.Unlock 后才真正开跑，顺序安全。
			go e.runLoop(runCtx, threadID, queuedTask)
		}
	}()

	slog.Info("runLoop 开始", "thread", threadID, "task", taskID)
	// turn_started 标一个持久变化（running）：bump 版本 → 落盘 meta（rev 随盘）→ 再发事件。
	e.mu.Lock()
	baseRev, rev := e.bumpRevSaveLocked(threadID)
	e.mu.Unlock()
	e.bus.Publish(events.Event{Type: events.EventTurnStarted, ThreadID: threadID, TaskID: taskID, Rev: rev, BaseRev: baseRev})
	// turn 级快照：Thread 只按显式绑定解析（空绑定/解析不了 = 该 turn 失败，不猜快照），
	// SubThread 按工种默认或父 Thread 绑定（见 resolveSubBinding）；切换只影响新 turn。
	e.mu.Lock()
	var snapT *domain.Thread
	var snapS *domain.SubThread
	turnBaseMsgs := 0
	if tt, ok := e.threads[threadID]; ok {
		cp := *tt
		snapT = &cp
		turnBaseMsgs = len(tt.Messages)
	} else if ss, ok := e.subThreads[threadID]; ok {
		cp := *ss
		snapS = &cp
		turnBaseMsgs = len(ss.Messages)
	}
	e.mu.Unlock()
	seededLastInput := 0
	if snapT != nil {
		seededLastInput = snapT.LastInputTokens
	} else if snapS != nil {
		seededLastInput = snapS.LastInputTokens
	}
	var prov providers.Provider
	if snapT != nil {
		prov, _ = e.resolveBinding(*snapT)
	} else if snapS != nil {
		prov, _ = e.resolveSubBinding(*snapS)
	}
	// 标题并行精修：起手就异步跑 LLM，不堵主回复流；占位才跑，定制标题直接跳过。
	// 保持 NewThread 等 LLM 回来再更新（无秒写截断）；SubThread仅占位时补截断（无 LLM）。
	if snapT != nil {
		if isPlaceholderTitle(snapT.Title) {
			snapCopy := append([]domain.Message(nil), snapT.Messages...)
			go e.rewriteTitle(context.Background(), threadID, snapCopy)
		}
	} else if snapS != nil {
		if isPlaceholderTitle(snapS.Title) {
			snapCopy := append([]domain.Message(nil), snapS.Messages...)
			go e.rewriteTitle(context.Background(), threadID, snapCopy)
		}
	}
	if prov == nil {
		// threadUnbound 区分两种「没 provider」：Thread 从未绑定供应商（可在设置页选模型自愈），
		// 与「没有可用供应商/绑定的 ID 解析不了」，后者只能先建/修供应商。
		msg := "未配置可用供应商，请先在设置页新建供应商后重试"
		if snapT != nil && snapT.ProviderID == "" {
			msg = "该 Thread 未绑定供应商，请在设置页选择模型后重试"
		}
		// 裸 Engine（单测直调开子）无 provider：记失败不 panic，旧存在性断言不受影响。
		slog.Error("runLoop 无 provider", "thread", threadID, "task", taskID)
		e.finishFailWithSteer(threadID, taskID, turnBaseMsgs, msg, "未配置可用供应商")
		return
	}
	for iter, lastInput, overflowCompacts, contStrikes := 0, seededLastInput, 0, 0; ; iter++ {
		if ctx.Err() != nil {
			slog.Warn("runLoop 迭代前已取消", "thread", threadID, "task", taskID, "iter", iter+1, "elapsed", time.Since(loopStart))
			e.finishCancelWithSteer(threadID, taskID, turnBaseMsgs)
			return
		}
		// 发请求前统一收口：历史尾部若还停在缺配对 toolresult 的 toolcall（用户中断、归档解封等），
		// 先在流尾按出现序补合成错误结果，buildReq 拼出的请求才不含悬空 toolcall。
		e.repairDanglingToolResults(threadID, syntheticUserInterruptToolResultText)
		// 上一迭代的工具批次已收口：补落批次内延后的 steer，buildReq 才能带上。
		e.flushPendingSteer(threadID)
		req, reqErr := e.buildReqErr(threadID)
		if reqErr != nil {
			slog.Error("runLoop 请求构造失败", "thread", threadID, "task", taskID, "iter", iter+1, "err", logging.ErrText(reqErr, 500))
			e.finishFailWithSteer(threadID, taskID, turnBaseMsgs, reqErr.Error(), reqErr.Error())
			return
		}
		if req == nil {
			slog.Error("runLoop Thread消失", "thread", threadID, "task", taskID, "elapsed", time.Since(loopStart))
			return
		}
		// turn 内自触发：只认上一轮 usage 真值（首轮由持久化 LastInputTokens 播种，无真值靠溢出 force 兜底）。
		// 默认走本地归档（不调 LLM），压缩全程同步阻塞本迭代；压完重建请求后才继续本轮任务迭代（续跑）。
		if compactedReq, ok, cerr := e.ensureCompacted(ctx, threadID, taskID, prov, req.Model, req, lastInput, false); cerr != nil {
			slog.Error("runLoop 压缩产物缺失", "thread", threadID, "task", taskID, "err", logging.ErrText(cerr, 500))
			e.finishFailWithSteer(threadID, taskID, turnBaseMsgs, cerr.Error(), cerr.Error())
			return
		} else if ok {
			req = compactedReq
			lastInput = 0
			// 压缩用 WithoutCancel 不中断：若期间被 cancel，压缩完成后直接收尾，
			// 不再用已取消的 ctx 发 provider/tool（真正的暂停→续跑/停）。
			if ctx.Err() != nil {
				slog.Warn("runLoop 压缩后已取消", "thread", threadID, "task", taskID, "iter", iter+1)
				e.finishCancelWithSteer(threadID, taskID, turnBaseMsgs)
				return
			}
		}
		// baseMsgs 取压缩后的消息数（不含注入的 system 消息），与收尾时 curLen 同口径对比；
		// 消息只追加不删（压缩只插块不删消息，此处已对齐压缩后的基准），计数单调。
		e.mu.Lock()
		baseMsgs := 0
		if tt, ok := e.threads[threadID]; ok {
			baseMsgs = len(tt.Messages)
		} else if ss, ok := e.subThreads[threadID]; ok {
			baseMsgs = len(ss.Messages)
		}
		e.mu.Unlock()
		slog.Debug("runLoop 迭代", "thread", threadID, "task", taskID, "iter", iter+1, "msgs", len(req.Messages), "tools", len(req.Tools))
		var msg providers.Message
		var err error
		var lastUsage providers.Usage
		for attempt := 0; ; attempt++ {
			provStart := time.Now()
			msg, err = prov.Stream(ctx, *req, func(ev providers.StreamEvent) {
				if ev.Type == "usage" {
					lastUsage = ev.Usage
					e.addUsage(threadID, ev.Usage, time.Since(provStart))
				}
				e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID, TaskID: taskID, Payload: ev})
			})
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				slog.Warn("runLoop provider 取消", "thread", threadID, "task", taskID, "iter", iter+1, "attempt", attempt+1, "elapsed", time.Since(loopStart), "err", logging.ErrText(ctx.Err(), 200))
				e.finishCancelWithSteer(threadID, taskID, turnBaseMsgs)
				return
			}
			slog.Warn("runLoop provider 失败", "thread", threadID, "task", taskID, "iter", iter+1, "attempt", attempt+1, "provElapsed", time.Since(provStart), "elapsed", time.Since(loopStart), "err", logging.ErrText(err, 500))
			if attempt >= maxRetries {
				break
			}
			// 失败只重试该Thread：新 Attempt
			e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID, TaskID: taskID, Payload: fmt.Sprintf("attempt %d 重试", attempt+2)})
			select {
			case <-ctx.Done():
				slog.Warn("runLoop 退避中取消", "thread", threadID, "task", taskID, "elapsed", time.Since(loopStart))
				e.finishCancelWithSteer(threadID, taskID, turnBaseMsgs)
				return
			case <-time.After(time.Duration(attempt+1) * 200 * time.Millisecond):
			}
		}
		if err != nil {
			// 穿透兜底：provider 报 context 超限时强制本地归档再续跑（最多 2 次且每次必须有进展，
			// 无进展即直接失败，禁止无限重试；自动路径绝不调用 soft）。
			if isContextOverflow(err) && overflowCompacts < 2 {
				overflowCompacts++
				slog.Warn("runLoop context 穿透强制压缩", "thread", threadID, "task", taskID, "iter", iter+1, "err", logging.ErrText(err, 300))
				// 溢出路径与阈值路径共用 ensureCompacted(force)：keep 预算由 compactKeepBudget(threshold) 统一派生。
				compactedReq, ok, cerr := e.ensureCompacted(ctx, threadID, taskID, prov, req.Model, req, lastInput, true)
				if cerr != nil {
					slog.Error("runLoop 强制压缩产物缺失", "thread", threadID, "task", taskID, "err", logging.ErrText(cerr, 500))
					e.finishFailWithSteer(threadID, taskID, turnBaseMsgs, cerr.Error(), cerr.Error())
					return
				}
				if ok {
					req = compactedReq
					lastInput = 0
					continue
				}
				slog.Warn("runLoop 强制压缩无进展", "thread", threadID, "task", taskID)
			}
			slog.Error("runLoop Thread失败", "thread", threadID, "task", taskID, "elapsed", time.Since(loopStart), "usageIn", lastUsage.InputTokens, "usageOut", lastUsage.OutputTokens, "usageHit", lastUsage.CachedTokens, "err", logging.ErrText(err, 500))
			// 失败出口同样检查落盘后的 steer：有未消费 steer 则按 continue-new 起新 turn，
			// 否则落 Failed 并唤醒父（不再等下一个 turn）。
			e.finishFailWithSteer(threadID, taskID, turnBaseMsgs, err.Error(), err.Error())
			return
		}
		// usage 真值记一轮：下一迭代的压缩阈值以此为准（触发只认上一轮 usage 真值，无真值不压）。
		if lastUsage.InputTokens > 0 {
			lastInput = lastUsage.InputTokens
		}
		calls := msg.ToolCalls()
		if len(calls) == 0 {
			// 文本回捞（删不得，见 textcalls.go 头注）：模型把调用写成正文时解析成 toolcall 再执行，
			// 避免零调用静默成功。块在落盘前补齐，历史保持调用/结果配对。
			if parsed := ParseTextToolCalls(msg.Text(), e.registry); len(parsed) > 0 {
				msg.Blocks = append(msg.Blocks, parsed...)
				calls = parsed
				slog.Info("runLoop 文本回捞工具调用", "thread", threadID, "task", taskID, "calls", len(parsed))
			}
		}
		if len(calls) > 0 {
			// 去重：调用标记已落成 toolcall 块，原文标记清掉只留自然语言，
			// 否则 UI 重复展示、历史反复回带浪费 token。无调用时不洗，
			// 保留失败尝试现场供诊断。
			msg.Blocks = ScrubAssistantBlocks(msg.Blocks)
		}
		assistantMsg, _, assistantOK := e.appendAssistant(threadID, msg)
		if len(calls) == 0 {
			// 成功收尾判定与清 running 同一临界区（与 SteerBlocks 跑中追加互斥）：
			// 本次 buildReq 后有新消息（只有跑中 steer 直接追加能触发，子 done 走 WakeQueue 不进消息流，
			// curLen>base+1，+1 为刚追加的 assistant）则继续同 task 再迭代消费；无则在同一锁内清 running 并置 succeeded，
			// 此后 steer 追加必走启新 loop 分支，不会插进已收尾的空隙无人消费。
			// 此处清 running 后到 defer 之间可被 steer/入队抢跑起新 turn，turnTask 归属守卫防旧 defer 误清。
			// 冒号偷懒续跑：无工具调用且正文以 :/：结尾视为未完工，同 turn 直接再迭代（不注入
			// 用户消息，上一轮 assistant 已落盘，下一轮 buildReq 自然带上）；连续封顶后按正常成功收尾。
			// 标题由 runLoop 起手异步精修，此处只存 Summary，不再同步堵 completed。
			lazy := isLazyColonEnding(msg.Text())
			// 截断直通：本轮输出被长度砍半是事实性未完工，不经二判直接续跑（省一次判官调用）。
			truncated := msg.Truncated
			// 空正文直通：零工具调用且无正文（纯思考/空回复）视为未完工，同 turn 直接再迭代；
			// 与工具尾同理，不断 turn、不注入用户消息，下一轮 buildReq 自然带上已落盘的思考块。
			// 判官无正文可判（空直接放行），此处不经二判；仍受同 turn 连续上限约束。
			empty := strings.TrimSpace(msg.Text()) == ""
			// 未知工具直通：网关吞掉本Thread未下发工具的调用后只剩代偿正文，
			// 须同 turn 续跑让模型用实有工具重试；不经二判，仍受连续上限约束。
			unknownTool := isUnknownToolText(msg.Text())
			// 实验性 LLM 二判：非冒号、非截断、非空、非未知工具、零工具调用时用本 turn 同款模型判是否烂尾（fail-open）。
			// 默认关闭（e.llmJudge，[defaults].llm_judge_continue 手动打开）：关时省掉这次额外模型调用。
			// 放锁前调用不占 e.mu；若判定期间有新消息（steer）落盘，下面新消息分支优先，
			// 本次二判结果作废，只多花一次调用，防空转计数不受影响。
			judgeCont := false
			if e.llmJudge.Load() && !lazy && !truncated && !empty && !unknownTool {
				judgeCont = e.judgeUnfinished(ctx, prov, req.Model, threadID, msg.Text())
				if ctx.Err() != nil {
					slog.Warn("runLoop 二判后已取消", "thread", threadID, "task", taskID)
					e.finishCancelWithSteer(threadID, taskID, turnBaseMsgs)
					return
				}
			}
			e.mu.Lock()
			action, curLen, baseRev, rev := e.finishDecisionLocked(threadID, baseMsgs, lazy, truncated, empty, unknownTool, judgeCont, contStrikes, msg.Text())
			e.mu.Unlock()
			switch action {
			case "gone":
				return
			case "continue-new":
				slog.Info("runLoop 发现新消息继续消费", "thread", threadID, "task", taskID, "base", baseMsgs, "cur", curLen)
				continue
			case "continue-lazy":
				contStrikes++
				slog.Info("runLoop 冒号偷懒续跑", "thread", threadID, "task", taskID, "strikes", contStrikes)
				continue
			case "continue-truncated":
				contStrikes++
				slog.Info("runLoop 截断续跑", "thread", threadID, "task", taskID, "strikes", contStrikes)
				e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID, TaskID: taskID, Payload: fmt.Sprintf("输出被截断，续跑第%d次", contStrikes)})
				continue
			case "continue-empty":
				contStrikes++
				slog.Info("runLoop 空正文续跑", "thread", threadID, "task", taskID, "strikes", contStrikes)
				e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID, TaskID: taskID, Payload: fmt.Sprintf("只返回思考无正文，续跑第%d次", contStrikes)})
				continue
			case "continue-unknown-tool":
				contStrikes++
				slog.Info("runLoop 未知工具续跑", "thread", threadID, "task", taskID, "strikes", contStrikes)
				e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID, TaskID: taskID, Payload: fmt.Sprintf("模型请求了不存在的工具，续跑第%d次", contStrikes)})
				continue
			case "continue-judge":
				contStrikes++
				slog.Info("runLoop LLM判定续跑", "thread", threadID, "task", taskID, "strikes", contStrikes)
				e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID, TaskID: taskID, Payload: fmt.Sprintf("LLM判定未完工，续跑第%d次", contStrikes)})
				continue
			}
			slog.Info("runLoop Thread成功", "thread", threadID, "task", taskID, "elapsed", time.Since(loopStart), "iters", iter+1, "textLen", len(msg.Text()), "usageIn", lastUsage.InputTokens, "usageOut", lastUsage.OutputTokens, "usageHit", lastUsage.CachedTokens)
			e.bus.Publish(events.Event{Type: events.EventThreadCompleted, ThreadID: threadID, TaskID: taskID, Payload: msg.Text(), Rev: rev, BaseRev: baseRev})
			e.wakeParent(threadID, true, msg.Text())
			return
		}
		// 任一轮真正调工具即清零未完工连续计数（正常工作一次清空，防误伤正常间隔冒号）。
		contStrikes = 0
		cont := func() bool {
			if !assistantOK {
				return e.runTools(ctx, threadID, taskID, calls, nil, turnBaseMsgs)
			}
			cp := assistantMsg
			return e.runTools(ctx, threadID, taskID, calls, &cp, turnBaseMsgs)
		}()
		if !cont {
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
		e.flushPendingSteerOnExit(threadID)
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
func (e *Engine) buildReq(threadID string) *providers.ChatReq {
	req, err := e.buildReqErr(threadID)
	if err != nil {
		slog.Warn("buildReq 失败", "thread", threadID, "err", logging.ErrText(err, 300))
		return nil
	}
	return req
}

// buildReqErr 把Thread历史转统一请求；带版本化归档的压缩块在此按视觉能力展开，
// 展示流不改、近期尾部原样保留；归档产物缺失/损坏/版本不符显式回 error。
func (e *Engine) buildReqErr(threadID string) (*providers.ChatReq, error) {
	// 先锁内快照Thread（含绑定），锁外解析模型并转换（避免 resolver/文件读在 e.mu 内阻塞）。
	e.mu.Lock()
	var kind domain.ThreadKind
	var workspaces []domain.Workspace
	var msgs []domain.Message
	var providerID, model, thinkingEffort, parentThreadID string
	var storeDir string
	isThread := false
	exists := false
	if t, ok := e.threads[threadID]; ok {
		exists = true
		isThread = true
		kind = t.Kind
		providerID, model = t.ProviderID, t.Model
		thinkingEffort = t.ThinkingEffort
		storeDir = e.storeDir
		workspaces = domain.CloneWorkspaces(t.Workspaces)
		msgs = append([]domain.Message(nil), t.Messages...)
		for i := range msgs {
			msgs[i].Blocks = append([]domain.Block(nil), t.Messages[i].Blocks...)
		}
	} else if s, ok := e.subThreads[threadID]; ok {
		exists = true
		isThread = false
		kind = s.Kind
		providerID, model = s.ProviderID, s.Model
		parentThreadID = s.ParentThreadID
		thinkingEffort = s.ThinkingEffort
		storeDir = e.storeDir
		workspaces = domain.CloneWorkspaces(s.Workspaces)
		msgs = append([]domain.Message(nil), s.Messages...)
		for i := range msgs {
			msgs[i].Blocks = append([]domain.Block(nil), s.Messages[i].Blocks...)
		}
	}
	e.mu.Unlock()
	if !exists {
		return nil, nil
	}
	// 展示历史不进模型：窗口取上一个压缩块记下的保留起点到流尾，
	// 窗口内的压缩块在拼请求时提到最前（摘要先于它所总结的历史）；展示流顺序不动。
	msgs = modelMsgs(msgs)
	// SubThread模型与 runLoop 的 prov 同源（工种默认/父兜底），不取快照 ProviderID/Model，
	// 否则工种默认被改后会出现新 provider 配旧模型名；resolveSubBinding 回落父Thread需 e.mu，
	// 只能在上面释放锁后调用，与 compact/context_usage 同范式。
	var prov providers.Provider
	var reqModel string
	if isThread {
		view := domain.Thread{ID: threadID, Kind: kind, ProviderID: providerID, Model: model, ThinkingEffort: thinkingEffort}
		prov, reqModel = e.resolveBinding(view)
	} else {
		prov, reqModel = e.resolveSubBinding(domain.SubThread{ID: threadID, Kind: kind, ParentThreadID: parentThreadID})
	}
	// 视觉能力只认档案显式 vision = true；未知/文本模型一律走有界文本视图。
	vision := providers.SupportsVision(prov, reqModel)
	// 连续压缩时窗口内可能有多个归档头块；最新归档的 Source 已累计此前全部归档，
	// 只展开时间序最后一个，避免前次归档重复出现并耗尽单次请求预算。
	lastArchiveHead := -1
	for i, m := range msgs {
		if isCompactOnly(m) && m.Blocks[0].Compact != nil && m.Blocks[0].Compact.ArchivePath != "" {
			lastArchiveHead = i
		}
	}
	archiveBudget := newArchiveReqBudget()
	var out []providers.Message
	for i, m := range msgs {
		pm := providers.Message{Role: m.Role}
		// 有版本化归档的压缩块：在请求构造时展开为文本视图（或显式 vision 模型的图像帧），
		// 不修改展示流，之后的新消息仍原样接在尾部。
		if isCompactOnly(m) && m.Blocks[0].Compact != nil && m.Blocks[0].Compact.ArchivePath != "" {
			if i != lastArchiveHead {
				// 最新累计归档已经包含更早归档；旧 marker 不能再以提示文本重复进入请求。
				continue
			}
			expanded, err := e.expandArchiveBlocks(threadID, m.Blocks[0], vision, archiveBudget)
			if err != nil {
				return nil, err
			}
			pm.Blocks = expanded
			out = append(out, pm)
			continue
		}
		for _, blk := range m.Blocks {
			if blk.Kind == "image" {
				// image 块只存引用（Name=attID）：此处预读拼成 provider 可消费的 data URL，
				// 塞 Args（data:<mime>;base64,<b64>），Text 留空，Kind 保持 image，
				// 供下一轮三转换器直接用，不把盘路径漏进 provider。读不到则跳过该块。
				raw, mime, err := domain.OpenAttachment(storeDir, threadID, blk.Name)
				if err != nil {
					slog.Warn("buildReq 跳过缺失附件", "thread", threadID, "att", blk.Name)
					continue
				}
				pm.Blocks = append(pm.Blocks, providers.Block{
					Kind: "image",
					Name: blk.Name,
					Args: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw),
				})
				continue
			}
			// providers.Block 是 domain.Block 的别名，直接值拷（签名/加密字段随块原样透传）。
			pm.Blocks = append(pm.Blocks, blk)
		}
		if len(pm.Blocks) == 0 && len(m.Blocks) != 0 {
			continue
		}
		out = append(out, pm)
	}
	var tdefs []providers.ToolDef
	// SubThread不给 spawn 工具：SubThread调了也注定被拒（禁开子），
	// 不如直接不下发，省 token 与无效 tool 往返。动态条件（归档/满员）仍走 toolresult。
	canSpawn := isThread && kind == domain.KindWorker
	// explorer SubThread只读侦察：非只读 MCP 工具不下发（执行点亦拦截，双保险）。
	isExplorerSub := !isThread && kind == domain.KindExplorer
	opts := e.getCodemodeOptions()
	allDefs := e.registry.List()
	var listedDirect []tools.ToolDef
	for _, t := range allDefs {
		// 暴露档位是工具声明的唯一决策点：deferred/codemode 不进 provider Tools 与 <tools>，
		// 但 registry.ExecuteHandler 执行路径不变，脚本仍可调用。
		if !t.Declared() {
			continue
		}
		if t.Name == "spawn" && !canSpawn {
			continue
		}
		if isExplorerSub && t.Handler != nil && !t.ReadOnly {
			continue
		}
		if opts.Mode == prompt.CodemodeModeOnly && t.Exposure != tools.ExposureModelOnly {
			listedDirect = append(listedDirect, t)
			continue
		}
		tdefs = append(tdefs, providers.ToolDef{Name: t.Name, Description: t.Description, Parameters: t.Parameters})
	}
	// 首条 system：底座 preamble(Thread/SubThread 有别) → 本 turn 实发工具(按注册表顺序，不置顶) → dispatch(仅父 Thread worker) → rules → docs(TODO 空) → branch_context → skills → commands → cwd，
	// 合一条（anthropic 单抽 system 字段，多条合并口径不一）。
	names := make([]string, 0, len(tdefs))
	for _, t := range tdefs {
		names = append(names, t.Name)
	}
	// codemode 对 Thread/SubThread/explorer 一律下发，声明按注册表 schema 动态渲染防漂移；
	// explorer SubThread只声明只读可调工具（执行点 codDispatch 还会再拦一层，声明只是省无效往返）。
	var callable []tools.ToolDef
	for _, n := range codemodeCallable {
		if def, ok := e.registry.Get(n); ok {
			if isExplorerSub && !def.ReadOnly {
				continue
			}
			callable = append(callable, def)
		}
	}
	// spawn 声明口径与 direct 工具下发一致：只给顶层 worker Thread，
	// 片段内受理走 codDispatch 的同源特判，SubThread 侧仍由 SpawnSubThread 拒绝。
	if canSpawn {
		if def, ok := e.registry.Get("spawn"); ok {
			callable = append(callable, def)
		}
	}
	codemodeSection := ""
	for _, n := range names {
		if n == "codemode" {
			var pending []*tools.PendingNamespace
			if e.registry != nil {
				pending = e.registry.PendingNamespaces()
			}
			codemodeSection = prompt.CodemodeSection(prompt.CodemodeSectionOpts{
				Callable:     callable,
				Namespaces:   e.registry.Namespaces(),
				Pending:      pending,
				Mode:         opts.Mode,
				InlineBudget: opts.InlineBudget,
				ListedDirect: listedDirect,
				ReadOnlyOnly: isExplorerSub,
			})
			break
		}
	}
	dispatch := ""
	if canSpawn {
		dispatch = prompt.DispatchRules()
	}
	if sys := prompt.Assemble(prompt.Preamble(isThread, kind), prompt.ToolsSection(names), codemodeSection, dispatch, prompt.Rules(), prompt.LoadInstructions(workspaces), prompt.LoadSkills(workspaces), prompt.LoadCommands(workspaces), prompt.Cwd(workspaces)); sys != "" {
		out = append([]providers.Message{{
			Role:   "system",
			Blocks: []providers.Block{{Kind: "text", Text: sys}},
		}}, out...)
	}
	return &providers.ChatReq{Model: reqModel, Messages: out, Tools: tdefs, ThinkingEffort: providers.NormalizeEffort(thinkingEffort), ThreadID: threadID}, nil
}

// providerBlocksToThread 把 provider 消息块拷成落盘块（appendAssistant 共用口径）。
// providers.Block 是 domain.Block 的别名（同一份真源），只需拷切片不共享底层数组。
func providerBlocksToThread(blocks []providers.Block) []domain.Block {
	return append([]domain.Block(nil), blocks...)
}

func (e *Engine) appendAssistant(threadID string, msg providers.Message) (domain.Message, int, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// 归档封存守卫在 appendMessageLocked 内（与 setStatus 同口径，只有归档方法能解封）。
	h, ok := e.convLocked(threadID)
	if !ok {
		return domain.Message{}, 0, false
	}
	sm := stampMsg(domain.Message{Role: msg.Role, Blocks: providerBlocksToThread(msg.Blocks)})
	if !e.appendMessageLocked(h, sm) {
		return domain.Message{}, 0, false
	}
	return sm, len(*h.msgs), true
}

// runTools 执行一批 toolcall，返回是否继续 loop。
// 全自动放行直接跑；写操作（非 ReadOnly 工具）前写审计（非文件快照，
// Diff 只是调用描述 JSON，供 UI/单测断言，不做文件回滚）；同 Repo 写互斥。
// 归档封存：入口及每轮检查 archived，跑中被归档即停（与 setStatus 同口径）。
// 增量交接：pendingAssistant 为本轮刚落盘的 assistant（首个 tool_finished 附带下发，
// 后续仅带各自 toolresult），total 为落盘后总条数，前端对齐即 append、不齐回退全量。
// turnBaseMsgs 可选：runLoop 传入本 turn 消息基线，供批次被取消时检查未消费 steer（测试直调可省略）。
func (e *Engine) runTools(ctx context.Context, threadID, taskID string, calls []providers.Block, pendingAssistant *domain.Message, turnBaseMsgs ...int) bool {
	base := 0
	if len(turnBaseMsgs) > 0 {
		base = turnBaseMsgs[0]
	}
	e.mu.Lock()
	if t, ok := e.threads[threadID]; !ok || t.Status == domain.StatusArchived {
		if _, ok2 := e.subThreads[threadID]; !ok2 {
			e.mu.Unlock()
			return false
		} else if e.subThreads[threadID].Status == domain.StatusArchived {
			e.mu.Unlock()
			return false
		}
	}
	e.mu.Unlock()
	for i, c := range calls {
		if ctx.Err() != nil {
			// 批次被中断：尚未执行的剩余调用当场各落一条合成 toolresult 闭合批次，
			// 不让历史尾部停在悬空 toolcall（否则下次请求被网关 400，失败还被固化成 Failed）。
			e.fillInterruptedToolCalls(threadID, calls[i:])
			e.finishCancelWithSteer(threadID, taskID, base)
			return false
		}
		e.mu.Lock()
		archived := false
		missing := true
		if t, ok := e.threads[threadID]; ok {
			missing = false
			archived = t.Status == domain.StatusArchived
		} else if s, ok := e.subThreads[threadID]; ok {
			missing = false
			archived = s.Status == domain.StatusArchived
		}
		e.mu.Unlock()
		if missing || archived {
			return false
		}
		e.bus.Publish(events.Event{Type: events.EventToolStarted, ThreadID: threadID, TaskID: taskID, CallID: c.ToolID, Payload: c.Name})
		e.mu.Lock()
		_, okT := e.threads[threadID]
		_, okS := e.subThreads[threadID]
		e.mu.Unlock()
		if !okT && !okS {
			return false
		}
		// 增量交接：首个工具附带本轮 assistant，后续仅带各自 toolresult；
		// 落盘失败（归档/消失）则无 payload，前端回退全量。
		publishFinished := func(toolMsg domain.Message, total int, ok bool, first bool) {
			if !ok {
				e.bus.Publish(events.Event{Type: events.EventToolFinished, ThreadID: threadID, TaskID: taskID, CallID: c.ToolID})
				return
			}
			var msgs []domain.Message
			if first && pendingAssistant != nil {
				msgs = []domain.Message{*pendingAssistant, toolMsg}
			} else {
				msgs = []domain.Message{toolMsg}
			}
			// 工具结果已落盘（appendToolResult 成功）→ 本次 tool_finished 是持久变更：bump → 落盘 meta → 发事件。
			e.mu.Lock()
			baseRev, rev := e.bumpRevSaveLocked(threadID)
			e.mu.Unlock()
			e.bus.Publish(events.Event{Type: events.EventToolFinished, ThreadID: threadID, TaskID: taskID, CallID: c.ToolID,
				Payload: events.ToolFinishedPayload{Messages: msgs, Total: total}, Rev: rev, BaseRev: baseRev})
		}
		first := pendingAssistant != nil && c.ToolID == calls[0].ToolID
		// 工具输出落盘目标：<threadDir>/tool-outputs/<callID>.txt，同 Thread 产物归堆，
		// 删除 Thread 时随目录级联清理；ctx 供 exec/codemode 在截断前拿到目标路径。
		callCtx := e.withSpillTarget(ctx, threadID, c.ToolID)
		// spawn 特判：不走 shell，不走 repo 锁（读/写都不拿），调 SpawnSubThread 建SubThread并自动启动。
		// SpawnSubThread 的拒绝（缺 task/SubThread禁开子/满员/非法工种）回成 toolresult，不炸 loop。
		if c.Name == "spawn" {
			res := e.runSpawnTool(callCtx, threadID, c.Args)
			toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
			publishFinished(toolMsg, total, ok, first)
			pendingAssistant = nil
			continue
		}
		// exec-background 特判（镜像 spawn）：仅顶层 Thread 受理，不拿 repo 锁（受理仍走 auditWriteCall 与嵌套口径一致）；
		// 参数错误（含 background 非 bool、数组>1）回 IsErr toolresult 不炸 loop，前台 exec 走原路径不变。
		if c.Name == "exec" {
			spec, perr := tools.ParseBackgroundExec(c.Args)
			if perr != nil {
				res := tools.Result{Output: perr.Error(), IsErr: true}
				toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
				publishFinished(toolMsg, total, ok, first)
				pendingAssistant = nil
				continue
			}
			if spec.Background {
				e.auditWriteCall(threadID, c.ToolID, c.Name, c.Args)
				res := e.runBackgroundExec(callCtx, threadID, c.ToolID, spec)
				toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
				publishFinished(toolMsg, total, ok, first)
				pendingAssistant = nil
				continue
			}
		}
		// codemode 特判：不拿外层 repo 锁、不走外层写审计，内层每次调用走 execWithRepoLock
		// 细粒度锁（同 goroutine 重入 RWMutex 必死锁），写审计也下沉到每次嵌套调用（auditWriteCall）。
		if c.Name == "codemode" {
			res := e.runCodemode(callCtx, threadID, c.Args)
			toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
			publishFinished(toolMsg, total, ok, first)
			pendingAssistant = nil
			continue
		}
		// 写审计（非文件快照）：非 ReadOnly 工具（write/exec/edit）执行前记录调用描述，
		// 口径与片段内嵌套写共用 auditWriteCall（Diff 存写审计 JSON，供 UI/单测断言）。
		if !e.isReadOnly(c.Name) {
			e.auditWriteCall(threadID, c.ToolID, c.Name, c.Args)
		}
		res := e.execWithRepoLock(callCtx, threadID, c.Name, c.Args)
		toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
		publishFinished(toolMsg, total, ok, first)
		pendingAssistant = nil
	}
	return true
}

// fillInterruptedToolCalls 批次中途被打断时，给尚未执行的剩余 toolcall 按出现序各落一条合成错误结果，
// 当场闭合批次。重启收尾用“进程重启”文案、用户 Interrupt 用“用户中断”文案，语义不同不混写。
// 已归档时 appendMessageLocked 的封存守卫会拒绝写入（不绕过），留给解封后发请求前的收口。
func (e *Engine) fillInterruptedToolCalls(threadID string, remaining []providers.Block) {
	if len(remaining) == 0 {
		return
	}
	text := syntheticUserInterruptToolResultText
	if e.restarting.Load() {
		text = syntheticRestartToolResultText
	}
	ids := make([]string, 0, len(remaining))
	for _, c := range remaining {
		ids = append(ids, c.ToolID)
	}
	e.mu.Lock()
	h, ok := e.convLocked(threadID)
	if !ok {
		e.mu.Unlock()
		return
	}
	added := e.appendSyntheticToolResultsLocked(h, ids, text)
	e.mu.Unlock()
	if added < len(ids) {
		slog.Warn("打断收尾未能补齐剩余工具结果", "thread", threadID, "remaining", len(ids), "added", added)
	}
}

// isReadOnly 查注册表：未知工具按写处理（走互斥串行）。
// spawn 按读处理：只建SubThread，不碰磁盘，不写 Diff，不拿 repo 写锁。
// codemode 在注册表按写（ReadOnly=false）：runTools 特判绕过外层审计/锁，
// 因为内层每次调用已单独审计（写）与拿 repo 锁，外层再叠一层只会重复记账或重入死锁。
func (e *Engine) isReadOnly(name string) bool {
	if name == "spawn" {
		return true
	}
	if t, ok := e.registry.Get(name); ok {
		return t.ReadOnly
	}
	return false
}

// execWithRepoLock 同 thread 写互斥、读可并行（按注册表 ReadOnly 划分），不跨 thread 共享。
// 记 name+args 长度+结果长度+isErr+耗时，不记 args/output 明文全量。
// 锁 key 为 thread:ID（repoKey 恒忽略 WS），改 key 后即隔离，无需删锁逻辑。
func (e *Engine) execWithRepoLock(ctx context.Context, threadID, name, args string) tools.Result {
	toolStart := time.Now()
	e.mu.Lock()
	var wsCopy []domain.Workspace
	found := false
	if t, ok := e.threads[threadID]; ok && t != nil {
		found = true
		wsCopy = domain.CloneWorkspaces(t.Workspaces)
	} else if s, ok := e.subThreads[threadID]; ok && s != nil {
		found = true
		wsCopy = domain.CloneWorkspaces(s.Workspaces)
	}
	e.mu.Unlock()
	if !found {
		slog.Error("tool thread not found", "thread", threadID, "tool", name, "elapsed", time.Since(toolStart))
		return tools.Result{Output: "Thread not found", IsErr: true}
	}
	rl := e.repoLockByKey(repoKey(wsCopy, threadID))
	if e.isReadOnly(name) {
		rl.RLock()
		defer rl.RUnlock()
	} else {
		rl.Lock()
		defer rl.Unlock()
	}
	// 锁内重取Thread指针（防 Delete/归档并发摘除后悬空复用拷贝）。
	e.mu.Lock()
	tCur, okT := e.threads[threadID]
	sCur, okS := e.subThreads[threadID]
	e.mu.Unlock()
	if !okT && !okS {
		slog.Error("tool thread not found", "thread", threadID, "tool", name, "elapsed", time.Since(toolStart))
		return tools.Result{Output: "Thread not found", IsErr: true}
	}
	// explorer SubThread禁调非只读 MCP 工具（buildReq 已不下发，此处拦截绕过下发的调用）。
	if okS && sCur != nil && sCur.Kind == domain.KindExplorer {
		if def, ok := e.registry.Get(name); ok && def.Handler != nil && !def.ReadOnly {
			slog.Warn("explorer tried non-readonly MCP tool", "thread", threadID, "tool", name)
			return tools.Result{Output: "explorer SubThreads may only call read-only MCP tools", IsErr: true}
		}
	}
	// 外部工具（MCP）优先走注册 Handler；无 Handler 才走内置分发。
	if res, handled, herr := e.registry.ExecuteHandler(ctx, name, args); handled {
		if herr != nil {
			slog.Warn("tool 执行失败", "thread", threadID, "tool", name, "argsLen", len(args), "elapsed", time.Since(toolStart), "err", logging.ErrText(herr, 300))
			return tools.Result{Output: herr.Error(), IsErr: true}
		}
		slog.Info("tool 执行", "thread", threadID, "tool", name, "argsLen", len(args), "outLen", len(res.Output), "isErr", res.IsErr, "elapsed", time.Since(toolStart))
		return res
	}
	var res tools.Result
	var err error
	if okT {
		res, err = tools.Execute(ctx, tCur, name, args)
	} else {
		res, err = tools.ExecuteSubThread(ctx, sCur, name, args)
	}
	if err != nil {
		slog.Warn("tool 执行失败", "thread", threadID, "tool", name, "argsLen", len(args), "elapsed", time.Since(toolStart), "err", logging.ErrText(err, 300))
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	slog.Info("tool 执行", "thread", threadID, "tool", name, "argsLen", len(args), "outLen", len(res.Output), "isErr", res.IsErr, "elapsed", time.Since(toolStart))
	return res
}

// withSpillTarget 把本 Thread 的 tool-outputs 目录与 callID 注入 ctx：
// exec/codemode 在截断前即可拿到落盘目标，读类工具无需感知。storeDir 未启用时透传原 ctx。
func (e *Engine) withSpillTarget(ctx context.Context, threadID, callID string) context.Context {
	dir := e.threadSpillDir(threadID)
	if dir == "" {
		return ctx
	}
	return tools.WithSpillTarget(ctx, dir, callID)
}

// trimToolOutput 是工具结果回主上下文的统一收口：超 64KB/2000 行先落盘再回预览。
// 已由工具自身流式落盘的结果用结构化 alreadySpilled 标记透传，不靠正文猜测。
func (e *Engine) trimToolOutput(threadID, callID, toolName, output string, alreadySpilled bool) string {
	if output == "" {
		return output
	}
	dir := e.threadSpillDir(threadID)
	return tools.TrimToolOutput(dir, callID, toolName, output, alreadySpilled)
}

func (e *Engine) appendToolResult(threadID, callID, toolName string, res tools.Result) (domain.Message, int, bool) {
	// trim 会落盘，先确认会话仍存在且未归档，避免为已删/已归档 Thread 写无引用文件。
	e.mu.Lock()
	h, ok := e.convLocked(threadID)
	if !ok || *h.status == domain.StatusArchived {
		e.mu.Unlock()
		return domain.Message{}, 0, false
	}
	e.mu.Unlock()
	output := e.trimToolOutput(threadID, callID, toolName, res.Output, res.Spilled)
	e.mu.Lock()
	defer e.mu.Unlock()
	// 归档封存守卫在 appendMessageLocked 内（与 setStatus 同口径，只有归档方法能解封）。
	h, ok = e.convLocked(threadID)
	if !ok {
		return domain.Message{}, 0, false
	}
	tm := stampMsg(domain.Message{
		Role:   "tool",
		Blocks: []domain.Block{{Kind: "toolresult", ToolID: callID, Text: output, IsErr: res.IsErr}},
	})
	if !e.appendMessageLocked(h, tm) {
		return domain.Message{}, 0, false
	}
	return tm, len(*h.msgs), true
}
