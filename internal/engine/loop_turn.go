package engine

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/version"
)

// turnState 承载单次 turn 的可变状态，供各阶段方法显式穿线，替代 runLoop 闭包变量。
type turnState struct {
	e         *Engine
	ctx       context.Context
	threadID  string
	taskID    string
	loopStart time.Time

	turnBaseMsgs     int
	prov             providers.Provider
	model            string
	providerID       string // turn 记录用：实际解析到的供应商 ID（解析失败为尝试绑定的 ID）
	effortOverride   string
	lastInput        int
	overflowCompacts int
	contStrikes      int
	iter             int
	// turn 记录行累计（finalize 落盘，见 domain.TurnUse）：usage 只记成功 attempt，
	// 与 addUsage 同口径；errKind 只在失败类出口赋值。
	iterStarted bool
	usageIn     int
	usageOut    int
	usageCached int
	errKind     string
}

func newTurnState(e *Engine, ctx context.Context, threadID, taskID string) *turnState {
	return &turnState{
		e:         e,
		ctx:       logging.WithThread(ctx, threadID, taskID),
		threadID:  threadID,
		taskID:    taskID,
		loopStart: time.Now(),
	}
}

// finalize 是 runLoop defer 的收尾体：flush steer、清理 turn 登记并按终态续跑队首。
// 必须在 threadLock 持有期间执行，与 runLoop 的 defer l.Unlock 构成 LIFO。
func (s *turnState) finalize() {
	e, threadID, taskID := s.e, s.threadID, s.taskID
	// 终态收尾：排队中的 steer 按守卫落盘防丢（取消/重启/失败都走这里；子 done 走 WakeQueue 不经此路）。
	e.drainPendingSteer(threadID)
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
	// 正常终态（含收尾优先的 succeeded）清掉残留暂停请求，不遗留到下一次新 turn。
	// 内存与落盘字段一起清；字段真被清时当场落盘（正常终态路径已由那次的 save 清过，
	// 这里只兜住「请求已挂但 turn 以别的出口收掉」的缝隙，dirty 空时 flush 是 0 次提交）。
	if e.clearPauseRequestLocked(threadID) {
		if err := e.flushStateLocked(); err != nil {
			slog.Warn("暂停请求清理落盘失败", "thread", threadID, "err", err.Error())
		}
	}
	// 成功/失败终态才自动续跑队首回调；取消/中断/暂停/归档保留队列不续跑（归档已由归档入口清队）。
	var runCtx context.Context
	var queuedTask string
	queued := false
	// turn 记录的终态必须在 startQueuedLocked 把状态改回 running 之前取。
	status := domain.Status("")
	if h, ok := e.convLocked(threadID); ok {
		status = *h.status
		if status == domain.StatusSucceeded || status == domain.StatusFailed {
			runCtx, queuedTask, queued = e.startQueuedLocked(threadID)
		}
	} else {
		e.warnConvLoadFailureLocked(threadID, "终态续跑队列")
	}
	// 终态复核 hook 需在锁内取父 id（顶层 Thread 无父，SubThread 无待补发记录，两边互斥）。
	parentThreadID := ""
	if st, isSub := e.subThreads[threadID]; isSub {
		parentThreadID = st.ParentThreadID
	}
	e.mu.Unlock()
	s.recordTurnUse(status)
	if queued {
		// 新 goroutine 会卡在 threadLock 上，等本 loop 的 defer l.Unlock 后才真正开跑，顺序安全。
		go e.runLoop(runCtx, threadID, queuedTask)
	}
	// 终态已落定且 running 已清，复核待补发的 Super 回调能否此刻补发：
	// - 子单：复核父 Thread（若父此前因本子单在跑而推迟了回调，此刻无在跑子单就补发，
	//   覆盖子单取消/归档/暂停这类不唤醒父的收尾）；
	// - 顶层 Thread：复核自身（失败出口到 finalize 之间子单以不唤醒父的方式收尾时，
	//   那时自身仍在 running 册上判不就绪，这里清完 running 才能补发）。
	if parentThreadID != "" {
		e.maybeNotifySuperSettled(parentThreadID)
	} else {
		e.maybeNotifySuperSettled(threadID)
	}
}

