package engine

import (
	"bytes"
	"context"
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

// Engine 是最小可用后端链：prompt→loop→runLoop。
// 单 Branch 串行；同 Repo 写互斥读并行；取消 DFS；失败重试该子树；写先存 Diff。
// 工具全自动放行，无审批（Approve 为形式 no-op）。
type Engine struct {
	mu        sync.Mutex
	branches  map[string]*session.Branch
	running   map[string]bool
	locks     map[string]*sync.Mutex
	cancels   map[string]context.CancelFunc
	repoLocks map[string]*sync.RWMutex

	provider providers.Provider
	provMu   sync.RWMutex // provider 热切换锁：切换只影响新 turn，在跑 turn 保持旧实现
	registry *tools.Registry
	bus      *transport.EventBus

	// 分模型绑定（见 provider_binding.go）：resolver 按 ID 构建并缓存，kind 默认绑定，全局默认供应商 ID 与模型覆盖。
	bindingMu         sync.Mutex
	resolver          func(providerID string) (providers.Provider, error)
	providerCache     map[string]providers.Provider
	kindDefaults      map[session.SessionKind]ProviderRef
	defaultProviderID string
	defaultModel      string

	maxIters int

	idSeq   atomic.Int64
	taskSeq atomic.Int64

	// storeDir 会话落盘目录（见 persist.go）；空=未启用，变异点保存为 no-op。
	storeDir string
}

// DefaultMaxIters 是 runLoop 默认迭代上限：正常多步工具调用（10-20 轮）
// 留足余量，同时仍兜住失控循环的成本/日志。0 或缺省回落此值。
// 选 32 而非 40：4 倍于旧 8，2 的幂，覆盖常见任务且上限更紧，
// 失控时浪费更少；40 的额外余量无明确收益。
const DefaultMaxIters = 32

const maxRetries = 2

// NormalizeMaxIters 归一化上限：0 或负数回落 DefaultMaxIters。
func NormalizeMaxIters(n int) int {
	if n <= 0 {
		return DefaultMaxIters
	}
	return n
}

// New 组装 Engine。provider 必须为真 net/http+SSE 实现。
// runLoop 上限默认 DefaultMaxIters，可经 SetMaxIters 覆盖。
func New(p providers.Provider, bus *transport.EventBus, reg *tools.Registry) *Engine {
	if bus == nil {
		bus = transport.NewEventBus()
	}
	if reg == nil {
		reg = tools.NewRegistry()
	}
	return &Engine{
		branches:      map[string]*session.Branch{},
		running:       map[string]bool{},
		locks:         map[string]*sync.Mutex{},
		cancels:       map[string]context.CancelFunc{},
		repoLocks:     map[string]*sync.RWMutex{},
		provider:      p,
		registry:      reg,
		bus:           bus,
		maxIters:      DefaultMaxIters,
		providerCache: map[string]providers.Provider{},
		kindDefaults:  map[session.SessionKind]ProviderRef{},
	}
}

// SetMaxIters 覆盖 runLoop 迭代上限；0 或负数回落 DefaultMaxIters。
// maxRetries 保持 2 不动。
func (e *Engine) SetMaxIters(n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.maxIters = NormalizeMaxIters(n)
}

// MaxIters 返回当前 runLoop 迭代上限。
func (e *Engine) MaxIters() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.maxIters <= 0 {
		return DefaultMaxIters
	}
	return e.maxIters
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

func (e *Engine) nextID() string {
	return fmt.Sprintf("br_%d", e.idSeq.Add(1))
}

// branchLock 取单 Branch 串行锁。
func (e *Engine) branchLock(id string) *sync.Mutex {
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
// 空 Workspace 用 branchID 回退（防所有空分支全挤在一把锁上）。
// 调用方须在 e.mu 内拷贝 Workspaces 后再调 repoLockByKey（见 execWithRepoLock），
// 防并发变异导致的数据竞态。
func (e *Engine) repoLock(b *session.Branch) *sync.RWMutex {
	return e.repoLockByKey(repoKey(b.Workspaces, b.ID))
}

// repoKey 算同 Repo 锁的 key：全部 WS 的 Path|Repo|Scope 排序后 fnv64。
// 空 WS 回退 branch:ID，保证隔离。
func repoKey(ws []session.Workspace, branchID string) string {
	if len(ws) == 0 {
		return "branch:" + branchID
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

// CreateBranch 建 Depth1 会话分支（Depth0 根筐不跑 LLM，由调用方自行组织）。
// goal 为空/空白时回退 session.DefaultGoal（新建不强制填标题，首轮成功后自动改写）。
func (e *Engine) CreateBranch(ctx context.Context, goal string, ws []session.Workspace) session.Branch {
	return e.CreateBranchWithProvider(ctx, goal, ws, "", "")
}

// CreateBranchWithProvider 同 CreateBranch 并支持显式供应商/模型绑定。
// 绑定 materialize 口径（双保险）：显式入参 > kind 默认（worker）> 空；
// 落盘存入解析结果，运行时 resolveBinding 仍兜底（配置热改/老落盘分支绑定为空时回落全局）。
func (e *Engine) CreateBranchWithProvider(_ context.Context, goal string, ws []session.Workspace, providerID, model string) session.Branch {
	e.mu.Lock()
	defer e.mu.Unlock()
	if strings.TrimSpace(goal) == "" {
		goal = session.DefaultGoal
	}
	kd := e.kindDefault(session.KindWorker)
	providerID = firstNonEmpty(providerID, kd.ProviderID)
	model = firstNonEmpty(model, kd.Model)
	b := &session.Branch{
		ID:         e.nextID(),
		Depth:      1,
		Kind:       session.KindWorker,
		Goal:       goal,
		Status:     session.StatusPending,
		Workspaces: ws,
		ProviderID: providerID,
		Model:      model,
	}
	e.branches[b.ID] = b
	e.saveOneLocked(b)
	e.bus.Publish(transport.Event{Type: transport.EventBranchCreated, BranchID: b.ID, Payload: goal})
	return *b
}

// DeleteBranch 级联删整棵子树：每分支 map 摘除 + 落盘文件删；只对子树根做父 Children 摘除。
// Depth0 根筐不可删；归档分支可删（删即清盘）。
// 通过检查后 cancelDFS 中断整棵子树运行；子树内任一分支 running（含调用时 running 标记）则整单拒绝。
// 文件不存在视为已删；文件删失败只 warn 记首错返回（map 照删，供 UI 提示后重试不管）。
// 跑中禁删：只取子树根分支锁 TryLock 快拒（不逐个加锁防死锁），失败报“正在跑”（与 Prompt 同口径），
// e.mu 内再查整棵子树 running 标记（与 Prompt/Revert 双重口径一致），防删 map/文件与 runLoop 并发竞态。
// 事件：每被删分支各发一条 branch.deleted（先子后父，供前端逐个摘除），Payload 沿用无 Payload 口径。
func (e *Engine) DeleteBranch(branchID string) error {
	l := e.branchLock(branchID)
	if !l.TryLock() {
		slog.Warn("delete 拒绝：分支串行中", "branch", branchID)
		return fmt.Errorf("分支 %s 正在跑，稍后重试", branchID)
	}
	defer l.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.branches[branchID]
	if !ok {
		return fmt.Errorf("分支 %s 不存在", branchID)
	}
	if b.Depth == 0 {
		return fmt.Errorf("Depth0 根筐不可删")
	}
	// 收集整棵子树（后序：先子后父），visited 防环（脏 Children 形态）。
	visited := make(map[string]bool)
	var order []string
	var dfs func(cur string)
	dfs = func(cur string) {
		if visited[cur] {
			return
		}
		visited[cur] = true
		br, ok := e.branches[cur]
		if !ok {
			return
		}
		for _, cid := range br.Children {
			if cid == cur {
				continue
			}
			if _, ok := e.branches[cid]; !ok {
				continue
			}
			dfs(cid)
		}
		order = append(order, cur)
	}
	dfs(branchID)
	// 同 Revert：runLoop 异步抢锁窗口内 TryLock 可能成功，须再查整棵子树 running 快拒。
	for _, id := range order {
		if e.running[id] {
			slog.Warn("delete 拒绝：子树串行中", "branch", branchID, "running", id)
			return fmt.Errorf("子树中有正在跑的分支，稍后重试")
		}
	}
	e.cancelDFS(branchID)
	parentOf := make(map[string]string, len(order))
	for _, id := range order {
		if br, ok := e.branches[id]; ok {
			parentOf[id] = br.ParentID
		}
	}
	parentID := parentOf[branchID]
	var firstErr error
	if e.storeDir != "" {
		for _, id := range order {
			if err := session.DeleteBranchFile(e.storeDir, id); err != nil {
				slog.Warn("分支删盘失败", "branch", id, "err", logging.ErrText(err, 200))
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	for _, id := range order {
		delete(e.cancels, id)
		delete(e.running, id)
		delete(e.locks, id)
		delete(e.branches, id)
	}
	if parentID != "" {
		if p, ok := e.branches[parentID]; ok {
			kept := make([]string, 0, len(p.Children))
			for _, cid := range p.Children {
				if cid != branchID {
					kept = append(kept, cid)
				}
			}
			p.Children = kept
			e.saveOneLocked(p)
		}
	}
	for _, id := range order {
		e.bus.Publish(transport.Event{Type: transport.EventBranchDeleted, BranchID: id, ParentID: parentOf[id]})
	}
	return firstErr
}

// ArchiveBranch 标 archived/取消归档：归档中断本子树运行（子由各自 runLoop 落
// cancelled），本分支状态标 archived，文件留盘；取消归档状态回 pending。
// Depth0 根筐不可归档；重复标同值幂等 nil。
// 归档后 Prompt 禁发、CanSpawn 禁开子（灰掉）；只有本方法能解封，
// runLoop 尾态经 setStatus 守卫不得覆盖 archived。
// 与 Delete 区分：Delete 只取消本分支且跑中禁删（TryLock 快拒）；Archive 允许跑中
// 归档（中断子树语义），故故意不取分支锁，快拒会卡死“归档跑中任务”主流程。
// 跑中归档后消息不再追加由 appendAssistant/appendToolResult/runTools 入口守卫保证。
func (e *Engine) ArchiveBranch(branchID string, archived bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.branches[branchID]
	if !ok {
		return fmt.Errorf("分支 %s 不存在", branchID)
	}
	if b.Depth == 0 {
		return fmt.Errorf("Depth0 根筐不可归档")
	}
	want := session.StatusArchived
	if !archived {
		want = session.StatusPending
	}
	if b.Status == want {
		return nil
	}
	if archived {
		e.cancelDFS(branchID)
	}
	b.Status = want
	e.saveOneLocked(b)
	e.bus.Publish(transport.Event{Type: transport.EventBranchArchived, BranchID: branchID, Payload: archived})
	return nil
}

// GetBranch 取分支快照。
func (e *Engine) GetBranch(id string) (session.Branch, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.branches[id]
	if !ok {
		return session.Branch{}, false
	}
	return *b, true
}

// Prompt 追加用户消息并起 runLoop。单 Branch 串行：已在跑则拒绝。
// 用 TryLock 快拒：runLoop 全程持有分支锁，阻塞 Lock 会卡住 UI 线程，
// 必须立即返回“正在跑”而不是等一整个流式循环。
func (e *Engine) Prompt(ctx context.Context, branchID, text string) (string, error) {
	l := e.branchLock(branchID)
	if !l.TryLock() {
		slog.Warn("prompt 拒绝：分支串行中", "branch", branchID, "textLen", len(text))
		return "", fmt.Errorf("分支 %s 正在跑，单 Branch 串行", branchID)
	}
	defer l.Unlock()
	e.mu.Lock()
	b, ok := e.branches[branchID]
	if !ok {
		e.mu.Unlock()
		slog.Warn("prompt 拒绝：分支不存在", "branch", branchID, "known", len(e.branches))
		return "", fmt.Errorf("分支 %s 不存在", branchID)
	}
	if b.Status == session.StatusArchived {
		e.mu.Unlock()
		slog.Warn("prompt 拒绝：已归档", "branch", branchID)
		return "", fmt.Errorf("分支 %s 已归档，取消归档后可发", branchID)
	}
	if b.Depth == 0 {
		e.mu.Unlock()
		slog.Warn("prompt 拒绝：Depth0 根筐", "branch", branchID)
		return "", fmt.Errorf("Depth0 根筐不跑 LLM")
	}
	if len(b.Workspaces) == 0 {
		e.mu.Unlock()
		slog.Warn("prompt 拒绝：未绑定工作区", "branch", branchID)
		return "", fmt.Errorf("分支未绑定工作区，请先绑定后再发")
	}
	if e.running[branchID] {
		e.mu.Unlock()
		slog.Warn("prompt 拒绝：分支串行中", "branch", branchID, "textLen", len(text))
		return "", fmt.Errorf("分支 %s 正在跑，单 Branch 串行", branchID)
	}
	b.Messages = append(b.Messages, session.Message{
		Role:   "user",
		Blocks: []session.Block{{Kind: "text", Text: text}},
	})
	b.Status = session.StatusRunning
	taskID := fmt.Sprintf("task_%d", e.taskSeq.Add(1))
	// 生命周期由 Interrupt/cancelDFS 管理：剥离调用方取消，但保留 values/deadline
	// （context.WithoutCancel 只去取消，连 deadline 一起剥离后由 runLoop 限时兜底；
	// 此处用 WithoutCancel 包一层再 WithCancel，使 UI 断开不杀后台任务）。
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	e.cancels[branchID] = cancel
	e.running[branchID] = true
	e.saveOneLocked(b)
	e.mu.Unlock()

	slog.Info("prompt 已受理", "branch", branchID, "task", taskID, "textLen", len(text))
	go e.runLoop(runCtx, branchID, taskID)
	return taskID, nil
}

// Approve 形式 no-op：无审批门控，任意 callID 直接返回 nil。
func (e *Engine) Approve(_ context.Context, _ string, _ bool) error {
	return nil
}

// Interrupt 取消 DFS：本分支及所有子孙。
func (e *Engine) Interrupt(branchID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.branches[branchID]; !ok {
		return fmt.Errorf("分支 %s 不存在", branchID)
	}
	e.cancelDFS(branchID)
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
		if b, ok := e.branches[cur]; ok {
			seen := make(map[string]bool, len(b.Children))
			for _, cid := range b.Children {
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
func (e *Engine) Revert(branchID string, keepMsgs int) error {
	l := e.branchLock(branchID)
	if !l.TryLock() {
		slog.Warn("revert 拒绝：分支串行中", "branch", branchID)
		return fmt.Errorf("分支 %s 正在跑，稍后重试", branchID)
	}
	defer l.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	// runLoop 起后先置 running 再异步抢分支锁：TryLock 成功也须再查 running，
	// 否则快拒窗口漏检（与 Prompt 双重口径一致）。
	if e.running[branchID] {
		slog.Warn("revert 拒绝：分支串行中", "branch", branchID)
		return fmt.Errorf("分支 %s 正在跑，稍后重试", branchID)
	}
	b, ok := e.branches[branchID]
	if !ok {
		return fmt.Errorf("分支 %s 不存在", branchID)
	}
	if b.Status == session.StatusArchived {
		return fmt.Errorf("分支 %s 已归档，取消归档后可改", branchID)
	}
	if keepMsgs < 0 || keepMsgs > len(b.Messages) {
		return fmt.Errorf("keepMsgs %d 越界", keepMsgs)
	}
	b.Messages = append([]session.Message(nil), b.Messages[:keepMsgs]...)
	b.Diff = nil
	b.Status = session.StatusPending
	e.saveOneLocked(b)
	return nil
}

func (e *Engine) setStatus(id string, s session.Status) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if b, ok := e.branches[id]; ok {
		// 归档封存：只有 ArchiveBranch 能解封，runLoop 成功/失败/取消尾态不得覆盖。
		if b.Status == session.StatusArchived && s != session.StatusArchived {
			return
		}
		b.Status = s
		e.saveOneLocked(b)
	}
}

// runLoop 核心循环：provider→toolcall→exec→toolresult，直到无工具调用或超限。
func (e *Engine) runLoop(ctx context.Context, branchID, taskID string) {
	loopStart := time.Now()
	l := e.branchLock(branchID)
	l.Lock()
	defer l.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.running, branchID)
		delete(e.cancels, branchID)
		e.mu.Unlock()
	}()

	slog.Info("runLoop 开始", "branch", branchID, "task", taskID, "maxIters", e.MaxIters())
	e.bus.Publish(transport.Event{Type: transport.EventTurnStarted, BranchID: branchID, TaskID: taskID})
	limit := e.MaxIters()
	// turn 级快照：resolveBinding 取该分支 provider（绑定 > kind 默认 > 全局快照），切换只影响新 turn。
	e.mu.Lock()
	var snapB session.Branch
	if bb, ok := e.branches[branchID]; ok {
		snapB = *bb
	}
	e.mu.Unlock()
	prov, _ := e.resolveBinding(snapB)
	if prov == nil {
		// 裸 Engine（单测直调 Spawn）无 provider：记失败不 panic，旧分支存在性断言不受影响。
		slog.Error("runLoop 无 provider", "branch", branchID, "task", taskID)
		e.setStatus(branchID, session.StatusFailed)
		e.bus.Publish(transport.Event{Type: transport.EventBranchFailed, BranchID: branchID, TaskID: taskID, Payload: "无 provider"})
		e.wakeParent(branchID, false, "无 provider")
		return
	}
	for iter := 0; iter < limit; iter++ {
		if ctx.Err() != nil {
			slog.Warn("runLoop 迭代前已取消", "branch", branchID, "task", taskID, "iter", iter+1, "elapsed", time.Since(loopStart))
			e.finishCancel(branchID)
			return
		}
		// baseMsgs 取会话消息数（不含注入的 system 消息），与收尾时 curLen 同口径对比；
		// Revert 跑中被禁故单调。
		e.mu.Lock()
		baseMsgs := 0
		if bb, ok := e.branches[branchID]; ok {
			baseMsgs = len(bb.Messages)
		}
		e.mu.Unlock()
		req := e.buildReq(branchID)
		if req == nil {
			slog.Error("runLoop 分支消失", "branch", branchID, "task", taskID, "elapsed", time.Since(loopStart))
			return
		}
		slog.Debug("runLoop 迭代", "branch", branchID, "task", taskID, "iter", iter+1, "msgs", len(req.Messages), "tools", len(req.Tools))
		var msg providers.Message
		var err error
		var lastUsage providers.Usage
		for attempt := 0; ; attempt++ {
			provStart := time.Now()
			msg, err = prov.Stream(ctx, *req, func(ev providers.StreamEvent) {
				if ev.Type == "usage" {
					lastUsage = ev.Usage
				}
				e.bus.Publish(transport.Event{Type: transport.EventTaskUpdated, BranchID: branchID, TaskID: taskID, Payload: ev})
			})
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				slog.Warn("runLoop provider 取消", "branch", branchID, "task", taskID, "iter", iter+1, "attempt", attempt+1, "elapsed", time.Since(loopStart), "err", logging.ErrText(ctx.Err(), 200))
				e.finishCancel(branchID)
				return
			}
			slog.Warn("runLoop provider 失败", "branch", branchID, "task", taskID, "iter", iter+1, "attempt", attempt+1, "provElapsed", time.Since(provStart), "elapsed", time.Since(loopStart), "err", logging.ErrText(err, 500))
			if attempt >= maxRetries {
				break
			}
			// 失败只重试该子树：新 Attempt
			e.bus.Publish(transport.Event{Type: transport.EventTaskUpdated, BranchID: branchID, TaskID: taskID, Payload: fmt.Sprintf("attempt %d 重试", attempt+2)})
			select {
			case <-ctx.Done():
				slog.Warn("runLoop 退避中取消", "branch", branchID, "task", taskID, "elapsed", time.Since(loopStart))
				e.finishCancel(branchID)
				return
			case <-time.After(time.Duration(attempt+1) * 200 * time.Millisecond):
			}
		}
		if err != nil {
			e.setStatus(branchID, session.StatusFailed)
			slog.Error("runLoop 分支失败", "branch", branchID, "task", taskID, "elapsed", time.Since(loopStart), "usageIn", lastUsage.InputTokens, "usageOut", lastUsage.OutputTokens, "err", logging.ErrText(err, 500))
			e.bus.Publish(transport.Event{Type: transport.EventBranchFailed, BranchID: branchID, TaskID: taskID, Payload: err.Error()})
			// 失败终态消息留给下个 turn：此处不做新消息检查，直接唤醒父。
			e.wakeParent(branchID, false, err.Error())
			return
		}
		e.appendAssistant(branchID, msg)
		calls := msg.ToolCalls()
		if len(calls) == 0 {
			e.setStatus(branchID, session.StatusSucceeded)
			// 占位标题检查：锁内只存 Summary + 拷消息快照，LLM 起名在锁外做
			// （prov.Stream 阻塞期间必须放开 e.mu，否则 SSE 刷新全卡住）。
			var snap []session.Message
			needTitle := false
			e.mu.Lock()
			if b, ok := e.branches[branchID]; ok {
				b.Summary = msg.Text()
				e.saveOneLocked(b)
				if strings.TrimSpace(b.Goal) == "" || b.Goal == session.DefaultGoal {
					snap = append([]session.Message(nil), b.Messages...)
					needTitle = true
				}
			}
			e.mu.Unlock()
			if needTitle {
				e.rewriteTitle(ctx, branchID, snap)
			}
			var curLen int
			e.mu.Lock()
			if b, ok := e.branches[branchID]; ok {
				curLen = len(b.Messages)
			}
			e.mu.Unlock()
			// 成功收尾前新消息检查：子唤醒在本次 buildReq 后追加了消息（curLen>base+1，
			// +1 为刚追加的 assistant），则 continue 同 task 再迭代消费，不急着 completed。
			if curLen > baseMsgs+1 {
				slog.Info("runLoop 发现新唤醒消息继续消费", "branch", branchID, "task", taskID, "base", baseMsgs, "cur", curLen)
				continue
			}
			slog.Info("runLoop 分支成功", "branch", branchID, "task", taskID, "elapsed", time.Since(loopStart), "iters", iter+1, "textLen", len(msg.Text()), "usageIn", lastUsage.InputTokens, "usageOut", lastUsage.OutputTokens)
			e.bus.Publish(transport.Event{Type: transport.EventBranchCompleted, BranchID: branchID, TaskID: taskID, Payload: msg.Text()})
			e.wakeParent(branchID, true, msg.Text())
			return
		}
		cont := e.runTools(ctx, branchID, taskID, calls)
		if !cont {
			return
		}
	}
	e.setStatus(branchID, session.StatusFailed)
	slog.Error("runLoop 迭代超限", "branch", branchID, "task", taskID, "elapsed", time.Since(loopStart), "maxIters", limit)
	e.bus.Publish(transport.Event{Type: transport.EventBranchFailed, BranchID: branchID, TaskID: taskID, Payload: fmt.Sprintf("迭代超限（上限 %d）", limit)})
	// 迭代超限同 provider 失败口径：唤醒父，失败终态消息留给下个 turn。
	e.wakeParent(branchID, false, fmt.Sprintf("迭代超限（上限 %d）", limit))
}

func (e *Engine) finishCancel(branchID string) {
	slog.Warn("runLoop 分支取消", "branch", branchID)
	e.setStatus(branchID, session.StatusCancelled)
	e.bus.Publish(transport.Event{Type: transport.EventBranchInterrupted, BranchID: branchID})
}

// buildReq 把分支历史转统一请求。
// 首条消息为注入的系统提示（各 Workspace 根的 AGENTS.md，见 instructions.go）：
// 无系统提示时模型看不到项目硬约束，只能凭通用直觉做事；
// 三协议转换层均支持 system role（anthropic 单独抽 system 字段）。
func (e *Engine) buildReq(branchID string) *providers.ChatReq {
	// 先锁内快照分支（含绑定），锁外解析 model 并转换（避免 resolver/文件读在 e.mu 内阻塞）。
	e.mu.Lock()
	b0, ok := e.branches[branchID]
	if !ok {
		e.mu.Unlock()
		return nil
	}
	b := *b0
	b.Messages = append([]session.Message(nil), b0.Messages...)
	for i := range b.Messages {
		b.Messages[i].Blocks = append([]session.Block(nil), b0.Messages[i].Blocks...)
	}
	b.Workspaces = append([]session.Workspace(nil), b0.Workspaces...)
	e.mu.Unlock()
	_, model := e.resolveBinding(b)
	var msgs []providers.Message
	if instr := loadInstructions(b.Workspaces); instr != "" {
		msgs = append(msgs, providers.Message{
			Role:   "system",
			Blocks: []providers.Block{{Kind: "text", Text: instr}},
		})
	}
	for _, m := range b.Messages {
		pm := providers.Message{Role: m.Role}
		for _, blk := range m.Blocks {
			pb := providers.Block{Kind: blk.Kind, Text: blk.Text, ToolID: blk.ToolID, Name: blk.Name, Args: blk.Args, IsErr: blk.IsErr, Signature: blk.Signature, Encrypted: blk.Encrypted, Redacted: blk.Redacted}
			if blk.Kind == "reasoning" && blk.Signature == "" {
				pb.Signature = blk.Args // 旧盘兼容：Signature 曾借 Args 存
			}
			pm.Blocks = append(pm.Blocks, pb)
		}
		msgs = append(msgs, pm)
	}
	var tdefs []providers.ToolDef
	// subagent 不给 spawn 工具：Depth2/非 worker 调了也注定被拒（CanSpawn），
	// 不如直接不下发，省 token 与无效 tool 往返。动态条件（归档/满员）仍走 toolresult。
	canSpawn := b.Depth < session.MaxDepth && b.Kind == session.KindWorker
	for _, t := range e.registry.List() {
		if t.Name == "spawn" && !canSpawn {
			continue
		}
		tdefs = append(tdefs, providers.ToolDef{Name: t.Name, Description: t.Description, Parameters: t.Parameters})
	}
	return &providers.ChatReq{Model: model, Messages: msgs, Tools: tdefs}
}

func (e *Engine) appendAssistant(branchID string, msg providers.Message) {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.branches[branchID]
	if !ok {
		return
	}
	// 归档封存：跑中被归档后消息不再追加（与 setStatus 同口径，只有 ArchiveBranch 能解封）。
	if b.Status == session.StatusArchived {
		return
	}
	sm := session.Message{Role: msg.Role}
	for _, blk := range msg.Blocks {
		sb := session.Block{Kind: blk.Kind, Text: blk.Text, ToolID: blk.ToolID, Name: blk.Name, Args: blk.Args, IsErr: blk.IsErr, Signature: blk.Signature, Encrypted: blk.Encrypted, Redacted: blk.Redacted}
		sm.Blocks = append(sm.Blocks, sb)
	}
	b.Messages = append(b.Messages, sm)
	e.saveOneLocked(b)
}

// runTools 执行一批 toolcall，返回是否继续 loop。
// 全自动放行直接跑；写操作（非 ReadOnly 工具）前写审计（非文件快照，
// Diff 只是调用描述 JSON，供 UI/单测断言，不做文件回滚）；同 Repo 写互斥。
// 归档封存：入口及每轮检查 archived，跑中被归档即停（与 setStatus 同口径）。
func (e *Engine) runTools(ctx context.Context, branchID, taskID string, calls []providers.Block) bool {
	e.mu.Lock()
	if b, ok := e.branches[branchID]; !ok || b.Status == session.StatusArchived {
		e.mu.Unlock()
		return false
	}
	e.mu.Unlock()
	for _, c := range calls {
		if ctx.Err() != nil {
			e.finishCancel(branchID)
			return false
		}
		e.mu.Lock()
		if b, ok := e.branches[branchID]; !ok || b.Status == session.StatusArchived {
			e.mu.Unlock()
			return false
		}
		e.mu.Unlock()
		e.bus.Publish(transport.Event{Type: transport.EventToolStarted, BranchID: branchID, TaskID: taskID, CallID: c.ToolID, Payload: c.Name})
		e.mu.Lock()
		_, ok := e.branches[branchID]
		e.mu.Unlock()
		if !ok {
			return false
		}
		// spawn 特判：不走 shell，不走 repo 锁（读/写都不拿），调 Engine.Spawn 建分支并自动启动。
		// Spawn 的拒绝（缺 task/Depth2/scout/满员/非法 kind）回成 toolresult，不炸 loop。
		if c.Name == "spawn" {
			res := e.runSpawnTool(ctx, branchID, c.Args)
			e.appendToolResult(branchID, c.ToolID, res.Output, res.IsErr)
			e.bus.Publish(transport.Event{Type: transport.EventToolFinished, BranchID: branchID, TaskID: taskID, CallID: c.ToolID})
			continue
		}
		// 写审计（非文件快照）：非 ReadOnly 工具（write/exec）执行前记录调用描述
		// （call_id/name/args/at），Diff 存的是写审计 JSON（非 unified diff/unified patch，
		// 供 UI 可读渲染与单测断言），Revert 清即丢审计行，不回滚文件。
		if !e.isReadOnly(c.Name) {
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false) // 解 \u0026（& 可读）；args 双重编码保留但可读
			if err := enc.Encode(map[string]string{"call_id": c.ToolID, "name": c.Name, "args": c.Args, "at": time.Now().UTC().Format(time.RFC3339)}); err == nil {
				desc := bytes.TrimRight(buf.Bytes(), "\n") // Encoder 尾换行去掉，保持与 Marshal 同口径
				e.mu.Lock()
				if bb, ok := e.branches[branchID]; ok {
					bb.Diff = desc
					e.saveOneLocked(bb)
				}
				e.mu.Unlock()
			}
		}
		res := e.execWithRepoLock(ctx, branchID, c.Name, c.Args)
		e.appendToolResult(branchID, c.ToolID, res.Output, res.IsErr)
		e.bus.Publish(transport.Event{Type: transport.EventToolFinished, BranchID: branchID, TaskID: taskID, CallID: c.ToolID})
	}
	return true
}

// isReadOnly 查注册表：未知工具按写处理（走互斥串行）。
// spawn 按读处理：只建分支，不碰磁盘，不写 Diff，不拿 repo 写锁。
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
func (e *Engine) execWithRepoLock(ctx context.Context, branchID, name, args string) tools.Result {
	toolStart := time.Now()
	e.mu.Lock()
	b, ok := e.branches[branchID]
	var wsCopy []session.Workspace
	if ok && b != nil {
		wsCopy = append([]session.Workspace(nil), b.Workspaces...)
		for i := range wsCopy {
			wsCopy[i].Scope = append([]string(nil), wsCopy[i].Scope...)
		}
	}
	e.mu.Unlock()
	if !ok {
		slog.Error("tool 执行分支消失", "branch", branchID, "tool", name, "elapsed", time.Since(toolStart))
		return tools.Result{Output: "分支不存在", IsErr: true}
	}
	rl := e.repoLockByKey(repoKey(wsCopy, branchID))
	if e.isReadOnly(name) {
		rl.RLock()
		defer rl.RUnlock()
	} else {
		rl.Lock()
		defer rl.Unlock()
	}
	// 锁内重取分支指针（防 Delete/归档并发摘除后悬空复用拷贝）。
	e.mu.Lock()
	cur, ok := e.branches[branchID]
	e.mu.Unlock()
	if !ok {
		slog.Error("tool 执行分支消失", "branch", branchID, "tool", name, "elapsed", time.Since(toolStart))
		return tools.Result{Output: "分支不存在", IsErr: true}
	}
	res, err := tools.Execute(ctx, cur, name, args)
	if err != nil {
		slog.Warn("tool 执行失败", "branch", branchID, "tool", name, "argsLen", len(args), "elapsed", time.Since(toolStart), "err", logging.ErrText(err, 300))
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	slog.Info("tool 执行", "branch", branchID, "tool", name, "argsLen", len(args), "outLen", len(res.Output), "isErr", res.IsErr, "elapsed", time.Since(toolStart))
	return res
}

func (e *Engine) appendToolResult(branchID, callID, output string, isErr bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.branches[branchID]
	if !ok {
		return
	}
	// 归档封存：跑中被归档后消息不再追加（与 setStatus 同口径，只有 ArchiveBranch 能解封）。
	if b.Status == session.StatusArchived {
		return
	}
	b.Messages = append(b.Messages, session.Message{
		Role:   "tool",
		Blocks: []session.Block{{Kind: "toolresult", ToolID: callID, Text: output, IsErr: isErr}},
	})
	e.saveOneLocked(b)
}
