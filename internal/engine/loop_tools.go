package engine

import (
	"context"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
	"log/slog"
	"time"
)

func (e *Engine) runTools(ctx context.Context, threadID, taskID string, calls []providers.Block, turnBaseMsgs ...int) bool {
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
			pause := e.pauseStatus(threadID)
			e.fillInterruptedToolCalls(threadID, calls[i:], pause)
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
		// 增量交接：assistant 已单独发 thread.assistant_appended，这里恒只带本条 toolresult；
		// 落盘失败（归档/消失）则无 payload，前端回退全量。
		publishFinished := func(toolMsg domain.Message, total int, ok bool) {
			e.publishToolFinished(threadID, taskID, c.ToolID, toolMsg, total, ok)
		}
		// description 强制：schema 已标 required 首位，但非 strict 网关不校验，
		// 弱模型会整批漏写（界面标题只剩路径/命令）。顶层内置工具缺失即响亮
		// 拒绝并附期望形状，模型下一轮带 description 重发；MCP 外部工具不注入
		// 该字段、豁免；codemode 嵌套调用不走此处，嵌套 description 可选。
		if def, ok := e.registry.Get(c.Name); ok && def.Handler == nil && tools.CallDescription(c.Args) == "" {
			res := tools.Result{Output: "missing required first argument \"description\": resend this call with description as the first argument — one short sentence saying what the call does and the expected result." + tools.ArgShapeTail(c.Name), IsErr: true}
			e.recordToolReject(c.Name, threadID, originOfCtx(ctx), "", c.ToolID, "err", "missing_description", res.Output, len(c.Args), "")
			toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
			publishFinished(toolMsg, total, ok)
			continue
		}
		// 执行点复查（与 buildReq 同源禁用判定）：模型既有调用被明确拒绝，
		// 用 IsErr toolresult 闭合批次；已在执行中的其它调用不受影响。
		if e.isToolDisabled(c.Name) {
			res := disabledToolResult(c.Name)
			e.recordToolReject(c.Name, threadID, originOfCtx(ctx), "", c.ToolID, "disabled", "disabled", res.Output, len(c.Args), tools.CallDescription(c.Args))
			toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
			publishFinished(toolMsg, total, ok)
			continue
		}
		// Super 工具面双向复核（与 buildReq 下发同源能力表）：Super 调执行工具拒绝，
		// 非 Super 调专属工具拒绝；模型绕过下发清单的调用在此闭合为 IsErr 结果。
		if gateMsg := e.superToolGate(threadID, c.Name); gateMsg != "" {
			res := tools.Result{Output: gateMsg, IsErr: true}
			e.recordToolReject(c.Name, threadID, originOfCtx(ctx), "", c.ToolID, "err", "denied", res.Output, len(c.Args), tools.CallDescription(c.Args))
			toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
			publishFinished(toolMsg, total, ok)
			continue
		}
		// 工具输出落盘目标：<threadDir>/tool-outputs/<callID>.txt，同 Thread 产物归堆，
		// 删除 Thread 时随目录级联清理；ctx 供 exec/codemode 在截断前拿到目标路径。
		callCtx := withToolCallID(e.withSpillTarget(ctx, threadID, c.ToolID), c.ToolID)
		// spawn 特判：不走 shell，不走 repo 锁（读/写都不拿），调 SpawnSubThread 建SubThread并自动启动。
		// SpawnSubThread 的拒绝（缺 task/SubThread禁开子/满员/非法工种）回成 toolresult，不炸 loop。
		if c.Name == "spawn" {
			res := e.runSpawnTool(callCtx, threadID, c.Args)
			toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
			publishFinished(toolMsg, total, ok)
			continue
		}
		// sub_* 特判（镜像 spawn）：引擎受理点 runSubControlTool，不走 shell/repo 锁；
		// sub_steer/sub_interrupt 是写操作，受理前写审计与嵌套口径一致，sub_list 只读免审计。
		if isSubControlTool(c.Name) {
			if !e.isReadOnly(c.Name) {
				e.auditWriteCall(threadID, c.ToolID, c.Name, c.Args)
			}
			res := e.runSubControlTool(callCtx, threadID, c.Name, c.Args)
			toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
			publishFinished(toolMsg, total, ok)
			continue
		}
		// Super 专属工具特判（镜像 sub_*）：引擎受理点 runSuperTool，不走 shell/repo 锁；
		// 写类（派活/记忆/日历变更）受理前写审计，只读类（list/read/search）免审计。
		if domain.IsSuperOnlyTool(c.Name) {
			if !e.isReadOnly(c.Name) {
				e.auditWriteCall(threadID, c.ToolID, c.Name, c.Args)
			}
			res := e.runSuperTool(callCtx, threadID, c.Name, c.Args)
			toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
			publishFinished(toolMsg, total, ok)
			continue
		}
		// exec-background 特判（镜像 spawn）：仅顶层 Thread 受理，不拿 repo 锁（受理仍走 auditWriteCall 与嵌套口径一致）；
		// 参数错误（含 background 非 bool、数组>1）回 IsErr toolresult 不炸 loop，前台 exec 走原路径不变。
		if c.Name == "exec" {
			spec, perr := tools.ParseBackgroundExec(c.Args)
			if perr != nil {
				res := tools.Result{Output: perr.Error(), IsErr: true}
				toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
				publishFinished(toolMsg, total, ok)
				continue
			}
			if spec.Background {
				e.auditWriteCall(threadID, c.ToolID, c.Name, c.Args)
				res := e.runBackgroundExec(callCtx, threadID, c.ToolID, spec)
				toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
				publishFinished(toolMsg, total, ok)
				continue
			}
		}
		// ask_user 特判：挂起等用户决策（不拿 repo 锁、不写审计，问题落盘在 PendingAsk）。
		// 暂停退出（askSuspended）不落 toolresult、保留问题，loop 落暂停态，恢复后重新等待。
		if c.Name == "ask_user" {
			res, outcome := e.runAskUserTool(callCtx, threadID, c.ToolID, c.Args)
			if outcome == askSuspended {
				e.finishCancelWithSteer(threadID, taskID, base)
				return false
			}
			toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
			publishFinished(toolMsg, total, ok)
			continue
		}
		// codemode 特判：不拿外层 repo 锁、不走外层写审计，内层每次调用走 execWithRepoLock
		// 细粒度锁（同 goroutine 重入 RWMutex 必死锁），写审计也下沉到每次嵌套调用（auditWriteCall）。
		if c.Name == "codemode" {
			// 外层 codemode 的 call_id 随 ctx 下传，片段内嵌套调用据此归入 origin=codemode。
			codeCtx := withToolOrigin(callCtx, c.ToolID)
			res := e.runCodemode(codeCtx, threadID, c.Args)
			toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
			publishFinished(toolMsg, total, ok)
			continue
		}
		// 写审计（非文件快照）：非 ReadOnly 工具（write/exec/edit）执行前记录调用描述，
		// 口径与片段内嵌套写共用 auditWriteCall（Diff 存写审计 JSON，供 UI/单测断言）。
		if !e.isReadOnly(c.Name) {
			e.auditWriteCall(threadID, c.ToolID, c.Name, c.Args)
		}
		res := e.execWithRepoLock(callCtx, threadID, c.Name, c.Args)
		toolMsg, total, ok := e.appendToolResult(threadID, c.ToolID, c.Name, res)
		publishFinished(toolMsg, total, ok)
	}
	return true
}

