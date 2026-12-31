package engine

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/logging"
)

// Thread 持久化胶水：Store 实现在 internal/domain/store.go（选 domain 而非 engine，
// 因为 Thread 类型在 internal/domain，engine 本就依赖 internal/domain，无循环；transport 接口不动）。
// New 签名保持不变（headless 单测直调）：SetStoreDir+LoadThreads 由 main 组装时调。
// storeDir 为空时所有落盘均为 no-op，老单测行为不变。

// SetStoreDir 指定Thread目录（~/.local/share/tree/threads，见 domain.ThreadsDir）并打开状态库。
// 打开失败只记在 storeOpenErr、state=nil（不落盘，业务不崩），但错误不丢：
// LoadThreads 必须据此报错——「库打不开」曾被当成「库为空」，新线程从 th_1 重号覆写盘上历史。
// 若目录切换先关旧库。
func (e *Engine) SetStoreDir(dir string) {
	e.FlushToolUsage()
	e.mu.Lock()
	defer e.mu.Unlock()
	var st *domain.StateStore
	var openErr error
	if dir != "" {
		st, openErr = domain.OpenStateStore(dir)
		if openErr != nil {
			slog.Warn("状态库打开失败，不启用持久化", "dir", dir, "err", logging.ErrText(openErr, 200))
			st = nil
		}
	}
	old := e.state
	e.storeDir = dir
	e.state = st
	e.storeOpenErr = openErr
	if old != nil {
		_ = old.Close()
	}
	// 实例盐随状态库走：库在就用库里的（首次生成落盘，跨重启不变），库不可用退回进程内随机盐。
	e.ensureSessionSalt(st)
}

// StoreDir 返回当前Thread目录（空=未启用持久化）。
func (e *Engine) StoreDir() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.storeDir
}

// StateStore 返回当前 bbolt 状态库句柄（nil=未启用）。
func (e *Engine) StateStore() *domain.StateStore {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state
}

// CloseStateStore 释放状态库句柄（幂等；同目录共享计数由 domain 维护）。
func (e *Engine) CloseStateStore() error {
	// 日历 ticker 与状态库同生命周期（serve Shutdown 经此关闭）：先停 ticker，
	// 防它在库关后还查到期投递。停后 EnsureSuperThread 可再启动。
	e.stopSuperCalendar()
	e.FlushToolUsage()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state == nil {
		return nil
	}
	st := e.state
	e.state = nil
	return st.Close()
}

// threadSpillDir 返回该 Thread 的 tool-outputs 目录；Thread 目录不存在（已删/尚未落盘）
// 时回空，调用方退系统临时目录，避免 trim 竞态把已删 Thread 的目录重新建出来。
func (e *Engine) threadSpillDir(threadID string) string {
	dir, err := domain.ThreadToolOutputDir(e.StoreDir(), threadID)
	if err != nil {
		return ""
	}
	info, err := os.Stat(filepath.Dir(dir))
	if err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

// ListThreads 返回 Thread 快照，按 th_N 数字序排（末尾即最新，供 main 恢复 active）。
// includeArchived=false 默认隐藏已归档（侧栏同口径）；true 查全量（供取消归档/恢复）。
func (e *Engine) ListThreads(includeArchived bool) []domain.Thread {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]domain.Thread, 0, len(e.threads))
	for _, t := range e.threads {
		if !includeArchived && t.Status == domain.StatusArchived {
			continue
		}
		cp := *t
		cp.BgJobs = append([]domain.BackgroundJob(nil), t.BgJobs...)
		cp.MessageCount = e.messageCountLocked(cp.ID)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return domain.CompareThreadID(out[i].ID, out[j].ID) < 0 })
	return out
}

// ListSubThreads 返回SubThread快照，按 th_N 数字序排（与 ListThreads 同口径）。
func (e *Engine) ListSubThreads(includeArchived bool) []domain.SubThread {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]domain.SubThread, 0, len(e.subThreads))
	for _, s := range e.subThreads {
		if !includeArchived && s.Status == domain.StatusArchived {
			continue
		}
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return domain.CompareThreadID(out[i].ID, out[j].ID) < 0 })
	return out
}

// messageCountLocked 取消息总条数（调用方须持 e.mu）：已载入用 len(Messages)，否则用盘上计数。
func (e *Engine) messageCountLocked(id string) int {
	if e.msgsLoaded[id] {
		if t, ok := e.threads[id]; ok {
			return len(t.Messages)
		}
		if s, ok := e.subThreads[id]; ok {
			return len(s.Messages)
		}
	}
	return e.persisted[id]
}

