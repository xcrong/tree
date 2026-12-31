package providers

import "strings"

// profileOf 显式枚举三协议外壳共用的 baseProvider.profileFor。
// 其余实现（如 engine 测试 stub）无模型档案，回 nil 让调用方走默认兜底。
func profileOf(p Provider, model string) *ModelProfile {
	switch v := p.(type) {
	case *ChatProvider:
		return v.profileFor(model)
	case *ResponsesProvider:
		return v.profileFor(model)
	case *AnthropicProvider:
		return v.profileFor(model)
	default:
		return nil
	}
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
	if pr := profileOf(p, m); pr != nil {
		return pr.ContextTokens
	}
	return 0
}

// SupportsVision 取该模型的视觉能力：档案显式 vision=false 才关闭；
// nil（未声明）或档案缺失时默认支持，不按模型名猜测。
func SupportsVision(p Provider, model string) bool {
	if p == nil {
		return false
	}
	m := model
	if m == "" {
		m = p.ModelName()
	}
	if pr := profileOf(p, m); pr != nil && pr.Vision != nil {
		return *pr.Vision
	}
	return true
}

// IsImageRejection 判 provider 错误是否为「模型不支持图片输入」类拒绝：
// 未声明 vision 的纯文本模型默认发图后，网关通常 400 并在文案里点名 image/vision。
// 只认明确点名图片且带否定/不支持语义的文案，避免把普通 400 误判成拒图。
func IsImageRejection(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	mentionsImage := strings.Contains(s, "image") || strings.Contains(s, "vision") || strings.Contains(s, "multimodal")
	if !mentionsImage {
		return false
	}
	for _, neg := range []string{
		"not support", "doesn't support", "does not support", "unsupported",
		"not supported", "no vision", "text-only", "text only",
		"invalid image", "image input is not", "images are not",
		"cannot process image", "can't process image", "unable to process image",
	} {
		if strings.Contains(s, neg) {
			return true
		}
	}
	return false
}
