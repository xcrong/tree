package engine

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/transport"
)

// CompactManual 手动压缩入口：mode 空/snapshot 走无 LLM 的快照硬切，soft 走 compactNow 摘要替换。
// 两种模式共用 auto-compact 的切分点与 keep 预算（按会话绑定模型的 context 上限算），
// 保证手动与自动触发后的尾部水位一致。调用方持有会话锁期间不得并发跑 runLoop。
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
		slog.Warn("compact 拒绝：会话串行中", "thread", threadID, "mode", mode)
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
		snap     []session.Message
		archived bool
		thread   *session.Thread
		sub      *session.SubThread
	)
	if t, ok := e.threads[threadID]; ok {
		cp := *t
		thread = &cp
		snap = append([]session.Message(nil), cp.Messages...)
		archived = cp.Status == session.StatusArchived
	} else if s, ok := e.subThreads[threadID]; ok {
		cp := *s
		sub = &cp
		snap = append([]session.Message(nil), cp.Messages...)
		archived = cp.Status == session.StatusArchived
	} else {
		e.mu.Unlock()
		return mode, 0, 0, fmt.Errorf("Thread %s 不存在", threadID)
	}
	e.mu.Unlock()
	if archived {
		if sub != nil {
			return mode, len(snap), len(snap), fmt.Errorf("子会话 %s 已归档，跳过压缩", threadID)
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
	split := findCompactSplit(snap, keepBudget)
	if split <= 0 {
		return mode, len(snap), len(snap), fmt.Errorf("消息过少或尾部过大，无需压缩")
	}

	if mode == "soft" {
		if err := e.compactNow(context.Background(), threadID, "", prov, model, keepBudget, "soft"); err != nil {
			return mode, len(snap), 0, err
		}
		e.mu.Lock()
		after := 0
		if t, ok := e.threads[threadID]; ok {
			after = len(t.Messages)
		} else if s, ok := e.subThreads[threadID]; ok {
			after = len(s.Messages)
		}
		e.mu.Unlock()
		return mode, len(snap), after, nil
	}

	// 快照先落盘再改内存/主消息流：落盘失败时会话保持原样，不产生“截了却没归档”。
	snapshotPath := "（未启用会话落盘，本次未生成快照文件）"
	if e.storeDir != "" {
		p, err := session.SaveSnapshot(e.storeDir, threadID, snap)
		if err != nil {
			return mode, len(snap), 0, fmt.Errorf("历史快照落盘失败: %w", err)
		}
		snapshotPath = p
	}
	snapshotBlock := session.Message{
		Role: "user",
		Blocks: []session.Block{{Kind: "compact", Text: "",
			Compact: &session.CompactInfo{Mode: "snapshot", At: time.Now().UTC().Format(time.RFC3339), SnapshotPath: snapshotPath}}},
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	var cur []session.Message
	if t, ok := e.threads[threadID]; ok {
		if t.Status == session.StatusArchived {
			return mode, len(snap), len(snap), fmt.Errorf("Thread %s 已归档，跳过压缩", threadID)
		}
		cur = t.Messages
	} else if s, ok := e.subThreads[threadID]; ok {
		if s.Status == session.StatusArchived {
			return mode, len(snap), len(snap), fmt.Errorf("子会话 %s 已归档，跳过压缩", threadID)
		}
		cur = s.Messages
	} else {
		return mode, len(snap), 0, fmt.Errorf("Thread %s 不存在", threadID)
	}
	// 快照窗口内 steer 追加的消息按 append-only 保留，不随前缀一起截掉。
	var appended []session.Message
	if len(cur) > len(snap) {
		appended = append([]session.Message(nil), cur[len(snap):]...)
	}
	tail := append([]session.Message(nil), snap[split:]...)
	next := make([]session.Message, 0, len(tail)+len(appended)+1)
	next = append(next, snapshotBlock)
	next = append(next, tail...)
	next = append(next, appended...)
	before := len(cur)
	if ci := next[0].Blocks[0].Compact; ci != nil {
		ci.Before = before
		ci.After = len(next)
	}
	if t, ok := e.threads[threadID]; ok {
		t.Messages = next
		if err := e.rewriteMessagesLocked(t.ID, next); err != nil {
			return mode, before, 0, err
		}
		e.saveThreadLocked(t)
	} else if s, ok := e.subThreads[threadID]; ok {
		s.Messages = next
		if err := e.rewriteMessagesLocked(s.ID, next); err != nil {
			return mode, before, 0, err
		}
		e.saveSubThreadLocked(s)
	}
	slog.Info("手动 compact 已快照硬切", "thread", threadID, "mode", mode, "before", before, "split", split, "after", len(next))
	e.bus.Publish(transport.Event{Type: transport.EventThreadCompacted, ThreadID: threadID, Payload: len(next)})
	return mode, before, len(next), nil
}
