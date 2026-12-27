package engine

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/logging"
)

// branches.go：Branch（Branch）的建/查/挂载。
// Branch 绑定单个Branch文件夹（不可改），Thread 经 AttachThread 挂到 Branch 下，
// 落盘与 Thread 元数据同在状态库（branches 桶），LoadThreads 一并载入。

// nextBranchID 原子分配 br_N（调用方须持有 e.mu）。
func (e *Engine) nextBranchID() string {
	return domain.BranchID(e.branchSeq.Add(1))
}

// CreateBranch 建 Branch：绑定单个Branch文件夹（不可改），只建 Branch+落盘，不跑 loop。
// ws 为空表示临时Thread；非空须恰为 1 个，且 Path 非空、为绝对路径、
// os.Stat 存在且是目录，否则整单报错。标题兜底与落盘结构交 domain.NewBranch（含 "/" 回退）。
func (e *Engine) CreateBranch(_ context.Context, title string, ws []domain.Workspace) (domain.Branch, error) {
	if len(ws) > 1 {
		return domain.Branch{}, fmt.Errorf("Branch 只绑定单个文件夹，实际 %d 个", len(ws))
	}
	if len(ws) == 1 {
		if ws[0].Path == "" {
			return domain.Branch{}, fmt.Errorf("工作区 0 Path 为空")
		}
		if !filepath.IsAbs(ws[0].Path) {
			return domain.Branch{}, fmt.Errorf("工作区 0 Path 须为绝对路径：%q", ws[0].Path)
		}
		fi, err := os.Stat(ws[0].Path)
		if err != nil {
			return domain.Branch{}, fmt.Errorf("工作区 Path 须指向已存在的目录：%q: %v", ws[0].Path, err)
		}
		if !fi.IsDir() {
			return domain.Branch{}, fmt.Errorf("工作区 Path 须为目录：%q", ws[0].Path)
		}
	}
	cp := domain.CloneWorkspaces(ws)
	e.mu.Lock()
	defer e.mu.Unlock()
	b := domain.NewBranch(e.nextBranchID(), title, cp)
	e.branches[b.ID] = &b
	e.saveBranchLocked(&b)
	return b, nil
}

// branchSubtreeLocked 收集Branch 下整棵子树：根 Thread（Branch ThreadIDs 序优先，
// 再补 BranchID 反向挂载者）+ 各自 SubThread（Children 序优先，再补反向者）。
// 删除序先子后父；调用方须持有 e.mu。Branch不存在 ok=false。
func (e *Engine) branchSubtreeLocked(branchID string) (roots, order []string, parentOf map[string]string, ok bool) {
	b, ok := e.branches[branchID]
	if !ok {
		return nil, nil, nil, false
	}
	seenRoot := make(map[string]bool)
	for _, id := range b.ThreadIDs {
		if _, exists := e.threads[id]; exists && !seenRoot[id] {
			seenRoot[id] = true
			roots = append(roots, id)
		}
	}
	var extraRoots []string
	for id, t := range e.threads {
		if t.BranchID == branchID && !seenRoot[id] {
			seenRoot[id] = true
			extraRoots = append(extraRoots, id)
		}
	}
	sort.Slice(extraRoots, func(i, j int) bool { return domain.CompareThreadID(extraRoots[i], extraRoots[j]) < 0 })
	roots = append(roots, extraRoots...)
	parentOf = make(map[string]string, len(roots))
	seen := make(map[string]bool)
	var subs []string
	for _, rid := range roots {
		parentOf[rid] = ""
		var kids []string
		seenKid := make(map[string]bool)
		for _, cid := range e.threads[rid].Children {
			if _, exists := e.subThreads[cid]; exists && !seenKid[cid] && !seen[cid] {
				seenKid[cid] = true
				kids = append(kids, cid)
			}
		}
		var extraKids []string
		for id, s := range e.subThreads {
			if s.ParentThreadID == rid && !seenKid[id] && !seen[id] {
				seenKid[id] = true
				extraKids = append(extraKids, id)
			}
		}
		sort.Slice(extraKids, func(i, j int) bool { return domain.CompareThreadID(extraKids[i], extraKids[j]) < 0 })
		for _, cid := range append(kids, extraKids...) {
			seen[cid] = true
			parentOf[cid] = rid
			subs = append(subs, cid)
		}
	}
	order = append(append([]string{}, subs...), roots...)
	return roots, order, parentOf, true
}

