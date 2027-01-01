package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/textutil"
	"github.com/xcrong/tree/internal/tools"
)

// supertree.go：Super Tree 单例的确保、工具门控与 tree_* 调度工具受理。
// Super 是单例特殊顶层 Thread（Kind=super、BranchID 空、无 Workspace），只调度不执行：
// 工具面由 domain 能力表 allowlist 锁死（下发面 loop_req、执行点本文件 superToolGate
// 双向复核、codemode 内一律拒绝）。记忆/日历/通知在 supertree_store.go。

// SetSuperProviderSeed 注入新建 Thread 的缺省绑定种子：master 优先、master 空回落
// 全局当前选择（与 transport 建 Thread 的缺省绑定同口径），serve 装配时经
// providerctl.GetDefaults 接入；未注入/回空 Provider 时新建 Thread 空绑定（底栏可绑）。
func (e *Engine) SetSuperProviderSeed(fn func() ProviderRef) {
	e.superSeedMu.Lock()
	defer e.superSeedMu.Unlock()
	e.superSeed = fn
}

// superSeedRef 取当前缺省绑定种子（未注入回空引用）。
func (e *Engine) superSeedRef() ProviderRef {
	e.superSeedMu.RLock()
	fn := e.superSeed
	e.superSeedMu.RUnlock()
	if fn == nil {
		return ProviderRef{}
	}
	ref := fn()
	ref.Provider = strings.TrimSpace(ref.Provider)
	ref.Model = strings.TrimSpace(ref.Model)
	if ref.Provider == "" {
		return ProviderRef{}
	}
	return ref
}

// superThreadIDLocked 找已存在的 Super 单例 ID（调用方须持 e.mu）；无回空。
// 万一盘上有多个 kind=super（手工改库），取 ID 最小者为正主，其余只 warn 不删。
func (e *Engine) superThreadIDLocked() string {
	best := ""
	for id, t := range e.threads {
		if t.IsSuper() && (best == "" || domain.CompareThreadID(id, best) < 0) {
			best = id
		}
	}
	return best
}

// superThreadID 是 superThreadIDLocked 的自带加锁版本（通知/日历投递用，不创建）。
func (e *Engine) superThreadID() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.superThreadIDLocked()
}

// EnsureSuperThread 幂等确保 Super Tree 单例存在并回其快照：
// 已有 kind=super 的 Thread 则复用（顺手归一 BranchID/Workspaces/空标题/归档态），
// 没有则按缺省绑定种子新建（无种子空绑定，底栏可绑）。serve 在 LoadThreads 后调用，
// GET /api/super 每次也走这里（自愈）。确保后启动日历 ticker 并补投 overdue 条目。
func (e *Engine) EnsureSuperThread() (domain.Thread, error) {
	e.mu.Lock()
	if id := e.superThreadIDLocked(); id != "" {
		t := e.threads[id]
		changed := false
		if t.BranchID != "" {
			t.BranchID = ""
			changed = true
		}
		if t.Workspaces != nil {
			t.Workspaces = nil
			changed = true
		}
		if strings.TrimSpace(t.Title) == "" {
			t.Title = domain.SuperThreadTitle
			changed = true
		}
		if t.Status == domain.StatusArchived {
			// Super 不可归档（守卫在 ArchiveThread）；盘上若已归档只可能是旧数据/手工改库，解封回 pending。
			t.Status = domain.StatusPending
			t.PreArchiveStatus = ""
			t.ArchiveID = ""
			changed = true
		}
		if changed {
			e.saveThreadLocked(t)
		}
		snap := *t
		snap.MessageCount = e.messageCountLocked(id)
		e.mu.Unlock()
		e.startSuperCalendar()
		return snap, nil
	}
	seed := e.superSeedRef()
	t := &domain.Thread{
		ID:             e.nextThreadID(),
		Kind:           domain.KindSuper,
		Title:          domain.SuperThreadTitle,
		Status:         domain.StatusPending,
		ProviderID:     seed.Provider,
		Model:          seed.Model,
		ThinkingEffort: seed.ThinkingEffort,
	}
	e.threads[t.ID] = t
	e.registerNewConvLocked(t.ID)
	base, rev := e.bumpRevLocked(t.ID)
	e.saveThreadLocked(t)
	snap := *t
	e.mu.Unlock()
	slog.Info("Super Tree 单例已创建", "thread", t.ID, "providerBound", seed.Provider != "")
	e.bus.Publish(events.Event{Type: events.EventThreadCreated, ThreadID: t.ID, Payload: t.Title, Rev: rev, BaseRev: base})
	e.startSuperCalendar()
	return snap, nil
}

