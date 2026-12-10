package providers

// ContextLimit 取该模型档案的上下文上限（context_tokens），找不到/未配置回 0。
// engine 侧据此算压缩阈值：0 走默认兜底，不炸 loop。
func ContextLimit(p Provider, model string) int {
	if p == nil {
		return 0
	}
	m := model
	if m == "" {
		m = p.ModelName()
	}
	switch v := p.(type) {
	case *ChatProvider:
		if pr := v.profileFor(m); pr != nil {
			return pr.ContextTokens
		}
	case *ResponsesProvider:
		if pr := v.profileFor(m); pr != nil {
			return pr.ContextTokens
		}
	case *AnthropicProvider:
		if pr := v.profileFor(m); pr != nil {
			return pr.ContextTokens
		}
	}
	return 0
}
