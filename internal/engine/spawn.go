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

// isPlaceholderTitle 认三种占位标题（需首轮改写）：TrimSpace 后为空、DefaultThreadTitle 与历史写死的 "New Thread"。
// 第三项为历史存量兼容：前端曾写死带空格版，与后端默认差一空格致改写永不触发。
func isPlaceholderTitle(title string) bool {
	t := strings.TrimSpace(title)
	return t == "" || t == domain.DefaultThreadTitle || t == "New Thread"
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
	var view domain.Thread
	if isThread {
		view = *t
	} else {
		view = domain.Thread{ID: s.ID, Kind: s.Kind, ProviderID: s.ProviderID, Model: s.Model}
	}
	e.mu.Unlock()
	first := firstUserText(snap)
	title := ""
	if isThread {
		prov, model := e.resolveBinding(view)
		title = e.llmTitle(ctx, first, prov, model)
	}
	if title == "" {
		title = deriveTitle(snap)
	}
	if title == "" {
		return
	}
	e.mu.Lock()
	var branchID, parentID, finalTitle string
	shouldPublish := false
	if tt, ok := e.threads[threadID]; ok {
		if isPlaceholderTitle(tt.Title) && tt.Title != title {
			tt.Title = title
			e.saveThreadLocked(tt)
			branchID = tt.BranchID
			finalTitle = title
			shouldPublish = true
		}
		e.mu.Unlock()
		if shouldPublish {
			e.bus.Publish(events.Event{Type: events.EventThreadTitleUpdated, ThreadID: threadID, BranchID: branchID, Payload: finalTitle})
		}
		return
	}
	if ss, ok := e.subThreads[threadID]; ok {
		if isPlaceholderTitle(ss.Title) && ss.Title != title {
			ss.Title = title
			e.saveSubThreadLocked(ss)
			branchID = ss.BranchID
			parentID = ss.ParentThreadID
			finalTitle = title
			shouldPublish = true
		}
		e.mu.Unlock()
		if shouldPublish {
			e.bus.Publish(events.Event{Type: events.EventThreadTitleUpdated, ThreadID: threadID, ParentThreadID: parentID, BranchID: branchID, Payload: finalTitle})
		}
		return
	}
	e.mu.Unlock()
}

// llmTitle 按首条 user 消息生成几个字标题（仅Thread调用方保证无父）。
// provider/model 由调用方按该Thread绑定解析传入；prov 为空直接回 ""。
// 失败/回空一律回 ""（调用方回退 deriveTitle）；绝不抛错炸 loop。
// 起名不需要思考：显式 off，避免空强度回落档案首档（判官/压缩同理）。
func (e *Engine) llmTitle(ctx context.Context, first string, prov providers.Provider, model string) string {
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
	running := 0
	for _, cid := range p.Children {
		if c, ok := e.subThreads[cid]; ok && c.Status == domain.StatusRunning {
			running++
		}
	}
	if err := domain.CheckRunningSubThreadLimit(running); err != nil {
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
	p.Children = append(p.Children, child.ID)
	// 复用 Prompt 启动序列：running/taskSeq/WithoutCancel ctx/cancels。
	child.Status = domain.StatusRunning
	runCtx, taskID := e.startTurnLocked(ctx, child.ID)
	e.saveSubThreadLocked(child)
	e.saveThreadLocked(p)
	e.bus.Publish(events.Event{Type: events.EventThreadCreated, ThreadID: child.ID, ParentThreadID: threadID, BranchID: p.BranchID, Payload: tidy})
	snap := *child
	e.mu.Unlock()

	slog.Info("spawn 已启动 SubThread", "parent", threadID, "child", snap.ID, "task", taskID, "title", tidy)
	go e.runLoop(runCtx, snap.ID, taskID)
	return snap, taskID, nil
}

// kindList 返回 "worker|scout|reviewer"（错误文案用，由 domain 白名单派生）。
func kindList() string {
	ks := domain.AllThreadKinds()
	out := make([]string, 0, len(ks))
	for _, k := range ks {
		out = append(out, string(k))
	}
	return strings.Join(out, "|")
}

// runSpawnTool 解析 {title?, task required, kind worker|scout|reviewer default worker}，
// 调 SpawnSubThread 建SubThread并自动启动（不透传 model/provider，与 tools registry 口径一致），
// 回 {subthreadId, title, taskId}。
// 所有拒绝（参数缺失/SubThread禁开子/scout 禁开子/满员/非法工种）都回成 toolresult，不炸 loop。
func (e *Engine) runSpawnTool(ctx context.Context, parentID, argsJSON string) tools.Result {
	args, perr := tools.ParseArgsMap(argsJSON)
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
	out, err := json.Marshal(map[string]any{"subthreadId": child.ID, "title": child.Title, "taskId": taskID})
	if err != nil {
		return tools.Result{Output: fmt.Sprintf("spawn created SubThread %s but encoding failed: %v", child.ID, err), IsErr: true}
	}
	return tools.Result{Output: string(out)}
}

// appendWakeParentLocked 把子任务 done 回报写进父 Thread（调用方须持 e.mu，随后自行落盘）。
// 父正在执行工具批次时先入队（与 steer 同一队列），由 runLoop 在批次收口或 turn 终态补成 user 消息，
// 避免 user 消息插进 assistant toolcall 与其 toolresult 之间。
func (e *Engine) appendWakeParentLocked(p *domain.Thread, childID, wake string) {
	blk := domain.Block{Kind: "done", Name: childID, Text: wake}
	if e.running[p.ID] && hasOpenToolBatch(p.Messages) {
		e.pendingSteer[p.ID] = append(e.pendingSteer[p.ID], blk)
		return
	}
	p.Messages = append(p.Messages, stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{blk}}))
}