// superToolGate 是执行点双向复核（runTools / codDispatch / execWithRepoLock 共用）：
// Super 调 allowlist 外工具拒绝；非 Super 调专属工具（tree_*/memory_*/calendar_*）拒绝。
// 回空串=放行，否则回拒绝文案（模型面英文，与既有工具错误同风格）。
func (e *Engine) superToolGate(threadID, name string) string {
	e.mu.Lock()
	isSuper := false
	if t, ok := e.threads[threadID]; ok {
		isSuper = t.IsSuper()
	}
	e.mu.Unlock()
	if isSuper {
		if !domain.Capability(true, domain.KindSuper).AllowsTool(name) {
			return fmt.Sprintf("Super Tree may only call its scheduling tools (tree_*/memory_*/calendar_*/ask_user); %s is an execution tool and is not available — dispatch a Thread to do that work instead", name)
		}
		return ""
	}
	if domain.IsSuperOnlyTool(name) {
		return fmt.Sprintf("tool %s is reserved for Super Tree and cannot be called from this Thread", name)
	}
	return ""
}

// isSuperThread 判 threadID 是否为 Super 单例（btw/守卫等单点判定）。
func (e *Engine) isSuperThread(threadID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.threads[threadID]
	return ok && t.IsSuper()
}

// runSuperTool 是专属工具的统一受理点（仿 runSubControlTool）：参数/权限拒绝一律回
// IsErr toolresult，不炸 loop；用量统计口径与 sub_* 一致。调用方已过 superToolGate，
// 这里再按调用方身份复核一次（直调路径也不漏）。
func (e *Engine) runSuperTool(ctx context.Context, callerID, name, argsJSON string) (res tools.Result) {
	start := time.Now()
	origin, parent := toolCallOriginFromCtx(ctx)
	defer func() {
		status, errKind, msg := toolResultStatus(name, res, nil)
		e.recordToolUse(domain.ToolUse{
			Ts: start.UnixMilli(), DurMs: time.Since(start).Milliseconds(),
			Tool: name, Thread: callerID, Origin: origin, Parent: parent, CallID: toolCallIDFromCtx(ctx),
			Status: status, ErrKind: errKind, ErrMsg: sanitizeToolErrMsg(msg),
			ArgsBytes: len(argsJSON), OutBytes: len(res.Output), ExitCode: -1, Desc: tools.CallDescription(argsJSON),
		})
	}()
	if !e.isSuperThread(callerID) {
		return tools.Result{Output: fmt.Sprintf("tool %s is reserved for Super Tree and cannot be called from this Thread", name), IsErr: true}
	}
	args, perr := tools.ParseArgsMap(argsJSON)
	tools.NormalizeArgs(name, args)
	if perr != nil {
		return tools.Result{Output: fmt.Sprintf("Tool args are not JSON: %v", perr), IsErr: true}
	}
	switch name {
	case "tree_list":
		return e.runTreeListTool()
	case "tree_create_branch":
		return e.runTreeCreateBranchTool(ctx, args)
	case "tree_create_thread":
		return e.runTreeCreateThreadTool(ctx, callerID, args)
	case "tree_send":
		return e.runTreeSendTool(ctx, args)
	case "tree_read":
		return e.runTreeReadTool(args)
	case "tree_interrupt":
		return e.runTreeInterruptTool(args)
	case "tree_archive":
		return e.runTreeArchiveTool(args)
	case "tree_rename_branch":
		return e.runTreeRenameBranchTool(args)
	case "tree_rename_thread":
		return e.runTreeRenameThreadTool(args)
	case "tree_pause", "tree_resume":
		return e.runTreePauseResumeTool(name, args)
	case "tree_set_model":
		return e.runTreeSetModelTool(args)
	case "tree_sub_steer":
		return e.runTreeSubSteerTool(ctx, callerID, args)
	case "tree_sub_interrupt":
		return e.runTreeSubInterruptTool(callerID, args)
	case "tree_delete_thread":
		return e.runTreeDeleteThreadTool(args)
	case "tree_delete_branch":
		return e.runTreeDeleteBranchTool(args)
	case "tree_inbox":
		return e.runTreeInboxTool()
	case "tree_stats":
		return e.runTreeStatsTool(args)
	case "tree_search":
		return e.runTreeSearchTool(args)
	case "memory_save":
		return e.runMemorySaveTool(args)
	case "memory_search":
		return e.runMemorySearchTool(args)
	case "memory_forget":
		return e.runMemoryForgetTool(args)
	case "calendar_add":
		return e.runCalendarAddTool(args)
	case "calendar_list":
		return e.runCalendarListTool()
	case "calendar_cancel":
		return e.runCalendarCancelTool(args)
	}
	return tools.Result{Output: fmt.Sprintf("unknown tool %s", name), IsErr: true}
}

