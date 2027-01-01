package engine

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/textutil"
	"github.com/xcrong/tree/internal/tools"
)

// supertree_tools.go：Super Tree 四类工具补齐的受理点（调度改名/暂停恢复/切模型/
// 跨 Thread 控 SubThread/删除确认 + 观察收件箱/统计/搜索），与 supertree.go 同包拆文件防超行。
// 定稿原则：Super 是人的代理，工具与界面上人能做的操作一一对应；破坏性删除必须
// confirmed=true（先 ask_user 向用户确认），归档可撤销优先。受理口径同 runSuperTool：
// 参数/权限拒绝一律回 IsErr toolresult，不炸 loop；用量统计在 runSuperTool 统一记。

// superIntArg 取可选整数参数：缺失回 (0,false,nil)；数字/数字字符串受理，其余报错。
func superIntArg(args map[string]any, key string) (int, bool, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false, nil
	}
	switch x := v.(type) {
	case float64:
		return int(x), true, nil
	case int:
		return x, true, nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		if err != nil {
			return 0, false, fmt.Errorf("%s must be an integer, got %q", key, x)
		}
		return n, true, nil
	}
	return 0, false, fmt.Errorf("%s must be an integer", key)
}

// superBoolArg 取布尔参数：缺失回 (false,false)；非 bool 回 (false,true) 由调用方响亮拒绝，
// 不把 "true" 字符串等弱模型写法静默当确认（删除确认尤其不能猜）。
func superBoolArg(args map[string]any, key string) (val, present, isBool bool) {
	raw, present := args[key]
	if !present {
		return false, false, false
	}
	val, isBool = raw.(bool)
	return val, true, isBool
}

func (e *Engine) runTreeRenameBranchTool(args map[string]any) tools.Result {
	branchID, err := superStringArg(args, "branchId")
	if err != nil {
		return superErrResult("tree_rename_branch %v (see tree_list)", err)
	}
	title, err := superStringArg(args, "title")
	if err != nil {
		return superErrResult("tree_rename_branch %v", err)
	}
	branchID = strings.TrimSpace(branchID)
	if err := e.RenameBranch(branchID, title); err != nil {
		return superErrResult("tree_rename_branch failed: %v", err)
	}
	b, _ := e.GetBranch(branchID)
	return superJSONResult(map[string]any{"branchId": branchID, "title": b.Title})
}

func (e *Engine) runTreeRenameThreadTool(args map[string]any) tools.Result {
	threadID, err := superStringArg(args, "threadId")
	if err != nil {
		return superErrResult("tree_rename_thread %v (see tree_list)", err)
	}
	title, err := superStringArg(args, "title")
	if err != nil {
		return superErrResult("tree_rename_thread %v", err)
	}
	threadID = strings.TrimSpace(threadID)
	if e.isSuperThread(threadID) {
		return superErrResult("tree_rename_thread: Super Tree's own title is fixed and cannot be renamed")
	}
	if err := e.RenameThread(threadID, title); err != nil {
		return superErrResult("tree_rename_thread failed: %v", err)
	}
	// 回落盘后的真标题（归一/截断后），不回模型原样输入。
	finalTitle := ""
	e.mu.Lock()
	if t, ok := e.threads[threadID]; ok {
		finalTitle = t.Title
	} else if s, ok := e.subThreads[threadID]; ok {
		finalTitle = s.Title
	}
	e.mu.Unlock()
	return superJSONResult(map[string]any{"threadId": threadID, "title": finalTitle})
}

