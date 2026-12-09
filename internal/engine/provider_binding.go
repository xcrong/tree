package engine

import (
	"fmt"
	"log/slog"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
)

// ProviderRef 是 engine 内的供应商+模型引用（kind 默认绑定用）。
type ProviderRef struct {
	ProviderID string
	Model      string
}

// SetProviderResolver 注入按 ID 构建真 provider 的能力（main 侧注入）；
// 构建结果在 Engine 内按 ID 缓存，缓存随 resolver 更换而清空。
func (e *Engine) SetProviderResolver(fn func(providerID string) (providers.Provider, error)) {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	e.resolver = fn
	e.providerCache = map[string]providers.Provider{}
}

// SetKindProviderDefaults 设置各 kind 的默认供应商绑定（拷贝入参 map）。
func (e *Engine) SetKindProviderDefaults(m map[session.SessionKind]ProviderRef) {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	e.kindDefaults = make(map[session.SessionKind]ProviderRef, len(m))
	for k, v := range m {
		e.kindDefaults[k] = v
	}
}

// SetDefaultModel 设置全局默认模型覆盖（[defaults] model）；空=不覆盖，仍用 provider 钉死模型。
func (e *Engine) SetDefaultModel(model string) {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	e.defaultModel = model
}

func (e *Engine) kindDefault(kind session.SessionKind) ProviderRef {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	if e.kindDefaults == nil {
		return ProviderRef{}
	}
	return e.kindDefaults[kind]
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// providerByID 按 ID 取缓存或经 resolver 构建（只构建一次）；resolver 未注入/报错返回 error。
func (e *Engine) providerByID(id string) (providers.Provider, error) {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	if e.providerCache != nil {
		if p, ok := e.providerCache[id]; ok {
			return p, nil
		}
	}
	if e.resolver == nil {
		return nil, fmt.Errorf("未注入 provider resolver")
	}
	p, err := e.resolver(id)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("provider resolver 返回空")
	}
	if e.providerCache == nil {
		e.providerCache = map[string]providers.Provider{}
	}
	e.providerCache[id] = p
	return p, nil
}

// resolveBinding 解析分支的 provider+model 快照。
// 优先级（provider 与 model 各自独立、逐字段取第一个非空）：
// 分支显式绑定 > 该 kind 默认绑定 > 全局默认（e.provider 快照 / defaultModel）。
// 任一层 provider ID 解析失败（resolver 报错/未注入）记 warn 回落下一层，最终回落全局；
// resolver 未注入时分支/kind 绑定的 ID 一律回落 e.provider（model 仍按绑定透传），保旧单测路径不炸。
// model 全空时返回 ""，由 provider 用其构造时钉死的模型。
func (e *Engine) resolveBinding(b session.Branch) (providers.Provider, string) {
	kd := e.kindDefault(b.Kind)
	// provider 层层回落
	seen := map[string]bool{}
	for _, id := range []string{b.ProviderID, kd.ProviderID} {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		p, err := e.providerByID(id)
		if err == nil && p != nil {
			// model 独立解析（见下），此处只定 provider
			return p, e.resolveModel(b, kd)
		}
		slog.Warn("分支绑定供应商解析失败回落", "branch", b.ID, "provider", id, "err", errText(err))
	}
	// model
	model := e.resolveModel(b, kd)
	return e.getProvider(), model
}

func (e *Engine) resolveModel(b session.Branch, kd ProviderRef) string {
	if m := firstNonEmpty(b.Model, kd.Model); m != "" {
		return m
	}
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	return e.defaultModel
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