// registerNewConvLocked 登记新建的 Thread/SubThread 到懒载入账本：
// 新会话的消息本就在内存（空或分叉前缀）且盘上尚无消息流，故标已载入、已落盘计数为 0。
// 调用方须持 e.mu。
func (e *Engine) registerNewConvLocked(id string) {
	e.msgsLoaded[id] = true
	e.bigLoaded[id] = true
	e.persisted[id] = 0
}

// seedMsgsLedgerLocked 在 LoadThreads 里登记一条从状态库恢复的会话的消息账本（调用方须持 e.mu）。
// 「消息流是否已载入」不能由 MessageCount 推断：写入顺序是先 append jsonl（含 fsync）再提交
// bbolt 轻头，DB 提交失败或进程死在两次提交之间，DB 计数会停在旧值（最坏 0），盘上 jsonl 才是
// 消息真相。故 MessageCount==0 时做一次不反序列化的盘面核对：
//   - 盘上也确无消息（零消息会话常态，空文件直接回 0）才标已载入（内存空流即真相）；
//   - 盘上有 N 行则计数校成 N、保持未载入，由首次 ensureMsgsLocked 读盘校正，不改写已有行。
//
// 核对只跑在 MessageCount==0 的线程上（零消息新线程，空文件走 Stat 快路），
// 启动热路径不做全量消息解码。
func (e *Engine) seedMsgsLedgerLocked(id string, metaCount int) {
	e.persisted[id] = metaCount
	if metaCount > 0 {
		// 计数非 0 说明曾有消息，必走按需载入（陈旧计数由 ensureMsgsLocked 校正）。
		e.msgsLoaded[id] = false
		return
	}
	n, err := domain.CountThreadMessages(e.storeDir, id)
	if err != nil {
		// 读不出盘面就不敢认定内存空流是真相，按未载入处理（首次访问再试）。
		slog.Warn("Thread 消息流核对失败，按未载入处理", "thread", id, "err", logging.ErrText(err, 200))
		e.msgsLoaded[id] = false
		return
	}
	e.persisted[id] = n
	e.msgsLoaded[id] = n == 0
	if n > 0 {
		slog.Warn("状态库计数为 0 但盘上有消息流，已按盘面校正", "thread", id, "diskMsgs", n)
	}
}

// ThreadExists 只判存在性，不载入消息（供存在性校验/动作分发）。
func (e *Engine) ThreadExists(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, okT := e.threads[id]
	_, okS := e.subThreads[id]
	return okT || okS
}

// GetThreadMeta 取轻量 Thread 元数据快照（不载入消息；MessageCount 盖为真实条数）。
func (e *Engine) GetThreadMeta(id string) (domain.Thread, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.threads[id]
	if !ok {
		return domain.Thread{}, false
	}
	cp := *t
	cp.Messages = nil
	cp.BgJobs = append([]domain.BackgroundJob(nil), t.BgJobs...)
	cp.MessageCount = e.messageCountLocked(id)
	return cp, true
}

// GetSubThreadMeta 取轻量 SubThread 元数据快照（不载入消息；MessageCount 盖为真实条数）。
func (e *Engine) GetSubThreadMeta(id string) (domain.SubThread, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.subThreads[id]
	if !ok {
		return domain.SubThread{}, false
	}
	cp := *s
	cp.Messages = nil
	cp.MessageCount = e.messageCountLocked(id)
	return cp, true
}