// recordTurnUse 在 turn 终态落一条 turn 记录行（结果标签+模型/供应商/版本快照）。
// 状态取 finalize 时的终态；抢跑守卫已在 finalize 前段挡掉归属不明的旧 turn，不在此误记。
// 无状态库直接丢弃；落盘失败只 warn，不影响终态与续跑。
func (s *turnState) recordTurnUse(status domain.Status) {
	st := s.e.StateStore()
	if st == nil || status == "" {
		return
	}
	sub, kind, _ := s.e.toolUseThreadSnapshot(s.threadID)
	iterations := 0
	if s.iterStarted {
		iterations = s.iter + 1
	}
	row := domain.TurnUse{
		Ts: s.loopStart.UnixMilli(), Thread: s.threadID, Task: s.taskID,
		Sub: sub, Kind: kind, Model: s.model, Provider: s.providerID,
		TreeVersion: version.Version, Status: string(status),
		DurMs: time.Since(s.loopStart).Milliseconds(), Iterations: iterations,
		UsageIn: s.usageIn, UsageOut: s.usageOut, UsageCached: s.usageCached,
		ErrKind: s.errKind,
	}
	if err := st.AppendTurnUse(row, time.Now()); err != nil {
		slog.Warn("turn 记录落盘失败", "thread", s.threadID, "err", logging.ErrText(err, 200))
	}
}