func superJSONResult(v any) tools.Result {
	out, err := json.Marshal(v)
	if err != nil {
		return tools.Result{Output: fmt.Sprintf("encoding failed: %v", err), IsErr: true}
	}
	return tools.Result{Output: string(out)}
}

func superErrResult(format string, a ...any) tools.Result {
	return tools.Result{Output: fmt.Sprintf(format, a...), IsErr: true}
}

// superStringArg 取必填字符串参数（去空白后非空），缺失/类型错回清晰英文错。
func superStringArg(args map[string]any, key string) (string, error) {
	v, err := tools.StringArg(args, key, true)
	if err != nil || strings.TrimSpace(v) == "" {
		return "", fmt.Errorf("requires a non-empty %s param", key)
	}
	return v, nil
}

// latestRecap 取 Recaps 里下标最大的一条（无回空）。
func latestRecap(recaps map[int]string) string {
	best := -1
	for idx := range recaps {
		if idx > best {
			best = idx
		}
	}
	if best < 0 {
		return ""
	}
	return recaps[best]
}

// runTreeListTool 列出全盘未归档的 Branch 与 Thread/SubThread：完整、不设条数上限、
// 不截断——总管靠它枚举全部在办工作，任何截断都会把「全盘」变成误导（旧版 100 条上限
// 且混着归档会话，既数不全也数不准）。已归档的会话与已归档的 Branch（连同其下会话）都不进本列表
// （归档＝收起，退出全盘）；要找归档的走 tree_search，其扫描面覆盖归档会话。行字段与旧版一致。
func (e *Engine) runTreeListTool() tools.Result {
	e.mu.Lock()
	defer e.mu.Unlock()
	branchThreadCount := map[string]int{}
	for _, t := range e.threads {
		// threadCount 与列表同口径：只数未归档的顶层 Thread。
		if t.BranchID != "" && t.Status != domain.StatusArchived {
			branchThreadCount[t.BranchID]++
		}
	}
	branches := make([]map[string]any, 0, len(e.branches))
	branchIDs := make([]string, 0, len(e.branches))
	for id := range e.branches {
		branchIDs = append(branchIDs, id)
	}
	sort.Slice(branchIDs, func(i, j int) bool { return domain.CompareBranchID(branchIDs[i], branchIDs[j]) < 0 })
	for _, id := range branchIDs {
		b := e.branches[id]
		if b.Archived {
			continue
		}
		path := ""
		if len(b.Workspaces) == 1 {
			path = b.Workspaces[0].Path
		}
		branches = append(branches, map[string]any{
			"id": b.ID, "title": b.Title, "path": path, "threadCount": branchThreadCount[b.ID],
		})
	}
	// 已归档 Branch 下的会话随 Branch 一并退出全盘（即使有意外的未归档残留行也不露出）。
	archivedBranch := func(bid string) bool {
		if bid == "" {
			return false
		}
		if b, ok := e.branches[bid]; ok && b.Archived {
			return true
		}
		return false
	}
	type row struct {
		id   string
		item map[string]any
	}
	rows := make([]row, 0, len(e.threads)+len(e.subThreads))
	for _, t := range e.threads {
		if t.Status == domain.StatusArchived || archivedBranch(t.BranchID) {
			continue
		}
		rows = append(rows, row{t.ID, map[string]any{
			"id": t.ID, "branchId": t.BranchID, "parentId": "", "title": t.Title,
			"kind": string(t.Kind), "status": string(t.Status),
			"needsUser": t.NeedsUser(), "unread": t.Unread,
			"recap": textutil.TruncRunes(latestRecap(t.Recaps), 200),
		}})
	}
	for _, s := range e.subThreads {
		if s.Status == domain.StatusArchived || archivedBranch(s.BranchID) {
			continue
		}
		rows = append(rows, row{s.ID, map[string]any{
			"id": s.ID, "branchId": s.BranchID, "parentId": s.ParentThreadID, "title": s.Title,
			"kind": string(s.Kind), "status": string(s.Status),
			"needsUser": false, "unread": false,
			"recap": textutil.TruncRunes(latestRecap(s.Recaps), 200),
		}})
	}
	// 最新在前定序（只定序不截断）：总管关心的是近况；Summary 在 thread_big，recap 空的行补载。
	sort.Slice(rows, func(i, j int) bool { return domain.CompareThreadID(rows[i].id, rows[j].id) > 0 })
	items := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		if r.item["recap"] == "" {
			if e.ensureBigLocked(r.id) {
				summary := ""
				if t, ok := e.threads[r.id]; ok {
					summary = t.Summary
				} else if s, ok := e.subThreads[r.id]; ok {
					summary = s.Summary
				}
				r.item["recap"] = textutil.TruncRunes(strings.TrimSpace(summary), 200)
			}
		}
		items = append(items, r.item)
	}
	return superJSONResult(map[string]any{
		"branches": branches, "threads": items, "totalThreads": len(items),
	})
}