// runTreePauseResumeTool 受理 tree_pause/tree_resume：引擎 PauseThread/ResumeThread
// 本就支持 Thread 与 SubThread（convLocked），此处只做参数与 Super 自身守卫。
// 暂停是协作式的（迭代边界落盘 paused），恢复起新 turn 续跑；状态不符引擎响亮拒绝。
func (e *Engine) runTreePauseResumeTool(name string, args map[string]any) tools.Result {
	threadID, err := superStringArg(args, "threadId")
	if err != nil {
		return superErrResult("%s %v (see tree_list)", name, err)
	}
	threadID = strings.TrimSpace(threadID)
	if e.isSuperThread(threadID) {
		return superErrResult("%s: cannot %s Super Tree itself", name, strings.TrimPrefix(name, "tree_"))
	}
	if name == "tree_pause" {
		err = e.PauseThread(threadID)
	} else {
		err = e.ResumeThread(threadID)
	}
	if err != nil {
		return superErrResult("%s failed: %v", name, err)
	}
	status := ""
	e.mu.Lock()
	if t, ok := e.threads[threadID]; ok {
		status = string(t.Status)
	} else if s, ok := e.subThreads[threadID]; ok {
		status = string(s.Status)
	}
	e.mu.Unlock()
	note := "Pause requested; it takes effect at the target's next iteration boundary (status becomes paused), the current step is not cut off."
	if name == "tree_resume" {
		note = "Resumed; a new turn is running from the persisted history."
	}
	return superJSONResult(map[string]any{"threadId": threadID, "status": status, "note": note})
}

// runTreeSetModelTool 受理 tree_set_model：切顶层 Thread（含 Super 自身）的
// provider/model/思考强度，口径同底栏切换（transport setThreadProvider）：
// provider 空而 model 非空拒绝、强度走 ValidateEffort 白名单、SubThread 拒绝
// （其模型在设置 SubThreads 配）。provider 存在性在 engine 侧无供应商目录可查，
// 以 resolver 可构建为准（与 resolveBinding 同源：构建不出即绑定不可用，响亮拒绝
// 不落盘）；model 保持自由填（候选仅提示，不做白名单）。thinkingEffort 未传=不动
// 存量，传空串=清除回自动。目标跑中切换只影响下一 turn（本 turn 请求已构建）。
func (e *Engine) runTreeSetModelTool(args map[string]any) tools.Result {
	threadID, err := superStringArg(args, "threadId")
	if err != nil {
		return superErrResult("tree_set_model %v (see tree_list)", err)
	}
	providerID, err := tools.StringArg(args, "providerId", false)
	if err != nil {
		return superErrResult("tree_set_model %v", err)
	}
	model, err := tools.StringArg(args, "model", false)
	if err != nil {
		return superErrResult("tree_set_model %v", err)
	}
	threadID = strings.TrimSpace(threadID)
	providerID = strings.TrimSpace(providerID)
	model = strings.TrimSpace(model)
	if providerID == "" && model != "" {
		return superErrResult("tree_set_model: model must be empty when providerId is empty")
	}
	var effort *string
	if raw, present := args["thinkingEffort"]; present && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return superErrResult("tree_set_model: thinkingEffort must be a string")
		}
		effort = &s
	}
	e.mu.Lock()
	_, isThread := e.threads[threadID]
	_, isSub := e.subThreads[threadID]
	e.mu.Unlock()
	if isSub {
		return superErrResult("tree_set_model: SubThread models are configured in Settings (SubThreads), not per SubThread; switch its parent Thread instead")
	}
	if !isThread {
		return superErrResult("tree_set_model: Thread %s not found; use tree_list", threadID)
	}
	if providerID != "" {
		// 校验在落盘之前：resolver 构建不出（供应商不存在/配置坏）整单拒绝，
		// 不把 Thread 绑到一个跑不起来的 provider 上。构建结果进既有缓存，无副作用。
		if _, perr := e.providerFor(providerID, model); perr != nil {
			return superErrResult("tree_set_model: provider %q is not usable: %v", providerID, perr)
		}
	}
	if err := e.SetThreadProviderWithEffort(threadID, providerID, model, effort); err != nil {
		return superErrResult("tree_set_model failed: %v", err)
	}
	out := map[string]any{"threadId": threadID, "providerId": providerID, "model": model}
	e.mu.Lock()
	if t, ok := e.threads[threadID]; ok {
		out["thinkingEffort"] = t.ThinkingEffort
	}
	e.mu.Unlock()
	out["note"] = "Binding updated; a running turn keeps its current model, the next turn uses the new binding."
	return superJSONResult(out)
}

