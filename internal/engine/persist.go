package engine

import (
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

// SetStoreDir 指定Thread目录（~/.local/share/tree/threads，见 domain.ThreadsDir）。
func (e *Engine) SetStoreDir(dir string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.storeDir = dir
}

// StoreDir 返回当前Thread目录（空=未启用持久化）。
func (e *Engine) StoreDir() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.storeDir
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
	e.persisted[id] = 0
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

// LoadThreads 从 storeDir 恢复Thread与SubThread，并把 idSeq 置为 max(th_N)。
// includeArchived=false 默认跳过已归档（侧栏默认隐藏同口径）；true 查全量。
// 坏目录整目录跳过（store 层已定）；已删=目录没了，LoadAllMeta 见不到即跳过。
// nextThreadID 是 Add(1) 后用值，故存 max 即可让新Thread=th_{max+1}；
// 上次 running 的Thread已随进程死亡，统一标 interrupted 待 ResumeInterrupted 按尾部形状修复后续跑
// （不按 pending：pending 分不清“从未启动”与“被重启打断”，续跑标记会丢）。
func (e *Engine) LoadThreads(includeArchived bool) error {
	e.mu.Lock()
	dir := e.storeDir
	e.mu.Unlock()
	if dir == "" {
		return nil
	}
	threads, subs, err := domain.LoadAllMeta(dir)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	loaded := 0
	// present 是全量盘上存在集（含 includeArchived=false 时未载入内存的归档 Thread）：
	// Branch 剪枝只剔除真正缺盘（已删）的 dangling 边，归档 Thread 的 Branch 关联必须保留，
	// 否则 Sync 回写会把归档 Thread 从 Branch.ThreadIDs 永久抹掉。
	present := make(map[string]bool, len(threads)+len(subs))
	// owners 是盘上 Thread/SubThread 的 Branch 归属表（同样全量含归档，Branch 剪枝要它剪改挂残留）。
	// 与 present 同源从本次 meta 扫描一并建，不再二次扫盘：曾在此处调 domain.LoadAll
	// 只为取 BranchID 却全量反序列化所有消息流，启动峰值随消息总量线性涨（276MB 盘 → 484MB 峰值）。
	owners := make(map[string]string, len(threads)+len(subs))
	for i := range threads {
		t := threads[i]
		present[t.ID] = true
		owners[t.ID] = t.BranchID
		if !includeArchived && t.Status == domain.StatusArchived {
			continue
		}
		if t.Status == domain.StatusRunning {
			t.Status = domain.StatusInterrupted
		}
		cp := t
		e.threads[cp.ID] = &cp
		// 新布局消息流只追加：未载入时已落盘计数=盘上条数（meta 快照，旧盘数行回退）；
		// 零消息线程无需再读盘，直接标已载入。
		e.persisted[cp.ID] = cp.MessageCount
		e.msgsLoaded[cp.ID] = cp.MessageCount == 0
		loaded++
	}
	for i := range subs {
		s := subs[i]
		present[s.ID] = true
		owners[s.ID] = s.BranchID
		if !includeArchived && s.Status == domain.StatusArchived {
			continue
		}
		if s.Status == domain.StatusRunning {
			s.Status = domain.StatusInterrupted
		}
		cp := s
		e.subThreads[cp.ID] = &cp
		e.persisted[cp.ID] = cp.MessageCount
		e.msgsLoaded[cp.ID] = cp.MessageCount == 0
		loaded++
	}
	if max := domain.MaxThreadNum(threads, subs); max >= 0 {
		for {
			cur := e.idSeq.Load()
			if int64(max) <= cur || e.idSeq.CompareAndSwap(cur, int64(max)) {
				break
			}
		}
	}
	e.loadBranchesLocked(present, owners)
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

// Sync 全量同步落盘（退出时调一次；坏文件只 warn，首错返回）。
// 持 mu 全程写：小 JSON 落盘可接受，避免快照后并发追加丢失（Sync-concurrent-append
// 回归：快照外写会丢更新，全程持锁保证追加与落盘串行）。
// 新布局下 Sync=全员 meta 重写 + 未落盘尾部追加（与单点 save 同口径）。
func (e *Engine) Sync() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	dir := e.storeDir
	if dir == "" {
		return nil
	}
	var firstErr error
	fail := func(id string, err error) {
		slog.Warn("Thread同步失败", "thread", id, "err", logging.ErrText(err, 200))
		if firstErr == nil {
			firstErr = err
		}
	}
	for _, t := range e.threads {
		if err := e.persistThreadLocked(t); err != nil {
			fail(t.ID, err)
		}
	}
	for _, s := range e.subThreads {
		if err := e.persistSubThreadLocked(s); err != nil {
			fail(s.ID, err)
		}
	}
	for _, b := range e.branches {
		if err := domain.SaveBranch(dir, *b); err != nil {
			slog.Warn("Branch同步失败", "branch", b.ID, "err", logging.ErrText(err, 200))
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// persistConvLocked meta 重写 + 消息尾部追加共用段（调用方须持有 e.mu）。
// storeDir 为空直接跳过（老单测 no-op 口径不变）。
func (e *Engine) persistConvLocked(id string, msgs []domain.Message, saveMeta func() error) error {
	if e.storeDir == "" {
		return nil
	}
	// 有路径绕过 ensure 直接把消息放进内存（例如直写内存态的单测）：按新会话补登记，
	// 否则 persistTailLocked 守卫会把这批消息静默漏盘。
	if !e.msgsLoaded[id] && len(msgs) > 0 {
		slog.Warn("未登记的消息已入内存，按新会话补登记", "thread", id, "msgs", len(msgs))
		e.registerNewConvLocked(id)
	}
	if err := saveMeta(); err != nil {
		return err
	}
	return e.persistTailLocked(id, msgs)
}

// persistThreadLocked 落盘单个Thread：meta.json 重写 + 消息尾部追加。
// 调用方须持有 e.mu；返回落盘错误（Sync 汇总用，单点 save 只 warn）。
func (e *Engine) persistThreadLocked(t *domain.Thread) error {
	if t == nil {
		return nil
	}
	return e.persistConvLocked(t.ID, t.Messages, func() error {
		t.MessageCount = e.messageCountLocked(t.ID)
		return domain.SaveThreadMeta(e.storeDir, *t)
	})
}

// persistSubThreadLocked 落盘单个SubThread，口径与 persistThreadLocked 一致。
func (e *Engine) persistSubThreadLocked(s *domain.SubThread) error {
	if s == nil {
		return nil
	}
	return e.persistConvLocked(s.ID, s.Messages, func() error {
		s.MessageCount = e.messageCountLocked(s.ID)
		return domain.SaveSubThreadMeta(e.storeDir, *s)
	})
}

// persistTailLocked 追加内存中尚未落盘的消息尾部（调用方须持有 e.mu）。
// 消息流只追加不重写（压缩也只追加压缩块），已落盘计数 e.persisted[id] 只增不减，
// 内存恒不短于计数，故这里只有追加一种形态；追加失败不推进计数，下次 save 重发同一批。
func (e *Engine) persistTailLocked(id string, msgs []domain.Message) error {
	if e.storeDir == "" {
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

// saveThreadLocked Thread变异点后同步落盘。调用方须持有 e.mu；
// storeDir 为空时 no-op；失败只 warn，永不崩业务。
func (e *Engine) saveThreadLocked(t *domain.Thread) {
	if t == nil {
		return
	}
	e.saveConvLocked(t.ID, e.persistThreadLocked(t), "Thread")
}

// saveSubThreadLocked SubThread变异点后同步落盘，口径与 saveThreadLocked 一致。
func (e *Engine) saveSubThreadLocked(s *domain.SubThread) {
	if s == nil {
		return
	}
	e.saveConvLocked(s.ID, e.persistSubThreadLocked(s), "SubThread")
}

// bumpRevLocked 把该 Thread/SubThread 的状态版本 +1，返回 (变更前, 变更后)。
// 版本随 meta.json 落盘；只给「进入事件流的持久变更」用，草稿改动不得调用。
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
// bump 内存版本 → 落盘 meta.json（rev 随 meta 落盘）→ 返回 (base, rev)，调用方随后 Publish。
// 顺序不可颠倒：先 bump 再落盘再发事件，客户端拿到的 rev 不得大于盘上的 rev。
// 发布点前已有 save 在同一锁内时改用 bumpRevLocked + 那次 save（不重复写 meta）。
func (e *Engine) bumpRevSaveLocked(id string) (base, rev uint64) {
	base, rev = e.bumpRevLocked(id)
	if h, ok := e.convLocked(id); ok {
		h.save()
	}
	return base, rev
}
