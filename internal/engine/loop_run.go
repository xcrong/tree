package engine

import (
	"context"
	"fmt"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"log/slog"
	"strings"
	"time"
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
