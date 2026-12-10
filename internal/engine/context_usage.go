package engine

import (
	"fmt"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
)

// ContextUsage 给底栏容量树提供权威口径：直接复用 buildReq 的真实请求估算，
// 拆分 system/tools/history，避免前端按落盘消息瞎估（图片 base64 展开等差异）。
func (e *Engine) ContextUsage(threadID string) (session.ContextUsage, error) {
	var u session.ContextUsage
	req := e.buildReq(threadID)
	if req == nil {
		return u, fmt.Errorf("Thread %s 不存在", threadID)
	}

	// buildReq 已在锁外完成；绑定快照也只在锁内取标量，provider 解析放锁外，
	// 避免 resolveBinding/resolveSubBinding 里再拿 e.mu/bindingMu 死锁。
	e.mu.Lock()
	var t session.Thread
	var s session.SubThread
	parentProviderID := ""
	isThread := false
	if cur, ok := e.threads[threadID]; ok {
		isThread = true
		t = *cur
	} else if cur, ok := e.subThreads[threadID]; ok {
		s = *cur
		if parent, ok := e.threads[s.ParentThreadID]; ok {
			parentProviderID = parent.ProviderID
		}
	} else {
		e.mu.Unlock()
		return u, fmt.Errorf("Thread %s 不存在", threadID)
	}
	e.mu.Unlock()

	var prov providers.Provider
	if isThread {
		u.ProviderID = t.ProviderID
		prov, u.Model = e.resolveBinding(t)
	} else {
		kd := e.kindDefault(s.Kind)
		u.ProviderID = kd.ProviderID
		if u.ProviderID == "" {
			u.ProviderID = parentProviderID
		}
		prov, u.Model = e.resolveSubBinding(s)
	}

	historyMsgs := req.Messages
	if len(historyMsgs) > 0 && historyMsgs[0].Role == "system" {
		u.System = estimateMessagesTokens(historyMsgs[:1])
		historyMsgs = historyMsgs[1:]
	}
	u.History = estimateMessagesTokens(historyMsgs)
	u.Tools = estimateReqTokens(req) - u.System - u.History
	for _, m := range historyMsgs {
		for _, b := range m.Blocks {
			if b.Kind == "image" {
				u.Images += estimateBlockTokens(b)
			}
		}
	}
	u.Used = u.System + u.Tools + u.History // Images 是 History 子项，不另加。
	u.Messages = len(req.Messages)

	limit := providers.ContextLimit(prov, u.Model)
	u.LimitSource = session.LimitSourceUnknown
	switch {
	case limit > 0:
		u.LimitSource = session.LimitSourceProfile
	case prov != nil:
		limit = compactDefaultCtx
		u.LimitSource = session.LimitSourceDefault
	}
	u.Limit = limit
	u.Threshold = compactThreshold(limit)
	return u, nil
}

// estimateMessagesTokens 是 estimateReqTokens 消息部分的同一口径，单独抽出供拆分用。
// 只复用 estimateBlockTokens，不改 compact.go 的估算行为。
func estimateMessagesTokens(msgs []providers.Message) int {
	total := 0
	for _, m := range msgs {
		total += 8
		for _, b := range m.Blocks {
			total += estimateBlockTokens(b)
		}
	}
	return total
}
