package engine

import (
	"fmt"
	"path/filepath"

	"github.com/xcrong/tree/internal/session"
)

// SetWorkspaces 整体替换分支工作区（空分支事后绑定的补救口：
// Prompt 空 Workspace fail-fast 后经此绑定即可再发）。
// 跑中禁改（沿 Prompt/Delete 同口径：分支锁 TryLock 快拒 + running 双重检查）；
// Depth0 根筐不可改；不存在报错。校验底线：每项 Path 非空且为绝对路径，
// 失败整单拒绝、原值不动；Repo/Scope/ReadOnly 原样存，不存在不拦。成功后落盘。
func (e *Engine) SetWorkspaces(branchID string, ws []session.Workspace) error {
	l := e.branchLock(branchID)
	if !l.TryLock() {
		return fmt.Errorf("分支 %s 正在跑，稍后重试", branchID)
	}
	defer l.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.running[branchID] {
		return fmt.Errorf("分支 %s 正在跑，稍后重试", branchID)
	}
	b, ok := e.branches[branchID]
	if !ok {
		return fmt.Errorf("分支 %s 不存在", branchID)
	}
	if b.Depth == 0 {
		return fmt.Errorf("Depth0 根筐不可改")
	}
	for i := range ws {
		if ws[i].Path == "" {
			return fmt.Errorf("工作区 %d Path 为空", i)
		}
		if !filepath.IsAbs(ws[i].Path) {
			return fmt.Errorf("工作区 %d Path 须为绝对路径：%q", i, ws[i].Path)
		}
	}
	cp := make([]session.Workspace, 0, len(ws))
	for _, w := range ws {
		cp = append(cp, session.Workspace{
			Path: w.Path, Repo: w.Repo,
			Scope:    append([]string(nil), w.Scope...),
			ReadOnly: w.ReadOnly,
		})
	}
	b.Workspaces = cp
	e.saveOneLocked(b)
	return nil
}
