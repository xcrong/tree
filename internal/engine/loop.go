package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// Engine 是最小可用后端链：prompt→runLoop。
// 单 Thread 串行；同 Repo 写互斥读并行；取消 DFS；失败重试该 Thread；写先存 Diff。
// 工具全自动放行，无审批（Approve 为形式 no-op）。
type Engine struct {
	mu         sync.Mutex
	threads    map[string]*session.Thread
	subThreads map[string]*session.SubThread
	branches   map[string]*session.Branch
	running    map[string]bool
	locks      map[string]*sync.Mutex
	cancels    map[string]context.CancelFunc
	repoLocks  map[string]*sync.RWMutex

	provider providers.Provider
	provMu   sync.RWMutex // provider 热切换锁：切换只影响新 turn，在跑 turn 保持旧实现
	registry *tools.Registry
	bus      *transport.EventBus

	// 分模型绑定（见 provider_binding.go）：resolver 按 ID 构建并缓存，工种默认绑定，全局默认供应商 ID 与模型覆盖。
	bindingMu         sync.Mutex
	resolver          func(providerID string) (providers.Provider, error)
	providerCache     map[string]providers.Provider
	kindDefaults      map[session.ThreadKind]ProviderRef
	defaultProviderID string
	defaultModel      string

	idSeq   atomic.Int64
	taskSeq atomic.Int64
	// branchSeq 是项目筐 br_N 序列（与会话 th_ 序列互斥）。
	branchSeq atomic.Int64

	// persisted 是各会话已落盘到 thread.jsonl 的消息条数（新布局消息流只追加）：
	// save 时只追加内存中超出该计数的尾部，计数随成功追加推进；
	// Revert 截断后内存短于计数，下次 save 走显式压实对齐。
	// 由 e.mu 保护；LoadThreads 按载入条数初始化。
	persisted map[string]int

	// storeDir 会话落盘目录（见 persist.go）；空=未启用，变异点保存为 no-op。
	storeDir string
}

// runLoop 无迭代上限：直到无工具调用成功、provider 失败或取消才退出。
const maxRetries = 2

// New 组装 Engine。provider 必须为真 net/http+SSE 实现。
func New(p providers.Provider, bus *transport.EventBus, reg *tools.Registry) *Engine {
	if bus == nil {
		bus = transport.NewEventBus()
	}
	if reg == nil {
		reg = tools.NewRegistry()
	}
	return &Engine{
		threads:       map[string]*session.Thread{},
		subThreads:    map[string]*session.SubThread{},
		branches:      map[string]*session.Branch{},
		running:       map[string]bool{},
		locks:         map[string]*sync.Mutex{},
		cancels:       map[string]context.CancelFunc{},
		repoLocks:     map[string]*sync.RWMutex{},
		provider:      p,
		registry:      reg,
		bus:           bus,
		providerCache: map[string]providers.Provider{},
		kindDefaults:  map[session.ThreadKind]ProviderRef{},
		persisted:     map[string]int{},
	}
}

// getProvider 取当前 provider：runLoop 每 turn 取一次快照，
// 在跑的 turn 不受切换影响。
func (e *Engine) getProvider() providers.Provider {
	e.provMu.RLock()
	defer e.provMu.RUnlock()
	return e.provider
}

// SetProvider 热切换 provider（不断事件泵）：新 turn 生效，
// 在跑的 turn 保持旧实现。nil 直接忽略，防误清。
func (e *Engine) SetProvider(p providers.Provider) {
	if p == nil {
		return
	}
	e.provMu.Lock()
	defer e.provMu.Unlock()
	e.provider = p
}

func (e *Engine) nextThreadID() string {
	return fmt.Sprintf("th_%d", e.idSeq.Add(1))
}

// threadLock 取单 Thread 串行锁（Thread 与子会话共用一套锁表，统一 th_ 前缀不区分）。
func (e *Engine) threadLock(id string) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	l, ok := e.locks[id]
	if !ok {
		l = &sync.Mutex{}
		e.locks[id] = l
	}
	return l
}

// repoLock 取同 Repo 锁：写互斥，读可并行。
// key 由全部 Workspace 的 Path+Repo+Scope 哈希决定（防只看 [0] 导致的跨仓碰撞）；
// 空 Workspace 用 threadID 回退（防所有空会话全挤在一把锁上）。
// 调用方须在 e.mu 内拷贝 Workspaces 后再调 repoLockByKey（见 execWithRepoLock），
// 防并发变异导致的数据竞态。
func (e *Engine) repoLock(ws []session.Workspace, id string) *sync.RWMutex {
	return e.repoLockByKey(repoKey(ws, id))
}

// repoKey 算同 Repo 锁的 key：全部 WS 的 Path|Repo|Scope 排序后 fnv64。
// 空 WS 回退 thread:ID，保证隔离。
func repoKey(ws []session.Workspace, threadID string) string {
	if len(ws) == 0 {
		return "thread:" + threadID
	}
	parts := make([]string, 0, len(ws))
	for _, w := range ws {
		parts = append(parts, w.Path+"\x00"+w.Repo+"\x00"+strings.Join(w.Scope, ","))
	}
	sort.Strings(parts)
	h := fnv.New64a()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return fmt.Sprintf("repo:%x", h.Sum64())
}

// repoLockByKey 按 key 取锁（e.mu 内建锁，不做 IO，可持 e.mu 调）。
func (e *Engine) repoLockByKey(key string) *sync.RWMutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	l, ok := e.repoLocks[key]
	if !ok {
		l = &sync.RWMutex{}
		e.repoLocks[key] = l
	}
	return l
}

// CreateThread 建主会话（跑主 agent 的单位）。
// title 为空/空白时回退 DefaultThreadTitle（runLoop 起手并行 LLM 精修，保持 NewThread 等 LLM 回来再更新）。
func (e *Engine) CreateThread(ctx context.Context, title string, ws []session.Workspace) session.Thread {
	return e.CreateThreadWithProvider(ctx, title, ws, "", "")
}

// CreateThreadWithProvider 同 CreateThread 并支持显式供应商/模型绑定。
// 主会话只存显式（不物化工种默认）：主模型走底栏（显式 > 快照），
// 工种默认只给子会话用，避免主线程误用 Worker 模型。
func (e *Engine) CreateThreadWithProvider(ctx context.Context, title string, ws []session.Workspace, providerID, model string) session.Thread {
	return e.CreateThreadWithProviderEffort(ctx, title, ws, providerID, model, "")
}