// fillInterruptedToolCalls 批次中途被打断时，给尚未执行的剩余 toolcall 按出现序各落一条合成错误结果，
// 当场闭合批次。文案按暂停态区分（paused/suspended/用户中断/重启），语义不同不混写。
// 已归档时 appendMessageLocked 的封存守卫会拒绝写入（不绕过），留给解封后发请求前的收口。
func (e *Engine) fillInterruptedToolCalls(threadID string, remaining []providers.Block, pause domain.Status) {
	if len(remaining) == 0 {
		return
	}
	text := syntheticUserInterruptToolResultText
	switch {
	case pause == domain.StatusPaused:
		text = syntheticPauseToolResultText
	case pause == domain.StatusSuspended:
		text = syntheticSuspendToolResultText
	case e.restarting.Load():
		text = syntheticRestartToolResultText
	}
	ids := make([]string, 0, len(remaining))
	for _, c := range remaining {
		ids = append(ids, c.ToolID)
	}
	e.mu.Lock()
	h, ok := e.convLocked(threadID)
	if !ok {
		e.warnConvLoadFailureLocked(threadID, "打断收尾补工具结果")
		e.mu.Unlock()
		return
	}
	added := e.appendSyntheticToolResultsLocked(h, ids, text)
	e.mu.Unlock()
	for _, c := range remaining {
		e.recordToolReject(c.Name, threadID, "top", "", c.ToolID, "interrupted", "interrupted", text, len(c.Args), tools.CallDescription(c.Args))
	}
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
		return domain.SpawnReadOnly()
	}
	if t, ok := e.registry.Get(name); ok {
		return t.ReadOnly
	}
	return false
}

