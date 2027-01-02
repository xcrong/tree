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
//	旧进程: PrepareRestart 收尾 → 换新进程（internal/updater ScheduleRestart 调）
//	新进程: LoadThreads（running→interrupted）→ ResumeInterrupted 按尾部形状修复后续跑（main.go 调）
//
// 为什么需要：交接重启是整进程换新实例，内存里的 runLoop goroutine、provider 流、
// 工具子进程全死。每步变异已即时落盘（AppendThreadMessages 带 Sync），
// 故盘面尾部形状即检查点，足够无损或近无损续跑——除工具执行中那一格：
// toolcall 已落盘、toolresult 未回，副作用是否已生效未知，禁止重放，
// 改补合成错误 toolresult 让模型先核实工作区（见 danglingToolCalls）。

// SuspendDrainTimeout 是系统暂停（Ctrl+C / ta stop / 更新重启收尾）等各在跑 loop 在边界落盘的上限：
// 系统暂停与手动暂停同为协作式，在途模型输出与工具批次都跑完才到边界，绝不提前掐断；
// 300s 覆盖前台 exec 单次时长上限，超过仍未退的只能是无视 ctx 的工具，才退回强标。
// 导出供宿主（ta stop 等待进程退出）对齐上限；测试内 t.Cleanup 还原 suspendDrainTimeout。
const SuspendDrainTimeout = 300 * time.Second

// var 而非 const：测试临时调小以触达超时兜底路径（用例内 t.Cleanup 还原，不得并行）。
var suspendDrainTimeout = SuspendDrainTimeout

// syntheticRestartToolResultText 补给悬空 toolcall 的合成结果（IsErr）：
// 模型据此先核实再重试，不默认已成功、也不默认未执行（write/exec 无幂等保证）。
const syntheticRestartToolResultText = "[进程重启中断：该工具调用在重启时未返回结果，是否已执行未知（可能已生效）。不要默认成功或失败，请先核实工作区现状再决定是否重试。]"

// syntheticUserInterruptToolResultText 补给被用户中断（Interrupt/归档打断）的批次的合成结果（IsErr）：
// 与重启文案分开，模型才不会把用户叫停误读成进程重启。
const syntheticUserInterruptToolResultText = "[用户中断：该工具调用被中断，未返回结果，是否已执行未知（可能已生效）。不要默认成功或失败，请先核实工作区现状再决定是否重试。]"

// syntheticPauseToolResultText 补给被用户手动暂停（PauseThread）的批次的合成结果（IsErr）：
// 协作式暂停落在这批工具开跑的边界上，补的永远是尚未执行的调用（未产生副作用），
// 与中断/系统暂停分开，模型才不会把暂停误读成放弃或进程重启。
const syntheticPauseToolResultText = "[用户暂停：该工具调用尚未执行（未产生任何副作用）。用户恢复后会重新决定是否调用。]"

// syntheticSuspendToolResultText 补给系统暂停（PrepareRestart/Shutdown）的批次的合成结果（IsErr）：
// 与用户暂停/中断分开，恢复后模型据此核实工作区再续跑。
const syntheticSuspendToolResultText = "[系统暂停：该工具调用在系统暂停（更新/重启/退出）时被中断，未返回结果，是否已执行未知（可能已生效）。不要默认成功或失败，请先核实工作区现状再决定是否重试。]"