// wakeParent 子终态后事件驱动唤醒父：成功/ provider 失败终态才调，
// 取消（Interrupt/归档封存）不调。父不存在/已归档/工种为空则丢弃记日志。
// 父跑中只追加（下次 buildReq 自然消费，工具批次执行中先入队）；父空闲起新 turn（同 Prompt 启动序列，ctx 用 Background）。
func (e *Engine) wakeParent(childID string, success bool, summaryOrErr string) {
	e.mu.Lock()
	child, ok := e.subThreads[childID]
	if !ok {
		e.mu.Unlock()
		return
	}
	parentID := child.ParentThreadID
	childTitle := child.Title
	e.mu.Unlock()
	if parentID == "" {
		return
	}
	e.mu.Lock()
	parent, ok := e.threads[parentID]
	if !ok {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父 Thread 不存在", "child", childID, "parent", parentID)
		return
	}
	if parent.Status == domain.StatusArchived {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父已归档", "child", childID, "parent", parentID)
		return
	}
	if parent.Kind == "" {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父工种为空", "child", childID, "parent", parentID)
		return
	}
	e.mu.Unlock()

	// 子回报全文过长时同样落父 Thread 的 tool-outputs，父上下文只收预览 + 路径。
	summaryOrErr = e.trimToolOutput(parentID, "wake-"+childID, "spawn", summaryOrErr, false)
	var wake string
	if success {
		wake = prompt.BuildWakeCompleted(childID, childTitle, summaryOrErr)
	} else {
		wake = prompt.BuildWakeFailed(childID, childTitle, summaryOrErr)
	}
	pl := e.threadLock(parentID)
	if !pl.TryLock() {
		// 父跑中只追加，下次 buildReq 自然消费（工具批次执行中则入队，批次收口后补落盘）。
		e.mu.Lock()
		if p, ok := e.threads[parentID]; ok && p.Status != domain.StatusArchived {
			e.appendWakeParentLocked(p, childID, wake)
			e.saveThreadLocked(p)
		}
		e.mu.Unlock()
		slog.Info("wakeParent 父跑中已追加", "child", childID, "parent", parentID)
		return
	}
	defer pl.Unlock()
	e.mu.Lock()
	p2, ok := e.threads[parentID]
	if !ok {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父 Thread 不存在", "child", childID, "parent", parentID)
		return
	}
	if p2.Status == domain.StatusArchived {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父已归档", "child", childID, "parent", parentID)
		return
	}
	if p2.Kind == "" {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父工种为空", "child", childID, "parent", parentID)
		return
	}
	// 父跑中、或进程正在更新重启收尾：只落 done 不起新 loop（重启收尾起的 loop 会被 Exec 半路掐死且状态回滚）。
	if e.running[parentID] || e.restarting.Load() {
		e.appendWakeParentLocked(p2, childID, wake)
		// 重启收尾且父未在跑：done 无须等新进程续跑入口——标 interrupted，ResumeInterrupted 见尾部 done 起 loop。
		// 父在跑时不标：其 loop 的 finishCancel/收尾标记会处理，且成功收尾须能覆盖为 succeeded。
		if e.restarting.Load() && !e.running[parentID] {
			p2.Status = domain.StatusInterrupted
		}
		e.saveThreadLocked(p2)
		e.mu.Unlock()
		slog.Info("wakeParent 父跑中已追加", "child", childID, "parent", parentID)
		return
	}
	// 父空闲起新 turn（同 Prompt 启动序列，ctx 用 Background）。
	p2.Messages = append(p2.Messages, stampMsg(domain.Message{
		Role:   "user",
		Blocks: []domain.Block{{Kind: "done", Name: childID, Text: wake}},
	}))
	p2.Status = domain.StatusRunning
	runCtx, taskID := e.startTurnLocked(context.Background(), parentID)
	e.saveThreadLocked(p2)
	e.mu.Unlock()
	slog.Info("wakeParent 已唤醒父 Thread", "child", childID, "parent", parentID, "task", taskID)
	go e.runLoop(runCtx, parentID, taskID)
}