// runTreeSubSteerTool / runTreeSubInterruptTool 受理 tree_sub_steer/tree_sub_interrupt：
// 复用 subcontrol 内核，放宽 ownChild 到任意 SubThread（Super 是人的代理，界面上人能
// 控任意子单）；终态转向拒绝、终态回报入父 WakeQueue 等语义与 sub_* 一致。
func (e *Engine) runTreeSubSteerTool(ctx context.Context, callerID string, args map[string]any) tools.Result {
	childID, err := superStringArg(args, "subthreadId")
	if err != nil {
		return superErrResult("tree_sub_steer %v (see tree_list)", err)
	}
	message, err := superStringArg(args, "message")
	if err != nil {
		return superErrResult("tree_sub_steer %v", err)
	}
	return e.steerSubThreadTool(ctx, callerID, strings.TrimSpace(childID), strings.TrimSpace(message), true)
}

func (e *Engine) runTreeSubInterruptTool(callerID string, args map[string]any) tools.Result {
	childID, err := superStringArg(args, "subthreadId")
	if err != nil {
		return superErrResult("tree_sub_interrupt %v (see tree_list)", err)
	}
	return e.interruptSubThreadTool(callerID, strings.TrimSpace(childID), true)
}

// superDeleteConfirmed 校验删除确认：confirmed 必须为布尔 true 才放行。
// 未传/非 bool/false 一律响亮拒绝并指路 ask_user——删除不可撤销，确认不能猜、
// 不能由模型自问自答，须先经 ask_user 拿到用户明确同意再带 confirmed=true 重调。
func superDeleteConfirmed(name string, args map[string]any) tools.Result {
	confirmed, present, isBool := superBoolArg(args, "confirmed")
	if present && isBool && confirmed {
		return tools.Result{}
	}
	return superErrResult("%s refused: deletion is irreversible and requires confirmed=true, which you may only pass after asking the user via ask_user and getting explicit confirmation for this exact target; if archiving (reversible) suffices, use tree_archive instead", name)
}

// runTreeDeleteThreadTool 受理 tree_delete_thread：顶层 Thread 级联删其 SubThread，
// 单个 SubThread 只删自身（界面上人能删两者，同口径）；Super 自身不可删；
// 跑中拒绝沿用引擎 DeleteThread/DeleteSubThread 口径（TryLock + running 双查）。
func (e *Engine) runTreeDeleteThreadTool(args map[string]any) tools.Result {
	threadID, err := superStringArg(args, "threadId")
	if err != nil {
		return superErrResult("tree_delete_thread %v (see tree_list)", err)
	}
	if res := superDeleteConfirmed("tree_delete_thread", args); res.IsErr {
		return res
	}
	threadID = strings.TrimSpace(threadID)
	if e.isSuperThread(threadID) {
		return superErrResult("tree_delete_thread: Super Tree itself cannot be deleted")
	}
	e.mu.Lock()
	title := ""
	_, isThread := e.threads[threadID]
	s, isSub := e.subThreads[threadID]
	if isThread {
		title = e.threads[threadID].Title
	} else if isSub {
		title = s.Title
	}
	e.mu.Unlock()
	if !isThread && !isSub {
		return superErrResult("tree_delete_thread: Thread %s not found; use tree_list", threadID)
	}
	if isThread {
		err = e.DeleteThread(threadID)
	} else {
		err = e.DeleteSubThread(threadID)
	}
	if err != nil {
		return superErrResult("tree_delete_thread failed: %v", err)
	}
	return superJSONResult(map[string]any{
		"threadId": threadID, "title": title, "deleted": true,
		"note": "Deleted permanently (a top-level Thread's SubThreads are deleted with it).",
	})
}

