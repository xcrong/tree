package engine

import (
	"context"
	"encoding/json"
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

// spawn.go：SubThread派发与唤醒（SpawnSubThread 起新 turn + wakeParent 回父），与 loop.go 跑法分离。
// loop.go 只留 prompt→runLoop 主循环，保持单文件 <1000 行。

// truncRunes 薄封装：真实实现已收拢到 internal/prompt（TruncRunes）。
// deriveTitle 标题截断与 rewriteTitle 共用（30 rune 标题）。
// wakeParent 按约定格式全文回抛 Summary（见 prompt.BuildWakeCompleted/Failed）。
func truncRunes(s string, n int) string {
	return prompt.TruncRunes(s, n)
}

// llmTitlePrefix 薄封装：真实常量已收拢到 internal/prompt（TitlePrefix），
// 测试桩靠它识别标题请求，与正常对话区分（正常 turn 从不带此前缀）。
const llmTitlePrefix = prompt.TitlePrefix

const llmTitleMaxInput = prompt.TitleMaxInput
const llmTitleMaxLen = prompt.TitleMaxLen
const llmTitleTimeout = 20 * time.Second

// firstUserText 取首条 user 消息正文（text/dispatch/done 白名单；image/reasoning
// 一律排除，防 mime/alt 与思考流污染标题）。LLM 起名与截断回退都以它为输入。
func firstUserText(msgs []domain.Message) string {
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		var sb strings.Builder
		for _, blk := range m.Blocks {
			// 引用块只取用户写的评论：blk.Text 是模型侧文本（引文行首带 `> `），会把标题污染成 "`> 引文…`"。
			if blk.Quote != nil {
				sb.WriteString(blk.Quote.Comment)
				continue
			}
			if blk.Kind == "text" || blk.Kind == "dispatch" || blk.Kind == "done" {
				sb.WriteString(blk.Text)
			}
		}
		if t := strings.Join(strings.Fields(sb.String()), " "); t != "" {
			return t
		}
	}
	return ""
}

// deriveTitle 按首条 user 文本生成标题：空白折单空格，取首行，截 30 rune（超长加 …）。
// dispatch 视为 user 文本（SubThread开局只有 dispatch 首条，标题须从中取）。
// 无 user 文本时回空（调用方保持原标题）。
func deriveTitle(msgs []domain.Message) string {
	t := firstUserText(msgs)
	if t == "" {
		return ""
	}
	if i := strings.Index(t, "\n"); i >= 0 {
		t = t[:i]
	}
	if t = strings.TrimSpace(t); t == "" {
		return ""
	}
	return truncRunes(t, 30)
}

// isPlaceholderTitle 认占位标题（需首轮改写）：TrimSpace 后为空或 DefaultThreadTitle。
func isPlaceholderTitle(title string) bool {
	t := strings.TrimSpace(title)
	return t == "" || t == domain.DefaultThreadTitle
}

