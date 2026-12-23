package engine

import (
	"fmt"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

// ContextUsage 给底栏容量树提供权威口径：Used 只认服务端 usage 真值
// （上轮 InputTokens），不做任何本地估算拆解；首轮前/压缩后无真值回 0。
// 前端只看 Used/Limit/Threshold/Messages（Messages 为 len(req.Messages) 真值）。
func (e *Engine) ContextUsage(threadID string) (domain.ContextUsage, error) {
	var u domain.ContextUsage
	req := e.buildReq(threadID)
	if req == nil {
		return u, fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}

	// buildReq 已在锁外完成；绑定快照也只在锁内取标量，provider 解析放锁外，
	// 避免 resolveBinding/resolveSubBinding 里再拿 e.mu/bindingMu 死锁。
	e.mu.Lock()
	var t domain.Thread
	var s domain.SubThread
	parentProviderID := ""
	isThread := false
	lastInput := 0
	if cur, ok := e.threads[threadID]; ok {
		isThread = true
		t = *cur
		lastInput = cur.LastInputTokens
	} else if cur, ok := e.subThreads[threadID]; ok {
		s = *cur
		lastInput = cur.LastInputTokens
		if parent, ok := e.threads[s.ParentThreadID]; ok {
			parentProviderID = parent.ProviderID
		}
	} else {
		e.mu.Unlock()
		return u, fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	e.mu.Unlock()

	var prov providers.Provider
	if isThread {
		u.ProviderID = t.ProviderID
		prov, u.Model = e.resolveBinding(t)
	} else {
		kd := e.kindDefault(s.Kind)
		u.ProviderID = kd.Provider
		if u.ProviderID == "" {
			u.ProviderID = parentProviderID
		}
		prov, u.Model = e.resolveSubBinding(s)
	}

	u.Used = lastInput
	u.Messages = len(req.Messages)

	limit := providers.ContextLimit(prov, u.Model)
	u.LimitSource = domain.LimitSourceUnknown
	switch {
	case limit > 0:
		u.LimitSource = domain.LimitSourceProfile
	case prov != nil:
		limit = compactDefaultCtx
		u.LimitSource = domain.LimitSourceDefault
	}
	u.Limit = limit
	u.Threshold = compactThreshold(limit)
	return u, nil
}