// runTreeDeleteBranchTool 受理 tree_delete_branch：级联删 Branch 与其下整棵子树，
// 跑中拒绝沿用引擎 DeleteBranch 口径；Super 不在任何 Branch 子树内，天然不受波及。
func (e *Engine) runTreeDeleteBranchTool(args map[string]any) tools.Result {
	branchID, err := superStringArg(args, "branchId")
	if err != nil {
		return superErrResult("tree_delete_branch %v (see tree_list)", err)
	}
	if res := superDeleteConfirmed("tree_delete_branch", args); res.IsErr {
		return res
	}
	branchID = strings.TrimSpace(branchID)
	b, ok := e.GetBranch(branchID)
	if !ok {
		return superErrResult("tree_delete_branch: Branch %s not found; use tree_list", branchID)
	}
	if err := e.DeleteBranch(branchID); err != nil {
		return superErrResult("tree_delete_branch failed: %v", err)
	}
	return superJSONResult(map[string]any{
		"branchId": branchID, "title": b.Title, "deleted": true,
		"note": "Branch and all its Threads/SubThreads deleted permanently.",
	})
}

// treeInboxMax 是 tree_inbox 单次回条数上限（needsUser 优先序已由 ListInbox 定好，
// 截断只砍尾部未读项；total/truncated 明示）。
const treeInboxMax = 50

// runTreeInboxTool 受理 tree_inbox：ListInbox 结果（等你决策优先、其后未读终态
// 按 DoneAt 倒序），排除 Super 自身（总管自己的未读/待答不进自己的收件箱）与
// Super 派发出去的 Thread（ListInbox 已整体排除它们：那些回执走 done 块）。
func (e *Engine) runTreeInboxTool() tools.Result {
	items := e.ListInbox()
	out := make([]map[string]any, 0, len(items))
	for _, t := range items {
		if t.IsSuper() {
			continue
		}
		item := map[string]any{
			"threadId": t.ID, "branchId": t.BranchID, "title": t.Title,
			"kind": string(t.Kind), "status": string(t.Status),
			"needsUser": t.NeedsUser(), "unread": t.Unread,
		}
		if !t.DoneAt.IsZero() {
			item["doneAt"] = t.DoneAt.UTC().Format(time.RFC3339)
		}
		if t.PendingAsk != nil {
			item["pendingQuestion"] = textutil.TruncRunes(t.PendingAsk.Question, 300)
		}
		out = append(out, item)
	}
	total := len(out)
	truncated := false
	if len(out) > treeInboxMax {
		out = out[:treeInboxMax]
		truncated = true
	}
	return superJSONResult(map[string]any{
		"inbox": out, "total": total, "truncated": truncated,
		"note": "needsUser items wait on a user decision (answer via the UI or ask the user); unread items are finished results the user has not seen yet.",
	})
}

// treeStatsTopN 是 tree_stats 的 Top 工具/Top 模型条数上限（摘要口径，不回全量聚合）。
const treeStatsTopN = 10