// SuspendAll 对所有 running Thread/SubThread 请求 suspended 暂停并等其在边界落盘，
// 供重启收尾与优雅退出（Ctrl+C / ta stop）共用；与手动暂停同为协作式（不掐在途流/工具），
// 超时残留直接标 suspended，新进程 ResumeInterrupted 自动续跑。
func (e *Engine) SuspendAll() {
	deadline := time.Now().Add(suspendDrainTimeout)
	for {
		e.mu.Lock()
		ids := make([]string, 0, len(e.running))
		seen := make(map[string]bool, len(e.running))
		collect := func(id string) {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		for id := range e.running {
			collect(id)
		}
		for id, t := range e.threads {
			if t.Status == domain.StatusRunning {
				collect(id)
			}
		}
		for id, s := range e.subThreads {
			if s.Status == domain.StatusRunning {
				collect(id)
			}
		}
		// 只补登记还没请求过的 id（后续轮次多半无新 id，空脏集合 flush 即 0 次提交），
		// 且不改写已挂的用户暂停请求（paused 的线程照旧落 paused，重启后不自动续跑）。
		var pending []string
		for _, id := range ids {
			if _, asked := e.pauseReq[id]; asked {
				continue
			}
			// 内存表缺登记但盘上已挂用户暂停请求（paused）：持久字段才是跨崩溃真相
			// （内存快路径缺失的窗口：半途恢复/崩溃后内存未重建）。只把它在内存补回，
			// 让它按用户暂停落 paused（协作式，同样等边界）；绝不登记系统 suspended 覆盖盘字段。
			if e.pauseRequestFieldLocked(id) == domain.StatusPaused {
				e.pauseReq[id] = domain.StatusPaused
				continue
			}
			pending = append(pending, id)
		}
		if len(pending) > 0 {
			// N 个暂停请求合成一个状态库事务（withTxLocked 内 save*Locked 只标脏）：
			// 请求字段必须落盘（崩溃重启靠它，见 ResumeInterrupted），但不该每 id 提交一次。
			if err := e.withTxLocked(func() error {
				for _, id := range pending {
					e.requestPauseLocked(id, domain.StatusSuspended)
				}
				return nil
			}); err != nil {
				slog.Warn("系统暂停请求落盘失败", "err", err.Error())
			}
		}
		runningCount := len(e.running)
		e.mu.Unlock()
		if runningCount == 0 {
			// running 归零即安全退出：所有会置终态的路径都在同一个 e.mu 临界区里把「子终态 + 父 done 入队」
			// 合成单次 flushStateLocked 落盘（成功 finishDecisionLocked / 失败 finishFailWithSteer 走
			// commitTerminalLocked；重启修复的文本尾 resumeOne 同口径），且成功路径删 e.running 与其同锁。
			// 取消/暂停按设计不唤醒父。故此刻盘上不可能残留「子已终态而父队列没 done」的缺口，
			// 换新进程后 ResumeInterrupted 的尾部扫描能把未消费的 done 全捞回。
			break
		}
		if time.Now().After(deadline) {
			slog.Warn("系统暂停等待超时，仍有Thread未退出", "running", runningCount)
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	// 超时残留（300s 仍未在边界落盘，一般是无视 ctx 的工具）：按盘面标好待续跑标记，
	// 新进程 ResumeInterrupted 仍做悬空 toolcall 修复兜底。
	// 状态变更与事件同 finishPausedLocked 口径：bumpRev → 同一次事务落盘 → 解锁后发
	// thread.interrupted；绕过它客户端 revVerdict 会以为本地 rev 已最新（盘上 rev 没动）
	// 而收敛不上，SSE 订阅者也收不到状态变化。
	var evs []events.Event
	e.mu.Lock()
	// 残留批量标 suspended 合成一个状态库事务（N 次 save → 1 次提交）。
	err := e.withTxLocked(func() error {
		// 只取 Status==running 的条目：归档封存（archived）天然不会被本兜底覆盖，
		// 与 setStatusLocked 的归档守卫同口径。按 ID 排序让事件发布顺序确定，
		// 不受 map 遍历随机序影响（测试可断言）。
		ids := make([]string, 0, len(e.threads)+len(e.subThreads))
		for id, t := range e.threads {
			if t.Status == domain.StatusRunning {
				ids = append(ids, id)
			}
		}
		for id, s := range e.subThreads {
			if s.Status == domain.StatusRunning {
				ids = append(ids, id)
			}
		}
		sort.Slice(ids, func(i, j int) bool { return domain.CompareThreadID(ids[i], ids[j]) < 0 })
		for _, id := range ids {
			baseRev, rev := e.bumpRevLocked(id)
			// 只清落盘请求字段、故意不动内存 pauseReq：那个 loop 还在（无视 ctx 的工具），
			// 留着内存请求它才在边界落成 suspended 而非 cancelled；盘上状态已 suspended，
			// 重启由 ResumeInterrupted 自动续跑，不再需要请求字段（别留陈旧字段）。
			// 唯独用户手动暂停请求（paused）不能清：强标 suspended 又清掉它，换新进程会被
			// 当系统暂停自动续跑（W12 同型丢失）；保留字段让新进程 resumeOne 照样落 paused。
			if e.pauseRequestFieldLocked(id) != domain.StatusPaused {
				e.setPauseRequestFieldLocked(id, "")
			}
			if t, ok := e.threads[id]; ok {
				t.Status = domain.StatusSuspended
				e.saveThreadLocked(t)
			} else if s, ok := e.subThreads[id]; ok {
				s.Status = domain.StatusSuspended
				e.saveSubThreadLocked(s)
			}
			evs = append(evs, events.Event{
				Type: events.EventThreadInterrupted, ThreadID: id,
				Payload: string(domain.StatusSuspended), Rev: rev, BaseRev: baseRev,
			})
		}
		return nil
	})
	e.mu.Unlock()
	if err != nil {
		// 落盘失败＝盘上 rev 仍停在变更前：此时发事件会让客户端拿到盘上没有的 rev
		// （正是本段要修的不变量），故不发布，只告警；脏集合保留给后续 Sync 重试补盘。
		slog.Warn("残留Thread标 suspended 落盘失败", "err", err.Error())
		return
	}
	// 先落盘再发事件，且解锁后发（订阅者回调不得在持 e.mu 时被调用）。
	for _, ev := range evs {
		e.bus.Publish(ev)
	}
}

// PrepareRestart 是换新实例前收尾：关门拒新活（restarting 置位后 Prompt/Steer/Spawn 全拒、
// 子唤醒父只入队不起 loop）、对全部在跑 loop 请求 suspended 并等其在边界落盘
// （落 suspended 而非 cancelled/interrupted，新进程自动续跑）、
// 超时仍跑的残留Thread直接标 suspended、最后 Sync 全量落盘。
// 调用方须在 HTTP 200 写完后调（ScheduleRestart 已睡 500ms 让响应出去）；
// 返回 Sync 的首错仅供记日志——收尾已扰动在跑 loop，失败也必须继续重启，
// 停在半路会让Thread卡在 suspended 无人续跑。
func (e *Engine) PrepareRestart() error {
	e.restarting.Store(true)
	// 后台命令不孤立存活：换镜像前先强制杀全部在途 bg 并落 killed 唤醒块，
	// 新进程只消费已入队的 killed 通知、不收养任何在途进程（防无主进程泄漏）。
	e.ShutdownBgJobs(true)
	e.SuspendAll()
	if err := e.Sync(); err != nil {
		slog.Warn("重启收尾同步Thread失败", "err", err)
		return err
	}
	slog.Info("重启收尾完成")
	return nil
}

// ResumeInterrupted 续跑全部 interrupted（崩溃/强杀兜底）与 suspended（系统暂停）Thread/SubThread，
// 不扫 paused（用户手动暂停须由 ResumeThread 恢复）；落盘字段 PauseRequested=paused 的
// （用户点了暂停但边界还没落盘就崩了）在此落成 paused，绝不当作普通 interrupted 自动续跑。
// 逐Thread按尾部形状分三档（见 resumeOne）：纯文本 assistant 尾＝推定已答完直接收尾，
// 其余（user/tool/空正文尾）＝新起 loop 续跑，悬空 toolcall 先补合成结果。
// 尾部再扫一遍 WakeQueue 非空的 Thread 出队续跑：重启收尾期入队的 done 已落盘在此，
// 父当时空闲未标 suspended 也靠这遍捡回（见 wakeParent）；paused 线程由 startQueuedLocked 拒绝唤醒。
// 顺序：先 SubThread 后 Thread（见下）；父子本身并行跑（既有形态），子终态经 wakeParent 入父队列，父空闲才起新 turn。
func (e *Engine) ResumeInterrupted() {
	e.mu.Lock()
	var threadIDs, subIDs []string
	isResumable := func(s domain.Status) bool {
		return s == domain.StatusInterrupted || s == domain.StatusSuspended
	}
	for _, t := range e.threads {
		if isResumable(t.Status) {
			threadIDs = append(threadIDs, t.ID)
		}
	}
	for _, s := range e.subThreads {
		if isResumable(s.Status) {
			subIDs = append(subIDs, s.ID)
		}
	}
	e.mu.Unlock()
	sort.Slice(subIDs, func(i, j int) bool { return domain.CompareThreadID(subIDs[i], subIDs[j]) < 0 })
	sort.Slice(threadIDs, func(i, j int) bool { return domain.CompareThreadID(threadIDs[i], threadIDs[j]) < 0 })
	// 先恢复 SubThread 再恢复顶层 Thread：子单 resumeOne 同步登记 e.running（或先走完文本尾
	// 把 done 入父队列），父 resumeOne 判 Super 回调就绪（childSubThreadBusyLocked 只认 e.running）时
	// 子单仍在跑的已可见、已完成的已在队列，不会误判成无在跑子单而过早回传。
	// 恢复期间子单文本尾入父队列不当场起父 turn（startParentTurn=false）：否则父 loop 与
	// 尚未 resumeOne 的剩余子单并发，父极快收尾时仍会把未在册子单误判成无在跑；交给下面
	// queuedIDs 尾扫在全部子单恢复完后统一起。
	for _, id := range append(subIDs, threadIDs...) {
		e.resumeOne(id, false)
	}
	// 陈旧暂停请求收尾：落态与清请求本是同一次 save，残留只出现在半途崩溃或旧盘面。
	// 用户暂停请求（paused）一律落到 paused 再清字段——它是跨重启的意图真相，状态还停在
	// running/interrupted/suspended 的也要翻成 paused；系统暂停（suspended）本就可自动续跑，只清字段。
	// 内存里还挂着同一请求或在跑 loop 的（AbortRestart 回滚：旧 loop 还活着）不动，留给它自己消费。
	e.mu.Lock()
	if err := e.withTxLocked(func() error {
		settle := func(id string, status, field *domain.Status) {
			if *field == "" || e.running[id] {
				return
			}
			if _, pending := e.pauseReq[id]; pending {
				return
			}
			switch *status {
			case domain.StatusRunning, domain.StatusInterrupted, domain.StatusSuspended:
				if *field == domain.StatusPaused {
					*status = domain.StatusPaused
				}
			}
			*field = ""
			e.markConvDirtyLocked(id)
		}
		for _, t := range e.threads {
			settle(t.ID, &t.Status, &t.PauseRequested)
		}
		for _, s := range e.subThreads {
			settle(s.ID, &s.Status, &s.PauseRequested)
		}
		return nil
	}); err != nil {
		slog.Warn("陈旧暂停请求清理落盘失败", "err", err.Error())
	}
	e.mu.Unlock()
	// 尾部扫描：WakeQueue / PendingSteer 非空的 Thread（重启收尾期子 done 入队、后台命令 killed done 入队）
	// 逐个消费起新 turn：前者出队成消息（startQueuedLocked），后者 drain 落盘（startSteerTurnLocked）。
	// resumeOne 已起 loop 的 Thread 此刻 running=true，两个入口都自然跳过不重复起。
	e.mu.Lock()
	var queuedIDs []string
	for _, t := range e.threads {
		// 计数口径：未载入时队列数组是 nil，不能拿 len 当「有没有排队」的答案，
		// 也不为了判空把 thread_big 载入内存（确切队列在下面 startQueued/startSteer 里按需载入）。
		wakeQ, _, pendingSteer := e.inflightSnapshotLocked(t.ID)
		if wakeQ > 0 || pendingSteer > 0 {
			queuedIDs = append(queuedIDs, t.ID)
		}
	}
	e.mu.Unlock()
	sort.Slice(queuedIDs, func(i, j int) bool { return domain.CompareThreadID(queuedIDs[i], queuedIDs[j]) < 0 })
	for _, id := range queuedIDs {
		e.mu.Lock()
		runCtx, taskID, started := e.startQueuedLocked(id)
		var steerCtx context.Context
		var steerTask string
		steerStarted := false
		if !started {
			steerCtx, steerTask, steerStarted = e.startSteerTurnLocked(id)
		}
		e.mu.Unlock()
		switch {
		case started:
			slog.Info("恢复续跑：已启动排队唤醒Thread", "thread", id, "task", taskID)
			go e.runLoop(runCtx, id, taskID)
		case steerStarted:
			slog.Info("恢复续跑：已启动待注入 steer 的Thread", "thread", id, "task", steerTask)
			go e.runLoop(steerCtx, id, steerTask)
		}
	}
	e.reattachBgJobs()
}

// AbortRestart 是重启拉起失败回滚（新实例没起来、继续以旧代码存活）：
// 清 restarting 拒收标志并立即续跑 PrepareRestart 已中断的Thread，免得服务卡在拒收状态。
// 仅 cmd/tree 在 doRestart 返回 false 后调（新实例拉起失败，三端同路径）。
func (e *Engine) AbortRestart() {
	e.restarting.Store(false)
	e.bgClosed.Store(false)
	slog.Warn("重启已中止，恢复被收尾中断的Thread")
	e.ResumeInterrupted()
}

// resumeOne 修复并续跑单个 interrupted/suspended Thread。非这两态（含 paused；已被 wakeParent 等先行启动）、
// 或仍在 running 表中的（AbortRestart 时超时残留 loop 未退）直接跳过。
// startParentTurn 控制子单文本尾收尾时是否当场唤醒父 turn（ResumeInterrupted 传 false，
// 留待尾扫统一起；其它调用方保持 true）。
func (e *Engine) resumeOne(id string, startParentTurn bool) {
	e.mu.Lock()
	h, ok := e.convLocked(id)
	if !ok {
		e.warnConvLoadFailureLocked(id, "重启续跑")
		e.mu.Unlock()
		return
	}
	resumeStatus := *h.status
	if (resumeStatus != domain.StatusInterrupted && resumeStatus != domain.StatusSuspended) || e.running[id] {
		e.mu.Unlock()
		return
	}
	// 用户手动暂停的意图必须跨重启活下来：崩溃/强杀落在「点了暂停 → 边界还没落盘」之间时，
	// 盘上状态仍是 running（被 LoadThreads 标成 interrupted），但 PauseRequested=paused 是真的。
	// 这里落 paused 并同一次 save 清掉字段，绝不起 loop、不发终态事件，等用户显式 ResumeThread。
	// 口径对齐下面「零消息 → pending」分支：只 save，不 bumpRev 不发事件（重启后快照/列表即真相）。
	if *h.pauseReqd == domain.StatusPaused {
		*h.status = domain.StatusPaused
		*h.pauseReqd = ""
		h.save()
		e.mu.Unlock()
		slog.Info("恢复续跑：尊重用户暂停请求", "thread", id, "from", resumeStatus)
		return
	}
	// 其余（suspended 请求或空）本就按可自动续跑处理：字段随各分支的那次 save 清掉。
	*h.pauseReqd = ""
	// 悬空修复：尾部 assistant 的 toolcall 缺配对 toolresult 者逐个补合成错误结果落盘。
	// 补完尾部变为 tool 消息，与正常 loop「工具批次完成、未进下一迭代」的盘面同形，可安全续跑。
	// 待答 ask_user 的 toolcall 不合成修复：起 loop 后 waitPendingAsk 重新挂起等答，卡片原样恢复。
	if missing := e.excludePendingAskLocked(id, danglingToolCalls(*h.msgs)); len(missing) > 0 {
		slog.Info("恢复续跑：补悬空工具结果", "thread", id, "missing", missing)
		text := syntheticRestartToolResultText
		if resumeStatus == domain.StatusSuspended {
			text = syntheticSuspendToolResultText
		}
		e.appendSyntheticToolResultsLocked(h, missing, text)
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
		isSub := h.isSub
		trimmed := text
		if isSub {
			// 子终态与父 done 必须同一次落盘：trim 回报会写父 Thread 的 tool-outputs（磁盘 IO），
			// 不能带进 e.mu，故先解锁备好文本，再回锁复核「这段尾巴没被并发改走」后提交。
			e.mu.Unlock()
			trimmed = e.trimWakeSummary(id, text)
			e.mu.Lock()
			reH, reOK := e.convLocked(id)
			if !reOK || e.running[id] || (*reH.status != domain.StatusInterrupted && *reH.status != domain.StatusSuspended) {
				if !reOK {
					e.warnConvLoadFailureLocked(id, "重启续跑复核")
				}
				e.mu.Unlock()
				return
			}
			if reMsgs := *reH.msgs; len(reMsgs) == 0 {
				e.mu.Unlock()
				return
			} else if t, stillComplete := completedTextTail(reMsgs[len(reMsgs)-1]); !stillComplete || t != text {
				e.mu.Unlock()
				return
			}
			h = reH
		}
		*h.status = domain.StatusSucceeded
		*h.summary = text
		// Summary 住 thread_big：标 big 脏，随下面 commitTerminalLocked 的 flush 落盘。
		e.markBigDirtyLocked(id)
		// 与 finishDecisionLocked 同口径：顶层 Thread 完成即标未读（与 rev bump 同一次落盘）；
		// 重启修复收尾也是「用户没看到的终态成功」，不能漏进收件箱（Super 派发的归总管，见 helper）。
		e.markTerminalUnreadLocked(id, h.isSub)
		baseRev, rev := e.bumpRevLocked(id)
		parentID, queued := "", false
		if isSub {
			parentID, queued = e.wakeParentLocked(id, true, trimmed)
		}
		// 子尾态与父入队同一次落盘（单个 StateDelta），不再分两次提交。
		e.commitTerminalLocked(id, true)
		var ws wakeStart
		if queued {
			ws = e.finishWakeLocked(parentID, id, startParentTurn)
		}
		e.mu.Unlock()
		slog.Info("恢复续跑：文本尾推定完成", "thread", id, "isSub", isSub)
		e.bus.Publish(events.Event{Type: events.EventThreadCompleted, ThreadID: id, Payload: text, Rev: rev, BaseRev: baseRev})
		// 重启修复推断的成功与正常成功同口径：派发给 Super 的 Thread 也要回传完成通知。
		e.notifySuperThreadSucceeded(id, rev)
		if ws.started {
			go e.runLoop(ws.runCtx, ws.parentID, ws.taskID)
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
		e.warnConvLoadFailureLocked(threadID, "补悬空工具结果")
		return 0
	}
	missing := e.excludePendingAskLocked(threadID, danglingToolCalls(*h.msgs))
	if len(missing) == 0 {
		return 0
	}
	added := e.appendSyntheticToolResultsLocked(h, missing, text)
	slog.Warn("发请求前补悬空工具结果", "thread", threadID, "missing", missing, "added", added)
	return added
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
