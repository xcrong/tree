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

// SupportsVision 只认模型档案里显式 vision = true；不按模型名/供应商猜测视觉能力。
// 未知/文本模型回 false，压缩归档展开为有界文本视图并附明确省略提示。
func SupportsVision(p Provider, model string) bool {
	if p == nil {
		return false
	}
	m := model
	if m == "" {
		m = p.ModelName()
	}
	switch v := p.(type) {
	case *ChatProvider:
		if pr := v.profileFor(m); pr != nil {
			return pr.Vision
		}
	case *ResponsesProvider:
		if pr := v.profileFor(m); pr != nil {
			return pr.Vision
		}
	case *AnthropicProvider:
		if pr := v.profileFor(m); pr != nil {
			return pr.Vision
		}
	}
	return false
}