// runTreeStatsTool 受理 tree_stats：ToolUsageReport 摘要（总调用/总错误/错误率 +
// Top 工具 + Top 模型，有界截断）。days 缺省 7，clamp 1..90（与统计查询硬上限同源）。
func (e *Engine) runTreeStatsTool(args map[string]any) tools.Result {
	days, present, err := superIntArg(args, "days")
	if err != nil {
		return superErrResult("tree_stats %v", err)
	}
	if !present {
		days = 7
	}
	if days < 1 {
		days = 1
	}
	if days > domain.StatsQueryMaxDays {
		days = domain.StatsQueryMaxDays
	}
	report, err := e.ToolUsageReport(days)
	if err != nil {
		return superErrResult("tree_stats failed: %v", err)
	}
	totalCalls, totalErrs := 0, 0
	for _, agg := range report.Tools {
		totalCalls += agg.Calls
		totalErrs += agg.Errs
	}
	errRate := 0.0
	if totalCalls > 0 {
		errRate = math.Round(float64(totalErrs)/float64(totalCalls)*10000) / 10000
	}
	toolsAgg := append([]domain.ToolUseAgg(nil), report.Tools...)
	sort.Slice(toolsAgg, func(i, j int) bool {
		if toolsAgg[i].Calls != toolsAgg[j].Calls {
			return toolsAgg[i].Calls > toolsAgg[j].Calls
		}
		return toolsAgg[i].Tool < toolsAgg[j].Tool
	})
	topTools := make([]map[string]any, 0, treeStatsTopN)
	for _, agg := range toolsAgg {
		if len(topTools) >= treeStatsTopN {
			break
		}
		topTools = append(topTools, map[string]any{
			"tool": agg.Tool, "calls": agg.Calls, "errs": agg.Errs, "durP90Ms": agg.DurP90Ms,
		})
	}
	modelsAgg := append([]domain.ToolUseModelAgg(nil), report.Models...)
	sort.Slice(modelsAgg, func(i, j int) bool {
		if modelsAgg[i].Calls != modelsAgg[j].Calls {
			return modelsAgg[i].Calls > modelsAgg[j].Calls
		}
		return modelsAgg[i].Model < modelsAgg[j].Model
	})
	topModels := make([]map[string]any, 0, treeStatsTopN)
	for _, agg := range modelsAgg {
		if len(topModels) >= treeStatsTopN {
			break
		}
		topModels = append(topModels, map[string]any{
			"model": agg.Model, "calls": agg.Calls, "errs": agg.Errs,
		})
	}
	return superJSONResult(map[string]any{
		"days": days, "from": report.From,
		"totalCalls": totalCalls, "totalErrs": totalErrs, "errorRate": errRate,
		"topTools": topTools, "topModels": topModels,
		"toolCount": len(report.Tools), "modelCount": len(report.Models),
	})
}

// tree_search 有界口径：最多扫最近 treeSearchMaxThreads 个 Thread/SubThread，
// 每会话消息只扫尾部 treeSearchTailMsgs 条，命中片段截 treeSearchSnippetRunes。
const (
	treeSearchMaxThreads   = 200
	treeSearchTailMsgs     = 200
	treeSearchSnippetRunes = 200
	treeSearchDefaultLimit = 20
	treeSearchMaxLimit     = 50
)

// searchSnippet 在 text 里找 query（大小写不敏感子串），命中回以命中点为中心的片段。
func searchSnippet(text, queryLower string) (string, bool) {
	idx := strings.Index(strings.ToLower(text), queryLower)
	if idx < 0 {
		return "", false
	}
	runes := []rune(text)
	// 字节下标转 rune 下标（命中点之前）。
	hit := len([]rune(text[:idx]))
	start := hit - treeSearchSnippetRunes/3
	if start < 0 {
		start = 0
	}
	end := start + treeSearchSnippetRunes
	if end > len(runes) {
		end = len(runes)
	}
	snippet := strings.Join(strings.Fields(string(runes[start:end])), " ")
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(runes) {
		snippet += "…"
	}
	return snippet, true
}