// setup 做起手记账、快照、绑定解析与异步标题精修；返回 false 表示无 provider 已落失败终态。
func (s *turnState) setup() bool {
	e, threadID, taskID := s.e, s.threadID, s.taskID
	// turn_started 标一个持久变化（running）：先清上一轮未读，再 bump 版本 → 落盘 meta（rev 随盘）→ 再发事件。
	e.mu.Lock()
	e.clearUnreadLocked(threadID)
	// 当前轮开始时刻落轻头（侧栏 dash 运行时长读它）：与 turn_started 同一次落盘。
	if t, ok := e.threads[threadID]; ok {
		t.TurnStartedAt = s.loopStart.UTC()
	} else if st, ok := e.subThreads[threadID]; ok {
		st.TurnStartedAt = s.loopStart.UTC()
	}
	baseRev, rev := e.bumpRevSaveLocked(threadID)
	e.mu.Unlock()
	e.bus.Publish(events.Event{Type: events.EventTurnStarted, ThreadID: threadID, TaskID: taskID, Rev: rev, BaseRev: baseRev})
	// turn 级快照：Thread 只按显式绑定解析（空绑定/解析不了 = 该 turn 失败，不猜快照），
	// SubThread 按工种默认或父 Thread 绑定（见 resolveSubBinding）；切换只影响新 turn。
	e.mu.Lock()
	if !e.ensureMsgsLocked(threadID) {
		err := e.convUnreachableErrLocked(threadID)
		e.mu.Unlock()
		slog.Error("runLoop 消息流载入失败", "thread", threadID, "task", taskID, "err", err.Error())
		e.finishFailWithSteer(threadID, taskID, s.turnBaseMsgs, err.Error(), err.Error())
		return false
	}
	var snapT *domain.Thread
	var snapS *domain.SubThread
	if tt, ok := e.threads[threadID]; ok {
		cp := *tt
		snapT = &cp
		s.turnBaseMsgs = len(tt.Messages)
	} else if ss, ok := e.subThreads[threadID]; ok {
		cp := *ss
		snapS = &cp
		s.turnBaseMsgs = len(ss.Messages)
	}
	e.mu.Unlock()
	if snapT != nil {
		s.lastInput = snapT.LastInputTokens
	} else if snapS != nil {
		s.lastInput = snapS.LastInputTokens
	}
	if snapT != nil {
		s.prov, s.model = e.resolveBinding(*snapT)
		s.providerID = snapT.ProviderID
	} else if snapS != nil {
		s.prov, s.model = e.resolveSubBinding(*snapS)
		// 与 resolveSubBinding 同源记供应商 ID：工种默认优先，空则父 Thread 绑定。
		s.providerID = e.kindDefault(snapS.Kind).Provider
		if s.providerID == "" {
			e.mu.Lock()
			if parent, ok := e.threads[snapS.ParentThreadID]; ok && parent != nil {
				s.providerID = parent.ProviderID
			}
			e.mu.Unlock()
		}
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
	if s.prov == nil {
		// threadUnbound 区分两种「没 provider」：Thread 从未绑定供应商（可在设置页选模型自愈），
		// 与「没有可用供应商/绑定的 ID 解析不了」，后者只能先建/修供应商。
		msg := "未配置可用供应商，请先在设置页新建供应商后重试"
		if snapT != nil && snapT.ProviderID == "" {
			msg = "该 Thread 未绑定供应商，请在设置页选择模型后重试"
		}
		// 裸 Engine（单测直调开子）无 provider：记失败不 panic，旧存在性断言不受影响。
		s.errKind = "no_provider"
		slog.Error("runLoop 无 provider", "thread", threadID, "task", taskID)
		e.finishFailWithSteer(threadID, taskID, s.turnBaseMsgs, msg, "未配置可用供应商")
		return false
	}
	// 自动思考强度：turn 起手判一次（判官调用期间不持 e.mu），结果只存 turnState，
	// 本 turn 后续迭代/续跑/steer 沿用，绝不写回 Thread/SubThread 落盘元信息。
	var origEffort string
	if snapT != nil {
		origEffort = snapT.ThinkingEffort
	} else if snapS != nil {
		origEffort = snapS.ThinkingEffort
	}
	s.decideEffort(providers.ResolveEffortFor(s.prov, s.model, origEffort))
	return true
}

type prepOutcome int

const (
	prepReady prepOutcome = iota
	prepExit
)

// prepareIteration 收口上一迭代的悬空 toolcall/steer，构建并按需压缩请求，返回本轮 baseMsgs 口径。
func (s *turnState) prepareIteration() (*providers.ChatReq, int, prepOutcome) {
	s.iterStarted = true
	e, threadID, taskID, ctx := s.e, s.threadID, s.taskID, s.ctx
	// 边界优先认暂停请求（ctx 取消是硬停手段；先判 pauseReq 才能落成暂停态而非 cancelled）。
	// 读走 pauseStatus：内存表缺登记时回落到落盘字段，暂停意图不被读漏。
	paused := e.pauseStatus(threadID) != ""
	if paused || ctx.Err() != nil {
		slog.Warn("runLoop 迭代前已暂停或取消", "thread", threadID, "task", taskID, "iter", s.iter+1, "elapsed", time.Since(s.loopStart))
		e.finishCancelWithSteer(threadID, taskID, s.turnBaseMsgs)
		return nil, 0, prepExit
	}
	// ask_user 恢复等待：盘上有待答问题且其 toolcall 悬空（暂停/重启后恢复）时，
	// 先重新挂起等答、落 toolresult 再继续；绝不能让下面的悬空修复把问题合成作废。
	if !e.waitPendingAsk(ctx, threadID, taskID, s.turnBaseMsgs) {
		return nil, 0, prepExit
	}
	// 发请求前统一收口：历史尾部若还停在缺配对 toolresult 的 toolcall（用户中断、归档解封等），
	// 先在流尾按出现序补合成错误结果，buildReq 拼出的请求才不含悬空 toolcall。
	e.repairDanglingToolResults(threadID, syntheticUserInterruptToolResultText)
	// 上一迭代的工具批次已收口：drain 排队的 steer，buildReq 才能带上。
	e.drainPendingSteer(threadID)
	req, reqErr := e.buildReqErrWithEffort(threadID, s.effortOverride)
	if reqErr != nil {
		s.errKind = "build_req"
		slog.Error("runLoop 请求构造失败", "thread", threadID, "task", taskID, "iter", s.iter+1, "err", logging.ErrText(reqErr, 500))
		e.finishFailWithSteer(threadID, taskID, s.turnBaseMsgs, reqErr.Error(), reqErr.Error())
		return nil, 0, prepExit
	}
	if req == nil {
		slog.Error("runLoop Thread消失", "thread", threadID, "task", taskID, "elapsed", time.Since(s.loopStart))
		return nil, 0, prepExit
	}
	// turn 内自触发：只认上一轮 usage 真值（首轮由持久化 LastInputTokens 播种，无真值靠溢出 force 兜底）。
	// 默认走本地归档（不调 LLM），压缩全程同步阻塞本迭代；压完重建请求后才继续本轮任务迭代（续跑）。
	if compactedReq, ok, cerr := e.ensureCompacted(ctx, threadID, taskID, s.prov, req.Model, req, s.lastInput, false); cerr != nil {
		s.errKind = "compact"
		slog.Error("runLoop 压缩产物缺失", "thread", threadID, "task", taskID, "err", logging.ErrText(cerr, 500))
		e.finishFailWithSteer(threadID, taskID, s.turnBaseMsgs, cerr.Error(), cerr.Error())
		return nil, 0, prepExit
	} else if ok {
		req = compactedReq
		// 压缩重建走的是无覆盖口径的 buildReqErr，这里补回本 turn 的自动思考强度覆盖。
		if s.effortOverride != "" {
			req.ThinkingEffort = providers.NormalizeEffort(s.effortOverride)
		}
		s.lastInput = 0
		// 压缩用 WithoutCancel 不中断：若期间被 cancel，压缩完成后直接收尾，
		// 不再用已取消的 ctx 发 provider/tool（真正的暂停→续跑/停）。
		if ctx.Err() != nil {
			slog.Warn("runLoop 压缩后已取消", "thread", threadID, "task", taskID, "iter", s.iter+1)
			e.finishCancelWithSteer(threadID, taskID, s.turnBaseMsgs)
			return nil, 0, prepExit
		}
	}
	// baseMsgs 取压缩后的消息数（不含注入的 system 消息），与收尾时 curLen 同口径对比；
	// 消息只追加不删（压缩只插块不删消息，此处已对齐压缩后的基准），计数单调。
	e.mu.Lock()
	if !e.ensureMsgsLocked(threadID) {
		e.warnConvLoadFailureLocked(threadID, "迭代基线")
	}
	baseMsgs := 0
	if tt, ok := e.threads[threadID]; ok {
		baseMsgs = len(tt.Messages)
	} else if ss, ok := e.subThreads[threadID]; ok {
		baseMsgs = len(ss.Messages)
	}
	e.mu.Unlock()
	slog.Debug("runLoop 迭代", "thread", threadID, "task", taskID, "iter", s.iter+1, "msgs", len(req.Messages), "tools", len(req.Tools))
	return req, baseMsgs, prepReady
}

type providerResult struct {
	msg       providers.Message
	lastUsage providers.Usage
	err       error
}

// streamWithRetry 跑 provider 调用与可恢复错误重试：分类（providers.IsRetryable）→
// 指数退避/Retry-After → 发 thread.retrying → 等待；取消时当场落终态。
// 不可重试类别（其余 4xx、内容拦截、未知错误）直接退出交给 handleProviderFailure，不白烧重试。
func (s *turnState) streamWithRetry(req *providers.ChatReq) (providerResult, bool) {
	e, threadID, taskID, ctx := s.e, s.threadID, s.taskID, s.ctx
	policy := e.retryPolicy()
	var res providerResult
	for attempt := 0; ; attempt++ {
		provStart := time.Now()
		// 每轮独立记账：失败 attempt 已流出的 usage 是废弃的，不能累加到 Thread
		// （否则失败轮+成功轮重复计数；或成功轮无 usage 时沿用失败轮值污染压缩预算）；
		// usage 事件也按轮暂存，仅成功时补发，否则前端按轮累加同样虚高。
		var usageEvents []providers.Usage
		res = providerResult{}
		res.msg, res.err = s.prov.Stream(ctx, *req, func(ev providers.StreamEvent) {
			if ev.Type == "usage" {
				usageEvents = append(usageEvents, ev.Usage)
				return
			}
			e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID, TaskID: taskID, Payload: ev})
		})
		if len(usageEvents) > 0 {
			res.lastUsage = usageEvents[len(usageEvents)-1]
		}
		if res.err == nil {
			for _, u := range usageEvents {
				s.usageIn += u.InputTokens
				s.usageOut += u.OutputTokens
				s.usageCached += u.CachedTokens
				e.addUsage(threadID, u, time.Since(provStart))
				e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID, TaskID: taskID, Payload: providers.StreamEvent{Type: "usage", Usage: u}})
			}
			break
		}
		if ctx.Err() != nil {
			slog.Warn("runLoop provider 取消", "thread", threadID, "task", taskID, "iter", s.iter+1, "attempt", attempt+1, "elapsed", time.Since(s.loopStart), "err", logging.ErrText(ctx.Err(), 200))
			e.finishCancelWithSteer(threadID, taskID, s.turnBaseMsgs)
			return res, true
		}
		// 协作式暂停在重试间隙也生效：已请求暂停就不再开下一次尝试/等退避，当场落暂停态。
		if pause := e.pauseStatus(threadID); pause != "" {
			slog.Warn("runLoop 重试间隙已暂停", "thread", threadID, "task", taskID, "iter", s.iter+1, "attempt", attempt+1, "status", string(pause))
			e.finishCancelWithSteer(threadID, taskID, s.turnBaseMsgs)
			return res, true
		}
		slog.Warn("runLoop provider 失败", "thread", threadID, "task", taskID, "iter", s.iter+1, "attempt", attempt+1, "provElapsed", time.Since(provStart), "elapsed", time.Since(s.loopStart), "err", logging.ErrText(res.err, 500))
		// 拒图降级：未声明 vision 的纯文本模型首次发图被明确拒绝时，记住结论、
		// 以文本视图重建请求重试一次，保住整轮；此后 buildReqCore 直接走文本视图。
		if reqHasImages(req) && providers.IsImageRejection(res.err) && !e.visionDeniedFor(s.prov, req.Model) {
			e.markVisionDenied(s.prov, req.Model)
			if rebuilt, rerr := e.buildReqErrWithEffort(threadID, s.effortOverride); rerr == nil && rebuilt != nil {
				slog.Warn("runLoop 模型拒图，降级文本视图重试", "thread", threadID, "task", taskID, "model", req.Model)
				*req = *rebuilt
				attempt--
				continue
			}
		}
		if !policy.Enabled || !providers.IsRetryable(res.err) || retryBlockedByOverflow(res.err) {
			slog.Warn("runLoop provider 不可重试", "thread", threadID, "task", taskID, "iter", s.iter+1, "attempt", attempt+1, "err", logging.ErrText(res.err, 300))
			break
		}
		if attempt >= policy.MaxRetries {
			slog.Warn("runLoop provider 重试耗尽", "thread", threadID, "task", taskID, "iter", s.iter+1, "attempt", attempt+1, "maxRetries", policy.MaxRetries, "err", logging.ErrText(res.err, 300))
			break
		}
		wait, ok := retryWait(policy, attempt, res.err)
		if !ok {
			slog.Warn("runLoop 重试等待超上限", "thread", threadID, "task", taskID, "waitMs", wait.Milliseconds(), "maxDelayMs", policy.MaxDelay.Milliseconds(), "err", logging.ErrText(res.err, 300))
			break
		}
		slog.Warn("runLoop provider 重试", "thread", threadID, "task", taskID, "iter", s.iter+1, "attempt", attempt+1, "maxAttempts", policy.MaxRetries, "waitMs", wait.Milliseconds(), "err", logging.ErrText(res.err, 300))
		e.bus.Publish(events.Event{Type: events.EventThreadRetrying, ThreadID: threadID, TaskID: taskID, Payload: events.RetryPayload{
			Attempt: attempt + 1, MaxAttempts: policy.MaxRetries, DelayMs: int(wait.Milliseconds()), Error: logging.Trunc(res.err.Error(), 300),
		}})
		if !sleepCtx(ctx, wait) {
			slog.Warn("runLoop 退避中取消", "thread", threadID, "task", taskID, "elapsed", time.Since(s.loopStart))
			e.finishCancelWithSteer(threadID, taskID, s.turnBaseMsgs)
			return res, true
		}
	}
	return res, false
}