// CreateThreadWithProviderEffort 同 CreateThreadWithProvider 并支持显式思考强度（存规范化值，空=自动）。
func (e *Engine) CreateThreadWithProviderEffort(_ context.Context, title string, ws []session.Workspace, providerID, model, thinkingEffort string) session.Thread {
	e.mu.Lock()
	defer e.mu.Unlock()
	if strings.TrimSpace(title) == "" {
		title = session.DefaultThreadTitle
	}
	t := &session.Thread{
		ID:             e.nextThreadID(),
		Kind:           session.KindWorker,
		Title:          title,
		Status:         session.StatusPending,
		Workspaces:     ws,
		ProviderID:     providerID,
		Model:          model,
		ThinkingEffort: providers.NormalizeEffort(thinkingEffort),
	}
	e.threads[t.ID] = t
	e.saveThreadLocked(t)
	e.bus.Publish(transport.Event{Type: transport.EventThreadCreated, ThreadID: t.ID, Payload: title})
	return *t
}

// DeleteThread 级联删主会话与其子会话：每会话 map 摘除 + 落盘文件删；只对根做父摘除（本层即根）。
// 归档会话可删（删即清盘）。
// 通过检查后 cancelDFS 中断整棵运行；会话内任一 running（含调用时 running 标记）则整单拒绝。
// 文件不存在视为已删；文件删失败只 warn 记首错返回（map 照删，供 UI 提示后重试不管）。
// 跑中禁删：只取根锁 TryLock 快拒（不逐个加锁防死锁），失败报“正在跑”（与 Prompt 同口径），
// e.mu 内再查整棵 running 标记（与 Prompt/Revert 双重口径一致），防删 map/文件与 runLoop 并发竞态。
// 事件：每被删会话各发一条 deleted（先子后父，供前端逐个摘除），Payload 沿用无 Payload 口径。
func (e *Engine) DeleteThread(threadID string) error {
	l := e.threadLock(threadID)
	if !l.TryLock() {
		slog.Warn("delete 拒绝：会话串行中", "thread", threadID)
		return fmt.Errorf("Thread %s 正在跑，稍后重试", threadID)
	}
	defer l.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.threads[threadID]
	if !ok {
		return fmt.Errorf("Thread %s 不存在", threadID)
	}
	// 收集删除序（先子后父）。
	order := make([]string, 0, len(t.Children)+1)
	seen := make(map[string]bool, len(t.Children)+1)
	for _, cid := range t.Children {
		if cid == threadID || seen[cid] {
			continue
		}
		seen[cid] = true
		if _, ok := e.subThreads[cid]; !ok {
			continue
		}
		order = append(order, cid)
	}
	order = append(order, threadID)
	// 同 Revert：runLoop 异步抢锁窗口内 TryLock 可能成功，须再查整棵 running 快拒。
	for _, id := range order {
		if e.running[id] {
			slog.Warn("delete 拒绝：子树串行中", "thread", threadID, "running", id)
			return fmt.Errorf("子树中有正在跑的会话，稍后重试")
		}
	}
	e.cancelDFS(threadID)
	var firstErr error
	if e.storeDir != "" {
		for _, id := range order {
			if err := session.DeleteThreadDir(e.storeDir, id); err != nil {
				slog.Warn("会话删盘失败", "thread", id, "err", logging.ErrText(err, 200))
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	for _, id := range order {
		delete(e.persisted, id)
	}
	branchID := t.BranchID
	e.detachThreadFromBranchLocked(threadID)
	for _, id := range order {
		delete(e.cancels, id)
		delete(e.running, id)
		delete(e.locks, id)
		delete(e.threads, id)
		delete(e.subThreads, id)
	}
	parentOf := make(map[string]string, len(order))
	parentOf[threadID] = ""
	for _, cid := range order {
		if cid != threadID {
			parentOf[cid] = threadID
		}
	}
	for _, id := range order {
		e.bus.Publish(transport.Event{Type: transport.EventThreadDeleted, ThreadID: id, ParentThreadID: parentOf[id], BranchID: branchID})
	}
	return firstErr
}

// DeleteSubThread 删单个子会话：map 摘除 + 落盘文件删 + 父 Thread Children 摘除。
// 跑中禁删（TryLock 快拒 + running 双重检查，与 Prompt 同口径）；不存在报错；文件幂等。
// 事件：单条 thread.deleted，带父 Thread 与项目筐。
func (e *Engine) DeleteSubThread(subID string) error {
	l := e.threadLock(subID)
	if !l.TryLock() {
		slog.Warn("delete 拒绝：子会话串行中", "thread", subID)
		return fmt.Errorf("子会话 %s 正在跑，稍后重试", subID)
	}
	defer l.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.subThreads[subID]
	if !ok {
		return fmt.Errorf("子会话 %s 不存在", subID)
	}
	if e.running[subID] {
		slog.Warn("delete 拒绝：子会话串行中", "thread", subID)
		return fmt.Errorf("子会话 %s 正在跑，稍后重试", subID)
	}
	if cancel, ok := e.cancels[subID]; ok {
		cancel()
	}
	parentID := s.ParentThreadID
	if e.storeDir != "" {
		if err := session.DeleteThreadDir(e.storeDir, subID); err != nil {
			slog.Warn("子会话删盘失败", "thread", subID, "err", logging.ErrText(err, 200))
			delete(e.cancels, subID)
			delete(e.running, subID)
			delete(e.locks, subID)
			delete(e.persisted, subID)
			delete(e.subThreads, subID)
			if p, ok := e.threads[parentID]; ok {
				kept := make([]string, 0, len(p.Children))
				for _, cid := range p.Children {
					if cid != subID {
						kept = append(kept, cid)
					}
				}
				p.Children = kept
				e.saveThreadLocked(p)
			}
			e.bus.Publish(transport.Event{Type: transport.EventThreadDeleted, ThreadID: subID, ParentThreadID: parentID, BranchID: s.BranchID})
			return err
		}
	}
	delete(e.cancels, subID)
	delete(e.running, subID)
	delete(e.locks, subID)
	delete(e.persisted, subID)
	delete(e.subThreads, subID)
	if p, ok := e.threads[parentID]; ok {
		kept := make([]string, 0, len(p.Children))
		for _, cid := range p.Children {
			if cid != subID {
				kept = append(kept, cid)
			}
		}
		p.Children = kept
		e.saveThreadLocked(p)
	}
	e.bus.Publish(transport.Event{Type: transport.EventThreadDeleted, ThreadID: subID, ParentThreadID: parentID, BranchID: s.BranchID})
	return nil
}

// ArchiveThread 标 archived/取消归档：归档中断本会话及子会话运行（子由各自 runLoop 落
// cancelled，尾态被 setStatus 的 archived 守卫吃掉），并级联归档整棵子树；文件留盘。
// 级联必须做：父在侧栏隐藏后，子会话的 parentThreadId 找不到父，会被当顶层行漏出来
// （孤儿），必须与 Delete 同口径整棵子树一起翻状态。取消归档把子树里 archived 的
// 会话一并解封回 pending（状态只有单值，归档前的终态无从恢复，与单会话归档同口径）。
// 归档后 Prompt 禁发、禁开子（灰掉）；只有本方法能解封，
// runLoop 尾态经 setStatus 守卫不得覆盖 archived。
// 与 Delete 区分：Delete 只取消本会话且跑中禁删（TryLock 快拒）；Archive 允许跑中
// 归档（中断语义），故故意不取会话锁，快拒会卡死“归档跑中任务”主流程。
// 跑中归档后消息不再追加由 appendAssistant/appendToolResult/runTools 入口守卫保证。
func (e *Engine) ArchiveThread(threadID string, archived bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.threads[threadID]
	if !ok {
		return fmt.Errorf("Thread %s 不存在", threadID)
	}
	want := session.StatusArchived
	if !archived {
		want = session.StatusPending
	}
	// 先按父→子 DFS 收集子树（子会话 children 恒空，仍走 DFS 与 Delete 同口径、防重访）。
	ids := []string{threadID}
	seen := map[string]bool{threadID: true}
	var walk func(cur string)
	walk = func(cur string) {
		p, ok := e.threads[cur]
		if !ok {
			return
		}
		for _, cid := range p.Children {
			if seen[cid] {
				continue
			}
			seen[cid] = true
			ids = append(ids, cid)
			walk(cid)
		}
	}
	walk(threadID)
	if archived {
		e.cancelDFS(threadID)
	}
	branchID := t.BranchID
	changed := make([]string, 0, len(ids))
	if t.Status != want {
		t.Status = want
		e.saveThreadLocked(t)
		changed = append(changed, threadID)
	}
	for _, cid := range ids[1:] {
		s, ok := e.subThreads[cid]
		if !ok || s.Status == want {
			continue
		}
		s.Status = want
		e.saveSubThreadLocked(s)
		changed = append(changed, cid)
	}
	// 幂等：全部同态则不发事件（重复归档/取消归档按 no-op）。
	if len(changed) == 0 {
		return nil
	}
	for _, id := range changed {
		parentID := ""
		if id != threadID {
			parentID = threadID
		}
		e.bus.Publish(transport.Event{Type: transport.EventThreadArchived, ThreadID: id, ParentThreadID: parentID, BranchID: branchID, Payload: archived})
	}
	return nil
}

// ArchiveSubThread 标子会话 archived/取消归档：语义与 ArchiveThread 一致（中断自身运行，文件留盘）。
// 归档后 Prompt 禁发；只有本方法能解封。
func (e *Engine) ArchiveSubThread(subID string, archived bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.subThreads[subID]
	if !ok {
		return fmt.Errorf("子会话 %s 不存在", subID)
	}
	want := session.StatusArchived
	if !archived {
		want = session.StatusPending
	}
	if s.Status == want {
		return nil
	}
	if archived {
		e.cancelDFS(subID)
	}
	s.Status = want
	e.saveSubThreadLocked(s)
	e.bus.Publish(transport.Event{Type: transport.EventThreadArchived, ThreadID: subID, BranchID: s.BranchID, Payload: archived})
	return nil
}

// GetThread 取主会话快照。
func (e *Engine) GetThread(id string) (session.Thread, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.threads[id]
	if !ok {
		return session.Thread{}, false
	}
	return *t, true
}

// GetSubThread 取子会话快照。
func (e *Engine) GetSubThread(id string) (session.SubThread, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.subThreads[id]
	if !ok {
		return session.SubThread{}, false
	}
	return *s, true
}

// BlockInput 是有序块输入（与 transport.BlockInput 同形，engine 侧别名）：
// text 块带 Text，image 块带 ImageID（附件 ID，经 OpenAttachment 反查 mime）。
type BlockInput = transport.BlockInput

// Prompt 追加用户消息并起 runLoop（Thread 与子会话共用入口，按 ID 分流）。单会话串行：已在跑则拒绝。
// 用 TryLock 快拒：runLoop 全程持有会话锁，阻塞 Lock 会卡住 UI 线程，
// 必须立即返回“正在跑”而不是等一整个流式循环。
// 单 text 块最小情形：等价于 PromptBlocks(ctx, threadID, [{Kind:"text", Text:text}])。
func (e *Engine) Prompt(ctx context.Context, threadID, text string) (string, error) {
	return e.PromptBlocks(ctx, threadID, []BlockInput{{Kind: "text", Text: text}})
}

// buildOrderedBlocksLocked 把 inputs 按文档顺序组为落盘块：text 块存 trim 后非空原文，
// image 块 {Kind:"image", Name:attID, Args:mime(经 OpenAttachment 反查), Text:""}，空 text 块丢弃。
// 调用方须持有 e.mu（读 e.storeDir）。kind 非法/空附件 ID/附件读不到均返回含“附件”的中文错；
// 组完为空（无有效块）返回含“空/附件”的中文错（400 口径）。
func (e *Engine) buildOrderedBlocksLocked(threadID string, inputs []BlockInput) ([]session.Block, error) {
	out := make([]session.Block, 0, len(inputs))
	for _, in := range inputs {
		switch in.Kind {
		case "text":
			trimmed := strings.TrimSpace(in.Text)
			if trimmed == "" {
				continue
			}
			out = append(out, session.Block{Kind: "text", Text: trimmed})
		case "image":
			attID := strings.TrimSpace(in.ImageID)
			if attID == "" {
				return nil, fmt.Errorf("附件图片为空：image 块缺少附件 ID（会话 %s）", threadID)
			}
			if e.storeDir == "" {
				return nil, fmt.Errorf("附件未启用，图片无法读取（会话 %s 请先配置落盘）", threadID)
			}
			_, mime, err := session.OpenAttachment(e.storeDir, threadID, attID)
			if err != nil {
				return nil, fmt.Errorf("附件图片 %q 读失败: %w", attID, err)
			}
			out = append(out, session.Block{Kind: "image", Name: attID, Args: mime, Text: ""})
		default:
			return nil, fmt.Errorf("附件块 kind 非法 %q，仅支持 text/image", in.Kind)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("消息为空：至少一段非空文本或一个合法附件图片")
	}
	return out, nil
}

// PromptBlocks 是唯一图文入口：接受真正的有序块（Notion 式），按文档顺序落盘。
// 校验：至少一段非空 text 或一个合法 image 块，否则中文错（含空/附件，400 口径）；
// image 块逐个经 OpenAttachment 反查 mime，非法直接中文错（400 口径含附件/图片）；
// Thread/SubThread 双分支追加 user 消息，成功走现有 saveThreadLocked/runLoop 路。
func (e *Engine) PromptBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error) {
	textLen := 0
	for _, in := range inputs {
		if in.Kind == "text" {
			textLen += len(in.Text)
		}
	}
	l := e.threadLock(threadID)
	if !l.TryLock() {
		slog.Warn("prompt 拒绝：会话串行中", "thread", threadID, "textLen", textLen)
		return "", fmt.Errorf("Thread %s 正在跑，单 Thread 串行", threadID)
	}
	defer l.Unlock()
	e.mu.Lock()
	if t, ok := e.threads[threadID]; ok {
		if t.Status == session.StatusArchived {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：已归档", "thread", threadID)
			return "", fmt.Errorf("Thread %s 已归档，取消归档后可发", threadID)
		}
		if len(t.Workspaces) == 0 {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：未绑定工作区", "thread", threadID)
			return "", fmt.Errorf("会话未绑定工作区，请先绑定后再发")
		}
		if e.running[threadID] {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：会话串行中", "thread", threadID, "textLen", textLen)
			return "", fmt.Errorf("Thread %s 正在跑，单 Thread 串行", threadID)
		}
		blocks, err := e.buildOrderedBlocksLocked(threadID, inputs)
		if err != nil {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：附件非法", "thread", threadID, "err", err.Error())
			return "", err
		}
		t.Messages = append(t.Messages, session.Message{
			Role:   "user",
			Blocks: blocks,
		})
		t.Status = session.StatusRunning
		taskID := fmt.Sprintf("task_%d", e.taskSeq.Add(1))
		// 生命周期由 Interrupt/cancelDFS 管理：剥离调用方取消，但保留 values/deadline
		// （此处用 WithoutCancel 包一层再 WithCancel，使 UI 断开不杀后台任务）。
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		e.cancels[threadID] = cancel
		e.running[threadID] = true
		e.saveThreadLocked(t)
		e.mu.Unlock()

		slog.Info("prompt 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
		go e.runLoop(runCtx, threadID, taskID)
		return taskID, nil
	}
	if s, ok := e.subThreads[threadID]; ok {
		if s.Status == session.StatusArchived {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：子会话已归档", "thread", threadID)
			return "", fmt.Errorf("子会话 %s 已归档，取消归档后可发", threadID)
		}
		if len(s.Workspaces) == 0 {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：子会话未绑定工作区", "thread", threadID)
			return "", fmt.Errorf("会话未绑定工作区，请先绑定后再发")
		}
		if e.running[threadID] {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：子会话串行中", "thread", threadID, "textLen", textLen)
			return "", fmt.Errorf("子会话 %s 正在跑，单 Thread 串行", threadID)
		}
		blocks, err := e.buildOrderedBlocksLocked(threadID, inputs)
		if err != nil {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：附件非法", "thread", threadID, "err", err.Error())
			return "", err
		}
		s.Messages = append(s.Messages, session.Message{
			Role:   "user",
			Blocks: blocks,
		})
		s.Status = session.StatusRunning
		taskID := fmt.Sprintf("task_%d", e.taskSeq.Add(1))
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		e.cancels[threadID] = cancel
		e.running[threadID] = true
		e.saveSubThreadLocked(s)
		e.mu.Unlock()

		slog.Info("prompt 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
		go e.runLoop(runCtx, threadID, taskID)
		return taskID, nil
	}
	e.mu.Unlock()
	slog.Warn("prompt 拒绝：会话不存在", "thread", threadID, "known", len(e.threads)+len(e.subThreads))
	return "", fmt.Errorf("Thread %s 不存在", threadID)
}

// Approve 形式 no-op：无审批门控，任意 callID 直接返回 nil。
func (e *Engine) Approve(_ context.Context, _ string, _ bool) error {
	return nil
}

// Interrupt 取消运行：主会话 ID 则中断自身及全部子会话；子会话 ID 则只中断自身。
func (e *Engine) Interrupt(threadID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.threads[threadID]; !ok {
		if _, ok := e.subThreads[threadID]; !ok {
			return fmt.Errorf("Thread %s 不存在", threadID)
		}
	}
	e.cancelDFS(threadID)
	return nil
}

func (e *Engine) cancelDFS(id string) {
	visited := make(map[string]bool)
	var dfs func(cur string)
	dfs = func(cur string) {
		if visited[cur] {
			return
		}
		visited[cur] = true
		if cancel, ok := e.cancels[cur]; ok {
			cancel()
		}
		if t, ok := e.threads[cur]; ok {
			seen := make(map[string]bool, len(t.Children))
			for _, cid := range t.Children {
				if cid == cur || seen[cid] {
					continue
				}
				seen[cid] = true
				dfs(cid)
			}
		}
	}
	dfs(id)
}

// Subscribe 订阅事件。
func (e *Engine) Subscribe() <-chan transport.Event {
	return e.bus.Subscribe()
}

// Revert 截断消息到光标并清 Diff（Diff 只是写审计快照，非文件快照，清即丢审计行）。
func (e *Engine) Revert(threadID string, keepMsgs int) error {
	l := e.threadLock(threadID)
	if !l.TryLock() {
		slog.Warn("revert 拒绝：会话串行中", "thread", threadID)
		return fmt.Errorf("Thread %s 正在跑，稍后重试", threadID)
	}
	defer l.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	// runLoop 起后先置 running 再异步抢会话锁：TryLock 成功也须再查 running，
	// 否则快拒窗口漏检（与 Prompt 双重口径一致）。
	if e.running[threadID] {
		slog.Warn("revert 拒绝：会话串行中", "thread", threadID)
		return fmt.Errorf("Thread %s 正在跑，稍后重试", threadID)
	}
	if t, ok := e.threads[threadID]; ok {
		if t.Status == session.StatusArchived {
			return fmt.Errorf("Thread %s 已归档，取消归档后可改", threadID)
		}
		if keepMsgs < 0 || keepMsgs > len(t.Messages) {
			return fmt.Errorf("keepMsgs %d 越界", keepMsgs)
		}
		t.Messages = append([]session.Message(nil), t.Messages[:keepMsgs]...)
		t.Diff = nil
		t.Status = session.StatusPending
		e.saveThreadLocked(t)
		return nil
	}
	if s, ok := e.subThreads[threadID]; ok {
		if s.Status == session.StatusArchived {
			return fmt.Errorf("子会话 %s 已归档，取消归档后可改", threadID)
		}
		if keepMsgs < 0 || keepMsgs > len(s.Messages) {
			return fmt.Errorf("keepMsgs %d 越界", keepMsgs)
		}
		s.Messages = append([]session.Message(nil), s.Messages[:keepMsgs]...)
		s.Diff = nil
		s.Status = session.StatusPending
		e.saveSubThreadLocked(s)
		return nil
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}

func (e *Engine) setStatus(id string, s session.Status) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.threads[id]; ok {
		// 归档封存：只有 Archive 方法能解封，runLoop 成功/失败/取消尾态不得覆盖。
		if t.Status == session.StatusArchived && s != session.StatusArchived {
			return
		}
		t.Status = s
		e.saveThreadLocked(t)
		return
	}
	if sub, ok := e.subThreads[id]; ok {
		if sub.Status == session.StatusArchived && s != session.StatusArchived {
			return
		}
		sub.Status = s
		e.saveSubThreadLocked(sub)
	}
}

// addUsage 累计用量进 Thread/SubThread 元数据并落盘（多轮 tool 迭代累加）。
// prov.Stream 回调里调（此时未持 e.mu，加锁安全）；失败只 warn 不影响主流程。
func (e *Engine) addUsage(id string, u providers.Usage) {
	if u.InputTokens == 0 && u.OutputTokens == 0 && u.CachedTokens == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.threads[id]; ok {
		t.Usage.InputTokens += u.InputTokens
		t.Usage.OutputTokens += u.OutputTokens
		t.Usage.CachedTokens += u.CachedTokens
		e.saveThreadLocked(t)
		return
	}
	if s, ok := e.subThreads[id]; ok {
		s.Usage.InputTokens += u.InputTokens
		s.Usage.OutputTokens += u.OutputTokens
		s.Usage.CachedTokens += u.CachedTokens
		e.saveSubThreadLocked(s)
	}
}

// runLoop 核心循环：provider→toolcall→exec→toolresult，直到无工具调用成功、provider 失败或取消。
func (e *Engine) runLoop(ctx context.Context, threadID, taskID string) {
	loopStart := time.Now()
	l := e.threadLock(threadID)
	l.Lock()
	defer l.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.running, threadID)
		delete(e.cancels, threadID)
		e.mu.Unlock()
	}()

	slog.Info("runLoop 开始", "thread", threadID, "task", taskID)
	e.bus.Publish(transport.Event{Type: transport.EventTurnStarted, ThreadID: threadID, TaskID: taskID})
	// turn 级快照：resolveBinding 取该会话 provider（绑定 > 工种默认 > 全局快照），切换只影响新 turn。
	e.mu.Lock()
	var snapT *session.Thread
	var snapS *session.SubThread
	if tt, ok := e.threads[threadID]; ok {
		cp := *tt
		snapT = &cp
	} else if ss, ok := e.subThreads[threadID]; ok {
		cp := *ss
		snapS = &cp
	}
	e.mu.Unlock()
	var prov providers.Provider
	if snapT != nil {
		prov, _ = e.resolveBinding(*snapT)
	} else if snapS != nil {
		prov, _ = e.resolveSubBinding(*snapS)
	}
	// 标题并行精修：起手就异步跑 LLM，不堵主回复流；占位才跑，定制标题直接跳过。
	// 保持 NewThread 等 LLM 回来再更新（无秒写截断）；子会话仅占位时补截断（无 LLM）。
	if snapT != nil {
		if isPlaceholderTitle(snapT.Title) {
			snapCopy := append([]session.Message(nil), snapT.Messages...)
			go e.rewriteTitle(context.Background(), threadID, snapCopy)
		}
	} else if snapS != nil {
		if isPlaceholderTitle(snapS.Title) {
			snapCopy := append([]session.Message(nil), snapS.Messages...)
			go e.rewriteTitle(context.Background(), threadID, snapCopy)
		}
	}
	if prov == nil {
		// 裸 Engine（单测直调开子）无 provider：记失败不 panic，旧存在性断言不受影响。
		slog.Error("runLoop 无 provider", "thread", threadID, "task", taskID)
		e.setStatus(threadID, session.StatusFailed)
		e.bus.Publish(transport.Event{Type: transport.EventThreadFailed, ThreadID: threadID, TaskID: taskID, Payload: "无 provider"})
		e.wakeParent(threadID, false, "无 provider")
		return
	}
	for iter := 0; ; iter++ {
		if ctx.Err() != nil {
			slog.Warn("runLoop 迭代前已取消", "thread", threadID, "task", taskID, "iter", iter+1, "elapsed", time.Since(loopStart))
			e.finishCancel(threadID)
			return
		}
		// baseMsgs 取会话消息数（不含注入的 system 消息），与收尾时 curLen 同口径对比；
		// Revert 跑中被禁故单调。
		e.mu.Lock()
		baseMsgs := 0
		if tt, ok := e.threads[threadID]; ok {
			baseMsgs = len(tt.Messages)
		} else if ss, ok := e.subThreads[threadID]; ok {
			baseMsgs = len(ss.Messages)
		}
		e.mu.Unlock()
		req := e.buildReq(threadID)
		if req == nil {
			slog.Error("runLoop 会话消失", "thread", threadID, "task", taskID, "elapsed", time.Since(loopStart))
			return
		}
		slog.Debug("runLoop 迭代", "thread", threadID, "task", taskID, "iter", iter+1, "msgs", len(req.Messages), "tools", len(req.Tools))
		var msg providers.Message
		var err error
		var lastUsage providers.Usage
		for attempt := 0; ; attempt++ {
			provStart := time.Now()
			msg, err = prov.Stream(ctx, *req, func(ev providers.StreamEvent) {
				if ev.Type == "usage" {
					lastUsage = ev.Usage
					e.addUsage(threadID, ev.Usage)
				}
				e.bus.Publish(transport.Event{Type: transport.EventTaskUpdated, ThreadID: threadID, TaskID: taskID, Payload: ev})
			})
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				slog.Warn("runLoop provider 取消", "thread", threadID, "task", taskID, "iter", iter+1, "attempt", attempt+1, "elapsed", time.Since(loopStart), "err", logging.ErrText(ctx.Err(), 200))
				e.finishCancel(threadID)
				return
			}
			slog.Warn("runLoop provider 失败", "thread", threadID, "task", taskID, "iter", iter+1, "attempt", attempt+1, "provElapsed", time.Since(provStart), "elapsed", time.Since(loopStart), "err", logging.ErrText(err, 500))
			if attempt >= maxRetries {
				break
			}
			// 失败只重试该会话：新 Attempt
			e.bus.Publish(transport.Event{Type: transport.EventTaskUpdated, ThreadID: threadID, TaskID: taskID, Payload: fmt.Sprintf("attempt %d 重试", attempt+2)})
			select {
			case <-ctx.Done():
				slog.Warn("runLoop 退避中取消", "thread", threadID, "task", taskID, "elapsed", time.Since(loopStart))
				e.finishCancel(threadID)
				return
			case <-time.After(time.Duration(attempt+1) * 200 * time.Millisecond):
			}
		}
		if err != nil {
			e.setStatus(threadID, session.StatusFailed)
			slog.Error("runLoop 会话失败", "thread", threadID, "task", taskID, "elapsed", time.Since(loopStart), "usageIn", lastUsage.InputTokens, "usageOut", lastUsage.OutputTokens, "usageHit", lastUsage.CachedTokens, "err", logging.ErrText(err, 500))
			e.bus.Publish(transport.Event{Type: transport.EventThreadFailed, ThreadID: threadID, TaskID: taskID, Payload: err.Error()})
			// 失败终态消息留给下个 turn：此处不做新消息检查，直接唤醒父。
			e.wakeParent(threadID, false, err.Error())
			return
		}
		e.appendAssistant(threadID, msg)
		calls := msg.ToolCalls()
		if len(calls) == 0 {
			// 成功收尾判定与清 running 同一临界区（与 SteerBlocks 跑中追加互斥）：
			// 本次 buildReq 后有新消息（子唤醒 done/跑中 steer 追加，curLen>base+1，+1 为刚追加的
			// assistant）则继续同 task 再迭代消费；无则在同一锁内清 running 并置 succeeded，
			// 此后 steer 追加必走启新 loop 分支，不会插进已收尾的空隙无人消费。
			// 标题由 runLoop 起手异步精修，此处只存 Summary，不再同步堵 completed。
			e.mu.Lock()
			if t, ok := e.threads[threadID]; ok {
				t.Summary = msg.Text()
				if curLen := len(t.Messages); curLen > baseMsgs+1 {
					e.saveThreadLocked(t)
					e.mu.Unlock()
					slog.Info("runLoop 发现新消息继续消费", "thread", threadID, "task", taskID, "base", baseMsgs, "cur", curLen)
					continue
				}
				if t.Status != session.StatusArchived {
					t.Status = session.StatusSucceeded
				}
				delete(e.running, threadID)
				delete(e.cancels, threadID)
				e.saveThreadLocked(t)
				e.mu.Unlock()
			} else if s, ok := e.subThreads[threadID]; ok {
				s.Summary = msg.Text()
				if curLen := len(s.Messages); curLen > baseMsgs+1 {
					e.saveSubThreadLocked(s)
					e.mu.Unlock()
					slog.Info("runLoop 发现新消息继续消费", "thread", threadID, "task", taskID, "base", baseMsgs, "cur", curLen)
					continue
				}
				if s.Status != session.StatusArchived {
					s.Status = session.StatusSucceeded
				}
				delete(e.running, threadID)
				delete(e.cancels, threadID)
				e.saveSubThreadLocked(s)
				e.mu.Unlock()
			} else {
				e.mu.Unlock()
				return
			}
			slog.Info("runLoop 会话成功", "thread", threadID, "task", taskID, "elapsed", time.Since(loopStart), "iters", iter+1, "textLen", len(msg.Text()), "usageIn", lastUsage.InputTokens, "usageOut", lastUsage.OutputTokens, "usageHit", lastUsage.CachedTokens)
			e.bus.Publish(transport.Event{Type: transport.EventThreadCompleted, ThreadID: threadID, TaskID: taskID, Payload: msg.Text()})
			e.wakeParent(threadID, true, msg.Text())
			return
		}
		cont := e.runTools(ctx, threadID, taskID, calls)
		if !cont {
			return
		}
	}
}

func (e *Engine) finishCancel(threadID string) {
	slog.Warn("runLoop 会话取消", "thread", threadID)
	e.setStatus(threadID, session.StatusCancelled)
	e.bus.Publish(transport.Event{Type: transport.EventThreadInterrupted, ThreadID: threadID})
}

// buildReq 把会话历史转统一请求。
// 首条消息为注入的系统提示（各 Workspace 根的 AGENTS.md，见 instructions.go）：
// 无系统提示时模型看不到项目硬约束，只能凭通用直觉做事；
// 三协议转换层均支持 system role（anthropic 单独抽 system 字段）。
func (e *Engine) buildReq(threadID string) *providers.ChatReq {
	// 先锁内快照会话（含绑定），锁外解析模型并转换（避免 resolver/文件读在 e.mu 内阻塞）。
	e.mu.Lock()
	var kind session.ThreadKind
	var workspaces []session.Workspace
	var msgs []session.Message
	var providerID, model, thinkingEffort string
	var storeDir string
	isThread := false
	exists := false
	if t, ok := e.threads[threadID]; ok {
		exists = true
		isThread = true
		kind = t.Kind
		providerID, model = t.ProviderID, t.Model
		thinkingEffort = t.ThinkingEffort
		storeDir = e.storeDir
		workspaces = append([]session.Workspace(nil), t.Workspaces...)
		msgs = append([]session.Message(nil), t.Messages...)
		for i := range msgs {
			msgs[i].Blocks = append([]session.Block(nil), t.Messages[i].Blocks...)
		}
		for i := range workspaces {
			workspaces[i].Scope = append([]string(nil), t.Workspaces[i].Scope...)
		}
	} else if s, ok := e.subThreads[threadID]; ok {
		exists = true
		isThread = false
		kind = s.Kind
		providerID, model = s.ProviderID, s.Model
		thinkingEffort = s.ThinkingEffort
		storeDir = e.storeDir
		workspaces = append([]session.Workspace(nil), s.Workspaces...)
		msgs = append([]session.Message(nil), s.Messages...)
		for i := range msgs {
			msgs[i].Blocks = append([]session.Block(nil), s.Messages[i].Blocks...)
		}
		for i := range workspaces {
			workspaces[i].Scope = append([]string(nil), s.Workspaces[i].Scope...)
		}
	}
	e.mu.Unlock()
	if !exists {
		return nil
	}
	view := session.Thread{ID: threadID, Kind: kind, ProviderID: providerID, Model: model, ThinkingEffort: thinkingEffort}
	_, reqModel := e.resolveBinding(view)
	var out []providers.Message
	if instr := loadInstructions(workspaces); instr != "" {
		out = append(out, providers.Message{
			Role:   "system",
			Blocks: []providers.Block{{Kind: "text", Text: instr}},
		})
	}
	for _, m := range msgs {
		pm := providers.Message{Role: m.Role}
		for _, blk := range m.Blocks {
			if blk.Kind == "image" {
				// image 块只存引用（Name=attID）：此处预读拼成 provider 可消费的 data URL，
				// 塞 Args（data:<mime>;base64,<b64>），Text 留空，Kind 保持 image，
				// 供下一轮三转换器直接用，不把盘路径漏进 provider。读不到则跳过该块。
				raw, mime, err := session.OpenAttachment(storeDir, threadID, blk.Name)
				if err != nil {
					slog.Warn("buildReq 跳过缺失附件", "thread", threadID, "att", blk.Name)
					continue
				}
				pm.Blocks = append(pm.Blocks, providers.Block{
					Kind: "image",
					Name: blk.Name,
					Args: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw),
				})
				continue
			}
			pb := providers.Block{Kind: blk.Kind, Text: blk.Text, ToolID: blk.ToolID, Name: blk.Name, Args: blk.Args, IsErr: blk.IsErr, Signature: blk.Signature, Encrypted: blk.Encrypted, Redacted: blk.Redacted}
			if blk.Kind == "reasoning" && blk.Signature == "" {
				pb.Signature = blk.Args // 旧盘兼容：Signature 曾借 Args 存
			}
			pm.Blocks = append(pm.Blocks, pb)
		}
		if len(pm.Blocks) == 0 && len(m.Blocks) != 0 {
			continue
		}
		out = append(out, pm)
	}
	var tdefs []providers.ToolDef
	// 子会话不给 spawn 工具：子会话调了也注定被拒（禁开子），
	// 不如直接不下发，省 token 与无效 tool 往返。动态条件（归档/满员）仍走 toolresult。
	canSpawn := isThread && kind == session.KindWorker
	for _, t := range e.registry.List() {
		if t.Name == "spawn" && !canSpawn {
			continue
		}
		tdefs = append(tdefs, providers.ToolDef{Name: t.Name, Description: t.Description, Parameters: t.Parameters})
	}
	return &providers.ChatReq{Model: reqModel, Messages: out, Tools: tdefs, ThinkingEffort: providers.NormalizeEffort(thinkingEffort), SessionID: threadID}
}

func (e *Engine) appendAssistant(threadID string, msg providers.Message) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// 归档封存：跑中被归档后消息不再追加（与 setStatus 同口径，只有归档方法能解封）。
	if t, ok := e.threads[threadID]; ok {
		if t.Status == session.StatusArchived {
			return
		}
		sm := session.Message{Role: msg.Role}
		for _, blk := range msg.Blocks {
			sb := session.Block{Kind: blk.Kind, Text: blk.Text, ToolID: blk.ToolID, Name: blk.Name, Args: blk.Args, IsErr: blk.IsErr, Signature: blk.Signature, Encrypted: blk.Encrypted, Redacted: blk.Redacted}
			sm.Blocks = append(sm.Blocks, sb)
		}
		t.Messages = append(t.Messages, sm)
		e.saveThreadLocked(t)
		return
	}
	if s, ok := e.subThreads[threadID]; ok {
		if s.Status == session.StatusArchived {
			return
		}
		sm := session.Message{Role: msg.Role}
		for _, blk := range msg.Blocks {
			sb := session.Block{Kind: blk.Kind, Text: blk.Text, ToolID: blk.ToolID, Name: blk.Name, Args: blk.Args, IsErr: blk.IsErr, Signature: blk.Signature, Encrypted: blk.Encrypted, Redacted: blk.Redacted}
			sm.Blocks = append(sm.Blocks, sb)
		}
		s.Messages = append(s.Messages, sm)
		e.saveSubThreadLocked(s)
	}
}

