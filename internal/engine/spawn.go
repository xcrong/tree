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

// spawn.go：子分支派发与唤醒（Spawn 起新 turn + wakeParent 回父），与 loop.go 跑法分离。
// loop.go 只留 prompt→runLoop 主循环，保持单文件 <1000 行。

// truncRunes 按 rune 截断：超长回前 n 个 + …，短直接回原串。
// deriveTitle 标题截断与 wakeParent 摘要截断共用（2000 rune 摘要/30 rune 标题）。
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

// firstUserText 取首条 user 消息正文（text/reasoning/dispatch；done 是回父的
// 系统唤醒不算用户原话，跳过）。LLM 起名与截断回退都以它为输入。
func firstUserText(msgs []session.Message) string {
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		var sb strings.Builder
		for _, blk := range m.Blocks {
			if blk.Kind == "text" || blk.Kind == "reasoning" || blk.Kind == "dispatch" {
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
// dispatch 视为 user 文本（子分支开局只有 dispatch 首条，标题须从中取）。
// 无 user 文本时回空（调用方保持原 Goal）。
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

// rewriteTitle 首轮成功后改写占位标题：主分支（无父）调 LLM 按首条消息起名，
// subagent 沿用父给的名字（Spawn 建时已定名）；LLM 失败回退 deriveTitle 截断。
// 标题在 branch.completed 发布前落盘，前端一次刷新即拿到。
// 起名用该分支解析绑定（provider+model），不再只用全局。
func (e *Engine) rewriteTitle(ctx context.Context, branchID string, snap []session.Message) {
	e.mu.Lock()
	b, ok := e.branches[branchID]
	if !ok {
		e.mu.Unlock()
		return
	}
	if strings.TrimSpace(b.Goal) != "" && b.Goal != session.DefaultGoal {
		e.mu.Unlock()
		return
	}
	isMain := b.ParentID == ""
	bCopy := *b
	e.mu.Unlock()
	first := firstUserText(snap)
	title := ""
	if isMain {
		prov, model := e.resolveBinding(bCopy)
		title = e.llmTitle(ctx, first, prov, model)
	}
	if title == "" {
		title = deriveTitle(snap)
	}
	if title == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if bb, ok := e.branches[branchID]; ok {
		if strings.TrimSpace(bb.Goal) == "" || bb.Goal == session.DefaultGoal {
			bb.Goal = title
			e.saveOneLocked(bb)
		}
	}
}

// llmTitle 按首条 user 消息生成几个字标题（仅主分支调用方保证 ParentID==""）。
// provider/model 由调用方按该分支绑定解析传入；prov 为空直接回 ""。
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

// Spawn 开子分支并自动启动：Main→Sub 只给 Goal+路径约束包，不给全历史。
// name=子分支短标题（为空按 task 截断 30 字，复用 deriveTitle，再空回 DefaultGoal）；
// task=派发给子分支的指令正文（必填，空直接拒绝）；kind 默认 worker。
// 子分支首条消息为 Role user Block{Kind:"dispatch", Text:task}，建后即按 Prompt
// 启动序列起 runLoop（running/taskSeq/WithoutCancel ctx/cancels/turn.started 由
// runLoop 发布）；父跑中亦可派发（不做跨分支 running 检查）。
// 返回子分支快照 + 新 turn 的 taskID。
// 旧签名转调 SpawnWithProvider 空绑定（向后兼容）。
func (e *Engine) Spawn(ctx context.Context, parentID, name, task string, kind session.SessionKind) (session.Branch, string, error) {
	return e.SpawnWithProvider(ctx, parentID, name, task, kind, "", "")
}

// SpawnWithProvider 同 Spawn 并支持显式供应商/模型绑定。
// 子绑定顺序（provider 与 model 各自独立）：显式入参逐字段 > 该 kind 默认 >
// 父分支绑定逐字段继承 > 空（运行时 resolveBinding 仍兜底全局）。
func (e *Engine) SpawnWithProvider(ctx context.Context, parentID, name, task string, kind session.SessionKind, providerID, model string) (session.Branch, string, error) {
	if strings.TrimSpace(task) == "" {
		return session.Branch{}, "", fmt.Errorf("spawn 需要 task 参数")
	}
	providerID = strings.TrimSpace(providerID)
	model = strings.TrimSpace(model)
	e.mu.Lock()
	p, ok := e.branches[parentID]
	if !ok {
		e.mu.Unlock()
		return session.Branch{}, "", fmt.Errorf("父分支 %s 不存在", parentID)
	}
	if err := p.CanSpawn(); err != nil {
		e.mu.Unlock()
		return session.Branch{}, "", err
	}
	running := 0
	for _, cid := range p.Children {
		if c, ok := e.branches[cid]; ok && c.Status == session.StatusRunning {
			running++
		}
	}
	if err := session.CheckRunningLimit(running); err != nil {
		e.mu.Unlock()
		return session.Branch{}, "", err
	}
	if kind == "" {
		kind = session.KindWorker
	}
	if kind != session.KindWorker && kind != session.KindScout && kind != session.KindReviewer {
		e.mu.Unlock()
		return session.Branch{}, "", fmt.Errorf("spawn kind 非法：%q，只允许 worker|scout|reviewer", string(kind))
	}
	goal := strings.TrimSpace(name)
	if goal == "" {
		if t := deriveTitle([]session.Message{{Role: "user", Blocks: []session.Block{{Kind: "text", Text: task}}}}); t != "" {
			goal = t
		} else {
			goal = session.DefaultGoal
		}
	}
	kd := e.kindDefault(kind)
	childProvider := firstNonEmpty(providerID, kd.ProviderID, p.ProviderID)
	childModel := firstNonEmpty(model, kd.Model, p.Model)
	child := &session.Branch{
		ID:         e.nextID(),
		ParentID:   parentID,
		Depth:      p.Depth + 1,
		Kind:       kind,
		Goal:       goal,
		Status:     session.StatusPending,
		ProviderID: childProvider,
		Model:      childModel,
		// 只继承 Workspace（路径约束），不继承消息历史；首条为 dispatch 指令块
		Workspaces: append([]session.Workspace(nil), p.Workspaces...),
		Messages: []session.Message{{
			Role:   "user",
			Blocks: []session.Block{{Kind: "dispatch", Text: task}},
		}},
	}
	if err := child.ValidateDepth(); err != nil {
		e.mu.Unlock()
		return session.Branch{}, "", err
	}
	if kind != session.KindWorker {
		for i := range child.Workspaces {
			child.Workspaces[i].ReadOnly = true
		}
	}
	e.branches[child.ID] = child
	p.Children = append(p.Children, child.ID)
	// 复用 Prompt 启动序列：running/taskSeq/WithoutCancel ctx/cancels。
	child.Status = session.StatusRunning
	taskID := fmt.Sprintf("task_%d", e.taskSeq.Add(1))
	// 生命周期由 Interrupt/cancelDFS 管理：剥离调用方取消，保留 values/deadline
	// （与 Prompt 同口径，UI/父 turn 结束不杀子任务）。
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	e.cancels[child.ID] = cancel
	e.running[child.ID] = true
	e.saveOneLocked(child)
	e.saveOneLocked(p)
	e.bus.Publish(transport.Event{Type: transport.EventBranchCreated, BranchID: child.ID, ParentID: parentID, Payload: goal})
	snap := *child
	e.mu.Unlock()

	slog.Info("spawn 已启动子分支", "parent", parentID, "child", snap.ID, "task", taskID, "goal", goal)
	go e.runLoop(runCtx, snap.ID, taskID)
	return snap, taskID, nil
}

// runSpawnTool 解析 {name?, task required, kind worker|scout|reviewer default worker,
// provider?/model? 可选透传}，调 Engine.SpawnWithProvider 建分支并自动启动，
// 回 {branchID, depth, goal, taskId}。
// 所有拒绝（参数缺失/Depth2/scout 禁 spawn/满员）都回成 toolresult，不炸 loop。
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
	name, _ := args["name"].(string)
	kindStr, _ := args["kind"].(string)
	kind := session.SessionKind(kindStr)
	if kind == "" {
		kind = session.KindWorker
	}
	if kind != session.KindWorker && kind != session.KindScout && kind != session.KindReviewer {
		return tools.Result{Output: fmt.Sprintf("spawn kind 非法：%q，只允许 worker|scout|reviewer", kindStr), IsErr: true}
	}
	providerID, _ := args["provider"].(string)
	if strings.TrimSpace(providerID) == "" {
		// 兼容 HTTP/弹窗口径 providerId：LLM 按弹窗命名传时不静默丢弃。
		providerID, _ = args["providerId"].(string)
	}
	model, _ := args["model"].(string)
	child, taskID, err := e.SpawnWithProvider(ctx, parentID, name, task, kind, providerID, model)
	if err != nil {
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	out, err := json.Marshal(map[string]any{"branchID": child.ID, "depth": child.Depth, "goal": child.Goal, "taskId": taskID})
	if err != nil {
		return tools.Result{Output: fmt.Sprintf("spawn 建分支 %s 成功但编码失败: %v", child.ID, err), IsErr: true}
	}
	return tools.Result{Output: string(out)}
}

// wakeParent 子终态后事件驱动唤醒父：成功/ provider 失败/迭代超限终态才调，
// 取消（Interrupt/归档封存）不调。父不存在/已归档/Depth0/Kind 空则丢弃记日志。
// 父跑中只追加（下次 buildReq 自然消费）；父空闲起新 turn（同 Prompt 启动序列，ctx 用 Background）。
func (e *Engine) wakeParent(childID string, success bool, summaryOrErr string) {
	e.mu.Lock()
	child, ok := e.branches[childID]
	if !ok {
		e.mu.Unlock()
		return
	}
	parentID := child.ParentID
	childGoal := child.Goal
	e.mu.Unlock()
	if parentID == "" {
		return
	}
	e.mu.Lock()
	parent, ok := e.branches[parentID]
	if !ok {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父分支不存在", "child", childID, "parent", parentID)
		return
	}
	if parent.Status == session.StatusArchived {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父已归档", "child", childID, "parent", parentID)
		return
	}
	if parent.Depth == 0 {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父为 Depth0 根筐", "child", childID, "parent", parentID)
		return
	}
	if parent.Kind == "" {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父 Kind 为空", "child", childID, "parent", parentID)
		return
	}
	e.mu.Unlock()

	var wake string
	if success {
		wake = fmt.Sprintf("子任务 %s（%s）已完成：%s", childID, childGoal, truncRunes(summaryOrErr, 2000))
	} else {
		wake = fmt.Sprintf("子任务 %s（%s）已失败：%s", childID, childGoal, truncRunes(summaryOrErr, 2000))
	}
	pl := e.branchLock(parentID)
	if !pl.TryLock() {
		// 父跑中只追加，下次 buildReq 自然消费。
		e.mu.Lock()
		if p, ok := e.branches[parentID]; ok && p.Status != session.StatusArchived {
			p.Messages = append(p.Messages, session.Message{
				Role:   "user",
				Blocks: []session.Block{{Kind: "done", Name: childID, Text: wake}},
			})
			e.saveOneLocked(p)
		}
		e.mu.Unlock()
		slog.Info("wakeParent 父跑中已追加", "child", childID, "parent", parentID)
		return
	}
	defer pl.Unlock()
	e.mu.Lock()
	p2, ok := e.branches[parentID]
	if !ok {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父分支不存在", "child", childID, "parent", parentID)
		return
	}
	if p2.Status == session.StatusArchived {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父已归档", "child", childID, "parent", parentID)
		return
	}
	if p2.Depth == 0 || p2.Kind == "" {
		e.mu.Unlock()
		slog.Warn("wakeParent 丢弃：父 Depth0/Kind空", "child", childID, "parent", parentID)
		return
	}
	if e.running[parentID] {
		p2.Messages = append(p2.Messages, session.Message{
			Role:   "user",
			Blocks: []session.Block{{Kind: "done", Name: childID, Text: wake}},
		})
		e.saveOneLocked(p2)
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
	e.saveOneLocked(p2)
	e.mu.Unlock()
	slog.Info("wakeParent 已唤醒父分支", "child", childID, "parent", parentID, "task", taskID)
	go e.runLoop(runCtx, parentID, taskID)
}
