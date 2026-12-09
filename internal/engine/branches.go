package engine

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/session"
)

// branches.go：项目筐（Branch）的建/查/挂载。
// Branch 只装 Thread ID，不跑 LLM；Thread 经 AttachThread 挂到筐下，
// 落盘与会话同目录（br_*.json），LoadThreads/Sync 一并处理。

// nextBranchID 生成 br_N（调用方须持有 e.mu）。
func (e *Engine) nextBranchID() string {
	return fmt.Sprintf("br_%d", e.branchSeq.Add(1))
}

// CreateBranch 建项目筐：只建筐+落盘，不跑 loop。
// title 空/空白回退 DefaultBranchTitle。
func (e *Engine) CreateBranch(_ context.Context, title string) session.Branch {
	e.mu.Lock()
	defer e.mu.Unlock()
	if strings.TrimSpace(title) == "" {
		title = session.DefaultBranchTitle
	} else {
		title = strings.TrimSpace(title)
	}
	b := &session.Branch{ID: e.nextBranchID(), Title: title, ThreadIDs: []string{}}
	e.branches[b.ID] = b
	e.saveBranchLocked(b)
	return *b
}

// GetBranch 取项目筐快照。
func (e *Engine) GetBranch(id string) (session.Branch, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.branches[id]
	if !ok {
		return session.Branch{}, false
	}
	return *b, true
}

// ListBranches 返回项目筐快照，按 br_N 数字序排。
func (e *Engine) ListBranches() []session.Branch {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]session.Branch, 0, len(e.branches))
	for _, b := range e.branches {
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

// AttachThread 把 Thread 挂到项目筐下：置 Thread.BranchID + 筐 ThreadIDs 去重追加，双落盘。
// 项目/会话不存在报错；已挂载同一筐幂等成功。
func (e *Engine) AttachThread(branchID, threadID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.branches[branchID]
	if !ok {
		return fmt.Errorf("项目 %s 不存在", branchID)
	}
	t, ok := e.threads[threadID]
	if !ok {
		return fmt.Errorf("Thread %s 不存在", threadID)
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
}

// saveBranchLocked 项目变异点后同步 Save。调用方须持有 e.mu；
// storeDir 为空时 no-op；失败只 warn，永不崩业务。
func (e *Engine) saveBranchLocked(b *session.Branch) {
	if e.storeDir == "" || b == nil {
		return
	}
	if err := session.SaveBranch(e.storeDir, *b); err != nil {
		slog.Warn("项目落盘失败", "branch", b.ID, "err", logging.ErrText(err, 200))
	}
}

// loadBranchesLocked 从 storeDir 恢复项目筐，并把 branchSeq 置为 max(br_N)。
// 调用方须持有 e.mu；ThreadIDs dangling 的剪枝由 session.LoadBranches 按
// present（主会话存在集）完成。
func (e *Engine) loadBranchesLocked() {
	if e.storeDir == "" {
		return
	}
	present := make(map[string]bool, len(e.threads))
	for id := range e.threads {
		present[id] = true
	}
	branches, err := session.LoadBranches(e.storeDir, present)
	if err != nil {
		slog.Warn("项目恢复失败", "dir", e.storeDir, "err", logging.ErrText(err, 200))
		return
	}
	loaded := 0
	for i := range branches {
		cp := branches[i]
		e.branches[cp.ID] = &cp
		loaded++
	}
	if max := session.MaxBranchNum(branches); max >= 0 {
		for {
			cur := e.branchSeq.Load()
			if int64(max) <= cur || e.branchSeq.CompareAndSwap(cur, int64(max)) {
				break
			}
		}
	}
	slog.Info("项目已恢复", "dir", e.storeDir, "count", loaded)
}

// detachThreadFromBranchLocked 把 Thread 从其筐摘除（DeleteThread 级联时调）。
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