func (e *Engine) runTreeCreateBranchTool(ctx context.Context, args map[string]any) tools.Result {
	title, err := superStringArg(args, "title")
	if err != nil {
		return superErrResult("tree_create_branch %v", err)
	}
	path, err := tools.StringArg(args, "path", false)
	if err != nil {
		return superErrResult("tree_create_branch %v", err)
	}
	var ws []domain.Workspace
	if strings.TrimSpace(path) != "" {
		ws = []domain.Workspace{{Path: strings.TrimSpace(path)}}
	}
	b, err := e.CreateBranch(ctx, strings.TrimSpace(title), ws)
	if err != nil {
		return superErrResult("tree_create_branch failed: %v", err)
	}
	boundPath := ""
	if len(b.Workspaces) == 1 {
		boundPath = b.Workspaces[0].Path
	}
	return superJSONResult(map[string]any{"branchId": b.ID, "title": b.Title, "path": boundPath})
}

func (e *Engine) runTreeCreateThreadTool(ctx context.Context, callerID string, args map[string]any) tools.Result {
	branchID, err := superStringArg(args, "branchId")
	if err != nil {
		return superErrResult("tree_create_thread %v (see tree_list)", err)
	}
	task, err := superStringArg(args, "task")
	if err != nil {
		return superErrResult("tree_create_thread %v: state goal, scope and acceptance criteria", err)
	}
	title, _ := tools.StringArg(args, "title", false)
	title = strings.TrimSpace(title)
	if title == "" {
		title = textutil.TruncRunes(strings.TrimSpace(task), 30)
	}
	branchID = strings.TrimSpace(branchID)
	br, ok := e.GetBranch(branchID)
	if !ok {
		return superErrResult("tree_create_thread: Branch %s not found; use tree_list to see Branches", branchID)
	}
	if len(br.Workspaces) > 1 {
		return superErrResult("tree_create_thread: Branch %s binds multiple folders, cannot dispatch", branchID)
	}
	var ws []domain.Workspace
	if len(br.Workspaces) == 1 {
		ws = domain.CloneWorkspaces(br.Workspaces)
	} else {
		tmp, terr := domain.EnsureTempWorkspace()
		if terr != nil {
			return superErrResult("tree_create_thread: temporary workspace unavailable: %v", terr)
		}
		ws = []domain.Workspace{tmp}
	}
	seed := e.superSeedRef()
	fresh, err := e.CreateBranchThread(branchID, title, ws, seed.Provider, seed.Model, seed.ThinkingEffort)
	if err != nil {
		return superErrResult("tree_create_thread failed: %v", err)
	}
	// 记派发关联（须在 SteerBlocks 起火前写）：派发 Thread 终态成功时据此回传完成通知。
	e.mu.Lock()
	if t, ok := e.threads[fresh.ID]; ok {
		t.DispatchedBySuper = callerID
		e.saveThreadLocked(t)
	}
	e.mu.Unlock()
	taskID, err := e.SteerBlocks(ctx, fresh.ID, []BlockInput{{Kind: "text", Text: "[Dispatched by Super Tree]\n" + strings.TrimSpace(task)}})
	if err != nil {
		return superErrResult("tree_create_thread: Thread %s created but starting it failed: %v", fresh.ID, err)
	}
	return superJSONResult(map[string]any{
		"threadId": fresh.ID, "branchId": branchID, "title": fresh.Title, "taskId": taskID,
		"providerBound": seed.Provider != "",
		"note":          "Thread started asynchronously; do not poll — it is pushed back to you as a done block when it finishes (succeeded, failed or needs-user), and you can check progress with tree_read.",
	})
}