// runTools 执行一批 toolcall，返回是否继续 loop。
// 全自动放行直接跑；写操作（非 ReadOnly 工具）前写审计（非文件快照，
// Diff 只是调用描述 JSON，供 UI/单测断言，不做文件回滚）；同 Repo 写互斥。
// 归档封存：入口及每轮检查 archived，跑中被归档即停（与 setStatus 同口径）。
func (e *Engine) runTools(ctx context.Context, threadID, taskID string, calls []providers.Block) bool {
	e.mu.Lock()
	if t, ok := e.threads[threadID]; !ok || t.Status == session.StatusArchived {
		if _, ok2 := e.subThreads[threadID]; !ok2 {
			e.mu.Unlock()
			return false
		} else if e.subThreads[threadID].Status == session.StatusArchived {
			e.mu.Unlock()
			return false
		}
	}
	e.mu.Unlock()
	for _, c := range calls {
		if ctx.Err() != nil {
			e.finishCancel(threadID)
			return false
		}
		e.mu.Lock()
		archived := false
		missing := true
		if t, ok := e.threads[threadID]; ok {
			missing = false
			archived = t.Status == session.StatusArchived
		} else if s, ok := e.subThreads[threadID]; ok {
			missing = false
			archived = s.Status == session.StatusArchived
		}
		e.mu.Unlock()
		if missing || archived {
			return false
		}
		e.bus.Publish(transport.Event{Type: transport.EventToolStarted, ThreadID: threadID, TaskID: taskID, CallID: c.ToolID, Payload: c.Name})
		e.mu.Lock()
		_, okT := e.threads[threadID]
		_, okS := e.subThreads[threadID]
		e.mu.Unlock()
		if !okT && !okS {
			return false
		}
		// spawn 特判：不走 shell，不走 repo 锁（读/写都不拿），调 SpawnSubThread 建子会话并自动启动。
		// SpawnSubThread 的拒绝（缺 task/子会话禁开子/满员/非法工种）回成 toolresult，不炸 loop。
		if c.Name == "spawn" {
			res := e.runSpawnTool(ctx, threadID, c.Args)
			e.appendToolResult(threadID, c.ToolID, res.Output, res.IsErr)
			e.bus.Publish(transport.Event{Type: transport.EventToolFinished, ThreadID: threadID, TaskID: taskID, CallID: c.ToolID})
			continue
		}
		// 写审计（非文件快照）：非 ReadOnly 工具（write/exec/edit）执行前记录调用描述
		// （call_id/name/args/at），Diff 存的是写审计 JSON（非 unified diff/unified patch，
		// 供 UI 可读渲染与单测断言），Revert 清即丢审计行，不回滚文件。
		if !e.isReadOnly(c.Name) {
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false) // 解 \u0026（& 可读）；args 双重编码保留但可读
			if err := enc.Encode(map[string]string{"call_id": c.ToolID, "name": c.Name, "args": c.Args, "at": time.Now().UTC().Format(time.RFC3339)}); err == nil {
				desc := bytes.TrimRight(buf.Bytes(), "\n") // Encoder 尾换行去掉，保持与 Marshal 同口径
				e.mu.Lock()
				if tt, ok := e.threads[threadID]; ok {
					tt.Diff = desc
					e.saveThreadLocked(tt)
				} else if ss, ok := e.subThreads[threadID]; ok {
					ss.Diff = desc
					e.saveSubThreadLocked(ss)
				}
				e.mu.Unlock()
			}
		}
		res := e.execWithRepoLock(ctx, threadID, c.Name, c.Args)
		e.appendToolResult(threadID, c.ToolID, res.Output, res.IsErr)
		e.bus.Publish(transport.Event{Type: transport.EventToolFinished, ThreadID: threadID, TaskID: taskID, CallID: c.ToolID})
	}
	return true
}