// runTreeSearchTool 受理 tree_search：搜 Thread/SubThread 标题 + Summary + 最新
// recap + 消息文本（子串、大小写不敏感），每会话至多一条命中（字段优先级
// title > summary > recap > message），limit clamp 1..50。
//
// 内存口径（选不爆内存方案）：标题/状态恒在内存；Summary/recap 在 thread_big，
// 只对入选扫描的会话 ensureBig（与 tree_list 补 Summary 同口径）；消息只搜
// 已载入内存的会话（msgsLoaded），未载入的不为搜索全量 ensure——长寿实例上
// 数百会话全量载入会把懒载入省下的内存一次吃光。结果 note 明示此口径，
// scannedThreads/messagesSearchedThreads 报实际扫描面，找未载入会话靠标题/
// Summary 命中后 tree_read 直查（tree_read 会按需载入）。
func (e *Engine) runTreeSearchTool(args map[string]any) tools.Result {
	query, err := superStringArg(args, "query")
	if err != nil {
		return superErrResult("tree_search %v", err)
	}
	query = strings.TrimSpace(query)
	limit, present, err := superIntArg(args, "limit")
	if err != nil {
		return superErrResult("tree_search %v", err)
	}
	if !present {
		limit = treeSearchDefaultLimit
	}
	if limit < 1 {
		limit = 1
	}
	if limit > treeSearchMaxLimit {
		limit = treeSearchMaxLimit
	}
	queryLower := strings.ToLower(query)

	e.mu.Lock()
	defer e.mu.Unlock()
	type candidate struct {
		id, branchID, parentID, title, kind, status string
	}
	cands := make([]candidate, 0, len(e.threads)+len(e.subThreads))
	for _, t := range e.threads {
		cands = append(cands, candidate{t.ID, t.BranchID, "", t.Title, string(t.Kind), string(t.Status)})
	}
	for _, s := range e.subThreads {
		cands = append(cands, candidate{s.ID, s.BranchID, s.ParentThreadID, s.Title, string(s.Kind), string(s.Status)})
	}
	// 最新在前截断扫描面：总管找的多半是近况；totalThreads/scannedThreads 明示。
	sort.Slice(cands, func(i, j int) bool { return domain.CompareThreadID(cands[i].id, cands[j].id) > 0 })
	total := len(cands)
	if len(cands) > treeSearchMaxThreads {
		cands = cands[:treeSearchMaxThreads]
	}
	hits := make([]map[string]any, 0, limit)
	messagesSearched := 0
	for _, c := range cands {
		if len(hits) >= limit {
			break
		}
		field, snippet := "", ""
		if s, ok := searchSnippet(c.title, queryLower); ok {
			field, snippet = "title", s
		} else {
			// Summary/recap 需 big；载入失败只跳过这两字段，标题/消息口径不受影响。
			summary, recap := "", ""
			if e.ensureBigLocked(c.id) {
				if t, ok := e.threads[c.id]; ok {
					summary, recap = t.Summary, latestRecap(t.Recaps)
				} else if s, ok := e.subThreads[c.id]; ok {
					summary, recap = s.Summary, latestRecap(s.Recaps)
				}
			}
			if s, ok := searchSnippet(summary, queryLower); ok {
				field, snippet = "summary", s
			} else if s, ok := searchSnippet(recap, queryLower); ok {
				field, snippet = "recap", s
			} else if e.msgsLoaded[c.id] {
				messagesSearched++
				var msgs []domain.Message
				if t, ok := e.threads[c.id]; ok {
					msgs = t.Messages
				} else if s, ok := e.subThreads[c.id]; ok {
					msgs = s.Messages
				}
				if len(msgs) > treeSearchTailMsgs {
					msgs = msgs[len(msgs)-treeSearchTailMsgs:]
				}
				// 新→旧找最近一条命中消息。
				for i := len(msgs) - 1; i >= 0 && field == ""; i-- {
					for _, b := range msgs[i].Blocks {
						if b.Kind != "text" && b.Kind != "done" && b.Kind != "toolresult" {
							continue
						}
						if s, ok := searchSnippet(b.Text, queryLower); ok {
							field, snippet = "message", s
							break
						}
					}
				}
			}
		}
		if field == "" {
			continue
		}
		hits = append(hits, map[string]any{
			"threadId": c.id, "branchId": c.branchID, "parentId": c.parentID,
			"title": c.title, "kind": c.kind, "status": c.status,
			"field": field, "snippet": snippet,
		})
	}
	return superJSONResult(map[string]any{
		"query": query, "hits": hits, "limit": limit,
		"totalThreads": total, "scannedThreads": len(cands),
		"messagesSearchedThreads": messagesSearched,
		"note":                    "Searched title/summary/latest recap of the most recent threads, plus message text only for threads already loaded in memory (unloaded threads are not force-loaded for search); use tree_read on a hit to load and inspect it.",
	})
}
