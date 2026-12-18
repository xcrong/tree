package engine

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
)

// CompactManual 手动压缩入口：mode 空/snapshot 走无 LLM 的快照硬切，soft 走 compactNow 摘要替换。
// 两种模式共用 auto-compact 的切分点与 keep 预算（按Thread绑定模型的 context 上限算），
// 保证手动与自动触发后的尾部水位一致。调用方持有Thread 锁期间不得并发跑 runLoop。
func (e *Engine) CompactManual(threadID, mode string) (string, int, int, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "snapshot"
	}
	if mode != "snapshot" && mode != "soft" {
		return "", 0, 0, fmt.Errorf("compact mode 非法 %q，只允许 snapshot|soft", mode)
	}
	l := e.threadLock(threadID)
	if !l.TryLock() {
		slog.Warn("compact 拒绝：Thread串行中", "thread", threadID, "mode", mode)
		return mode, 0, 0, fmt.Errorf("Thread %s 正在跑，稍后重试", threadID)
	}
	defer l.Unlock()

	// 先取快照与绑定：provider 解析内部会拿 bindingMu/e.mu，不能在 e.mu 内调。
	e.mu.Lock()
	if e.running[threadID] {
		e.mu.Unlock()
		return mode, 0, 0, fmt.Errorf("Thread %s 正在跑，稍后重试", threadID)
	}
	var (
		snap     []domain.Message
		archived bool
		thread   *domain.Thread
		sub      *domain.SubThread
	)
	if t, ok := e.threads[threadID]; ok {
		cp := *t
		thread = &cp
		snap = append([]domain.Message(nil), cp.Messages...)
		archived = cp.Status == domain.StatusArchived
	} else if s, ok := e.subThreads[threadID]; ok {
		cp := *s
		sub = &cp
		snap = append([]domain.Message(nil), cp.Messages...)
		archived = cp.Status == domain.StatusArchived
	} else {
		e.mu.Unlock()
		return mode, 0, 0, fmt.Errorf("Thread %s 不存在", threadID)
	}
	e.mu.Unlock()
	if archived {
		if sub != nil {
			return mode, len(snap), len(snap), fmt.Errorf("SubThread %s 已归档，跳过压缩", threadID)
		}
		return mode, len(snap), len(snap), fmt.Errorf("Thread %s 已归档，跳过压缩", threadID)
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
		after := 0
		if t, ok := e.threads[threadID]; ok {
			after = len(t.Messages) - windowStart(t.Messages)
		} else if s, ok := e.subThreads[threadID]; ok {
			after = len(s.Messages) - windowStart(s.Messages)
		}
		e.mu.Unlock()
		return mode, len(snap) - win, after, nil
	}

	// 快照先落盘再改内存/主消息流：落盘失败时Thread保持原样，不产生“截了却没归档”。
	snapshotPath := "（未启用Thread落盘，本次未生成快照文件）"
	if e.storeDir != "" {
		p, err := domain.SaveSnapshot(e.storeDir, threadID, snap)
		if err != nil {
			return mode, len(snap), 0, fmt.Errorf("历史快照落盘失败: %w", err)
		}
		snapshotPath = p
	}
	snapshotBlock := stampMsg(domain.Message{
		Role: "user",
		Blocks: []domain.Block{{Kind: "compact", Text: "",
			Compact: &domain.CompactInfo{Mode: "snapshot", At: time.Now().UTC().Format(time.RFC3339), SnapshotPath: snapshotPath}}},
	})

	e.mu.Lock()
	defer e.mu.Unlock()
	before, after, err := e.applyCompactLocked(threadID, snap, win+split, snapshotBlock)
	if err != nil {
		return mode, before, after, err
	}
	slog.Info("手动 compact 已快照硬切", "thread", threadID, "mode", mode, "before", before, "keptFrom", win+split, "after", after)
	// 压缩是持久变更：bump 版本 → 落盘 meta（rev 随盘）→ 再发事件。
	baseRev, rev := e.bumpRevSaveLocked(threadID)
	e.bus.Publish(events.Event{Type: events.EventThreadCompacted, ThreadID: threadID, Payload: after, Rev: rev, BaseRev: baseRev})
	return mode, before, after, nil
}