// runningBgJobLocked 是删除路径的后台 exec 守卫（调用方须持 e.mu）：有 running descriptor 即拒删。
// 删 Thread 目录会让 watcher 收尾时 finishBgJobOnce 找不到线程，完成唤醒块被丢弃、
// e.bgJobs 里的 runtime 滞留。分支子树里的 SubThread 没有 BgJobs，传 nil 自然放行。
// 登记明细住 thread_big：未载入时 BgJobs 是 nil，先看轻头计数挡住「其实有在途任务」的误放行。
func (e *Engine) runningBgJobLocked(t *domain.Thread) (domain.BackgroundJob, bool) {
	if t == nil {
		return domain.BackgroundJob{}, false
	}
	if !e.bigLoaded[t.ID] {
		if t.RunningBgJobs == 0 {
			return domain.BackgroundJob{}, false
		}
		if !e.ensureBigLocked(t.ID) {
			// 明细读不出＝判不出有没有在途后台命令，按「有在途」拒删（删了就丢 job 收尾）。
			slog.Warn("后台 exec 登记读取失败，删除按有在途拒绝", "thread", t.ID)
			return domain.BackgroundJob{ID: "unknown"}, true
		}
	}
	for _, job := range t.BgJobs {
		if job.Status == bgJobStatusRunning {
			return job, true
		}
	}
	return domain.BackgroundJob{}, false
}