// rewriteTitle 并行精修占位标题：Thread调 LLM 按首条消息起名，
// SubThread沿用派发时给的名字（SpawnSubThread 建时已定名）；LLM 失败回退 deriveTitle 截断。
// 由 runLoop 起手异步调用（go rewriteTitle(Background)），不再堵 completed。
// 占位才覆盖，定制标题永不覆盖；成功后发 thread.title_updated，前端 refreshOne 即拿到。
// 起名用该Thread解析绑定（provider+model），不再只用全局。
func (e *Engine) rewriteTitle(ctx context.Context, threadID string, snap []domain.Message) {
	ctx = logging.WithThread(ctx, threadID, "")
	e.mu.Lock()
	t, isThread := e.threads[threadID]
	s, isSub := e.subThreads[threadID]
	if !isThread && !isSub {
		e.mu.Unlock()
		return
	}
	if isThread {
		if !isPlaceholderTitle(t.Title) {
			e.mu.Unlock()
			return
		}
	} else {
		if !isPlaceholderTitle(s.Title) {
			e.mu.Unlock()
			return
		}
	}
	// 起名只用 Thread 自己的显式绑定（SubThread 沿用派发名，不走 LLM）。
	var view domain.Thread
	if isThread {
		view = *t
	}
	e.mu.Unlock()
	first := firstUserText(snap)
	title := ""
	if isThread {
		prov, model := e.resolveBinding(view)
		title = e.llmTitle(ctx, threadID, first, prov, model)
	}
	if title == "" {
		title = deriveTitle(snap)
	}
	if title == "" {
		return
	}
	e.mu.Lock()
	var branchID, parentID, finalTitle string
	var baseRev, rev uint64
	shouldPublish := false
	if tt, ok := e.threads[threadID]; ok {
		if isPlaceholderTitle(tt.Title) && tt.Title != title {
			tt.Title = title
			baseRev, rev = e.bumpRevLocked(threadID)
			e.saveThreadLocked(tt)
			branchID = tt.BranchID
			finalTitle = title
			shouldPublish = true
		}
		e.mu.Unlock()
		if shouldPublish {
			e.bus.Publish(events.Event{Type: events.EventThreadTitleUpdated, ThreadID: threadID, BranchID: branchID, Payload: finalTitle, Rev: rev, BaseRev: baseRev})
		}
		return
	}
	if ss, ok := e.subThreads[threadID]; ok {
		if isPlaceholderTitle(ss.Title) && ss.Title != title {
			ss.Title = title
			baseRev, rev = e.bumpRevLocked(threadID)
			e.saveSubThreadLocked(ss)
			branchID = ss.BranchID
			parentID = ss.ParentThreadID
			finalTitle = title
			shouldPublish = true
		}
		e.mu.Unlock()
		if shouldPublish {
			e.bus.Publish(events.Event{Type: events.EventThreadTitleUpdated, ThreadID: threadID, ParentThreadID: parentID, BranchID: branchID, Payload: finalTitle, Rev: rev, BaseRev: baseRev})
		}
		return
	}
	e.mu.Unlock()
}

// llmTitle 按首条 user 消息生成几个字标题（仅Thread调用方保证无父）。
// provider/model 由调用方按该Thread绑定解析传入；prov 为空直接回 ""。
// 失败/回空一律回 ""（调用方回退 deriveTitle）；绝不抛错炸 loop。
// 起名不需要思考：显式 off，避免空强度回落档案首档（判官/压缩同理）。
func (e *Engine) llmTitle(ctx context.Context, threadID, first string, prov providers.Provider, model string) string {
	if strings.TrimSpace(first) == "" {
		return ""
	}
	if prov == nil {
		return ""
	}
	in := []rune(strings.TrimSpace(first))
	if len(in) > llmTitleMaxInput {
		in = in[:llmTitleMaxInput]
	}
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), llmTitleTimeout)
	defer cancel()
	msg, err := prov.Stream(tctx, providers.ChatReq{
		Model: model,
		Messages: []providers.Message{{
			Role:   "user",
			Blocks: []providers.Block{{Kind: "text", Text: llmTitlePrefix + string(in)}},
		}},
		ThinkingEffort: "off",
		ThreadID:       threadID,
		SessionID:      e.sessionID(threadID),
	}, nil)
	if err != nil {
		slog.Warn("LLM 起名失败回退截断", "err", logging.ErrText(err, 200))
		return ""
	}
	t := strings.TrimSpace(msg.Text())
	if i := strings.Index(t, "\n"); i >= 0 {
		t = t[:i]
	}
	t = strings.Trim(t, " \t\"'“”‘’「」『』《》〈〉:：")
	if t == "" {
		return ""
	}
	return truncRunes(t, llmTitleMaxLen)
}

// checkRunningSubThreadLimitLocked 校验 parentID 下（除 exceptID 自身外）同时 running 的子单未满员
// （铁律：同父 ≤ domain.MaxRunningSubThreads，第 5 个拒）。所有替 SubThread 起 turn 的入口共用这一处
// 口径：计数真相是 e.running（loop 活着的登记），不看落盘 Status——ArchiveThread/PrepareRestart 会在
// loop 未退时先翻 Status，按 Status 数会漏限。目标自身此刻是暂停/空闲态且即将占的就是它自己那一格，
// 故不计它、也不 +1：其余在跑数满 4 就拒。
func (e *Engine) checkRunningSubThreadLimitLocked(parentID, exceptID string) error {
	running := 0
	for _, cid := range e.childSubThreadsLocked(parentID) {
		if cid == exceptID {
			continue
		}
		if e.running[cid] {
			running++
		}
	}
	return domain.CheckRunningSubThreadLimit(running)
}