// handleProviderFailure 处理 context 溢出强制压缩兜底及 provider 失败终态；
// 返回 retry=true 表示强制压缩有进展，调用方直接续跑下一迭代。
func (s *turnState) handleProviderFailure(req *providers.ChatReq, res providerResult) (*providers.ChatReq, bool) {
	e, threadID, taskID := s.e, s.threadID, s.taskID
	// 穿透兜底：provider 报 context 超限时强制本地归档再续跑（最多 2 次且每次必须有进展，
	// 无进展即直接失败，禁止无限重试；自动路径绝不调用 soft）。
	if isContextOverflow(res.err) && s.overflowCompacts < 2 {
		s.overflowCompacts++
		slog.Warn("runLoop context 穿透强制压缩", "thread", threadID, "task", taskID, "iter", s.iter+1, "err", logging.ErrText(res.err, 300))
		// 溢出路径与阈值路径共用 ensureCompacted(force)：keep 预算由 compactKeepBudget(模型 context 上限) 统一派生。
		compactedReq, ok, cerr := e.ensureCompacted(s.ctx, threadID, taskID, s.prov, req.Model, req, s.lastInput, true)
		if cerr != nil {
			s.errKind = "compact"
			slog.Error("runLoop 强制压缩产物缺失", "thread", threadID, "task", taskID, "err", logging.ErrText(cerr, 500))
			e.finishFailWithSteer(threadID, taskID, s.turnBaseMsgs, cerr.Error(), cerr.Error())
			return req, false
		}
		if ok {
			s.lastInput = 0
			return compactedReq, true
		}
		slog.Warn("runLoop 强制压缩无进展", "thread", threadID, "task", taskID)
	}
	if isContextOverflow(res.err) {
		s.errKind = "context_overflow"
	} else {
		s.errKind = "provider_error"
	}
	slog.Error("runLoop Thread失败", "thread", threadID, "task", taskID, "elapsed", time.Since(s.loopStart), "usageIn", res.lastUsage.InputTokens, "usageOut", res.lastUsage.OutputTokens, "usageHit", res.lastUsage.CachedTokens, "err", logging.ErrText(res.err, 500))
	// 失败出口同样检查落盘后的 steer：有未消费 steer 则按 continue-new 起新 turn，
	// 否则落 Failed 并唤醒父（不再等下一个 turn）。
	e.finishFailWithSteer(threadID, taskID, s.turnBaseMsgs, res.err.Error(), res.err.Error())
	return req, false
}