// DeleteBranch 级联删 Branch与其下整棵子树（Thread map/落盘 + Branch 文件一并删）。
// 跑中禁删：先逐Thread TryLock 快拒，再 e.mu 内复查整棵 running / running 后台 exec
// 并复核收集集未变（快照后新挂Thread整单拒绝重试），与 DeleteThread 同口径。
// 内存表摘除复用 deleteConvsLocked（含 codemode store 内存层；PendingSteer 随 Thread 本体删除）。
// 顺序同 DeleteThread：先提交状态库删除，成功后再删盘（含 legacy Branch 文件）；提交失败则
// 回滚内存、不删盘、把错误交回调用方。删盘失败只留无害孤儿，warn 记首错返回。
// 事件：每Thread一条 thread.deleted（先子后父），最后 branch.deleted。
// 本函数整 Branch摘除，不走 detachThreadFromBranchLocked（其回写落盘会复活Branch 文件）。
func (e *Engine) DeleteBranch(branchID string) error {
	e.mu.Lock()
	_, order, _, ok := e.branchSubtreeLocked(branchID)
	e.mu.Unlock()
	if !ok {
		return fmt.Errorf("Branch %s 不存在%w", branchID, apicontract.ErrNotFound)
	}
	var held []*sync.Mutex
	unlockAll := func() {
		for _, l := range held {
			l.Unlock()
		}
	}
	for _, id := range order {
		l := e.threadLock(id)
		if !l.TryLock() {
			unlockAll()
			slog.Warn("删 Branch拒绝：Thread串行中", "branch", branchID, "thread", id)
			return fmt.Errorf("Branch %s 下有正在跑的Thread，稍后重试%w", branchID, apicontract.ErrConflict)
		}
		held = append(held, l)
	}
	defer unlockAll()
	e.mu.Lock()
	defer e.mu.Unlock()
	roots, order2, parentOf, ok := e.branchSubtreeLocked(branchID)
	if !ok {
		return fmt.Errorf("Branch %s 不存在%w", branchID, apicontract.ErrNotFound)
	}
	changed := len(order2) != len(order)
	if !changed {
		for i, id := range order2 {
			if id != order[i] {
				changed = true
				break
			}
		}
	}
	if changed {
		slog.Warn("删 Branch拒绝：子树已变更", "branch", branchID)
		return fmt.Errorf("Branch %s 下有正在跑的Thread，稍后重试%w", branchID, apicontract.ErrConflict)
	}
	for _, id := range order2 {
		if e.running[id] {
			slog.Warn("删 Branch拒绝：子树串行中", "branch", branchID, "running", id)
			return fmt.Errorf("Branch %s 下有正在跑的Thread，稍后重试%w", branchID, apicontract.ErrConflict)
		}
	}
	// 有 running 后台 exec 时拒删：bg 不是 turn，e.running 查不到它；删目录会让 watcher 收尾时
	// finishBgJobOnce 找不到线程而丢弃唤醒块、runtime 滞留（与 DeleteThread 同一规则）。
	for _, id := range order2 {
		if job, blocked := e.runningBgJobLocked(e.threads[id]); blocked {
			slog.Warn("删 Branch拒绝：有运行中后台 exec", "branch", branchID, "thread", id, "job", job.ID)
			return fmt.Errorf("Branch %s 下有正在跑的后台 exec（Thread %s job %s），稍后重试%w", branchID, id, job.ID, apicontract.ErrConflict)
		}
	}
	for _, rid := range roots {
		e.cancelDFS(rid)
	}
	for _, id := range order2 {
		e.cancelBtwForThread(id)
	}
	// 先内存摘除（含 Branch 本体与子树 Thread）+ 状态库一次事务提交，成功后才删盘：
	// 提交失败则回滚内存、不删盘（含 legacy Branch 文件）、把错误交回调用方，
	// 防留下「盘已删、库行还在」的幽灵 Thread/Branch。
	snap := e.snapshotDeleteStateLocked()
	if err := e.withTxLocked(func() error {
		// 与 DeleteThread 共用同一份内存表摘除（含 codemode store 内存层）；
		// 同时标删 Branch 与子树 Thread，一次 flush 提交两个删除集。
		e.deletedBranches[branchID] = true
		delete(e.branches, branchID)
		e.deleteConvsLocked(order2...)
		return nil
	}); err != nil {
		e.restoreDeleteStateLocked(snap)
		slog.Warn("Branch删状态库失败，已回滚内存且未删盘", "branch", branchID, "err", logging.ErrText(err, 200))
		return err
	}
	// DB 已删成功：再删盘（失败只留无害孤儿，warn 记首错返回）。
	var firstErr error
	if e.storeDir != "" {
		for _, id := range order2 {
			if err := domain.DeleteThreadDir(e.storeDir, id); err != nil {
				slog.Warn("Thread删盘失败", "branch", branchID, "thread", id, "err", logging.ErrText(err, 200))
				if firstErr == nil {
					firstErr = err
				}
			}
		}
		if err := domain.DeleteBranchFile(e.storeDir, branchID); err != nil {
			slog.Warn("Branch删盘失败", "branch", branchID, "err", logging.ErrText(err, 200))
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	for _, id := range order2 {
		e.bus.Publish(events.Event{Type: events.EventThreadDeleted, ThreadID: id, ParentThreadID: parentOf[id], BranchID: branchID})
	}
	e.bus.Publish(events.Event{Type: events.EventBranchDeleted, BranchID: branchID})
	return firstErr
}

// GetBranch 取Branch快照。
func (e *Engine) GetBranch(id string) (domain.Branch, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.branches[id]
	if !ok {
		return domain.Branch{}, false
	}
	return *b, true
}

// ListBranches 返回Branch快照，按 br_N 数字序排。
func (e *Engine) ListBranches() []domain.Branch {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]domain.Branch, 0, len(e.branches))
	for _, b := range e.branches {
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool { return domain.CompareBranchID(out[i].ID, out[j].ID) < 0 })
	return out
}