// execWithRepoLock 同 thread 写互斥、读可并行（按注册表 ReadOnly 划分），不跨 thread 共享。
// 记 name+args 长度+结果长度+isErr+耗时，不记 args/output 明文全量。
// 锁 key 为 thread:ID（repoKey 恒忽略 WS），改 key 后即隔离，无需删锁逻辑。
func (e *Engine) execWithRepoLock(ctx context.Context, threadID, name, args string) (res tools.Result) {
	toolStart := time.Now()
	origin, parent := toolCallOriginFromCtx(ctx)
	var lockMs int64
	var execErr error
	disabled := false
	defer func() {
		status, errKind, msg := toolResultStatus(name, res, execErr)
		if disabled {
			status, errKind = "disabled", "disabled"
		}
		e.recordToolUse(domain.ToolUse{
			Ts: toolStart.UnixMilli(), DurMs: time.Since(toolStart).Milliseconds(), LockMs: lockMs,
			Tool: name, Thread: threadID, Origin: origin, Parent: parent, CallID: toolCallIDFromCtx(ctx),
			Status: status, ErrKind: errKind, ErrMsg: sanitizeToolErrMsg(msg),
			ArgsBytes: len(args), OutBytes: len(res.Output), Spilled: res.Spilled,
			ExitCode: toolExitCode(name, res.Output),
			Desc:     tools.CallDescription(args),
		})
	}()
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
	// 执行点双保险：绕过 runTools 或侧问直调也按配置拒绝。
	if e.isToolDisabled(name) {
		disabled = true
		return disabledToolResult(name)
	}
	// Super 工具面双保险：侧问/codemode 等绕过 runTools 的路径同样双向拒绝
	// （专属工具的正常受理在 runTools 特判，不经此处）。
	if gateMsg := e.superToolGate(threadID, name); gateMsg != "" {
		return tools.Result{Output: gateMsg, IsErr: true}
	}
	rl := e.repoLockByKey(repoKey(wsCopy, threadID))
	lockWait := time.Now()
	if e.isReadOnly(name) {
		rl.RLock()
		defer rl.RUnlock()
	} else {
		rl.Lock()
		defer rl.Unlock()
	}
	lockMs = time.Since(lockWait).Milliseconds()
	// 锁内重取Thread指针（防 Delete/归档并发摘除后悬空复用拷贝）。
	e.mu.Lock()
	tCur, okT := e.threads[threadID]
	sCur, okS := e.subThreads[threadID]
	e.mu.Unlock()
	if !okT && !okS {
		slog.Error("tool thread not found", "thread", threadID, "tool", name, "elapsed", time.Since(toolStart))
		return tools.Result{Output: "Thread not found", IsErr: true}
	}
	// explorer SubThread禁调非只读 MCP 工具（buildReq 已不下发，此处拦截绕过下发的调用；
	// 只读范围来自能力表，当前执行面仅对 explorer 工种生效，与 codDispatch 一致）。
	if okS && sCur != nil && domain.Capability(false, sCur.Kind).ReadOnly {
		if def, ok := e.registry.Get(name); ok && def.Handler != nil && !def.ReadOnly {
			slog.Warn("explorer tried non-readonly MCP tool", "thread", threadID, "tool", name)
			return tools.Result{Output: "explorer SubThreads may only call read-only MCP tools", IsErr: true}
		}
	}
	// 外部工具（MCP）优先走注册 Handler；无 Handler 才走内置分发。
	if res, handled, herr := e.registry.ExecuteHandler(ctx, name, args); handled {
		if herr != nil {
			execErr = herr
			slog.Warn("tool 执行失败", "thread", threadID, "tool", name, "desc", tools.CallDescription(args), "argsLen", len(args), "elapsed", time.Since(toolStart), "err", logging.ErrText(herr, 300))
			return tools.Result{Output: herr.Error(), IsErr: true}
		}
		slog.Info("tool 执行", "thread", threadID, "tool", name, "desc", tools.CallDescription(args), "argsLen", len(args), "outLen", len(res.Output), "isErr", res.IsErr, "elapsed", time.Since(toolStart))
		return res
	}
	var err error
	if okT {
		res, err = tools.Execute(ctx, tCur, name, args)
	} else {
		res, err = tools.ExecuteSubThread(ctx, sCur, name, args)
	}
	if err != nil {
		execErr = err
		slog.Warn("tool 执行失败", "thread", threadID, "tool", name, "desc", tools.CallDescription(args), "argsLen", len(args), "elapsed", time.Since(toolStart), "err", logging.ErrText(err, 300))
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	slog.Info("tool 执行", "thread", threadID, "tool", name, "desc", tools.CallDescription(args), "argsLen", len(args), "outLen", len(res.Output), "isErr", res.IsErr, "elapsed", time.Since(toolStart))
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
		if !ok {
			e.warnConvLoadFailureLocked(threadID, "落盘工具结果")
		}
		e.mu.Unlock()
		return domain.Message{}, 0, false
	}
	storeDir := e.storeDir
	e.mu.Unlock()
	output := e.trimToolOutput(threadID, callID, toolName, res.Output, res.Spilled)
	blk := domain.Block{Kind: "toolresult", ToolID: callID, Text: output, IsErr: res.IsErr}
	// 图片字节落 attachments/，jsonl 只写引用（Name=attID, Args=mime），绝不存 base64。
	if len(res.Image) > 0 && res.ImageMIME != "" {
		if storeDir == "" {
			blk.Text += "\n[image attachment unavailable: storage disabled]"
		} else if attID, err := domain.SaveAttachment(storeDir, threadID, res.ImageMIME, res.Image); err != nil {
			slog.Warn("toolresult 图片附件落盘失败", "thread", threadID, "tool", toolName, "mime", res.ImageMIME, "err", err)
			blk.Text += "\n[image attachment could not be saved]"
		} else {
			blk.Name = attID
			blk.Args = res.ImageMIME
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	// 归档封存守卫在 appendMessageLocked 内（与 setStatus 同口径，只有归档方法能解封）。
	h, ok = e.convLocked(threadID)
	if !ok {
		e.warnConvLoadFailureLocked(threadID, "落盘工具结果")
		return domain.Message{}, 0, false
	}
	tm := stampMsg(domain.Message{
		Role:   "tool",
		Blocks: []domain.Block{blk},
	})
	if !e.appendMessageLocked(h, tm) {
		return domain.Message{}, 0, false
	}
	return tm, len(*h.msgs), true
}
