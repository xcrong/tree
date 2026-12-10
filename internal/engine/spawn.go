package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// spawn.go：子会话派发与唤醒（SpawnSubThread 起新 turn + wakeParent 回父），与 loop.go 跑法分离。
// loop.go 只留 prompt→runLoop 主循环，保持单文件 <1000 行。

// truncRunes 按 rune 截断：超长回前 n 个 + …，短直接回原串。
// deriveTitle 标题截断与 rewriteTitle 共用（30 rune 标题）。
// wakeParent 按约定格式全文回抛 Summary（不截断、不塞 Diff）：首行保持
// “子会话 {id}（{title}）已完成/已失败”以兼容前端 parseDoneLabel 与旧断言，
// 后跟 <subThreadResult> 数据块与核实指令（指令在块外，避免与子产物混淆）。
func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// llmTitlePrefix 是起名请求的 user 消息前缀：测试桩靠它识别标题请求，
// 与正常对话区分（正常 turn 从不带此前缀）。
const llmTitlePrefix = "给下面这条用户消息起一个简短中文标题只输出标题本身不超过10个字不要标点不要引号：\n"

const llmTitleMaxInput = 500
const llmTitleMaxLen = 10
const llmTitleTimeout = 20 * time.Second

// firstUserText 取首条 user 消息正文（text/dispatch/done 白名单；image/reasoning
// 一律排除，防 mime/alt 与思考流污染标题）。LLM 起名与截断回退都以它为输入。
func firstUserText(msgs []session.Message) string {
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
// dispatch 视为 user 文本（子会话开局只有 dispatch 首条，标题须从中取）。
// 无 user 文本时回空（调用方保持原标题）。
func deriveTitle(msgs []session.Message) string {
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
	return t == "" || t == session.DefaultThreadTitle || t == "New Thread"
}

// rewriteTitle 并行精修占位标题：主会话调 LLM 按首条消息起名，
// 子会话沿用派发时给的名字（SpawnSubThread 建时已定名）；LLM 失败回退 deriveTitle 截断。
// 由 runLoop 起手异步调用（go rewriteTitle(Background)），不再堵 completed。
// 占位才覆盖，定制标题永不覆盖；成功后发 thread.title_updated，前端 refreshOne 即拿到。
// 起名用该会话解析绑定（provider+model），不再只用全局。
func (e *Engine) rewriteTitle(ctx context.Context, threadID string, snap []session.Message) {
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
	var view session.Thread
	if isThread {
		view = *t
	} else {
		view = session.Thread{ID: s.ID, Kind: s.Kind, ProviderID: s.ProviderID, Model: s.Model}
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
	isThreadFinal := false
	shouldPublish := false
	if tt, ok := e.threads[threadID]; ok {
		if isPlaceholderTitle(tt.Title) && tt.Title != title {
			tt.Title = title
			e.saveThreadLocked(tt)
			branchID = tt.BranchID
			finalTitle = title
			isThreadFinal = true
			shouldPublish = true
		}
		e.mu.Unlock()
		if shouldPublish {
			e.bus.Publish(transport.Event{Type: transport.EventThreadTitleUpdated, ThreadID: threadID, BranchID: branchID, Payload: finalTitle})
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
			_ = isThreadFinal
			e.bus.Publish(transport.Event{Type: transport.EventThreadTitleUpdated, ThreadID: threadID, ParentThreadID: parentID, BranchID: branchID, Payload: finalTitle})
		}
		return
	}
	e.mu.Unlock()
}

// llmTitle 按首条 user 消息生成几个字标题（仅主会话调用方保证无父）。
// provider/model 由调用方按该会话绑定解析传入；prov 为空直接回 ""。
// 失败/回空一律回 ""（调用方回退 deriveTitle）；绝不抛错炸 loop。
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

// SpawnSubThread 开子会话并自动启动：主会话→子会话只给标题+路径约束包，不给全历史。
// title=子会话短标题（为空按 task 截断 30 字）；task=派发指令正文（必填）；kind 默认 worker。
// 子模型单来源：设置工种值，空继承父主模型。此处不接受显式透传。
// 返回子会话快照 + 新 turn 的 taskID。
func (e *Engine) SpawnSubThread(ctx context.Context, threadID, title, task string, kind session.ThreadKind) (session.SubThread, string, error) {
	if strings.TrimSpace(task) == "" {
		return session.SubThread{}, "", fmt.Errorf("spawn 需要 task 参数")
	}
	e.mu.Lock()
	p, ok := e.threads[threadID]
	if !ok {
		if _, okS := e.subThreads[threadID]; okS {
			e.mu.Unlock()
			return session.SubThread{}, "", fmt.Errorf("子会话禁止再开子")
		}
		e.mu.Unlock()
		return session.SubThread{}, "", fmt.Errorf("父 Thread %s 不存在", threadID)
	}
	if err := p.CanSpawnSubThread(); err != nil {
		e.mu.Unlock()
		return session.SubThread{}, "", err
	}
	running := 0
	for _, cid := range p.Children {
		if c, ok := e.subThreads[cid]; ok && c.Status == session.StatusRunning {
			running++
		}
	}
	if err := session.CheckRunningSubThreadLimit(running); err != nil {
		e.mu.Unlock()
		return session.SubThread{}, "", err
	}
	if kind == "" {
		kind = session.KindWorker
	}
	if kind != session.KindWorker && kind != session.KindScout && kind != session.KindReviewer {
		e.mu.Unlock()
		return session.SubThread{}, "", fmt.Errorf("spawn kind 非法：%q，只允许 worker|scout|reviewer", string(kind))
	}
	tidy := strings.TrimSpace(title)
	if tidy == "" {
		if t := deriveTitle([]session.Message{{Role: "user", Blocks: []session.Block{{Kind: "text", Text: task}}}}); t != "" {
			tidy = t
		} else {
			tidy = session.DefaultThreadTitle
		}
	}
	kd := e.kindDefault(kind)
	// 子单来源：设置工种值；空则用主模型兜底。忽略调用方透传的 providerID/model（弹窗/spawn 工具不再传）。
	childProvider := firstNonEmpty(kd.ProviderID, p.ProviderID)
	childModel := firstNonEmpty(kd.Model, p.Model)
	// 思考强度 spawn 时快照：工种默认优先，空回父会话强度（均为规范化值）。
	childEffort := firstNonEmpty(providers.NormalizeEffort(kd.ThinkingEffort), providers.NormalizeEffort(p.ThinkingEffort))
	child := &session.SubThread{
		ID:             e.nextThreadID(),
		ParentThreadID: threadID,
		BranchID:       p.BranchID,
		Kind:           kind,
		Title:          tidy,
		Status:         session.StatusPending,
		ProviderID:     childProvider,
		Model:          childModel,
		ThinkingEffort: childEffort,
		// 只继承 Workspace（路径约束），不继承消息历史；首条为 dispatch 指令块
		Workspaces: append([]session.Workspace(nil), p.Workspaces...),
		Messages: []session.Message{{
			Role:   "user",
			Blocks: []session.Block{{Kind: "dispatch", Text: task}},
		}},
	}
	if err := child.ValidateSubThread(); err != nil {
		e.mu.Unlock()
		return session.SubThread{}, "", err
	}
	if kind != session.KindWorker {
		for i := range child.Workspaces {
			child.Workspaces[i].ReadOnly = true
		}
	}
	e.subThreads[child.ID] = child
	p.Children = append(p.Children, child.ID)
	// 复用 Prompt 启动序列：running/taskSeq/WithoutCancel ctx/cancels。
	child.Status = session.StatusRunning
	taskID := fmt.Sprintf("task_%d", e.taskSeq.Add(1))
	// 生命周期由 Interrupt/cancelDFS 管理：剥离调用方取消，保留 values/deadline
	// （与 Prompt 同口径，UI/父 turn 结束不杀子任务）。
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	e.cancels[child.ID] = cancel
	e.running[child.ID] = true
	e.saveSubThreadLocked(child)
	e.saveThreadLocked(p)
	e.bus.Publish(transport.Event{Type: transport.EventThreadCreated, ThreadID: child.ID, ParentThreadID: threadID, BranchID: p.BranchID, Payload: tidy})
	snap := *child
	e.mu.Unlock()

	slog.Info("spawn 已启动子会话", "parent", threadID, "child", snap.ID, "task", taskID, "title", tidy)
	go e.runLoop(runCtx, snap.ID, taskID)
	return snap, taskID, nil
}

// runSpawnTool 解析 {title?, task required, kind worker|scout|reviewer default worker,
// provider?/model? 可选透传}，调 SpawnSubThreadWithProvider 建子会话并自动启动，
// 回 {subthreadId, title, taskId}。
// 所有拒绝（参数缺失/子会话禁开子/scout 禁开子/满员/非法工种）都回成 toolresult，不炸 loop。
func (e *Engine) runSpawnTool(ctx context.Context, parentID, argsJSON string) tools.Result {
	var args map[string]any
	if argsJSON != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return tools.Result{Output: fmt.Sprintf("工具参数非 JSON: %v", err), IsErr: true}
		}
	}
	task, _ := args["task"].(string)
	if strings.TrimSpace(task) == "" {
		return tools.Result{Output: "spawn 需要 task 参数", IsErr: true}
	}
	title, _ := args["title"].(string)
	kindStr, _ := args["kind"].(string)
	kind := session.ThreadKind(kindStr)
	if kind == "" {
		kind = session.KindWorker
	}
	if kind != session.KindWorker && kind != session.KindScout && kind != session.KindReviewer {
		return tools.Result{Output: fmt.Sprintf("spawn kind 非法：%q，只允许 worker|scout|reviewer", kindStr), IsErr: true}
	}
	// 子单来源：只走设置工种值（空继承父主），此处不传模型。
	child, taskID, err := e.SpawnSubThread(ctx, parentID, title, task, kind)
	if err != nil {
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	out, err := json.Marshal(map[string]any{"subthreadId": child.ID, "title": child.Title, "taskId": taskID})
	if err != nil {
		return tools.Result{Output: fmt.Sprintf("spawn 建子会话 %s 成功但编码失败: %v", child.ID, err), IsErr: true}
	}
	return tools.Result{Output: string(out)}
}

// wakeParent 子终态后事件驱动唤醒父：成功/ provider 失败终态才调，
// 取消（Interrupt/归档封存）不调。父不存在/已归档/工种为空则丢弃记日志。
// 父跑中只追加（下次 buildReq 自然消费）；父空闲起新 turn（同 Prompt 启动序列，ctx 用 Background）。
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
	if parent.Status == session.StatusArchived {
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

	var wake string
	if success {
		wake = fmt.Sprintf("子会话 %s（%s）已完成\n<subThreadResult id=%q status=\"completed\">\n%s\n</subThreadResult>\n子会话已完成你派发的任务，请调用工具核实其产物并推进后续工作，禁止只回复收到。", childID, childTitle, childID, summaryOrErr)
	} else {
		wake = fmt.Sprintf("子会话 %s（%s）已失败\n<subThreadResult id=%q status=\"failed\">\n%s\n</subThreadResult>\n子会话任务失败，请查看错误并决定重试或换方案推进后续工作，禁止只回复收到。", childID, childTitle, childID, summaryOrErr)
	}
	pl := e.threadLock(parentID)
	if !pl.TryLock() {
		// 父跑中只追加，下次 buildReq 自然消费。
		e.mu.Lock()
		if p, ok := e.threads[parentID]; ok && p.Status != session.StatusArchived {
			p.Messages = append(p.Messages, session.Message{
				Role:   "user",
				Blocks: []session.Block{{Kind: "done", Name: childID, Text: wake}},
			})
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
	if p2.Status == session.StatusArchived {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父已归档", "child", childID, "parent", parentID)
		return
	}
	if p2.Kind == "" {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父工种为空", "child", childID, "parent", parentID)
		return
	}
	if e.running[parentID] {
		p2.Messages = append(p2.Messages, session.Message{
			Role:   "user",
			Blocks: []session.Block{{Kind: "done", Name: childID, Text: wake}},
		})
		e.saveThreadLocked(p2)
		e.mu.Unlock()
		slog.Info("wakeParent 父跑中已追加", "child", childID, "parent", parentID)
		return
	}
	// 父空闲起新 turn（同 Prompt 启动序列，ctx 用 Background）。
	p2.Messages = append(p2.Messages, session.Message{
		Role:   "user",
		Blocks: []session.Block{{Kind: "done", Name: childID, Text: wake}},
	})
	p2.Status = session.StatusRunning
	taskID := fmt.Sprintf("task_%d", e.taskSeq.Add(1))
	runCtx, cancel := context.WithCancel(context.WithoutCancel(context.Background()))
	e.cancels[parentID] = cancel
	e.running[parentID] = true
	e.saveThreadLocked(p2)
	e.mu.Unlock()
	slog.Info("wakeParent 已唤醒父 Thread", "child", childID, "parent", parentID, "task", taskID)
	go e.runLoop(runCtx, parentID, taskID)
}