func (e *Engine) runTreeSendTool(ctx context.Context, args map[string]any) tools.Result {
	threadID, err := superStringArg(args, "threadId")
	if err != nil {
		return superErrResult("tree_send %v (see tree_list)", err)
	}
	message, err := superStringArg(args, "message")
	if err != nil {
		return superErrResult("tree_send %v", err)
	}
	threadID = strings.TrimSpace(threadID)
	if e.isSuperThread(threadID) {
		return superErrResult("tree_send: cannot send to Super Tree itself")
	}
	if !e.ThreadExists(threadID) {
		return superErrResult("tree_send: Thread %s not found; use tree_list", threadID)
	}
	taskID, err := e.SteerBlocks(ctx, threadID, []BlockInput{{Kind: "text", Text: "[Message from Super Tree] " + strings.TrimSpace(message)}})
	if err != nil {
		return superErrResult("tree_send failed: %v", err)
	}
	return superJSONResult(map[string]any{
		"threadId": threadID, "taskId": taskID, "queued": taskID == "",
		"note": "Queued messages take effect at the target's next iteration boundary; idle targets start a new turn immediately.",
	})
}

// treeReadTailMsgs / treeReadMsgRunes 是 tree_read 尾部摘要的有界口径：只摘要不全文。
const (
	treeReadTailMsgs = 6
	treeReadMsgRunes = 300
)

// messageExcerpt 把一条消息压成一行摘要：text 原文、toolcall 点名、toolresult 摘录、done 首行。
func messageExcerpt(m domain.Message) string {
	parts := make([]string, 0, len(m.Blocks))
	for _, b := range m.Blocks {
		switch b.Kind {
		case "text", "done":
			if s := strings.TrimSpace(b.Text); s != "" {
				parts = append(parts, s)
			}
		case "toolcall":
			parts = append(parts, "[toolcall "+b.Name+"]")
		case "toolresult":
			s := strings.TrimSpace(b.Text)
			if b.IsErr {
				s = "[error] " + s
			}
			if s != "" {
				parts = append(parts, s)
			}
		case "image":
			parts = append(parts, "[image]")
		case "compact":
			parts = append(parts, "[compacted history]")
		}
	}
	return textutil.TruncRunes(strings.Join(strings.Fields(strings.Join(parts, " ")), " "), treeReadMsgRunes)
}

