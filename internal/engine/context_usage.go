package engine

import (
	"fmt"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
)

// ContextUsage 给底栏容量树提供权威口径：Used 只认服务端 usage 真值
// （上轮 InputTokens），不做任何本地估算；首轮前无真值回 0。
// System/Tools/History/Images 恒为 0（旧估算拆解已删除，前端只看 Used/Limit/Threshold/Messages）。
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

	u.Used = lastInput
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
