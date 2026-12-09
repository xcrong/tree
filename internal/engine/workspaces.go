package engine

import (
	"fmt"
	"path/filepath"

	"github.com/xcrong/tree/internal/session"
)

// SetWorkspaces 整体替换会话工作区（空会话事后绑定的补救口：
// Prompt 空 Workspace fail-fast 后经此绑定即可再发）。
// 跑中禁改（沿 Prompt/Delete 同口径：会话锁 TryLock 快拒 + running 双重检查）；
// 不存在报错。校验底线：每项 Path 非空且为绝对路径，
// 失败整单拒绝、原值不动；Repo/Scope/ReadOnly 原样存，不存在不拦。成功后落盘。
func (e *Engine) SetWorkspaces(threadID string, ws []session.Workspace) error {
	l := e.threadLock(threadID)
	if !l.TryLock() {
		return fmt.Errorf("Thread %s 正在跑，稍后重试", threadID)
	}
	defer l.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.running[threadID] {
		return fmt.Errorf("Thread %s 正在跑，稍后重试", threadID)
	}
	if t, ok := e.threads[threadID]; ok {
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
		t.Workspaces = cp
		e.saveThreadLocked(t)
		return nil
	}
	if s, ok := e.subThreads[threadID]; ok {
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
		s.Workspaces = cp
		e.saveSubThreadLocked(s)
		return nil
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}