// acceptAssistant 做文本回捞与标记清洗后落盘 assistant，并在落盘边界发
// thread.assistant_appended（有工具与无工具两种 assistant 都发），返回最终 toolcall。
func (s *turnState) acceptAssistant(msg providers.Message) []providers.Block {
	calls := msg.ToolCalls()
	if len(calls) == 0 {
		// 文本回捞（删不得，见 textcalls.go 头注）：模型把调用写成正文时解析成 toolcall 再执行，
		// 避免零调用静默成功。块在落盘前补齐，历史保持调用/结果配对。
		if parsed := ParseTextToolCalls(msg.Text(), s.e.registry); len(parsed) > 0 {
			msg.Blocks = append(msg.Blocks, parsed...)
			calls = parsed
			slog.Info("runLoop 文本回捞工具调用", "thread", s.threadID, "task", s.taskID, "calls", len(parsed))
		}
	}
	if len(calls) > 0 {
		// 去重：调用标记已落成 toolcall 块，原文标记清掉只留自然语言，
		// 否则 UI 重复展示、历史反复回带浪费 token。无调用时不洗，
		// 保留失败尝试现场供诊断。
		msg.Blocks = ScrubAssistantBlocks(msg.Blocks)
	}
	assistantMsg, total, baseRev, rev, ok := s.e.appendAssistant(s.threadID, msg)
	if ok {
		s.e.bus.Publish(events.Event{
			Type: events.EventAssistantAppended, ThreadID: s.threadID, TaskID: s.taskID,
			Payload: events.AppendPayload{Messages: []domain.Message{assistantMsg}, Total: total},
			Rev:     rev, BaseRev: baseRev,
		})
	}
	return calls
}

