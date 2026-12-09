package engine

import (
	"log/slog"
	"sort"

	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/session"
)

// 会话持久化胶水：Store 实现在 internal/session/store.go（选 session 而非 engine，
// 因为 Branch 类型在 session，engine 本就依赖 session，无循环；transport 接口不动）。
// New 签名保持不变（headless 单测直调）：SetStoreDir+LoadBranches 由 main 组装时调。
// storeDir 为空时所有落盘均为 no-op，老单测行为不变。

// SetStoreDir 指定会话目录（~/.local/share/tree/sessions，见 session.SessionsDir）。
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

// ListBranches 返回分支快照，按 br_N 数字序排（末尾即最新，供 main 恢复 active）。
// includeArchived=false 默认隐藏已归档（侧栏同口径）；true 查全量（供取消归档/恢复）。
func (e *Engine) ListBranches(includeArchived bool) []session.Branch {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]session.Branch, 0, len(e.branches))
	for _, b := range e.branches {
		if !includeArchived && b.Status == session.StatusArchived {
			continue
		}
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool {
		ni, oki := session.BranchNum(out[i].ID)
		nj, okj := session.BranchNum(out[j].ID)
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

// LoadBranches 从 storeDir 恢复分支，并把 idSeq 置为 max(br_N)。
// includeArchived=false 默认跳过已归档（侧栏默认隐藏同口径）；true 查全量。
// 坏文件/空文件整文件跳过（store 层已定）；已删=文件没了，LoadAll 见不到即跳过。
// nextID 是 Add(1) 后用值，故存 max 即可让新分支=br_{max+1}；
// 上次 running 的分支已随进程死亡，统一按 pending 恢复，避免重启后“假跑中”。
func (e *Engine) LoadBranches(includeArchived bool) error {
	e.mu.Lock()
	dir := e.storeDir
	e.mu.Unlock()
	if dir == "" {
		return nil
	}
	all, err := session.LoadAll(dir)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	loaded := 0
	for i := range all {
		b := all[i]
		if !includeArchived && b.Status == session.StatusArchived {
			continue
		}
		if b.Status == session.StatusRunning {
			b.Status = session.StatusPending
		}
		cp := b
		e.branches[cp.ID] = &cp
		loaded++
	}
	if max := session.MaxBranchNum(all); max >= 0 {
		for {
			cur := e.idSeq.Load()
			if int64(max) <= cur || e.idSeq.CompareAndSwap(cur, int64(max)) {
				break
			}
		}
	}
	slog.Info("会话已恢复", "dir", dir, "count", loaded, "files", len(all), "includeArchived", includeArchived)
	return nil
}

// Sync 全量同步落盘（退出时调一次；坏文件只 warn，首错返回）。
func (e *Engine) Sync() error {
	e.mu.Lock()
	dir := e.storeDir
	snap := make([]session.Branch, 0, len(e.branches))
	for _, b := range e.branches {
		snap = append(snap, *b)
	}
	e.mu.Unlock()
	if dir == "" {
		return nil
	}
	var firstErr error
	for i := range snap {
		if err := session.SaveBranch(dir, snap[i]); err != nil {
			slog.Warn("会话同步失败", "branch", snap[i].ID, "err", logging.ErrText(err, 200))
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// saveOneLocked 变异点后同步 Save。调用方须持有 e.mu（锁内做小 JSON 写盘可接受）；
// storeDir 为空时 no-op；失败只 warn，永不崩业务。
func (e *Engine) saveOneLocked(b *session.Branch) {
	if e.storeDir == "" || b == nil {
		return
	}
	if err := session.SaveBranch(e.storeDir, *b); err != nil {
		slog.Warn("分支落盘失败", "branch", b.ID, "err", logging.ErrText(err, 200))
	}
}