// AttachThread 把 Thread 挂到 Branch 下：置 Thread.BranchID + Branch ThreadIDs 去重追加，双落盘。
// Branch/Thread不存在报错；已挂载同一Branch幂等成功。
func (e *Engine) AttachThread(branchID, threadID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.branches[branchID]
	if !ok {
		return fmt.Errorf("Branch %s 不存在%w", branchID, apicontract.ErrNotFound)
	}
	t, ok := e.threads[threadID]
	if !ok {
		return fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	// 跨 Branch 改挂：旧 Branch 摘除 + Thread 改挂 + 新 Branch 追加合成一个状态库事务：
	// 分次提交中途崩会留下「Thread 已改挂、旧 Branch 仍残留 ID」或丢挂载的半挂状态。
	if err := e.withTxLocked(func() error {
		// 跨 Branch 改挂：先从旧 Branch 摘除并落盘，避免旧 Branch 永久残留已迁走的 ID。
		if oldID := t.BranchID; oldID != "" && oldID != branchID {
			if old, ok := e.branches[oldID]; ok {
				kept := make([]string, 0, len(old.ThreadIDs))
				for _, id := range old.ThreadIDs {
					if id != threadID {
						kept = append(kept, id)
					}
				}
				old.ThreadIDs = kept
				e.saveBranchLocked(old)
			}
		}
		t.BranchID = branchID
		found := false
		for _, id := range b.ThreadIDs {
			if id == threadID {
				found = true
				break
			}
		}
		if !found {
			b.ThreadIDs = append(b.ThreadIDs, threadID)
		}
		e.saveThreadLocked(t)
		e.saveBranchLocked(b)
		return nil
	}); err != nil {
		e.saveConvLocked(threadID, err, "Thread")
	}
	return nil
}

// saveBranchLocked Branch变异点后标脏并（在无批量事务时）立即落盘。调用方须持有 e.mu；
// storeDir 为空时 no-op；失败只 warn，永不崩业务。
func (e *Engine) saveBranchLocked(b *domain.Branch) {
	if e.storeDir == "" || e.state == nil || b == nil {
		return
	}
	delete(e.deletedBranches, b.ID)
	e.dirtyBranches[b.ID] = true
	if err := e.flushStateLocked(); err != nil {
		slog.Warn("Branch落盘失败", "branch", b.ID, "err", logging.ErrText(err, 200))
	}
}

// loadBranchesLocked 从 storeDir 恢复 Branch，并把 branchSeq 置为 max(br_N)。
// 调用方须持有 e.mu；present 是全量盘上 Thread 存在集（由 LoadThreads 传入，含未载入的归档），
// owners 是盘上 Thread.BranchID 归属表：既剪缺盘 dangling 边，也剪跨 Branch 改挂后的旧 Branch 残留，
// 归档 Thread 的真实 Branch 关联保留不写丢。两者都由 LoadThreads 的 meta 扫描一并给出，
// 本函数不扫盘（扫盘只会取到 BranchID，却要付出全量消息反序列化的内存代价）。
// 读库失败返回 error、不降级成空 Branch 集：空集会让上层以「没有 Branch」启动，
// 随后的 Sync 回写把挂空的关联当真相落盘，同样永久丢关联（与 LoadAllMeta 的 fail-fast 同口径）。
func (e *Engine) loadBranchesLocked(present map[string]bool, owners map[string]string) error {
	if e.storeDir == "" || e.state == nil {
		return nil
	}
	branches, err := e.state.LoadBranches(present, owners)
	if err != nil {
		return err
	}
	loaded := 0
	for i := range branches {
		cp := branches[i]
		e.branches[cp.ID] = &cp
		loaded++
	}
	if max := domain.MaxBranchNum(branches); max >= 0 {
		for {
			cur := e.branchSeq.Load()
			if int64(max) <= cur || e.branchSeq.CompareAndSwap(cur, int64(max)) {
				break
			}
		}
	}
	slog.Info("Branch已恢复", "dir", e.storeDir, "count", loaded)
	return nil
}

// detachThreadFromBranchLocked 把 Thread 从其Branch摘除（DeleteThread 级联时调）。
// 调用方须持有 e.mu。
func (e *Engine) detachThreadFromBranchLocked(threadID string) {
	t, ok := e.threads[threadID]
	if !ok || t.BranchID == "" {
		return
	}
	b, ok := e.branches[t.BranchID]
	if !ok {
		return
	}
	kept := make([]string, 0, len(b.ThreadIDs))
	for _, id := range b.ThreadIDs {
		if id != threadID {
			kept = append(kept, id)
		}
	}
	b.ThreadIDs = kept
	e.saveBranchLocked(b)
}