// handoffTools 清零未完工连续计数并把本轮工具批次交给执行器。
func (s *turnState) handoffTools(calls []providers.Block) bool {
	// 任一轮真正调工具即清零未完工连续计数（正常工作一次清空，防误伤正常间隔冒号）。
	s.contStrikes = 0
	return s.e.runTools(s.ctx, s.threadID, s.taskID, calls, s.turnBaseMsgs)
}

type noToolsAction int

const (
	noToolsDone noToolsAction = iota
	noToolsContinue
	noToolsReturn
)

// 表驱动收敛五种未完工续跑分支，保持日志键与事件文案口径一致。
type continueOutcomeSpec struct {
	logText  string
	eventFmt string
}

var continueOutcomeSpecs = map[string]continueOutcomeSpec{
	"continue-lazy":         {logText: "runLoop 冒号偷懒续跑"},
	"continue-truncated":    {logText: "runLoop 截断续跑", eventFmt: "输出被截断，续跑第%d次"},
	"continue-empty":        {logText: "runLoop 空正文续跑", eventFmt: "只返回思考无正文，续跑第%d次"},
	"continue-unknown-tool": {logText: "runLoop 未知工具续跑", eventFmt: "模型请求了不存在的工具，续跑第%d次"},
	"continue-judge":        {logText: "runLoop LLM判定续跑", eventFmt: "LLM判定未完工，续跑第%d次"},
}