// checkParentRunningSlotLocked 是按「目标会话」的入口：threadID 是 SubThread 时按它的父 Thread 校验
// （ResumeThread / steer 起新 turn / prompt 等入口用）；Thread 或未知 id 不设限，回 nil。
func (e *Engine) checkParentRunningSlotLocked(threadID string) error {
	sub, ok := e.subThreads[threadID]
	if !ok {
		return nil
	}
	return e.checkRunningSubThreadLimitLocked(sub.ParentThreadID, threadID)
}

// SpawnSubThread 开SubThread并自动启动：Thread→SubThread只给标题+路径约束包，不给全历史。
// title=SubThread短标题（为空按 task 截断 30 字）；task=派发指令正文（必填）；kind 默认 worker。
// 子模型单来源：设置工种值，空继承父 Thread 模型。此处不接受显式透传。
// 返回SubThread快照 + 新 turn 的 taskID。
func (e *Engine) SpawnSubThread(ctx context.Context, threadID, title, task string, kind domain.ThreadKind) (domain.SubThread, string, error) {
	if e.restarting.Load() {
		return domain.SubThread{}, "", fmt.Errorf("服务正在更新重启，请稍后重试")
	}
	if strings.TrimSpace(task) == "" {
		return domain.SubThread{}, "", fmt.Errorf("spawn requires a task param")
	}
	e.mu.Lock()
	p, ok := e.threads[threadID]
	if !ok {
		if _, okS := e.subThreads[threadID]; okS {
			e.mu.Unlock()
			return domain.SubThread{}, "", fmt.Errorf("SubThread cannot spawn children")
		}
		e.mu.Unlock()
		return domain.SubThread{}, "", fmt.Errorf("Parent Thread %s not found", threadID)
	}
	if err := p.CanSpawnSubThread(); err != nil {
		e.mu.Unlock()
		return domain.SubThread{}, "", err
	}
	// 新子单此刻还不存在（exceptID 传空）：按父下在跑数校验同父限额（第 5 个拒）。
	if err := e.checkRunningSubThreadLimitLocked(p.ID, ""); err != nil {
		e.mu.Unlock()
		return domain.SubThread{}, "", err
	}
	if kind == "" {
		kind = domain.KindWorker
	}
	if !domain.ValidThreadKind(kind) {
		e.mu.Unlock()
		return domain.SubThread{}, "", fmt.Errorf("Invalid spawn kind %q, only %s allowed", string(kind), kindList())
	}
	tidy := strings.TrimSpace(title)
	if tidy == "" {
		if t := deriveTitle([]domain.Message{{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: task}}}}); t != "" {
			tidy = t
		} else {
			tidy = domain.DefaultThreadTitle
		}
	}
	kd := e.kindDefault(kind)
	// 子单来源：设置工种值；空则用父 Thread 模型兜底（与运行解析 resolveSubBinding 同口径）。
	// 忽略调用方透传的 providerID/model（弹窗/spawn 工具不再传）。
	childProvider, childModel := subSnapshotRef(kd, p)
	// 思考强度 spawn 时快照：工种默认优先，空回父Thread强度（均为规范化值）。
	childEffort := firstNonEmpty(providers.NormalizeEffort(kd.ThinkingEffort), providers.NormalizeEffort(p.ThinkingEffort))
	child := &domain.SubThread{
		ID:             e.nextThreadID(),
		ParentThreadID: threadID,
		BranchID:       p.BranchID,
		Kind:           kind,
		Title:          tidy,
		Status:         domain.StatusPending,
		ProviderID:     childProvider,
		Model:          childModel,
		ThinkingEffort: childEffort,
		// 只继承 Workspace（路径约束），不继承消息历史；首条为 dispatch 指令块
		Workspaces: domain.CloneWorkspaces(p.Workspaces),
		Messages: []domain.Message{stampMsg(domain.Message{
			Role:   "user",
			Blocks: []domain.Block{{Kind: "dispatch", Text: task}},
		})},
	}
	if err := child.ValidateSubThread(); err != nil {
		e.mu.Unlock()
		return domain.SubThread{}, "", err
	}
	if kind != domain.KindWorker {
		for i := range child.Workspaces {
			child.Workspaces[i].ReadOnly = true
		}
	}
	e.subThreads[child.ID] = child
	e.registerNewConvLocked(child.ID)
	p.Children = append(p.Children, child.ID)
	// 复用 Prompt 启动序列：running/taskSeq/WithoutCancel ctx/cancels。
	child.Status = domain.StatusRunning
	runCtx, taskID := e.startTurnLocked(ctx, child.ID)
	baseRev, rev := e.bumpRevLocked(child.ID)
	// 子单建行与父 Children 追加合成一个状态库事务：分两次提交中途崩会出现
	// 「子单查得到但父 Children 没它」（孤儿/漏显示）。
	if err := e.withTxLocked(func() error {
		e.saveSubThreadLocked(child)
		e.saveThreadLocked(p)
		return nil
	}); err != nil {
		e.saveConvLocked(child.ID, err, "SubThread")
	}
	e.bus.Publish(events.Event{Type: events.EventThreadCreated, ThreadID: child.ID, ParentThreadID: threadID, BranchID: p.BranchID, Payload: tidy, Rev: rev, BaseRev: baseRev})
	snap := *child
	e.mu.Unlock()

	slog.Info("spawn 已启动 SubThread", "parent", threadID, "child", snap.ID, "task", taskID, "title", tidy)
	go e.runLoop(runCtx, snap.ID, taskID)
	return snap, taskID, nil
}

