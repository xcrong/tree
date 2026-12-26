package engine

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

// CompactManual 手动压缩入口：默认（空/snapshot/local）走无 LLM 的本地版本化归档，
// 只有显式 soft 调用 LLM 摘要（同样写版本化归档以便后续继承）。
// 切分点与 keep 预算共享 auto-compact 口径（按 Thread 绑定模型的 context 上限算），
// 保证手动与自动触发后的尾部水位一致。调用方持有 Thread 锁期间不得并发跑 runLoop。
func (e *Engine) CompactManual(threadID, mode string) (string, int, int, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "", "snapshot", "local":
		mode = "local"
	case "soft":
	default:
		return "", 0, 0, fmt.Errorf("compact mode 非法 %q，只允许 local|snapshot|soft", mode)
	}
	l := e.threadLock(threadID)
	if !l.TryLock() {
		slog.Warn("compact 拒绝：Thread串行中", "thread", threadID, "mode", mode)
		return mode, 0, 0, fmt.Errorf("Thread %s 正在跑，稍后重试%w", threadID, apicontract.ErrConflict)
	}
	defer l.Unlock()

	// 先取快照与绑定：provider 解析内部会拿 bindingMu/e.mu，不能在 e.mu 内调。
	e.mu.Lock()
	if e.running[threadID] {
		e.mu.Unlock()
		return mode, 0, 0, fmt.Errorf("Thread %s 正在跑，稍后重试%w", threadID, apicontract.ErrConflict)
	}
	var (
		snap     []domain.Message
		archived bool
		thread   *domain.Thread
		sub      *domain.SubThread
	)
	if t, ok := e.threads[threadID]; ok {
		if !e.ensureMsgsLocked(threadID) {
			err := e.convUnreachableErrLocked(threadID)
			e.mu.Unlock()
			return mode, 0, 0, err
		}
		cp := *t
		thread = &cp
		snap = append([]domain.Message(nil), cp.Messages...)
		archived = cp.Status == domain.StatusArchived
	} else if s, ok := e.subThreads[threadID]; ok {
		if !e.ensureMsgsLocked(threadID) {
			err := e.convUnreachableErrLocked(threadID)
			e.mu.Unlock()
			return mode, 0, 0, err
		}
		cp := *s
		sub = &cp
		snap = append([]domain.Message(nil), cp.Messages...)
		archived = cp.Status == domain.StatusArchived
	} else {
		e.mu.Unlock()
		return mode, 0, 0, fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	e.mu.Unlock()
	if archived {
		if sub != nil {
			return mode, len(snap), len(snap), fmt.Errorf("SubThread %s 已归档，跳过压缩%w", threadID, apicontract.ErrConflict)
		}
		return mode, len(snap), len(snap), fmt.Errorf("Thread %s 已归档，跳过压缩%w", threadID, apicontract.ErrConflict)
	}

	var prov providers.Provider
	var model string
	if thread != nil {
		prov, model = e.resolveBinding(*thread)
	} else {
		prov, model = e.resolveSubBinding(*sub)
	}
	keepBudget := compactKeepBudget(compactThreshold(e.contextTokensFor(prov, model)))
	// 切分点与条数只在模型窗口（上一保留起点之后）里算，窗口外旧消息留作展示历史。
	win := windowStart(snap)
	split := findCompactSplit(snap, win, keepBudget)
	if split <= 0 {
		return mode, len(snap), len(snap), fmt.Errorf("消息过少或尾部过大，无需压缩")
	}

	if mode == "soft" {
		if err := e.compactNow(context.Background(), threadID, "", prov, model, keepBudget, "soft"); err != nil {
			return mode, len(snap) - win, 0, err
		}
		e.mu.Lock()
		if !e.ensureMsgsLocked(threadID) {
			e.warnConvLoadFailureLocked(threadID, "压缩后条数")
		}
		after := 0
		if t, ok := e.threads[threadID]; ok {
			after = len(t.Messages) - windowStart(t.Messages)
		} else if s, ok := e.subThreads[threadID]; ok {
			after = len(s.Messages) - windowStart(s.Messages)
		}
		e.mu.Unlock()
		return mode, len(snap) - win, after, nil
	}

	// 默认本地归档：先持久化版本化归档，再追加压缩块（归档落盘失败即中止，不留悬空元数据）。
	if err := e.compactLocalNow(context.Background(), threadID, prov, model, keepBudget); err != nil {
		return mode, len(snap) - win, 0, err
	}
	e.mu.Lock()
	if !e.ensureMsgsLocked(threadID) {
		e.warnConvLoadFailureLocked(threadID, "压缩后条数")
	}
	after := 0
	if t, ok := e.threads[threadID]; ok {
		after = len(t.Messages) - windowStart(t.Messages)
	} else if s, ok := e.subThreads[threadID]; ok {
		after = len(s.Messages) - windowStart(s.Messages)
	}
	e.mu.Unlock()
	return mode, len(snap) - win, after, nil
}