func (e *Engine) runTreeReadTool(args map[string]any) tools.Result {
	threadID, err := superStringArg(args, "threadId")
	if err != nil {
		return superErrResult("tree_read %v (see tree_list)", err)
	}
	threadID = strings.TrimSpace(threadID)
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.ensureMsgsLocked(threadID) {
		if _, ok := e.threads[threadID]; !ok {
			if _, ok := e.subThreads[threadID]; !ok {
				return superErrResult("tree_read: Thread %s not found; use tree_list", threadID)
			}
		}
		return superErrResult("tree_read: Thread %s could not be loaded, retry later", threadID)
	}
	out := map[string]any{"id": threadID}
	var msgs []domain.Message
	if t, ok := e.threads[threadID]; ok {
		out["branchId"], out["parentId"] = t.BranchID, ""
		out["title"], out["kind"], out["status"] = t.Title, string(t.Kind), string(t.Status)
		out["needsUser"], out["unread"] = t.NeedsUser(), t.Unread
		out["summary"] = textutil.TruncRunes(strings.TrimSpace(t.Summary), 1000)
		out["recap"] = textutil.TruncRunes(latestRecap(t.Recaps), 500)
		if t.PendingAsk != nil {
			out["pendingQuestion"] = textutil.TruncRunes(t.PendingAsk.Question, 500)
		}
		msgs = t.Messages
	} else {
		s := e.subThreads[threadID]
		out["branchId"], out["parentId"] = s.BranchID, s.ParentThreadID
		out["title"], out["kind"], out["status"] = s.Title, string(s.Kind), string(s.Status)
		out["needsUser"], out["unread"] = false, false
		out["summary"] = textutil.TruncRunes(strings.TrimSpace(s.Summary), 1000)
		out["recap"] = textutil.TruncRunes(latestRecap(s.Recaps), 500)
		msgs = s.Messages
	}
	out["messageCount"] = len(msgs)
	tail := msgs
	if len(tail) > treeReadTailMsgs {
		tail = tail[len(tail)-treeReadTailMsgs:]
	}
	excerpts := make([]map[string]any, 0, len(tail))
	for _, m := range tail {
		if ex := messageExcerpt(m); ex != "" {
			excerpts = append(excerpts, map[string]any{"role": m.Role, "excerpt": ex})
		}
	}
	out["recentMessages"] = excerpts
	return superJSONResult(out)
}

func (e *Engine) runTreeInterruptTool(args map[string]any) tools.Result {
	threadID, err := superStringArg(args, "threadId")
	if err != nil {
		return superErrResult("tree_interrupt %v (see tree_list)", err)
	}
	threadID = strings.TrimSpace(threadID)
	if e.isSuperThread(threadID) {
		return superErrResult("tree_interrupt: cannot interrupt Super Tree itself")
	}
	e.mu.Lock()
	running := e.running[threadID]
	status := domain.Status("")
	if t, ok := e.threads[threadID]; ok {
		status = t.Status
	} else if s, ok := e.subThreads[threadID]; ok {
		status = s.Status
	}
	e.mu.Unlock()
	if status == "" {
		return superErrResult("tree_interrupt: Thread %s not found; use tree_list", threadID)
	}
	if !running {
		return superJSONResult(map[string]any{
			"threadId": threadID, "interrupted": false, "status": string(status),
			"note": "Not running; nothing to interrupt.",
		})
	}
	if err := e.Interrupt(threadID); err != nil {
		return superErrResult("tree_interrupt failed: %v", err)
	}
	return superJSONResult(map[string]any{
		"threadId": threadID, "interrupted": true,
		"note": "Interrupt sent (a top-level Thread's SubThreads are interrupted too); partial changes remain on disk.",
	})
}

func (e *Engine) runTreeArchiveTool(args map[string]any) tools.Result {
	threadID, err := superStringArg(args, "threadId")
	if err != nil {
		return superErrResult("tree_archive %v (see tree_list)", err)
	}
	rawArchived, present := args["archived"]
	archived, isBool := rawArchived.(bool)
	if !present || !isBool {
		return superErrResult("tree_archive requires an archived boolean param (true to archive, false to unarchive)")
	}
	threadID = strings.TrimSpace(threadID)
	if e.isSuperThread(threadID) {
		return superErrResult("tree_archive: Super Tree itself cannot be archived")
	}
	e.mu.Lock()
	_, isThread := e.threads[threadID]
	_, isSub := e.subThreads[threadID]
	e.mu.Unlock()
	if !isThread && !isSub {
		return superErrResult("tree_archive: Thread %s not found; use tree_list", threadID)
	}
	if isThread {
		err = e.ArchiveThread(threadID, archived)
	} else {
		err = e.ArchiveSubThread(threadID, archived)
	}
	if err != nil {
		return superErrResult("tree_archive failed: %v", err)
	}
	return superJSONResult(map[string]any{"threadId": threadID, "archived": archived})
}

// superNewID 生成记忆/日历条目 ID（随机后缀防同刻碰撞）。
func superNewID(prefix string) string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(buf)
}

// errSuperNotFound 是守卫拒绝 Super 的统一哨兵包装（transport 映射 409）。
func errSuperGuard(op string) error {
	return fmt.Errorf("Super Tree 不能%s%w", op, apicontract.ErrConflict)
}
