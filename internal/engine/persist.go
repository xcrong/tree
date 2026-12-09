package engine

import (
	"log/slog"
	"sort"

	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/session"
)

// Thread 持久化胶水：Store 实现在 internal/session/store.go（选 session 而非 engine，
// 因为 Thread 类型在 session，engine 本就依赖 session，无循环；transport 接口不动）。
// New 签名保持不变（headless 单测直调）：SetStoreDir+LoadThreads 由 main 组装时调。
// storeDir 为空时所有落盘均为 no-op，老单测行为不变。

// SetStoreDir 指定会话目录（~/.local/share/tree/threads，见 session.ThreadsDir）。
func (e *Engine) SetStoreDir(dir string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.storeDir = dir
}

// StoreDir 返回当前会话目录（空=未启用持久化）。
func (e *Engine) StoreDir() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.storeDir
}

// ListThreads 返回主会话快照，按 th_N 数字序排（末尾即最新，供 main 恢复 active）。
// includeArchived=false 默认隐藏已归档（侧栏同口径）；true 查全量（供取消归档/恢复）。
func (e *Engine) ListThreads(includeArchived bool) []session.Thread {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]session.Thread, 0, len(e.threads))
	for _, t := range e.threads {
		if !includeArchived && t.Status == session.StatusArchived {
			continue
		}
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
		ni, oki := session.ThreadNum(out[i].ID)
		nj, okj := session.ThreadNum(out[j].ID)
		if oki && okj {
			return ni < nj
		}
		if oki != okj {
			return oki
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ListSubThreads 返回子会话快照，按 th_N 数字序排（与 ListThreads 同口径）。
func (e *Engine) ListSubThreads(includeArchived bool) []session.SubThread {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]session.SubThread, 0, len(e.subThreads))
	for _, s := range e.subThreads {
		if !includeArchived && s.Status == session.StatusArchived {
			continue
		}
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		ni, oki := session.ThreadNum(out[i].ID)
		nj, okj := session.ThreadNum(out[j].ID)
		if oki && okj {
			return ni < nj
		}
		if oki != okj {
			return oki
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// LoadThreads 从 storeDir 恢复主会话与子会话，并把 idSeq 置为 max(th_N)。
// includeArchived=false 默认跳过已归档（侧栏默认隐藏同口径）；true 查全量。
// 坏文件/空文件整文件跳过（store 层已定）；已删=文件没了，LoadAll 见不到即跳过。
// nextThreadID 是 Add(1) 后用值，故存 max 即可让新会话=th_{max+1}；
// 上次 running 的会话已随进程死亡，统一按 pending 恢复，避免重启后“假跑中”。
func (e *Engine) LoadThreads(includeArchived bool) error {
	e.mu.Lock()
	dir := e.storeDir
	e.mu.Unlock()
	if dir == "" {
		return nil
	}
	threads, subs, err := session.LoadAll(dir)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	loaded := 0
	for i := range threads {
		t := threads[i]
		if !includeArchived && t.Status == session.StatusArchived {
			continue
		}
		if t.Status == session.StatusRunning {
			t.Status = session.StatusPending
		}
		cp := t
		e.threads[cp.ID] = &cp
		loaded++
	}
	for i := range subs {
		s := subs[i]
		if !includeArchived && s.Status == session.StatusArchived {
			continue
		}
		if s.Status == session.StatusRunning {
			s.Status = session.StatusPending
		}
		cp := s
		e.subThreads[cp.ID] = &cp
		loaded++
	}
	if max := session.MaxThreadNum(threads, subs); max >= 0 {
		for {
			cur := e.idSeq.Load()
			if int64(max) <= cur || e.idSeq.CompareAndSwap(cur, int64(max)) {
				break
			}
		}
	}
	e.loadBranchesLocked()
	slog.Info("会话已恢复", "dir", dir, "count", loaded, "threads", len(threads), "subs", len(subs), "includeArchived", includeArchived)
	return nil
}

// Sync 全量同步落盘（退出时调一次；坏文件只 warn，首错返回）。
// 持 mu 全程写：小 JSON 落盘可接受，避免快照后并发追加丢失（Sync-concurrent-append
// 回归：快照外写会丢更新，全程持锁保证追加与落盘串行）。
func (e *Engine) Sync() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	dir := e.storeDir
	if dir == "" {
		return nil
	}
	var firstErr error
	for _, t := range e.threads {
		if err := session.SaveThread(dir, *t); err != nil {
			slog.Warn("会话同步失败", "thread", t.ID, "err", logging.ErrText(err, 200))
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	for _, s := range e.subThreads {
		if err := session.SaveSubThread(dir, *s); err != nil {
			slog.Warn("子会话同步失败", "thread", s.ID, "err", logging.ErrText(err, 200))
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	for _, b := range e.branches {
		if err := session.SaveBranch(dir, *b); err != nil {
			slog.Warn("项目同步失败", "branch", b.ID, "err", logging.ErrText(err, 200))
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// saveThreadLocked 主会话变异点后同步 Save。调用方须持有 e.mu（锁内做小 JSON 写盘可接受）；
// storeDir 为空时 no-op；失败只 warn，永不崩业务。
func (e *Engine) saveThreadLocked(t *session.Thread) {
	if e.storeDir == "" || t == nil {
		return
	}
	if err := session.SaveThread(e.storeDir, *t); err != nil {
		slog.Warn("主会话落盘失败", "thread", t.ID, "err", logging.ErrText(err, 200))
	}
}

// saveSubThreadLocked 子会话变异点后同步 Save，口径与 saveThreadLocked 一致。
func (e *Engine) saveSubThreadLocked(s *session.SubThread) {
	if e.storeDir == "" || s == nil {
		return
	}
	if err := session.SaveSubThread(e.storeDir, *s); err != nil {
		slog.Warn("子会话落盘失败", "thread", s.ID, "err", logging.ErrText(err, 200))
	}
}
