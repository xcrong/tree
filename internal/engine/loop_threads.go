package engine

import (
	"context"
	"fmt"
	"maps"
	"sync"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"log/slog"
	"strings"
)

// setArchivedLocked 置Thread archived/取消归档并落盘（ArchiveThread/SubThread 共用），
// 回 (是否真变了, 变更前 rev, 变更后 rev)；rev 先 bump 再落盘，调用方随后发 thread.archived。
// 归档把归档前状态记进 PreArchiveStatus（随轻头落盘），并给本次新增归档的行盖上 archiveID（归档根 ID）；
// 取消归档只解封归属 == archiveID 的行，并按 PreArchiveStatus 还原终态（与 pending），
// 不可还原态回落 pending 并清空记录：状态真相只留后端一份，刷新/跨端一致，前端不再本地记忆。
// 旧盘兼容：旧盘 archived 行无 ArchiveID（空归属），解封空归属的根时按空==空一并解封旧盘同批归档的后代，
// 保留旧行为；解封非空归属的根时空归属后代不匹配、保持 archived，互不误伤。
// 归档顺手清空在途队列（WakeQueue/BgJobs/PendingSteer）：归档语义为封存，防取消归档后旧输入复活
// 在无主空隙里自然落盘（对 PendingSteer 还会绕过「封存不动版本」）。PendingSteer 两者都要清。
func (e *Engine) setArchivedLocked(id string, want domain.Status, archiveID string) (bool, uint64, uint64, error) {
	h, ok := e.convLocked(id)
	if !ok {
		return false, 0, 0, e.convUnreachableErrLocked(id)
	}
	if want == domain.StatusArchived {
		// 重复归档幂等：已归档直接早退，既不会把 archived 记成归档前状态，
		// 也不会覆盖该行先前单独归档时的归属。
		if *h.status == want {
			return false, 0, 0, nil
		}
		*h.preArchive = *h.status
		*h.archiveID = archiveID
	} else {
		// 取消归档只对仍在归档态且归属匹配的生效：已是终态/pending 时再取消必须 no-op，
		// 否则 preArchive 早已清空 → 回落 pending，把刚还原的终态压回「待启动」
		// （双击归档按钮、级联扫过已单独解封的子项、路由重试都会走到这里）；
		// 归属不匹配则是别的归档封存的行（如先单独归档的子），保持 archived。
		if *h.status != domain.StatusArchived || *h.archiveID != archiveID {
			return false, 0, 0, nil
		}
		// 有可还原的归档前状态就还原（终态/pending），否则回落 pending——
		// running（loop 已被 cancelDFS 中断）与 paused/suspended（无 loop 可 resume）成幽灵态故不还原。
		want = domain.StatusPending
		if pre := *h.preArchive; domain.RestorableAfterArchive(pre) {
			want = pre
		}
		*h.preArchive = ""
		*h.archiveID = ""
	}
	*h.status = want
	// 归档清队列：明细都在 thread_big，清空了必须标 big 脏才写回盘面，
	// 否则取消归档后的首次载入会把已封存的旧输入复活。
	bigCleared := false
	if want == domain.StatusArchived {
		// 归档封存：作废待补发的 Super 回调（归档不投终态回调，解封后也应由新终态自己走）。
		delete(e.superPending, id)
		if len(*h.pending) > 0 {
			slog.Warn("待注入 steer 已清空：已归档", "thread", id, "items", len(*h.pending))
			*h.pending = nil
			bigCleared = true
		}
	}
	if want == domain.StatusArchived && !h.isSub {
		if t, ok := e.threads[id]; ok {
			// 归档即封存并视作已处理：清未读，取消归档不恢复（与归档语义一致）。
			t.Unread = false
			if len(t.WakeQueue) > 0 {
				slog.Warn("唤醒队列已清空：父已归档", "thread", id, "blocks", len(t.WakeQueue))
				t.WakeQueue = nil
				bigCleared = true
			}
			// 归档同步清 BgJobs：在途 runtime 由 ArchiveThread 路径收集 cancel，watcher 收尾因 descriptor 不存在而丢弃不复活。
			if len(t.BgJobs) > 0 {
				slog.Warn("后台 exec 登记已清空：Thread 已归档", "thread", id, "jobs", len(t.BgJobs))
				t.BgJobs = nil
				bigCleared = true
			}
		}
	}
	if bigCleared {
		e.markBigDirtyLocked(id)
	}
	base, rev := e.bumpRevLocked(id)
	h.save()
	return true, base, rev, nil
}