// LoadThreads 从 storeDir 恢复Thread与SubThread，并把 idSeq 置为 max(现存行最大号, ID 高水位)。
// includeArchived=false 默认跳过已归档（侧栏默认隐藏同口径）；true 查全量。
// 坏目录整目录跳过（store 层已定）；已删=目录没了，LoadAllMeta 见不到即跳过。
// nextThreadID 是 Add(1) 后用值，故存 max 即可让新Thread=th_{max+1}；
// 上次 running 的Thread已随进程死亡，统一标 interrupted 待 ResumeInterrupted 按尾部形状修复后续跑
// （不按 pending：pending 分不清“从未启动”与“被重启打断”，续跑标记会丢）。
//
// storeDir 非空时的可读性是硬要求：状态库打不开/读不出必须返回 error，
// 不得返回 nil 让上层以空集启动（空集 ⇒ idSeq 从 0 起 ⇒ 新线程从 th_1 重号）。
// 只有 storeDir == "" 的无持久化路径才走静默空集。
func (e *Engine) LoadThreads(includeArchived bool) error {
	e.mu.Lock()
	dir, st, openErr := e.storeDir, e.state, e.storeOpenErr
	e.mu.Unlock()
	if dir == "" {
		return nil
	}
	if st == nil {
		if openErr == nil {
			return fmt.Errorf("状态库未打开 dir=%s", dir)
		}
		return fmt.Errorf("状态库打开失败 dir=%s: %w", dir, openErr)
	}
	threads, subs, err := st.LoadAllMeta()
	if err != nil {
		return fmt.Errorf("读状态库失败 dir=%s: %w", dir, err)
	}
	highWater, err := st.IDHighWater()
	if err != nil {
		return fmt.Errorf("读线程 ID 高水位失败 dir=%s: %w", dir, err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	// present 是全量盘上存在集（含 includeArchived=false 时未载入内存的归档 Thread）：
	// Branch 剪枝只剔除真正缺盘（已删）的 dangling 边，归档 Thread 的 Branch 关联必须保留，
	// 否则 Sync 回写会把归档 Thread 从 Branch.ThreadIDs 永久抹掉。
	present := make(map[string]bool, len(threads)+len(subs))
	// owners 是盘上 Thread/SubThread 的 Branch 归属表（同样全量含归档，Branch 剪枝要它剪改挂残留）。
	// 与 present 同源从本次 meta 扫描一并建，不再二次扫盘：曾在此处全量扫盘读所有 Thread
	// 只为取 BranchID 却全量反序列化所有消息流，启动峰值随消息总量线性涨（276MB 盘 → 484MB 峰值）。
	owners := make(map[string]string, len(threads)+len(subs))
	for i := range threads {
		present[threads[i].ID] = true
		owners[threads[i].ID] = threads[i].BranchID
	}
	for i := range subs {
		present[subs[i].ID] = true
		owners[subs[i].ID] = subs[i].BranchID
	}
	// Branch 恢复放在灌内存之前：读库失败（坏 Branch 行）必须冒泡成启动失败，且不得改过引擎内存—
	// 否则会以「空 Branch 表」继续跑，后续 Sync 回写把挂空的关联当真相落盘，与 LoadAllMeta
	// 跳过坏行导致剪枝回写同源。
	if err := e.loadBranchesLocked(present, owners); err != nil {
		return fmt.Errorf("读状态库 Branch 失败 dir=%s: %w", dir, err)
	}
	loaded := 0
	for i := range threads {
		t := threads[i]
		if !includeArchived && t.Status == domain.StatusArchived {
			continue
		}
		if t.Status == domain.StatusRunning {
			t.Status = domain.StatusInterrupted
		}
		cp := t
		e.threads[cp.ID] = &cp
		// 未载入时已落盘计数=盘上条数（meta 快照，旧盘数行回退）；
		// MessageCount==0 不得直接认定内存空流是真相（jsonl 才是），见 seedMsgsLedgerLocked。
		e.seedMsgsLedgerLocked(cp.ID, cp.MessageCount)
		loaded++
	}
	for i := range subs {
		s := subs[i]
		if !includeArchived && s.Status == domain.StatusArchived {
			continue
		}
		if s.Status == domain.StatusRunning {
			s.Status = domain.StatusInterrupted
		}
		cp := s
		e.subThreads[cp.ID] = &cp
		e.seedMsgsLedgerLocked(cp.ID, cp.MessageCount)
		loaded++
	}
	// 播种取 max(现存行最大号, 高水位)：高水位只增不减，删线程、迁移跳过的孤儿目录、
	// 行被清空后重开都不回落，新 ID 永不复用旧号。
	seed := domain.MaxThreadNum(threads, subs)
	if highWater > seed {
		seed = highWater
	}
	if seed >= 0 {
		for {
			cur := e.idSeq.Load()
			if int64(seed) <= cur || e.idSeq.CompareAndSwap(cur, int64(seed)) {
				break
			}
		}
	}
	e.ensureTempWorkspacesLocked()
	slog.Info("Thread已恢复", "dir", dir, "count", loaded, "threads", len(threads), "subs", len(subs), "includeArchived", includeArchived)
	return nil
}

// ensureTempWorkspacesLocked 恢复后把临时工作区幂等补建回来：
// 临时目录归 OS 清（重启/定期清理），而进程退出前落的 Thread/Branch 仍指着它，
// 不补建则下一个 turn 的工具或终端会直接 chdir 失败。用户绑定的目录不重建。
// 调用方须持 e.mu；失败只 warn（使用点 DefaultCWD / 终端还会再兜一次）。
func (e *Engine) ensureTempWorkspacesLocked() {
	enc := func(paths ...string) {
		for _, p := range paths {
			if err := domain.EnsureWorkspacePath(p); err != nil {
				slog.Warn("临时工作区补建失败", "path", p, "err", logging.ErrText(err, 200))
			}
		}
	}
	wsPaths := func(ws []domain.Workspace) []string {
		out := make([]string, 0, len(ws))
		for _, w := range ws {
			out = append(out, w.Path)
		}
		return out
	}
	for _, b := range e.branches {
		enc(wsPaths(b.Workspaces)...)
	}
	for _, t := range e.threads {
		enc(wsPaths(t.Workspaces)...)
	}
	for _, s := range e.subThreads {
		enc(wsPaths(s.Workspaces)...)
	}
}

// withTxLocked 把一段多步业务操作包成单个状态库事务（调用方须持有 e.mu，且可能嵌套）：
// 内层 save*Locked / flushStateLocked 只攒脏集合、不落盘，最外层结束时统一 flushStateLocked 一次
// （单 StateDelta / 单 bbolt 事务），避开多步业务跨事务时崩在半挂状态。
// fn 返回 error 时的语义：已标脏的变更照旧提交——与既有单点 save 口径一致（save 只标脏+warn
// 不回滚：内存已改、rev 已 bump，不落盘反而制造「客户端 rev 大于盘上 rev」的裂缝）；
// 需要「失败即整体不留痕」的调用方（删除路径）须自己在 fn 前快照内存、失败后恢复
// （见 loop_threads.go deleteRollback）。
// flush 失败时脏集合保留（下次 Sync 重试），错误返回给调用方；fn 的业务错误优先于 flush 错。
func (e *Engine) withTxLocked(fn func() error) error {
	e.txDepth++
	var err error
	if fn != nil {
		err = fn()
	}
	e.txDepth--
	if e.txDepth > 0 {
		// 内层：脏集合交给最外层提交。
		return err
	}
	if ferr := e.flushStateLocked(); err == nil {
		err = ferr
	}
	return err
}

// flushStateLocked 把脏集合合成单个 StateDelta 一次提交（单事务单 fsync），成功后清空；
// state==nil 时直接清空返回 nil。withTxLocked 内调用只攒脏集合（不提前提交，也不清脏）。
// 调用方须持有 e.mu。
func (e *Engine) flushStateLocked() error {
	if e.state == nil {
		e.clearDirtyLocked()
		return nil
	}
	if e.txDepth > 0 {
		// 批量事务内：任何内层直接调 flush（save*/commitTerminalLocked/Sync）都不许偷跑提交。
		return nil
	}
	if len(e.dirtyThreads) == 0 && len(e.dirtyBig) == 0 && len(e.dirtyBranches) == 0 &&
		len(e.dirtyComments) == 0 && len(e.deletedThreads) == 0 && len(e.deletedBranches) == 0 {
		return nil
	}
	d := domain.StateDelta{
		Big:            make(map[string]domain.ThreadBig),
		Comments:       make(map[string][]domain.Comment, len(e.dirtyComments)),
		DeleteThreads:  make([]string, 0, len(e.deletedThreads)),
		DeleteBranches: make([]string, 0, len(e.deletedBranches)),
	}
	for id := range e.dirtyThreads {
		if e.deletedThreads[id] {
			continue
		}
		if t, ok := e.threads[id]; ok {
			// 已载入时计数由数组派生；计数变了＝明细真被改过，顺手补标 big 脏——
			// 某个写入点漏标 markBigDirtyLocked 也不会在盘上留下「计数 N、明细 M」的漂移。
			if e.bigLoaded[id] && t.SyncQueueCounts() {
				e.dirtyBig[id] = true
			}
			d.Threads = append(d.Threads, *t)
		} else if s, ok := e.subThreads[id]; ok {
			if e.bigLoaded[id] && s.SyncQueueCounts() {
				e.dirtyBig[id] = true
			}
			d.SubThreads = append(d.SubThreads, *s)
		}
	}
	for id := range e.dirtyBig {
		if e.deletedThreads[id] || !e.bigLoaded[id] {
			continue
		}
		var big domain.ThreadBig
		if t, ok := e.threads[id]; ok {
			big = domain.BigOfThread(*t)
		} else if s, ok := e.subThreads[id]; ok {
			big = domain.BigOfSubThread(*s)
		} else {
			continue
		}
		d.Big[id] = big
	}
	for id := range e.dirtyBranches {
		if e.deletedBranches[id] {
			continue
		}
		if b, ok := e.branches[id]; ok {
			d.Branches = append(d.Branches, *b)
		}
	}
	for id, cs := range e.dirtyComments {
		if !e.deletedThreads[id] {
			d.Comments[id] = cs
		}
	}
	for id := range e.deletedThreads {
		d.DeleteThreads = append(d.DeleteThreads, id)
	}
	for id := range e.deletedBranches {
		d.DeleteBranches = append(d.DeleteBranches, id)
	}
	if err := e.state.Apply(d); err != nil {
		return err
	}
	e.stateCommits++
	e.clearDirtyLocked()
	return nil
}

// clearDirtyLocked 清空所有脏集合（调用方须持有 e.mu）。
func (e *Engine) clearDirtyLocked() {
	e.dirtyThreads = map[string]bool{}
	e.dirtyBig = map[string]bool{}
	e.dirtyBranches = map[string]bool{}
	e.dirtyComments = map[string][]domain.Comment{}
	e.deletedThreads = map[string]bool{}
	e.deletedBranches = map[string]bool{}
}

// markConvDirtyLocked 只标 Thread/SubThread 轻头脏（调用方须持有 e.mu）。
// thread_big（Summary/Diff/Draft + 队列明细）不再随每次轻头 save 顺带重写：
// 只有真的改写了它才由 markBigDirtyLocked 标脏，免得 status/rev/unread 这类小改动
// 每次都重 marshal 整块大字节（大 Summary、大 Diff、大 Draft TipTap JSON）。
func (e *Engine) markConvDirtyLocked(id string) {
	if e.state == nil {
		return
	}
	e.dirtyThreads[id] = true
}

// healCountsLocked 读侧校验发现派生计数与明细不符后的自愈落盘：标脏轻头并立即提交
// （在 withTxLocked 内则由最外层统一提交）；只改计数、不碰 thread_big，slog.Warn 由调用方留痕。
// 调用方须持有 e.mu，且内存中的计数已按明细重算。
func (e *Engine) healCountsLocked(id string) {
	e.markConvDirtyLocked(id)
	if err := e.flushStateLocked(); err != nil {
		slog.Warn("派生计数自愈回写失败", "thread", id, "err", logging.ErrText(err, 200))
	}
}

// markBigDirtyLocked 标 thread_big 脏（调用方须持有 e.mu）：只在 Summary/Diff/Draft 或队列明细
// （WakeQueue/BgJobs/PendingSteer）真被改写的变异点调用，随后经既有 save*Locked 落盘。
// bigLoaded 仍是唯一的写回门槛：未载入（含懒载入读盘失败）时内存里还是零值/nil，
// 一旦回写就把盘上的大字段与队列清零，故宁可这次不写。
// 已载入时顺手把轻头计数镜像成数组真值（改大字段时计数不变，重复同步是幂等的）；
// SyncQueueCounts 可能真改了计数字段，故同时标轻头脏：否则「只 flush 不 save」这类
// 调用点会把明细写进 thread_big 却让盘上轻头计数停在旧值，两侧计数漂移。
func (e *Engine) markBigDirtyLocked(id string) {
	if e.state == nil || !e.bigLoaded[id] {
		return
	}
	if t, ok := e.threads[id]; ok {
		t.SyncQueueCounts()
	} else if s, ok := e.subThreads[id]; ok {
		s.SyncQueueCounts()
	} else {
		return
	}
	e.dirtyBig[id] = true
	e.dirtyThreads[id] = true
}

// Sync 提交尚存的脏集合（稳态为空=0 次写、0 次 fsync）；返回值语义不变。
// 调用方须持有 e.mu 全程，保证快照外并发变异不丢。
func (e *Engine) Sync() error {
	e.FlushToolUsage()
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.flushStateLocked()
}

// adoptUnregisteredConvLocked 兜底：有路径绕过 ensureMsgsLocked 就把消息放进了内存（如直写
// 内存态的单测）。只有盘上确实没有消息流时才认作新会话补登记；盘上已有 N 行则绝不能
// 把已落盘计数归零（那样尾部追加从 0 起写，内存这批会拼到老流末尾，盘上流与内存从此错位），
// 宁可这一批不落盘并由 persistTailLocked 的未载入守卫告警。调用方须持 e.mu。
func (e *Engine) adoptUnregisteredConvLocked(id string, msgCount int) {
	n, err := domain.CountThreadMessages(e.storeDir, id)
	if err != nil || n > 0 {
		slog.Warn("未载入的消息不入盘：盘上已有消息流", "thread", id, "msgs", msgCount,
			"diskMsgs", n, "err", logging.ErrText(err, 200))
		return
	}
	slog.Warn("未登记的消息已入内存，按新会话补登记", "thread", id, "msgs", msgCount)
	e.registerNewConvLocked(id)
}

// persistConvLocked 消息尾部追加 + 标脏（调用方须持有 e.mu）。
func (e *Engine) persistConvLocked(id string, msgs []domain.Message, markDirty func()) error {
	// state 为 nil（库打不开/已关）同样按未启用处理：只写 jsonl 不写状态库是半启用，
	// 重开必然「消息在、元数据无」再次对不上号。
	if e.storeDir == "" || e.state == nil {
		return nil
	}
	// 有路径绕过 ensure 直接把消息放进内存（例如直写内存态的单测）：盘上还没有消息流时按新会话
	// 补登记，否则 persistTailLocked 守卫会把这批消息静默漏盘。但 msgsLoaded=false 现在也是
	// 「DB 计数为 0/陈旧、盘上已有消息流」的常态，无条件补登记会把已落盘计数归零造成错位，
	// 故补登记前要先核对盘面（见 adoptUnregisteredConvLocked）。
	if !e.msgsLoaded[id] && len(msgs) > 0 {
		e.adoptUnregisteredConvLocked(id, len(msgs))
	}
	// markDirty 无条件执行：jsonl 消息流与状态库轻头是两份独立盘面，追加/建空失败只影响消息落盘，
	// 不得连带跳过轻头标脏——否则本次 save 的 Status/Rev/Unread 只留内存，而调用方已把带新 rev 的
	// 事件 Publish 出去（客户端 rev 大于盘上 rev，违反 bumpRevSaveLocked 的不变量），新建零消息
	// Thread 更连状态库行都留不下（重启即消失）。错误仍照旧返回给调用方记日志；重试由未推进的
	// e.persisted 与下一次 save 承担（len(msgs)==0 && persisted==0 时下次还会重建空文件）。
	var err error
	if aerr := e.persistTailLocked(id, msgs); aerr != nil {
		err = aerr
	} else if len(msgs) == 0 && e.persisted[id] == 0 {
		if ferr := domain.EnsureThreadFile(e.storeDir, id); ferr != nil {
			slog.Warn("Thread 消息流建空失败", "thread", id, "err", logging.ErrText(ferr, 200))
			err = ferr
		}
	}
	markDirty()
	return err
}

// persistedCountLocked 取「盘上真实已落盘条数」口径（调用方须持 e.mu）：轻头 MessageCount 必须与
// thread.jsonl 行数一致。messageCountLocked 在 msgsLoaded 时回内存 len(Messages)，而追加失败时
// 那批消息并不在盘上，写进 DB 就成了「DB 计数超前盘面」（重启按计数取历史会缺行）；e.persisted
// 只在 AppendThreadMessages 成功后推进，正是盘面口径——成功路径上它已被推进到 len(msgs)，
// 与旧口径（messageCountLocked）相等，语义不变。
func (e *Engine) persistedCountLocked(id string) int {
	if n := e.persisted[id]; n > 0 {
		return n
	}
	return 0
}

// persistThreadLocked 落盘单个Thread：消息尾部追加 + 标状态库脏（不再重写 meta.json）。
// 调用方须持有 e.mu；返回落盘错误（Sync 汇总用，单点 save 只 warn）。
func (e *Engine) persistThreadLocked(t *domain.Thread) error {
	if t == nil {
		return nil
	}
	return e.persistConvLocked(t.ID, t.Messages, func() {
		t.MessageCount = e.persistedCountLocked(t.ID)
		e.markConvDirtyLocked(t.ID)
	})
}

// persistSubThreadLocked 落盘单个SubThread，口径与 persistThreadLocked 一致。
func (e *Engine) persistSubThreadLocked(s *domain.SubThread) error {
	if s == nil {
		return nil
	}
	return e.persistConvLocked(s.ID, s.Messages, func() {
		s.MessageCount = e.persistedCountLocked(s.ID)
		e.markConvDirtyLocked(s.ID)
	})
}

// persistTailLocked 追加内存中尚未落盘的消息尾部（调用方须持有 e.mu）。
// 消息流只追加不重写（压缩也只追加压缩块），已落盘计数 e.persisted[id] 只增不减，
// 内存恒不短于计数，故这里只有追加一种形态；追加失败不推进计数，下次 save 重发同一批。
func (e *Engine) persistTailLocked(id string, msgs []domain.Message) error {
	if e.storeDir == "" || e.state == nil {
		return nil
	}
	if !e.msgsLoaded[id] {
		// 未载入的消息不能按局部内存尾部追加（会丢盘上已有消息）；有内存消息说明有路径绕过 ensure。
		if len(msgs) > 0 {
			slog.Warn("未载入消息的 Thread 跳过尾部追加", "thread", id, "msgs", len(msgs))
		}
		return nil
	}
	n := e.persisted[id]
	if n < 0 {
		n = 0
	}
	if n >= len(msgs) {
		return nil
	}
	if err := domain.AppendThreadMessages(e.storeDir, id, msgs[n:]); err != nil {
		return err
	}
	e.persisted[id] = len(msgs)
	return nil
}

// saveConvLocked 单点落盘共用尾段：失败只 warn（label 区分主/SubThread原文），永不崩业务。
func (e *Engine) saveConvLocked(id string, persistErr error, label string) {
	if persistErr != nil {
		slog.Warn(label+"落盘失败", "thread", id, "err", logging.ErrText(persistErr, 200))
	}
}

// saveThreadLocked Thread变异点后同步落盘并提交脏集合（在 withTxLocked 内只标脏，由最外层提交）。
// 调用方须持有 e.mu；storeDir 为空时 no-op；失败只 warn，永不崩业务。
func (e *Engine) saveThreadLocked(t *domain.Thread) {
	if t == nil {
		return
	}
	err := e.persistThreadLocked(t)
	if ferr := e.flushStateLocked(); err == nil {
		err = ferr
	}
	e.saveConvLocked(t.ID, err, "Thread")
}

// saveSubThreadLocked SubThread变异点后同步落盘，口径与 saveThreadLocked 一致。
func (e *Engine) saveSubThreadLocked(s *domain.SubThread) {
	if s == nil {
		return
	}
	err := e.persistSubThreadLocked(s)
	if ferr := e.flushStateLocked(); err == nil {
		err = ferr
	}
	e.saveConvLocked(s.ID, err, "SubThread")
}

// bumpRevLocked 把该 Thread/SubThread 的状态版本 +1，返回 (变更前, 变更后)。
// 版本随状态库轻头落盘；只给「进入事件流的持久变更」用，草稿改动不得调用。
// 找不到 id 时返回 (0,0) 且不 panic（事件照样发，只是不承诺 rev）；调用方须持有 e.mu。
func (e *Engine) bumpRevLocked(id string) (base, rev uint64) {
	if t, ok := e.threads[id]; ok {
		base = t.Rev
		t.Rev = base + 1
		return base, t.Rev
	}
	if s, ok := e.subThreads[id]; ok {
		base = s.Rev
		s.Rev = base + 1
		return base, s.Rev
	}
	return 0, 0
}

// bumpRevSaveLocked 是持久事件发布点前的统一前置（调用方须持有 e.mu）：
// bump 内存版本 → 落盘状态库（rev 随轻头落盘）→ 返回 (base, rev)，调用方随后 Publish。
// 顺序不可颠倒：先 bump 再落盘再发事件，客户端拿到的 rev 不得大于盘上的 rev。
// 发布点前已有 save 在同一锁内时改用 bumpRevLocked + 那次 save（不重复写 meta）。
func (e *Engine) bumpRevSaveLocked(id string) (base, rev uint64) {
	base, rev = e.bumpRevLocked(id)
	if h, ok := e.convLocked(id); ok {
		h.save()
	} else {
		e.warnConvLoadFailureLocked(id, "版本落盘")
	}
	return base, rev
}
