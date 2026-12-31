package engine

import (
	"fmt"

	"github.com/xcrong/tree/internal/providers"
)

// visionKey 是拒图记忆的键：provider 实例指针 + 模型名（同名模型在不同网关能力可不同）。
func visionKey(prov providers.Provider, model string) string {
	if model == "" && prov != nil {
		model = prov.ModelName()
	}
	return fmt.Sprintf("%p|%s", prov, model)
}

func (e *Engine) visionDeniedFor(prov providers.Provider, model string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.visionDenied[visionKey(prov, model)]
}

func (e *Engine) markVisionDenied(prov providers.Provider, model string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.visionDenied == nil {
		e.visionDenied = map[string]bool{}
	}
	e.visionDenied[visionKey(prov, model)] = true
}

// reqHasImages 判请求是否真的带图（toolresult 附件或 image 块）：
// 拒图降级只在真发了图时触发，纯文本请求的 image 字样错误不误伤。
func reqHasImages(req *providers.ChatReq) bool {
	if req == nil {
		return false
	}
	if len(req.ToolImages) > 0 {
		return true
	}
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "image" {
				return true
			}
		}
	}
	return false
}
