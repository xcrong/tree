package engine

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// Engine 是最小可用后端链：prompt→runLoop。
// 单 Thread 串行；工具锁按 thread 独立（同 thread 写互斥读并行，不跨 thread 共享）；取消 DFS；失败重试该 Thread；写先存 Diff。
// 工具全自动放行，无审批。
type Engine struct {
	mu         sync.Mutex
	threads    map[string]*domain.Thread
	subThreads map[string]*domain.SubThread
	branches   map[string]*domain.Branch
	running    map[string]bool
	locks      map[string]*sync.Mutex
	cancels    map[string]context.CancelFunc
	// restarting 为 true 时（线上 bin 更新重启收尾，见 restart.go PrepareRestart）：
	// 新 prompt/steer/spawn 一律拒，取消落 interrupted 而非 cancelled，
	// 子唤醒父只追加 done 不起新 loop，保证 syscall.Exec 前盘面干净。
	restarting atomic.Bool
	repoLocks  map[string]*sync.RWMutex // key 恒为 thread:ID，每 thread 独立一把，不跨 thread 共享

	// pendingSteer 暂存工具批次未闭合时收到的 steer 块（见 steer.go hasOpenToolBatch）：
	// user 消息若插在 assistant toolcall 与 toolresult 之间，下一请求与压缩切点都会出现无主结果。
	pendingSteer map[string][]domain.Block

	provider providers.Provider
	provMu   sync.RWMutex // provider 热切换锁：切换只影响新 turn，在跑 turn 保持旧实现
	registry *tools.Registry
	bus      *transport.EventBus

	// 分模型绑定（见 provider_binding.go）：resolver 按供应商+模型构建并缓存
	// （端点格式绑模型，同一供应商不同模型可走不同协议实现），工种默认绑定给SubThread。
	bindingMu     sync.Mutex
	resolver      func(providerID, model string) (providers.Provider, error)
	providerCache map[providerModelKey]providers.Provider
	kindDefaults  map[domain.ThreadKind]ProviderRef

	idSeq   atomic.Int64
	taskSeq atomic.Int64
	// branchSeq 是Branch br_N 序列（与Thread th_ 序列互斥）。
	branchSeq atomic.Int64

	// persisted 是各Thread已落盘到 thread.jsonl 的消息条数（新布局消息流只追加）：
	// save 时只追加内存中超出该计数的尾部，计数随成功追加推进；
	// Revert 截断后内存短于计数，下次 save 走显式压实对齐。
	// 由 e.mu 保护；LoadThreads 按载入条数初始化。
	persisted map[string]int

	// storeDir Thread落盘目录（见 persist.go）；空=未启用，变异点保存为 no-op。
	storeDir string

	// codestores 是 codemode store()/load() 的跨调用内存层（threadID → key → JSON 值）：
	// storeDir 非空时经 <threadDir>/codemode/store.json 落盘并懒加载，重启后免丢；
	// codestoreLoaded 记录已尝试过磁盘加载的Thread，防每次调用重读盘。
	// 独立锁而非复用 e.mu：VM 执行期间不持Thread 锁，这里只护两张表自身。
	codestoreMu     sync.Mutex
	codestores      map[string]map[string]any
	codestoreLoaded map[string]bool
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
		threads:         map[string]*domain.Thread{},
		subThreads:      map[string]*domain.SubThread{},
		branches:        map[string]*domain.Branch{},
		running:         map[string]bool{},
		locks:           map[string]*sync.Mutex{},
		cancels:         map[string]context.CancelFunc{},
		repoLocks:       map[string]*sync.RWMutex{},
		pendingSteer:    map[string][]domain.Block{},
		provider:        p,
		registry:        reg,
		bus:             bus,
		providerCache:   map[providerModelKey]providers.Provider{},
		kindDefaults:    map[domain.ThreadKind]ProviderRef{},
		persisted:       map[string]int{},
		codestores:      map[string]map[string]any{},
		codestoreLoaded: map[string]bool{},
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

// convHandle 是 Thread/SubThread 在 e.mu 内的统一操作面（内部 adapter）：
// 字段指针直达Thread本体，save 闭包保留原 saveThread/SubThreadLocked 落盘口径，
// 调用方须持有 e.mu（与 save*Locked 同约定）。
type convHandle struct {
	id       string
	isSub    bool
	kind     domain.ThreadKind
	msgs     *[]domain.Message
	status   *domain.Status
	summary  *string
	draft    *string
	ws       []domain.Workspace
	parentID string
	branchID string
	save     func()
}

// convLocked 按 ID 取统一句柄（调用方须持有 e.mu）；不存在回 ok=false。
func (e *Engine) convLocked(id string) (convHandle, bool) {
	if t, ok := e.threads[id]; ok {
		return convHandle{id: id, kind: t.Kind, msgs: &t.Messages, status: &t.Status, summary: &t.Summary, draft: &t.Draft, ws: t.Workspaces, branchID: t.BranchID, save: func() { e.saveThreadLocked(t) }}, true
	}
	if s, ok := e.subThreads[id]; ok {
		return convHandle{id: id, isSub: true, kind: s.Kind, msgs: &s.Messages, status: &s.Status, summary: &s.Summary, draft: &s.Draft, ws: s.Workspaces, parentID: s.ParentThreadID, branchID: s.BranchID, save: func() { e.saveSubThreadLocked(s) }}, true
	}
	return convHandle{}, false
}

// stampMsg 给消息盖落盘时间章（RFC3339 UTC）：At 已有时不覆盖
// （appendAssistant 先盖章再经 appendMessageLocked 追加，防止返回值副本丢时间）。
func stampMsg(m domain.Message) domain.Message {
	if m.At == "" {
		m.At = time.Now().UTC().Format(time.RFC3339)
	}
	return m
}

// appendMessageLocked 归档封存守卫 + 追加一条消息 + 落盘（appendAssistant/appendToolResult 共用）。
func (e *Engine) appendMessageLocked(h convHandle, m domain.Message) bool {
	if *h.status == domain.StatusArchived {
		return false
	}
	*h.msgs = append(*h.msgs, stampMsg(m))
	h.save()
	return true
}

// setArchivedLocked 置Thread archived/pending 并落盘（ArchiveThread/SubThread 共用），回是否真变了。
func (e *Engine) setArchivedLocked(id string, want domain.Status) bool {
	h, ok := e.convLocked(id)
	if !ok || *h.status == want {
		return false
	}
	*h.status = want
	h.save()
	return true
}

// deleteConvsLocked 从各内存表摘除Thread（调用方须持有 e.mu）；落盘目录由 deleteDirsLocked 另删。
func (e *Engine) deleteConvsLocked(ids ...string) {
	for _, id := range ids {
		delete(e.persisted, id)
		delete(e.cancels, id)
		delete(e.running, id)
		delete(e.pendingSteer, id)
		delete(e.locks, id)
		delete(e.threads, id)
		delete(e.subThreads, id)
	}
	// codemode 跨调用内存 store 也按 threadID 索引：删除/级联删后必须同步摘除，
	// 否则进程内仍残留已删 Thread 的数据，且磁盘新路径已随目录删除。
	e.codestoreMu.Lock()
	for _, id := range ids {
		delete(e.codestores, id)
		delete(e.codestoreLoaded, id)
	}
	e.codestoreMu.Unlock()
}

// deleteDirsLocked 逐个删Thread落盘目录并汇总首错（调用方须持有 e.mu；storeDir 空时跳过）。
func (e *Engine) deleteDirsLocked(ids []string) error {
	if e.storeDir == "" {
		return nil
	}
	var firstErr error
	for _, id := range ids {
		if err := domain.DeleteThreadDir(e.storeDir, id); err != nil {
			slog.Warn("Thread删盘失败", "thread", id, "err", logging.ErrText(err, 200))
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// detachSubLocked 把SubThread从父 Thread.Children 摘除并落盘父Thread（删除收尾共用，调用方须持有 e.mu）。
func (e *Engine) detachSubLocked(subID, parentID string) {
	p, ok := e.threads[parentID]
	if !ok {
		return
	}
	kept := make([]string, 0, len(p.Children))
	for _, cid := range p.Children {
		if cid != subID {
			kept = append(kept, cid)
		}
	}
	p.Children = kept
	e.saveThreadLocked(p)
}

// threadLock 取单 Thread 串行锁（Thread 与SubThread共用一套锁表，统一 th_ 前缀不区分）。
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

// repoKey 取同 thread 锁的 key：恒为 thread:ID，彻底忽略 WS。
// 用户已明确选择去共享彻底独立、并发写后果自负：锁只保证同 thread 内
// 并行工具调用互不影响，不跨 thread 共享（同目录多 Thread 不再抢同一把锁）。
func repoKey(_ []domain.Workspace, threadID string) string {
	return "thread:" + threadID
}

// repoLockByKey 按 key 取锁（e.mu 内建锁，不做 IO，可持 e.mu 调）。
// key 即 thread:ID，每 thread 独立一把（repoLocks 字段保留仅作兼容容器）。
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

// CreateThread 建 Thread（跑主 agent 的单位）。
// title 为空/空白时回退 DefaultThreadTitle（runLoop 起手并行 LLM 精修，保持 NewThread 等 LLM 回来再更新）。
// 仅测试便利入口，生产走 CreateThreadWithProviderEffort。
func (e *Engine) CreateThread(ctx context.Context, title string, ws []domain.Workspace) domain.Thread {
	return e.CreateThreadWithProvider(ctx, title, ws, "", "")
}

// CreateThreadWithProvider 同 CreateThread 并支持显式供应商/模型绑定。
// Thread 只存显式（不物化工种默认）：父 Thread 模型走底栏（显式 > 快照），
// 工种默认只给 SubThread 用，避免父 Thread 误用 Worker 模型。
// 仅测试便利入口，生产走 CreateThreadWithProviderEffort。
func (e *Engine) CreateThreadWithProvider(ctx context.Context, title string, ws []domain.Workspace, providerID, model string) domain.Thread {
	return e.CreateThreadWithProviderEffort(ctx, title, ws, providerID, model, "")
}

// CreateThreadWithProviderEffort 同 CreateThreadWithProvider 并支持显式思考强度（存规范化值，空=自动）。
func (e *Engine) CreateThreadWithProviderEffort(_ context.Context, title string, ws []domain.Workspace, providerID, model, thinkingEffort string) domain.Thread {
	e.mu.Lock()
	defer e.mu.Unlock()
	if strings.TrimSpace(title) == "" {
		title = domain.DefaultThreadTitle
	}
	t := &domain.Thread{
		ID:             e.nextThreadID(),
		Kind:           domain.KindWorker,
		Title:          title,
		Status:         domain.StatusPending,
		Workspaces:     domain.CloneWorkspaces(ws),
		ProviderID:     providerID,
		Model:          model,
		ThinkingEffort: providers.NormalizeEffort(thinkingEffort),
	}
	e.threads[t.ID] = t
	e.saveThreadLocked(t)
	e.bus.Publish(transport.Event{Type: transport.EventThreadCreated, ThreadID: t.ID, Payload: title})
	return *t
}

// DeleteThread 级联删Thread与其SubThread：每Thread map 摘除 + 落盘文件删；只对根做父摘除（本层即根）。
// 归档Thread可删（删即清盘）。
// 通过检查后 cancelDFS 中断整棵运行；Thread内任一 running（含调用时 running 标记）则整单拒绝。
// 文件不存在视为已删；文件删失败只 warn 记首错返回（map 照删，供 UI 提示后重试不管）。
// 跑中禁删：只取根锁 TryLock 快拒（不逐个加锁防死锁），失败报“正在跑”（与 Prompt 同口径），
// e.mu 内再查整棵 running 标记（与 Prompt/Revert 双重口径一致），防删 map/文件与 runLoop 并发竞态。
// 事件：每被删Thread各发一条 deleted（先子后父，供前端逐个摘除），Payload 沿用无 Payload 口径。
func (e *Engine) DeleteThread(threadID string) error {
	l := e.threadLock(threadID)
	if !l.TryLock() {
		slog.Warn("delete 拒绝：Thread串行中", "thread", threadID)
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
			return fmt.Errorf("子树中有正在跑的Thread，稍后重试")
		}
	}
	e.cancelDFS(threadID)
	firstErr := e.deleteDirsLocked(order)
	branchID := t.BranchID
	e.detachThreadFromBranchLocked(threadID)
	e.deleteConvsLocked(order...)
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

// DeleteSubThread 删单个SubThread：map 摘除 + 落盘文件删 + 父 Thread Children 摘除。
// 跑中禁删（TryLock 快拒 + running 双重检查，与 Prompt 同口径）；不存在报错；文件幂等。
// 事件：单条 thread.deleted，带父 Thread 与Branch。
func (e *Engine) DeleteSubThread(subID string) error {
	l := e.threadLock(subID)
	if !l.TryLock() {
		slog.Warn("delete 拒绝：SubThread串行中", "thread", subID)
		return fmt.Errorf("SubThread %s 正在跑，稍后重试", subID)
	}
	defer l.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.subThreads[subID]
	if !ok {
		return fmt.Errorf("SubThread %s 不存在", subID)
	}
	if e.running[subID] {
		slog.Warn("delete 拒绝：SubThread串行中", "thread", subID)
		return fmt.Errorf("SubThread %s 正在跑，稍后重试", subID)
	}
	if cancel, ok := e.cancels[subID]; ok {
		cancel()
	}
	parentID := s.ParentThreadID
	branchID := s.BranchID
	var delErr error
	if e.storeDir != "" {
		if err := domain.DeleteThreadDir(e.storeDir, subID); err != nil {
			slog.Warn("SubThread删盘失败", "thread", subID, "err", logging.ErrText(err, 200))
			delErr = err
		}
	}
	e.deleteConvsLocked(subID)
	e.detachSubLocked(subID, parentID)
	e.bus.Publish(transport.Event{Type: transport.EventThreadDeleted, ThreadID: subID, ParentThreadID: parentID, BranchID: branchID})
	return delErr
}

// ArchiveThread 标 archived/取消归档：归档中断本Thread及SubThread运行（子由各自 runLoop 落
// cancelled，尾态被 setStatus 的 archived 守卫吃掉），并级联归档整棵子树；文件留盘。
// 级联必须做：父在侧栏隐藏后，SubThread的 parentThreadId 找不到父，会被当顶层行漏出来
// （孤儿），必须与 Delete 同口径整棵子树一起翻状态。取消归档把子树里 archived 的
// Thread一并解封回 pending（状态只有单值，归档前的终态无从恢复，与单Thread归档同口径）。
// 归档后 Prompt 禁发、禁开子（灰掉）；只有本方法能解封，
// runLoop 尾态经 setStatus 守卫不得覆盖 archived。
// 与 Delete 区分：Delete 只取消本Thread且跑中禁删（TryLock 快拒）；Archive 允许跑中
// 归档（中断语义），故故意不取Thread 锁，快拒会卡死“归档跑中任务”主流程。
// 跑中归档后消息不再追加由 appendAssistant/appendToolResult/runTools 入口守卫保证。
func (e *Engine) ArchiveThread(threadID string, archived bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.threads[threadID]
	if !ok {
		return fmt.Errorf("Thread %s 不存在", threadID)
	}
	want := domain.StatusArchived
	if !archived {
		want = domain.StatusPending
	}
	// 先按父→子 DFS 收集子树（SubThread children 恒空，仍走 DFS 与 Delete 同口径、防重访）。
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
	for _, id := range ids {
		if e.setArchivedLocked(id, want) {
			changed = append(changed, id)
		}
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

// ArchiveSubThread 标SubThread archived/取消归档：语义与 ArchiveThread 一致（中断自身运行，文件留盘）。
// 归档后 Prompt 禁发；只有本方法能解封。
func (e *Engine) ArchiveSubThread(subID string, archived bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.subThreads[subID]
	if !ok {
		return fmt.Errorf("SubThread %s 不存在", subID)
	}
	want := domain.StatusArchived
	if !archived {
		want = domain.StatusPending
	}
	if s.Status == want {
		return nil
	}
	if archived {
		e.cancelDFS(subID)
	}
	e.setArchivedLocked(subID, want)
	e.bus.Publish(transport.Event{Type: transport.EventThreadArchived, ThreadID: subID, BranchID: s.BranchID, Payload: archived})
	return nil
}

// GetThread 取Thread快照。
func (e *Engine) GetThread(id string) (domain.Thread, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.threads[id]
	if !ok {
		return domain.Thread{}, false
	}
	return *t, true
}

// GetSubThread 取SubThread快照。
func (e *Engine) GetSubThread(id string) (domain.SubThread, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.subThreads[id]
	if !ok {
		return domain.SubThread{}, false
	}
	return *s, true
}

// BlockInput 是有序块输入（与 transport.BlockInput 同形，engine 侧别名）：
// text 块带 Text，image 块带 ImageID（附件 ID，经 OpenAttachment 反查 mime）。
type BlockInput = transport.BlockInput

// Prompt 追加用户消息并起 runLoop（Thread 与SubThread共用入口，按 ID 分流）。单Thread串行：已在跑则拒绝。
// 用 TryLock 快拒：runLoop 全程持有Thread 锁，阻塞 Lock 会卡住 UI 线程，
// 必须立即返回“正在跑”而不是等一整个流式循环。
// 单 text 块最小情形：等价于 PromptBlocks(ctx, threadID, [{Kind:"text", Text:text}])。
// 仅测试便利入口，生产走 PromptBlocks。
func (e *Engine) Prompt(ctx context.Context, threadID, text string) (string, error) {
	return e.PromptBlocks(ctx, threadID, []BlockInput{{Kind: "text", Text: text}})
}

// buildOrderedBlocksLocked 把 inputs 按文档顺序组为落盘块：text 块判空用 TrimSpace，
// 落盘去尾留头（TrimRight 只去右侧空白，保留开头空格与缩进），
// image 块 {Kind:"image", Name:attID, Args:mime(经 OpenAttachment 反查), Text:""}，空 text 块丢弃。
// 调用方须持有 e.mu（读 e.storeDir）。kind 非法/空附件 ID/附件读不到均返回含“附件”的中文错；
// 组完为空（无有效块）返回含“空/附件”的中文错（400 口径）。
func (e *Engine) buildOrderedBlocksLocked(threadID string, inputs []BlockInput) ([]domain.Block, error) {
	out := make([]domain.Block, 0, len(inputs))
	for _, in := range inputs {
		switch in.Kind {
		case "text":
			// 判空 TrimSpace（纯空白丢弃），落盘只 TrimRight 去右侧空白，
			// 保留开头空格与缩进（代码块/排版敏感输入不被剥头）。
			if strings.TrimSpace(in.Text) == "" {
				continue
			}
			out = append(out, domain.Block{Kind: "text", Text: strings.TrimRight(in.Text, " \t\r\n\v\f")})
		case "image":
			attID := strings.TrimSpace(in.ImageID)
			if attID == "" {
				return nil, fmt.Errorf("附件图片为空：image 块缺少附件 ID（Thread %s）", threadID)
			}
			if e.storeDir == "" {
				return nil, fmt.Errorf("附件未启用，图片无法读取（Thread %s 请先配置落盘）", threadID)
			}
			_, mime, err := domain.OpenAttachment(e.storeDir, threadID, attID)
			if err != nil {
				return nil, fmt.Errorf("附件图片 %q 读失败: %w", attID, err)
			}
			out = append(out, domain.Block{Kind: "image", Name: attID, Args: mime, Text: ""})
		default:
			return nil, fmt.Errorf("附件块 kind 非法 %q，仅支持 text/image", in.Kind)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("消息为空：至少一段非空文本或一个合法附件图片")
	}
	return out, nil
}

// startTurnLocked 起 turn 的登记尾段（调用方须持 e.mu 且已置 Status=Running）：
// 发 taskID、挂可中断 ctx、登记 running/cancels。落盘与起 goroutine 由调用方做。
func (e *Engine) startTurnLocked(ctx context.Context, threadID string) (context.Context, string) {
	taskID := fmt.Sprintf("task_%d", e.taskSeq.Add(1))
	// 生命周期由 Interrupt/cancelDFS 管理：WithoutCancel 只保留 values（deadline 一并丢弃），
	// 使 UI 断开/上游超时不杀后台任务，再 WithCancel 挂可中断的 cancel。
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	e.cancels[threadID] = cancel
	e.running[threadID] = true
	return runCtx, taskID
}

// prepareTurnLocked 是 Prompt/Steer 共用的受理前半段（调用方须持 e.mu）：
// 归档/工作区校验 → 斜杠展开 → 校验附件块 → 追加 user 消息并清草稿。
// deferInBatch 只在跑中 steer 置 true：工具批次未闭合时改为入队，由 runLoop 在批次收口后补落盘，
// 避免 user 消息把 assistant toolcall 与 toolresult 切开。
// isSub 只影响错误文案的“SubThread”前缀；msgs/draft 经指针回写Thread字段。
// 校验失败返回中文错（调用方负责 slog 与 Unlock，语义与旧四分支逐字一致）。
func (e *Engine) prepareTurnLocked(op, threadID string, isSub bool, ws []domain.Workspace, inputs []BlockInput, archived, deferInBatch bool, msgs *[]domain.Message, draft *string) error {
	label := ""
	if isSub {
		label = "SubThread"
	}
	if archived {
		slog.Warn(op+" 拒绝："+label+"已归档", "thread", threadID)
		if isSub {
			return fmt.Errorf("SubThread %s 已归档，取消归档后可发", threadID)
		}
		return fmt.Errorf("Thread %s 已归档，取消归档后可发", threadID)
	}
	if len(ws) == 0 {
		slog.Warn(op+" 拒绝："+label+"未绑定工作区", "thread", threadID)
		return fmt.Errorf("Thread未绑定工作区，请先绑定后再发")
	}
	expanded, err := e.expandSlashInputs(ws, inputs)
	if err != nil {
		slog.Warn(op+" 拒绝：未知斜杠命令", "thread", threadID, "err", err.Error())
		return err
	}
	blocks, err := e.buildOrderedBlocksLocked(threadID, expanded)
	if err != nil {
		slog.Warn(op+" 拒绝：附件非法", "thread", threadID, "err", err.Error())
		return err
	}
	if deferInBatch && hasOpenToolBatch(*msgs) {
		e.pendingSteer[threadID] = append(e.pendingSteer[threadID], blocks...)
		*draft = ""
		slog.Info("steer 延后到工具批次收口", "thread", threadID)
		return nil
	}
	// 先补落此前批次内延后的 steer/done，保 user 消息顺序（turn 终态已落盘，此处只兜残余）。
	e.flushPendingSteerLocked(threadID)
	*msgs = append(*msgs, stampMsg(domain.Message{Role: "user", Blocks: blocks}))
	// 发送即清草稿：与消息同一次 save，前端清编辑器后不被补拉复活。
	*draft = ""
	return nil
}

// PromptBlocks 是唯一图文入口：接受真正的有序块（Notion 式），按文档顺序落盘。
// 校验：至少一段非空 text 或一个合法 image 块，否则中文错（含空/附件，400 口径）；
// image 块逐个经 OpenAttachment 反查 mime，非法直接中文错（400 口径含附件/图片）；
// Thread/SubThread 双分支追加 user 消息，成功走现有 saveThreadLocked/runLoop 路。
func (e *Engine) PromptBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error) {
	if e.restarting.Load() {
		return "", fmt.Errorf("服务正在更新重启，请稍后重试")
	}
	textLen := 0
	for _, in := range inputs {
		if in.Kind == "text" {
			textLen += len(in.Text)
		}
	}
	l := e.threadLock(threadID)
	if !l.TryLock() {
		slog.Warn("prompt 拒绝：Thread串行中", "thread", threadID, "textLen", textLen)
		return "", fmt.Errorf("Thread %s 正在跑，单 Thread 串行", threadID)
	}
	defer l.Unlock()
	e.mu.Lock()
	if t, ok := e.threads[threadID]; ok {
		// 归档判定须先于 running（跑中归档合法，旧口径先回已归档）。
		if t.Status == domain.StatusArchived {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：已归档", "thread", threadID)
			return "", fmt.Errorf("Thread %s 已归档，取消归档后可发", threadID)
		}
		if e.running[threadID] {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：Thread串行中", "thread", threadID, "textLen", textLen)
			return "", fmt.Errorf("Thread %s 正在跑，单 Thread 串行", threadID)
		}
		if err := e.prepareTurnLocked("prompt", threadID, false, t.Workspaces, inputs, t.Status == domain.StatusArchived, false, &t.Messages, &t.Draft); err != nil {
			e.mu.Unlock()
			return "", err
		}
		t.Status = domain.StatusRunning
		runCtx, taskID := e.startTurnLocked(ctx, threadID)
		e.saveThreadLocked(t)
		e.mu.Unlock()

		slog.Info("prompt 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
		go e.runLoop(runCtx, threadID, taskID)
		return taskID, nil
	}
	if s, ok := e.subThreads[threadID]; ok {
		if s.Status == domain.StatusArchived {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：SubThread已归档", "thread", threadID)
			return "", fmt.Errorf("SubThread %s 已归档，取消归档后可发", threadID)
		}
		if e.running[threadID] {
			e.mu.Unlock()
			slog.Warn("prompt 拒绝：SubThread串行中", "thread", threadID, "textLen", textLen)
			return "", fmt.Errorf("SubThread %s 正在跑，单 Thread 串行", threadID)
		}
		if err := e.prepareTurnLocked("prompt", threadID, true, s.Workspaces, inputs, s.Status == domain.StatusArchived, false, &s.Messages, &s.Draft); err != nil {
			e.mu.Unlock()
			return "", err
		}
		s.Status = domain.StatusRunning
		runCtx, taskID := e.startTurnLocked(ctx, threadID)
		e.saveSubThreadLocked(s)
		e.mu.Unlock()

		slog.Info("prompt 已受理", "thread", threadID, "task", taskID, "textLen", textLen)
		go e.runLoop(runCtx, threadID, taskID)
		return taskID, nil
	}
	e.mu.Unlock()
	slog.Warn("prompt 拒绝：Thread不存在", "thread", threadID, "known", len(e.threads)+len(e.subThreads))
	return "", fmt.Errorf("Thread %s 不存在", threadID)
}

// Interrupt 取消运行：Thread ID 则中断自身及全部SubThread；SubThread ID 则只中断自身。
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

// Revert 截断消息到光标并清 Diff（Diff 只是写审计快照，非文件快照，清即丢审计行）。
func (e *Engine) Revert(threadID string, keepMsgs int) error {
	l := e.threadLock(threadID)
	if !l.TryLock() {
		slog.Warn("revert 拒绝：Thread串行中", "thread", threadID)
		return fmt.Errorf("Thread %s 正在跑，稍后重试", threadID)
	}
	defer l.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	// runLoop 起后先置 running 再异步抢Thread 锁：TryLock 成功也须再查 running，
	// 否则快拒窗口漏检（与 Prompt 双重口径一致）。
	if e.running[threadID] {
		slog.Warn("revert 拒绝：Thread串行中", "thread", threadID)
		return fmt.Errorf("Thread %s 正在跑，稍后重试", threadID)
	}
	if t, ok := e.threads[threadID]; ok {
		if t.Status == domain.StatusArchived {
			return fmt.Errorf("Thread %s 已归档，取消归档后可改", threadID)
		}
		if keepMsgs < 0 || keepMsgs > len(t.Messages) {
			return fmt.Errorf("keepMsgs %d 越界", keepMsgs)
		}
		if keepMsgs > 0 && keepMsgs < len(t.Messages) && t.Messages[keepMsgs].Role != "user" {
			return fmt.Errorf("keepMsgs %d 不在 turn 起点", keepMsgs)
		}
		t.Messages = append([]domain.Message(nil), t.Messages[:keepMsgs]...)
		// 回滚上下文：批次内入队的 steer/done 一并丢弃，防下次发消息时落到截断尾部之后。
		delete(e.pendingSteer, threadID)
		t.Diff = nil
		t.Status = domain.StatusPending
		e.saveThreadLocked(t)
		return nil
	}
	if s, ok := e.subThreads[threadID]; ok {
		if s.Status == domain.StatusArchived {
			return fmt.Errorf("SubThread %s 已归档，取消归档后可改", threadID)
		}
		if keepMsgs < 0 || keepMsgs > len(s.Messages) {
			return fmt.Errorf("keepMsgs %d 越界", keepMsgs)
		}
		if keepMsgs > 0 && keepMsgs < len(s.Messages) && s.Messages[keepMsgs].Role != "user" {
			return fmt.Errorf("keepMsgs %d 不在 turn 起点", keepMsgs)
		}
		s.Messages = append([]domain.Message(nil), s.Messages[:keepMsgs]...)
		delete(e.pendingSteer, threadID)
		s.Diff = nil
		s.Status = domain.StatusPending
		e.saveSubThreadLocked(s)
		return nil
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}

func (e *Engine) setStatus(id string, s domain.Status) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.threads[id]; ok {
		// 归档封存：只有 Archive 方法能解封，runLoop 成功/失败/取消尾态不得覆盖。
		if t.Status == domain.StatusArchived && s != domain.StatusArchived {
			return
		}
		t.Status = s
		e.saveThreadLocked(t)
		return
	}
	if sub, ok := e.subThreads[id]; ok {
		if sub.Status == domain.StatusArchived && s != domain.StatusArchived {
			return
		}
		sub.Status = s
		e.saveSubThreadLocked(sub)
	}
}

// addUsage 累计用量进 Thread/SubThread 元数据并落盘（多轮 tool 迭代累加）。
// prov.Stream 回调里调（此时未持 e.mu，加锁安全）；失败只 warn 不影响主流程。
// Usage 累加存累计；LastInputTokens 覆盖存当前窗口真值（容量树 Used 与 compact 阈值即读此）；
// LastTPS 覆盖为本次流的输出生成速度（elapsed=调用方自 provStart 的流时长），无输出或无时长不更新。
func (e *Engine) addUsage(id string, u providers.Usage, elapsed time.Duration) {
	if u.InputTokens == 0 && u.OutputTokens == 0 && u.CachedTokens == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.threads[id]; ok {
		t.Usage.InputTokens += u.InputTokens
		t.Usage.OutputTokens += u.OutputTokens
		t.Usage.CachedTokens += u.CachedTokens
		if u.InputTokens > 0 {
			t.LastInputTokens = u.InputTokens
		}
		if elapsed > 0 && u.OutputTokens > 0 {
			t.Usage.LastTPS = float64(u.OutputTokens) / elapsed.Seconds()
		}
		e.saveThreadLocked(t)
		return
	}
	if s, ok := e.subThreads[id]; ok {
		s.Usage.InputTokens += u.InputTokens
		s.Usage.OutputTokens += u.OutputTokens
		s.Usage.CachedTokens += u.CachedTokens
		if u.InputTokens > 0 {
			s.LastInputTokens = u.InputTokens
		}
		if elapsed > 0 && u.OutputTokens > 0 {
			s.Usage.LastTPS = float64(u.OutputTokens) / elapsed.Seconds()
		}
		e.saveSubThreadLocked(s)
	}
}