// kindList 返回 "worker|explorer|reviewer"（错误文案用，由 domain 白名单派生）。
func kindList() string {
	ks := domain.AllThreadKinds()
	out := make([]string, 0, len(ks))
	for _, k := range ks {
		out = append(out, string(k))
	}
	return strings.Join(out, "|")
}

// runSpawnTool 解析 {title?, task required, kind worker|explorer|reviewer default worker}，
// 调 SpawnSubThread 建SubThread并自动启动（不透传 model/provider，与 tools registry 口径一致），
// 回 {subthreadId, title, taskId, note}；note 重申队列语义（结果排队、turn 结束后以新 turn 送达），
// 这是模型刚派完活时最看得进去的位置，防它以为结果会插队回来而一直工作不结束 turn。
// 所有拒绝（参数缺失/SubThread禁开子/explorer 禁开子/满员/非法工种）都回成 toolresult，不炸 loop。
func (e *Engine) runSpawnTool(ctx context.Context, parentID, argsJSON string) (res tools.Result) {
	start := time.Now()
	origin, parent := toolCallOriginFromCtx(ctx)
	defer func() {
		status, errKind, msg := toolResultStatus("spawn", res, nil)
		e.recordToolUse(domain.ToolUse{
			Ts: start.UnixMilli(), DurMs: time.Since(start).Milliseconds(),
			Tool: "spawn", Thread: parentID, Origin: origin, Parent: parent, CallID: toolCallIDFromCtx(ctx),
			Status: status, ErrKind: errKind, ErrMsg: sanitizeToolErrMsg(msg),
			ArgsBytes: len(argsJSON), OutBytes: len(res.Output), ExitCode: -1, Desc: tools.CallDescription(argsJSON),
		})
	}()
	args, perr := tools.ParseArgsMap(argsJSON)
	tools.NormalizeArgs("spawn", args)
	if perr != nil {
		return tools.Result{Output: fmt.Sprintf("Tool args are not JSON: %v", perr), IsErr: true}
	}
	task, terr := tools.StringArg(args, "task", true)
	if terr != nil || strings.TrimSpace(task) == "" {
		return tools.Result{Output: "spawn requires a task param", IsErr: true}
	}
	title, titleErr := tools.StringArg(args, "title", false)
	if titleErr != nil {
		return tools.Result{Output: titleErr.Error(), IsErr: true}
	}
	kindStr, _ := args["kind"].(string)
	// 工种校验/默认只在 SpawnSubThread 一处（空=worker，非法回 err，由下面统一转 toolresult）。
	// 子单来源：只走设置工种值（空继承父 Thread 模型），此处不传模型。
	child, taskID, err := e.SpawnSubThread(ctx, parentID, title, task, domain.ThreadKind(kindStr))
	if err != nil {
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	out, err := json.Marshal(map[string]any{
		"subthreadId": child.ID, "title": child.Title, "taskId": taskID,
		"note": "SubThread runs asynchronously; its result is queued and will arrive as a new turn after this turn ends — it will not interrupt this turn. End your turn or do work that does not depend on the result; do not poll or wait. Use sub_list/sub_steer/sub_interrupt to control it; sub_btw asks it a read-only side question whose answer arrives the same way.",
	})
	if err != nil {
		return tools.Result{Output: fmt.Sprintf("spawn created SubThread %s but encoding failed: %v", child.ID, err), IsErr: true}
	}
	return tools.Result{Output: string(out)}
}

// trimWakeSummary 锁外预 trim 子终态回报：超 64KB/2000 行先把全文写进父 Thread 的 tool-outputs，
// 父上下文只收预览 + 路径（与工具结果同口径）。trim 会写盘，必须在进入「子终态 + 父入队」
// 那一个临界区之前做完，不把磁盘 IO 带进整引擎的 e.mu；子不存在/无父/父不可投递（已归档、工种空）
// 时原样返回（不建孤儿 spill 文件）。
func (e *Engine) trimWakeSummary(childID, summaryOrErr string) string {
	e.mu.Lock()
	child, ok := e.subThreads[childID]
	parentID := ""
	if ok {
		if p, pok := e.threads[child.ParentThreadID]; pok && p.Status != domain.StatusArchived && p.Kind != "" {
			parentID = child.ParentThreadID
		}
	}
	e.mu.Unlock()
	if parentID == "" {
		return summaryOrErr
	}
	return e.trimToolOutput(parentID, "wake-"+childID, "spawn", summaryOrErr, false)
}

// wakeParentLocked 在 e.mu 内把子终态的 done 块追加进父 WakeQueue 并标脏，但不 flush。
// 调用方须在同一临界区里连同子终态一起 flushStateLocked（单个 StateDelta / 单 bbolt 事务）：
// 「子已终态」与「父队列有 done」必须同一次提交——拆两次提交时，中间那一瞬
// （子已 succeeded/failed、e.running 已清、父队列还没写盘）被硬崩或更新重启换掉进程，
// 新进程只续跑 interrupted/suspended，已终态的子不会被重扫，done 永久丢失、父再不被唤醒。
// summaryOrErr 须已由 trimWakeSummary 在锁外 trim 过（大回报落盘 IO 不进这把锁）。
// 父不存在/已归档/工种为空时丢弃记 warn（与 enqueueWake 同护卫）；回 (父 id, 是否已入队)。
func (e *Engine) wakeParentLocked(childID string, success bool, summaryOrErr string) (string, bool) {
	child, ok := e.subThreads[childID]
	if !ok {
		return "", false
	}
	parentID, childTitle := child.ParentThreadID, child.Title
	if parentID == "" {
		return "", false
	}
	var wake string
	if success {
		wake = prompt.BuildWakeCompleted(childID, childTitle, summaryOrErr)
	} else {
		wake = prompt.BuildWakeFailed(childID, childTitle, summaryOrErr)
	}
	if !e.appendWakeLocked(parentID, domain.Block{Kind: "done", Name: childID, Text: wake}) {
		return "", false
	}
	return parentID, true
}

// wakeParent 是子终态唤醒父的独立入口（终态同事务之外的场景与测试用）：
// 锁外备好文本 → 锁内入队 → 自己落盘 → 解锁后按父空闲起新 turn。
// 成功/失败终态路径不走这里：它们用 trimWakeSummary + wakeParentLocked，
// 把子终态与父入队合成同一次落盘（见 commitTerminalLocked）。
// 取消（Interrupt/归档封存）按设计不调。
func (e *Engine) wakeParent(childID string, success bool, summaryOrErr string) {
	summaryOrErr = e.trimWakeSummary(childID, summaryOrErr)
	e.mu.Lock()
	parentID, queued := e.wakeParentLocked(childID, success, summaryOrErr)
	if queued {
		// 本入口无子终态要合并，入队后自己把脏集合落盘（与 enqueueWake 同口径）。
		if err := e.flushStateLocked(); err != nil {
			e.saveConvLocked(parentID, err, "Thread")
		}
	}
	ws := wakeStart{}
	if queued {
		ws = e.finishWakeLocked(parentID, childID, true)
	}
	e.mu.Unlock()
	if ws.started {
		go e.runLoop(ws.runCtx, ws.parentID, ws.taskID)
	}
}
