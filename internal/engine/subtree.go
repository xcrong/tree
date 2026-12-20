package engine

import (
	"sort"

	"github.com/xcrong/tree/internal/domain"
)

// subtree.go 是子树遍历的共用 helper：按「Children 序优先，再补 ParentThreadID 反向挂载」
// 合并两处边，避免只走 Children 漏掉反向挂载的子单（Delete/Archive/cancelDFS/spawn 限流同口径）。

// childSubThreadsLocked 返回 parentID 下全部直接子 SubThread ID（调用方须持 e.mu）：
// Children 序优先，再补反向挂载者（s.ParentThreadID == parentID，按 ID 序），去重、
// 跳过自身与不存在的 SubThread。
func (e *Engine) childSubThreadsLocked(parentID string) []string {
	seen := map[string]bool{parentID: true}
	var out []string
	if t, ok := e.threads[parentID]; ok {
		for _, cid := range t.Children {
			if seen[cid] {
				continue
			}
			if _, exists := e.subThreads[cid]; !exists {
				continue
			}
			seen[cid] = true
			out = append(out, cid)
		}
	}
	var extra []string
	for id, s := range e.subThreads {
		if s.ParentThreadID == parentID && !seen[id] {
			seen[id] = true
			extra = append(extra, id)
		}
	}
	sort.Slice(extra, func(i, j int) bool { return domain.CompareThreadID(extra[i], extra[j]) < 0 })
	return append(out, extra...)
}

// collectSubtreeLocked 按父→子前序收集 rootID 及其整棵子树（含 root 自身，调用方须持 e.mu）。
// 合并 Children 与反向挂载子单，visited 防环。
func (e *Engine) collectSubtreeLocked(rootID string) []string {
	seen := map[string]bool{rootID: true}
	ids := []string{rootID}
	var walk func(cur string)
	walk = func(cur string) {
		for _, cid := range e.childSubThreadsLocked(cur) {
			if seen[cid] {
				continue
			}
			seen[cid] = true
			ids = append(ids, cid)
			walk(cid)
		}
	}
	walk(rootID)
	return ids
}
