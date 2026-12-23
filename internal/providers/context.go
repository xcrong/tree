package providers

// profileLookup 由嵌 baseProvider 的协议实现满足，供档案查询复用。
type profileLookup interface {
	profileFor(string) *ModelProfile
}

func providerProfile(p Provider, model string) *ModelProfile {
	lookup, ok := p.(profileLookup)
	if !ok {
		return nil
	}
	return lookup.profileFor(model)
}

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
	if pr := providerProfile(p, m); pr != nil {
		return pr.ContextTokens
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
	if pr := providerProfile(p, m); pr != nil {
		return pr.Vision
	}
	return false
}