// deleteConvsLocked 从各内存表摘除Thread并标脏删除（调用方须持有 e.mu）：
// 只摘内存 + 标脏，不提交——调用方须在 withTxLocked 内调用，由事务收口统一提交；
// 落盘目录由 deleteDirsLocked 在状态库删除提交成功后才删（见 DeleteThread）。
func (e *Engine) deleteConvsLocked(ids ...string) {
	for _, id := range ids {
		delete(e.persisted, id)
		delete(e.msgsLoaded, id)
		delete(e.bigLoaded, id)
		delete(e.bigLoadErr, id)
		delete(e.msgsLoadErr, id)
		delete(e.cancels, id)
		delete(e.running, id)
		delete(e.turnTask, id)
		delete(e.superPending, id)
		delete(e.locks, id)
		delete(e.threads, id)
		delete(e.subThreads, id)
		if e.state != nil {
			e.deletedThreads[id] = true
			delete(e.dirtyThreads, id)
			delete(e.dirtyBig, id)
			delete(e.dirtyComments, id)
		}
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

// deleteRollback 是删除前内存态的完整快照：状态库删除提交失败时把内存表整体恢复回删除前
// （此时盘还没删，恢复后内存与库行/盘面一致），不让线程停在「内存已摘除、库行还在」的半删态。
// 覆盖删除路径会改动的全部内存表：会话/子会话、锁与在途登记、懒载入账本、codemode 内存层、
// 脏与删除集合，以及被整片替换的 Branch.ThreadIDs 与父 Thread.Children（浅拷 map 保不住）。
type deleteRollback struct {
	threads         map[string]*domain.Thread
	subThreads      map[string]*domain.SubThread
	locks           map[string]*sync.Mutex
	cancels         map[string]context.CancelFunc
	running         map[string]bool
	turnTask        map[string]string
	persisted       map[string]int
	msgsLoaded      map[string]bool
	bigLoaded       map[string]bool
	bigLoadErr      map[string]error
	msgsLoadErr     map[string]error
	codestores      map[string]map[string]any
	codestoreLoaded map[string]bool
	dirtyThreads    map[string]bool
	dirtyBig        map[string]bool
	dirtyBranches   map[string]bool
	dirtyComments   map[string][]domain.Comment
	deletedThreads  map[string]bool
	deletedBranches map[string]bool
	branches        map[string]*domain.Branch
	branchThreads   map[string][]string
	convChildren    map[string][]string
}

// snapshotDeleteStateLocked 快照删除会改动的内存表（调用方须持有 e.mu）。
func (e *Engine) snapshotDeleteStateLocked() deleteRollback {
	snap := deleteRollback{
		threads:         maps.Clone(e.threads),
		subThreads:      maps.Clone(e.subThreads),
		locks:           maps.Clone(e.locks),
		cancels:         maps.Clone(e.cancels),
		running:         maps.Clone(e.running),
		turnTask:        maps.Clone(e.turnTask),
		persisted:       maps.Clone(e.persisted),
		msgsLoaded:      maps.Clone(e.msgsLoaded),
		bigLoaded:       maps.Clone(e.bigLoaded),
		bigLoadErr:      maps.Clone(e.bigLoadErr),
		msgsLoadErr:     maps.Clone(e.msgsLoadErr),
		dirtyThreads:    maps.Clone(e.dirtyThreads),
		dirtyBig:        maps.Clone(e.dirtyBig),
		dirtyBranches:   maps.Clone(e.dirtyBranches),
		dirtyComments:   maps.Clone(e.dirtyComments),
		deletedThreads:  maps.Clone(e.deletedThreads),
		deletedBranches: maps.Clone(e.deletedBranches),
		branches:        maps.Clone(e.branches),
		branchThreads:   make(map[string][]string, len(e.branches)),
		convChildren:    make(map[string][]string, len(e.threads)),
	}
	// 指针原地改写的切片各存原值：ThreadIDs/Children 都是整片替换，浅拷 map 只保指针。
	for id, b := range e.branches {
		if b != nil {
			snap.branchThreads[id] = append([]string(nil), b.ThreadIDs...)
		}
	}
	for id, t := range e.threads {
		if t != nil {
			snap.convChildren[id] = append([]string(nil), t.Children...)
		}
	}
	e.codestoreMu.Lock()
	snap.codestores = maps.Clone(e.codestores)
	snap.codestoreLoaded = maps.Clone(e.codestoreLoaded)
	e.codestoreMu.Unlock()
	return snap
}

// restoreDeleteStateLocked 把内存表恢复回删除前（调用方须持有 e.mu）：
// 只用于状态库删除提交失败的回滚（盘尚未删，库行也未删，内存恢复后三者一致）；
// 在途取消（cancelDFS）已产生的副作用不回滚：重试删除时重新 cancel 即可。
func (e *Engine) restoreDeleteStateLocked(snap deleteRollback) {
	e.threads = snap.threads
	e.subThreads = snap.subThreads
	e.locks = snap.locks
	e.cancels = snap.cancels
	e.running = snap.running
	e.turnTask = snap.turnTask
	e.persisted = snap.persisted
	e.msgsLoaded = snap.msgsLoaded
	e.bigLoaded = snap.bigLoaded
	e.bigLoadErr = snap.bigLoadErr
	e.msgsLoadErr = snap.msgsLoadErr
	e.dirtyThreads = snap.dirtyThreads
	e.dirtyBig = snap.dirtyBig
	e.dirtyBranches = snap.dirtyBranches
	e.dirtyComments = snap.dirtyComments
	e.deletedThreads = snap.deletedThreads
	e.deletedBranches = snap.deletedBranches
	e.branches = snap.branches
	e.codestoreMu.Lock()
	e.codestores = snap.codestores
	e.codestoreLoaded = snap.codestoreLoaded
	e.codestoreMu.Unlock()
	for id, ids := range snap.branchThreads {
		if b, ok := e.branches[id]; ok && b != nil {
			b.ThreadIDs = ids
		}
	}
	for id, kids := range snap.convChildren {
		if t, ok := e.threads[id]; ok && t != nil {
			t.Children = kids
		}
	}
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

// CreateThreadWithProviderEffort 建 Thread（跑主 agent 的单位）：title 空/空白回退 DefaultThreadTitle
// （runLoop 起手并行 LLM 精修）；Thread 只存显式供应商/模型（不物化工种默认：父 Thread 模型走底栏，
// 工种默认只给 SubThread，避免父 Thread 误用 Worker 模型）；思考强度存规范化值（空=自动）。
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
	e.registerNewConvLocked(t.ID)
	base, rev := e.bumpRevLocked(t.ID)
	e.saveThreadLocked(t)
	e.bus.Publish(events.Event{Type: events.EventThreadCreated, ThreadID: t.ID, Payload: title, Rev: rev, BaseRev: base})
	return *t
}

// CreateBranchThread 在 Branch 下建 Thread（HTTP 建 Thread 的一步到位路径）：
// 同一把锁内建 Thread、挂 Branch、落盘并推进 Rev，发 thread.created 时已带 BranchID
// （与 ForkThread 同口径），避免事件流首快照「无 Branch」与随后全量不一致。
func (e *Engine) CreateBranchThread(branchID, title string, ws []domain.Workspace, providerID, model, thinkingEffort string) (domain.Thread, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.branches[branchID]
	if !ok {
		return domain.Thread{}, fmt.Errorf("Branch %s 不存在%w", branchID, apicontract.ErrNotFound)
	}
	if b.Archived {
		return domain.Thread{}, fmt.Errorf("Branch %s 已归档，不能新建 Thread%w", branchID, apicontract.ErrConflict)
	}
	if strings.TrimSpace(title) == "" {
		title = domain.DefaultThreadTitle
	}
	t := &domain.Thread{
		ID:             e.nextThreadID(),
		BranchID:       branchID,
		Kind:           domain.KindWorker,
		Title:          title,
		Status:         domain.StatusPending,
		Workspaces:     domain.CloneWorkspaces(ws),
		ProviderID:     providerID,
		Model:          model,
		ThinkingEffort: providers.NormalizeEffort(thinkingEffort),
	}
	found := false
	for _, id := range b.ThreadIDs {
		if id == t.ID {
			found = true
			break
		}
	}
	if !found {
		b.ThreadIDs = append(b.ThreadIDs, t.ID)
	}
	e.threads[t.ID] = t
	e.registerNewConvLocked(t.ID)
	var base, rev uint64
	// Branch 追加 ID + Thread 建行合成一个状态库事务：分两次提交时中途崩会留下
	// 「Thread 已在 Branch 清单里但轻行没写」或反之的半挂状态。
	if err := e.withTxLocked(func() error {
		e.saveBranchLocked(b)
		base, rev = e.bumpRevLocked(t.ID)
		e.saveThreadLocked(t)
		return nil
	}); err != nil {
		e.saveConvLocked(t.ID, err, "Thread")
	}
	e.bus.Publish(events.Event{
		Type:     events.EventThreadCreated,
		ThreadID: t.ID,
		BranchID: branchID,
		Payload:  title,
		Rev:      rev,
		BaseRev:  base,
	})
	return *t, nil
}

// DeleteThread 级联删Thread与其SubThread：每Thread map 摘除 + 落盘文件删；只对根做父摘除（本层即根）。
// 归档Thread可删（删即清盘）。
// 通过检查后 cancelDFS 中断整棵运行；Thread内任一 running（含调用时 running 标记）则整单拒绝。
// 顺序：先内存摘除 + 状态库删除提交成功，再删盘。反过来（先删盘、后提交 DB）会在 DB 提交失败时
// 留下「盘已删、库行还在」的幽灵线程（重启后消息全空）；故提交失败时回滚内存、不删盘、把错误
// 交回调用方。删盘失败只留无害孤儿目录（DB 行已删），按既有一致口径 warn + 记首错返回。
// 文件不存在视为已删。
// 跑中禁删：只取根锁 TryLock 快拒（不逐个加锁防死锁），失败报“正在跑”（与 Prompt 同口径），
// e.mu 内再查整棵 running 标记（与 Prompt 同口径），防删 map/文件与 runLoop 并发竞态。
// 事件：每被删Thread各发一条 deleted（先子后父，供前端逐个摘除），Payload 沿用无 Payload 口径。
func (e *Engine) DeleteThread(threadID string) error {
	l := e.threadLock(threadID)
	if !l.TryLock() {
		slog.Warn("delete 拒绝：Thread串行中", "thread", threadID)
		return fmt.Errorf("Thread %s 正在跑，稍后重试%w", threadID, apicontract.ErrConflict)
	}
	defer l.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.threads[threadID]
	if !ok {
		return fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	if t.IsSuper() {
		return errSuperGuard("删除")
	}
	// 收集删除序（先子后父）：合并 Children 与反向挂载子单（见 childSubThreadsLocked）。
	order := append(e.childSubThreadsLocked(threadID), threadID)
	// 同 Prompt：runLoop 异步抢锁窗口内 TryLock 可能成功，须再查整棵 running 快拒。
	for _, id := range order {
		if e.running[id] {
			slog.Warn("delete 拒绝：子树串行中", "thread", threadID, "running", id)
			return fmt.Errorf("子树中有正在跑的Thread，稍后重试%w", apicontract.ErrConflict)
		}
	}
	// 后台 exec 不挡删除：descriptor 随 Thread 一起摘除，留下的进程只会成无主孤儿；
	// 与归档同口径，删成功后把在途 runtime 摘出并整组杀（见下方）。
	e.cancelDFS(threadID)
	// 顺手取消整棵子树上在跑的 /btw 侧问（best-effort，不等它收尾；终态落盘时线程已删会被跳过）。
	for _, id := range order {
		e.cancelBtwForThread(id)
	}
	branchID := t.BranchID
	// 先内存摘除 + 状态库一次事务提交（含父 Branch 摘除），提交成功才删盘：
	// 提交失败则回滚内存、不删盘、把错误交回调用方。
	snap := e.snapshotDeleteStateLocked()
	if err := e.withTxLocked(func() error {
		e.detachThreadFromBranchLocked(threadID)
		e.deleteConvsLocked(order...)
		return nil
	}); err != nil {
		e.restoreDeleteStateLocked(snap)
		slog.Warn("Thread删状态库失败，已回滚内存且未删盘", "thread", threadID, "err", logging.ErrText(err, 200))
		return err
	}
	// 在途后台 exec 随 Thread 一并收口：先摘 runtime（watcher 收尾因线程已删而丢弃不复活），
	// 再异步整组杀（杀组含子进程等待，不同步持 e.mu 阻塞）。
	for _, rt := range e.collectBgRuntimesLocked(threadID) {
		if rt != nil && rt.cancel != nil {
			cancel := rt.cancel
			go cancel()
		}
	}
	firstErr := e.deleteDirsLocked(order)
	parentOf := make(map[string]string, len(order))
	parentOf[threadID] = ""
	for _, cid := range order {
		if cid != threadID {
			parentOf[cid] = threadID
		}
	}
	for _, id := range order {
		e.bus.Publish(events.Event{Type: events.EventThreadDeleted, ThreadID: id, ParentThreadID: parentOf[id], BranchID: branchID})
	}
	return firstErr
}

// DeleteSubThread 删单个SubThread：map 摘除 + 父 Thread Children 摘除 + 状态库提交，成功后才删盘。
// 跑中禁删（TryLock 快拒 + running 双重检查，与 Prompt 同口径）；不存在报错；文件幂等。
// 状态库提交失败则回滚内存（含父 Children）、不删盘、回错误（同 DeleteThread）。
// 事件：单条 thread.deleted，带父 Thread 与Branch。
func (e *Engine) DeleteSubThread(subID string) error {
	l := e.threadLock(subID)
	if !l.TryLock() {
		slog.Warn("delete 拒绝：SubThread串行中", "thread", subID)
		return fmt.Errorf("SubThread %s 正在跑，稍后重试%w", subID, apicontract.ErrConflict)
	}
	defer l.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.subThreads[subID]
	if !ok {
		return fmt.Errorf("SubThread %s 不存在%w", subID, apicontract.ErrNotFound)
	}
	if e.running[subID] {
		slog.Warn("delete 拒绝：SubThread串行中", "thread", subID)
		return fmt.Errorf("SubThread %s 正在跑，稍后重试%w", subID, apicontract.ErrConflict)
	}
	if cancel, ok := e.cancels[subID]; ok {
		cancel()
	}
	e.cancelBtwForThread(subID)
	parentID := s.ParentThreadID
	branchID := s.BranchID
	// 与 DeleteThread 同口径：先内存摘除 + 状态库提交成功，再删盘；提交失败回滚内存、不删盘、回错误。
	snap := e.snapshotDeleteStateLocked()
	if err := e.withTxLocked(func() error {
		e.deleteConvsLocked(subID)
		e.detachSubLocked(subID, parentID)
		return nil
	}); err != nil {
		e.restoreDeleteStateLocked(snap)
		slog.Warn("SubThread删状态库失败，已回滚内存且未删盘", "thread", subID, "err", logging.ErrText(err, 200))
		return err
	}
	var delErr error
	if e.storeDir != "" {
		if err := domain.DeleteThreadDir(e.storeDir, subID); err != nil {
			slog.Warn("SubThread删盘失败", "thread", subID, "err", logging.ErrText(err, 200))
			delErr = err
		}
	}
	e.bus.Publish(events.Event{Type: events.EventThreadDeleted, ThreadID: subID, ParentThreadID: parentID, BranchID: branchID})
	return delErr
}

// ArchiveThread 标 archived/取消归档：归档中断本Thread及SubThread运行（子由各自 runLoop 落
// cancelled，尾态被 setStatus 的 archived 守卫吃掉），并级联归档整棵子树；文件留盘。
// 级联必须做：父在侧栏隐藏后，SubThread的 parentThreadId 找不到父，会被当顶层行漏出来
// （孤儿），必须与 Delete 同口径整棵子树一起翻状态。取消归档只解封属于本次父归档的
// Thread（归属不匹配的行保持 archived）：各自按自己落盘的 PreArchiveStatus 还原归档前状态
// （不可还原态回落 pending）。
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
		return fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	if t.IsSuper() && archived {
		return errSuperGuard("归档")
	}
	want := domain.StatusArchived
	if !archived {
		want = domain.StatusPending
	}
	// 先按父→子前序收集子树（含反向挂载子单，见 collectSubtreeLocked）：与 Delete 同口径、防重访。
	ids := e.collectSubtreeLocked(threadID)
	// 归档先收集在途 bg runtime（setArchivedLocked 随即清 descriptor），解锁后 cancel 整组；
	// watcher 收尾时 descriptor 已不存在而丢弃，不会复活唤醒。
	var bgToCancel []*bgRuntime
	if archived {
		for _, id := range ids {
			bgToCancel = append(bgToCancel, e.collectBgRuntimesLocked(id)...)
		}
	}
	// 先做全子树可读预检：任一成员懒载入失败即整体拒绝（绝不做半截归档），
	// 也不能静默跳过让调用方以为已归档成功。
	for _, id := range ids {
		if _, ok := e.convLocked(id); !ok {
			return e.convUnreachableErrLocked(id)
		}
	}
	if archived {
		e.cancelDFS(threadID)
	}
	branchID := t.BranchID
	// 归档给本次新增归档的整棵子树盖同一个归档根 ID；取消归档只解封根自己带的那个归属。
	// 旧盘根无归属（空）时匹配空归属后代，故旧库行为不变。
	stamp := threadID
	if !archived {
		stamp = t.ArchiveID
	}
	// 归档是每个被翻状态的 Thread 的持久变更：逐条 bump 版本（setArchivedLocked 已先 bump 后落盘）。
	type archivedChange struct {
		id   string
		base uint64
		rev  uint64
	}
	changed := make([]archivedChange, 0, len(ids))
	// 子树逐项归档合成一个状态库事务提交（N 项 N 次 → 1 次），避免中途崩在
	// 「父已封存、子还没」的半归档态（子会以孤儿行露出侧栏）。
	txErr := e.withTxLocked(func() error {
		for _, id := range ids {
			ok, base, rev, aerr := e.setArchivedLocked(id, want, stamp)
			if aerr != nil {
				return aerr
			}
			if ok {
				changed = append(changed, archivedChange{id: id, base: base, rev: rev})
			}
		}
		return nil
	})
	if txErr != nil {
		e.saveConvLocked(threadID, txErr, "Thread")
		return txErr
	}
	// cancel 异步放行：杀组含 taskkill 等子进程等待，不同步持 e.mu 阻塞（watcher 收尾也要抢此锁丢弃）。
	// 须在下方 changed==0 早返回之前执行：重复归档时窗口内新登记的 runtime 也不能漏杀。
	for _, rt := range bgToCancel {
		if rt != nil && rt.cancel != nil {
			cancel := rt.cancel
			go cancel()
		}
	}
	// 幂等：全部同态则不发事件（重复归档/取消归档按 no-op）。
	if len(changed) == 0 {
		return nil
	}
	for _, c := range changed {
		parentID := ""
		if c.id != threadID {
			parentID = threadID
		}
		e.bus.Publish(events.Event{Type: events.EventThreadArchived, ThreadID: c.id, ParentThreadID: parentID, BranchID: branchID, Payload: archived, Rev: c.rev, BaseRev: c.base})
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
		return fmt.Errorf("SubThread %s 不存在%w", subID, apicontract.ErrNotFound)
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
	if _, ok := e.convLocked(subID); !ok {
		return e.convUnreachableErrLocked(subID)
	}
	stamp := subID
	if !archived {
		stamp = s.ArchiveID
	}
	changed, base, rev, aerr := e.setArchivedLocked(subID, want, stamp)
	if aerr != nil {
		return aerr
	}
	if !changed {
		// 未真变（如取消归档一个已不在归档态的子）：no-op，不发事件、不 bump 版本。
		return nil
	}
	e.bus.Publish(events.Event{Type: events.EventThreadArchived, ThreadID: subID, BranchID: s.BranchID, Payload: archived, Rev: rev, BaseRev: base})
	return nil
}

// renameTitleMaxRunes 是手动改名的标题长度上限（防模型塞小作文进侧栏；超长截断不拒绝）。
const renameTitleMaxRunes = 200

// normalizeRenameTitle 归一手动改名标题：去空白、空拒绝、超长截断（Branch/Thread 共用）。
func normalizeRenameTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", fmt.Errorf("标题不能为空")
	}
	if r := []rune(title); len(r) > renameTitleMaxRunes {
		title = string(r[:renameTitleMaxRunes])
	}
	return title, nil
}

// RenameThread 改 Thread/SubThread 标题：落盘 + bump rev + 发 thread.title_updated
// （与 rewriteTitle 同事件范式，前端 refreshOne 即拿到新标题）。
// Super 自身标题固定不可改；同名幂等成功不发事件；不存在回 ErrNotFound。
func (e *Engine) RenameThread(threadID, title string) error {
	title, err := normalizeRenameTitle(title)
	if err != nil {
		return err
	}
	e.mu.Lock()
	var branchID, parentID string
	var baseRev, rev uint64
	changed := false
	if t, ok := e.threads[threadID]; ok {
		if t.IsSuper() {
			e.mu.Unlock()
			return errSuperGuard("改名")
		}
		if t.Title != title {
			t.Title = title
			baseRev, rev = e.bumpRevLocked(threadID)
			e.saveThreadLocked(t)
			branchID, changed = t.BranchID, true
		}
	} else if s, ok := e.subThreads[threadID]; ok {
		if s.Title != title {
			s.Title = title
			baseRev, rev = e.bumpRevLocked(threadID)
			e.saveSubThreadLocked(s)
			branchID, parentID, changed = s.BranchID, s.ParentThreadID, true
		}
	} else {
		e.mu.Unlock()
		return fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	e.mu.Unlock()
	if changed {
		e.bus.Publish(events.Event{Type: events.EventThreadTitleUpdated, ThreadID: threadID, ParentThreadID: parentID, BranchID: branchID, Payload: title, Rev: rev, BaseRev: baseRev})
	}
	return nil
}

// GetThread 取Thread快照。BgJobs 元素会被 watcher 持锁原地改终态，故快照须深拷该切片防读端竞态。
// 返回前按需载入消息：大字段读失败时内存 Summary/Diff/Draft 仍是零值，绝不返回成功快照（回 false）；
// 仅消息流读失败时仍返回 meta-only 快照并盖章 MessageCount（调用方要区分读错走 ReadThread）。
func (e *Engine) GetThread(id string) (domain.Thread, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.threads[id]
	if !ok {
		return domain.Thread{}, false
	}
	if !e.ensureMsgsLocked(id) && e.bigLoadErr[id] != nil {
		return domain.Thread{}, false
	}
	cp := *t
	cp.BgJobs = append([]domain.BackgroundJob(nil), t.BgJobs...)
	cp.MessageCount = e.messageCountLocked(id)
	return cp, true
}

// GetSubThread 取SubThread快照（口径同 GetThread）。
func (e *Engine) GetSubThread(id string) (domain.SubThread, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.subThreads[id]
	if !ok {
		return domain.SubThread{}, false
	}
	if !e.ensureMsgsLocked(id) && e.bigLoadErr[id] != nil {
		return domain.SubThread{}, false
	}
	cp := *s
	cp.MessageCount = e.messageCountLocked(id)
	return cp, true
}

// ReadThread 取Thread全量快照（读侧严格口径）：不存在回 ErrNotFound 口径，
// 会话在但大字段或消息流懒载入失败回带 ErrStorage 哨兵的读错（绝不返回零值/残缺成功快照）。
func (e *Engine) ReadThread(id string) (domain.Thread, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.threads[id]; !ok {
		return domain.Thread{}, e.convUnreachableErrLocked(id)
	}
	if !e.ensureMsgsLocked(id) {
		return domain.Thread{}, e.convUnreachableErrLocked(id)
	}
	t := e.threads[id]
	cp := *t
	cp.BgJobs = append([]domain.BackgroundJob(nil), t.BgJobs...)
	cp.MessageCount = e.messageCountLocked(id)
	return cp, nil
}

// ReadSubThread 取SubThread全量快照（口径同 ReadThread）。
func (e *Engine) ReadSubThread(id string) (domain.SubThread, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.subThreads[id]; !ok {
		return domain.SubThread{}, e.convUnreachableErrLocked(id)
	}
	if !e.ensureMsgsLocked(id) {
		return domain.SubThread{}, e.convUnreachableErrLocked(id)
	}
	s := e.subThreads[id]
	cp := *s
	cp.MessageCount = e.messageCountLocked(id)
	return cp, nil
}