// isReadOnly 查注册表：未知工具按写处理（走互斥串行）。
// spawn 按读处理：只建子会话，不碰磁盘，不写 Diff，不拿 repo 写锁。
func (e *Engine) isReadOnly(name string) bool {
	if name == "spawn" {
		return true
	}
	if t, ok := e.registry.Get(name); ok {
		return t.ReadOnly
	}
	return false
}

// execWithRepoLock 同 Repo 写互斥、读可并行（按注册表 ReadOnly 划分）。
// 记 name+args 长度+结果长度+isErr+耗时，不记 args/output 明文全量。
// Workspaces 在 mu 内拷贝后算 repoKey（防并发变异竞态），锁 key 隔离到哈希。
func (e *Engine) execWithRepoLock(ctx context.Context, threadID, name, args string) tools.Result {
	toolStart := time.Now()
	e.mu.Lock()
	var wsCopy []session.Workspace
	found := false
	if t, ok := e.threads[threadID]; ok && t != nil {
		found = true
		wsCopy = append([]session.Workspace(nil), t.Workspaces...)
		for i := range wsCopy {
			wsCopy[i].Scope = append([]string(nil), wsCopy[i].Scope...)
		}
	} else if s, ok := e.subThreads[threadID]; ok && s != nil {
		found = true
		wsCopy = append([]session.Workspace(nil), s.Workspaces...)
		for i := range wsCopy {
			wsCopy[i].Scope = append([]string(nil), wsCopy[i].Scope...)
		}
	}
	e.mu.Unlock()
	if !found {
		slog.Error("tool 执行会话消失", "thread", threadID, "tool", name, "elapsed", time.Since(toolStart))
		return tools.Result{Output: "会话不存在", IsErr: true}
	}
	rl := e.repoLockByKey(repoKey(wsCopy, threadID))
	if e.isReadOnly(name) {
		rl.RLock()
		defer rl.RUnlock()
	} else {
		rl.Lock()
		defer rl.Unlock()
	}
	// 锁内重取会话指针（防 Delete/归档并发摘除后悬空复用拷贝）。
	e.mu.Lock()
	tCur, okT := e.threads[threadID]
	sCur, okS := e.subThreads[threadID]
	e.mu.Unlock()
	if !okT && !okS {
		slog.Error("tool 执行会话消失", "thread", threadID, "tool", name, "elapsed", time.Since(toolStart))
		return tools.Result{Output: "会话不存在", IsErr: true}
	}
	var res tools.Result
	var err error
	if okT {
		res, err = tools.Execute(ctx, tCur, name, args)
	} else {
		res, err = tools.ExecuteSubThread(ctx, sCur, name, args)
	}
	if err != nil {
		slog.Warn("tool 执行失败", "thread", threadID, "tool", name, "argsLen", len(args), "elapsed", time.Since(toolStart), "err", logging.ErrText(err, 300))
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	slog.Info("tool 执行", "thread", threadID, "tool", name, "argsLen", len(args), "outLen", len(res.Output), "isErr", res.IsErr, "elapsed", time.Since(toolStart))
	return res
}

func (e *Engine) appendToolResult(threadID, callID, output string, isErr bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// 归档封存：跑中被归档后消息不再追加（与 setStatus 同口径，只有归档方法能解封）。
	if t, ok := e.threads[threadID]; ok {
		if t.Status == session.StatusArchived {
			return
		}
		t.Messages = append(t.Messages, session.Message{
			Role:   "tool",
			Blocks: []session.Block{{Kind: "toolresult", ToolID: callID, Text: output, IsErr: isErr}},
		})
		e.saveThreadLocked(t)
		return
	}
	if s, ok := e.subThreads[threadID]; ok {
		if s.Status == session.StatusArchived {
			return
		}
		s.Messages = append(s.Messages, session.Message{
			Role:   "tool",
			Blocks: []session.Block{{Kind: "toolresult", ToolID: callID, Text: output, IsErr: isErr}},
		})
		e.saveSubThreadLocked(s)
	}
}
