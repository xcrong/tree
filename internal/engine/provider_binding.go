package engine

import (
	"fmt"
	"log/slog"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
)

// ProviderRef 是 engine 内的供应商+模型引用（工种默认绑定用）。
type ProviderRef struct {
	ProviderID string
	Model      string
}

// SetProviderResolver 注入按 ID 构建真 provider 的能力（main 侧注入）；
// 构建结果在 Engine 内按 ID 缓存，缓存随 resolver 更换而清空。
// 注意 resolver 指针永不更换时仍须靠 InvalidateProviderCache 逐 ID 失效，
// 否则 Update 改 BaseURL/Key/工种后绑定会话仍走旧对象（见下）。
func (e *Engine) SetProviderResolver(fn func(providerID string) (providers.Provider, error)) {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	e.resolver = fn
	e.providerCache = map[string]providers.Provider{}
}

// InvalidateProviderCache 按 ID 逐出 provider 缓存（Update/Delete/Switch 成功后各调一次）。
// 选按 ID 精准失效而非全清：resolver 是 c.all 配置的纯函数，单次变更只影响单个 ID 的
// 可构建结果，其他 ID 缓存仍有效；全清会逼无关 ID 重建（多余 Build 与 Key 文件重读）。
// providerByID 保持先查缓存，失效后下次按需经 resolver 重建；Delete 后该 ID 重建报错，
// resolveBinding 逐层回落快照，即“删掉的 ID 不可再解析”。
// Switch 口径（与 ProviderCtl.SwitchProvider 注释一致）：Switch 只换运行时快照、不落盘，
// c.all 内该 ID 配置不变，故清缓存后绑定会话（ProviderID 非空、Model 空）重建走配置钉死
// 模型，不保留运行时 model 覆盖；运行时覆盖只对无绑定回落快照的会话生效（经
// effectiveModel 取快照内置模型）。日志不打 Key 明文（只记 ID）。
func (e *Engine) InvalidateProviderCache(providerID string) {
	if providerID == "" {
		return
	}
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	if e.providerCache != nil {
		delete(e.providerCache, providerID)
	}
}

// SetKindProviderDefaults 设置各工种的默认供应商绑定（拷贝入参 map）。
func (e *Engine) SetKindProviderDefaults(m map[session.ThreadKind]ProviderRef) {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	e.kindDefaults = make(map[session.ThreadKind]ProviderRef, len(m))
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

// SetDefaultProviderID 设置全局默认供应商 ID（[defaults] provider），仅改运行时层不写盘；
// 空=清除该层，resolveBinding 回落快照 e.provider（POST current 切换后的运行时快照）。
// 该 ID 经 resolver 解析，失败 warn 后回落快照，不阻断本 turn。
func (e *Engine) SetDefaultProviderID(id string) {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	e.defaultProviderID = id
}

func (e *Engine) globalDefaultProviderID() string {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	return e.defaultProviderID
}

func (e *Engine) kindDefault(kind session.ThreadKind) ProviderRef {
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

// resolveBinding 解析主会话的 provider+model 快照。
// 优先级（provider 与 model 各自独立、逐字段取第一个非空）：
// 会话显式绑定 > 该工种默认绑定 > 全局默认供应商 ID（defaultProviderID）> e.provider 快照（POST current 运行时切换，含启动 pick 结果）；model 侧全局默认是 defaultModel。
// 任一层 provider ID 解析失败（resolver 报错/未注入）记 warn 回落下一层，最终回落快照；
// resolver 未注入时会话/工种/全局绑定的 ID 一律回落 e.provider（model 仍按绑定透传），保旧单测路径不炸。
// model 全空时返回 ""，由 provider 用其构造时钉死的模型。
func (e *Engine) resolveBinding(t session.Thread) (providers.Provider, string) {
	return e.resolveFor(t.ID, t.Kind, t.ProviderID, t.Model)
}

// resolveSubBinding 解析子会话的 provider+model 快照：先转主会话视图再走同一套优先级逻辑。
// 优先级与 resolveBinding 完全一致：子会话显式绑定 > 该工种默认 > 全局默认 ID > 快照。
// 转视图只取绑定四元组（ID/工种/ProviderID/Model），不拷贝消息与 Workspace。
func (e *Engine) resolveSubBinding(s session.SubThread) (providers.Provider, string) {
	return e.resolveFor(s.ID, s.Kind, s.ProviderID, s.Model)
}

// resolveFor 为主会话/子会话共用的绑定解析核：同一套优先级逻辑，会话显式 > 工种默认 > 全局。
func (e *Engine) resolveFor(id string, kind session.ThreadKind, providerID, model string) (providers.Provider, string) {
	kd := e.kindDefault(kind)
	// provider 层层回落
	seen := map[string]bool{}
	for _, pid := range []string{providerID, kd.ProviderID, e.globalDefaultProviderID()} {
		if pid == "" || seen[pid] {
			continue
		}
		seen[pid] = true
		p, err := e.providerByID(pid)
		if err == nil && p != nil {
			// model 独立解析（见下），此处只定 provider
			return p, e.resolveModel(session.Thread{ID: id, Kind: kind, ProviderID: providerID, Model: model}, kd)
		}
		slog.Warn("Thread 绑定供应商解析失败回落", "thread", id, "provider", pid, "err", errText(err))
	}
	// model
	m := e.resolveModel(session.Thread{ID: id, Kind: kind, ProviderID: providerID, Model: model}, kd)
	return e.getProvider(), m
}

func (e *Engine) resolveModel(t session.Thread, kd ProviderRef) string {
	if m := firstNonEmpty(t.Model, kd.Model); m != "" {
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