// handleNoToolsOutcome 做零工具调用的收尾判定、事件与唤醒；返回是否同 turn 续跑。
func (s *turnState) handleNoToolsOutcome(req *providers.ChatReq, baseMsgs int, msg providers.Message, lastUsage providers.Usage) noToolsAction {
	e, threadID, taskID := s.e, s.threadID, s.taskID
	// 成功收尾判定与清 running 同一临界区（与 SteerBlocks 跑中入队互斥）：
	// 本次 buildReq 后 drain 落盘的新消息（只有跑中 steer 经 drain 能触发，子 done 走 WakeQueue 不进消息流，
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
		judgeCont = e.judgeUnfinished(s.ctx, s.prov, req.Model, threadID, msg.Text())
		if s.ctx.Err() != nil {
			slog.Warn("runLoop 二判后已取消", "thread", threadID, "task", taskID)
			e.finishCancelWithSteer(threadID, taskID, s.turnBaseMsgs)
			return noToolsReturn
		}
	}
	// 锁外先 trim 父唤醒回报（超限会把全文写进父 tool-outputs，属磁盘 IO，不能带进终态临界区）；
	// 真正入队与子终态在 finishDecisionLocked 的同一次 flush 里提交。
	wakeSummary := e.trimWakeSummary(threadID, msg.Text())
	e.mu.Lock()
	action, curLen, baseRev, rev, ws := e.finishDecisionLocked(threadID, baseMsgs, lazy, truncated, empty, unknownTool, judgeCont, s.contStrikes, msg.Text(), wakeSummary)
	e.mu.Unlock()
	switch action {
	case "gone":
		return noToolsReturn
	case "continue-new":
		slog.Info("runLoop 发现新消息继续消费", "thread", threadID, "task", taskID, "base", baseMsgs, "cur", curLen)
		return noToolsContinue
	}
	if spec, ok := continueOutcomeSpecs[action]; ok {
		s.contStrikes++
		slog.Info(spec.logText, "thread", threadID, "task", taskID, "strikes", s.contStrikes)
		if spec.eventFmt != "" {
			e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID, TaskID: taskID, Payload: fmt.Sprintf(spec.eventFmt, s.contStrikes)})
		}
		return noToolsContinue
	}
	slog.Info("runLoop Thread成功", "thread", threadID, "task", taskID, "elapsed", time.Since(s.loopStart), "iters", s.iter+1, "textLen", len(msg.Text()), "usageIn", lastUsage.InputTokens, "usageOut", lastUsage.OutputTokens, "usageHit", lastUsage.CachedTokens)
	e.bus.Publish(events.Event{Type: events.EventThreadCompleted, ThreadID: threadID, TaskID: taskID, Payload: msg.Text(), Rev: rev, BaseRev: baseRev})
	// 派发给 Super Tree 的 Thread 成功收尾：解锁后回传完成通知（Super 空闲起新 turn，跑中入队）。
	e.notifySuperThreadSucceeded(threadID, rev)
	// 子终态与父 done 已在上面同一次落盘里提交，这里只管解锁后起父新 turn（如父空闲）。
	if ws.started {
		go e.runLoop(ws.runCtx, ws.parentID, ws.taskID)
	}
	// 轮末小结：completed/父唤醒之后异步起手，不阻塞终态与父唤醒。
	s.e.startRecap(s.ctx, threadID, s.prov, s.model, s.turnBaseMsgs, curLen)
	return noToolsDone
}
