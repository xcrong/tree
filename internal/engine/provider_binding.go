package engine

import (
	"fmt"
	"log/slog"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
)

// ProviderRef 是 engine 内的供应商+模型引用（工种默认绑定用）。
type ProviderRef struct {
	ProviderID     string
	Model          string
	ThinkingEffort string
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
// 选按 ID 精准失效而非全清；Delete 后该 ID 重建报错，主回快照、子回工种或父主，即“删掉的 ID 不可再解析”。
// Switch 只换运行时快照做展示与老空主迁移兜底（新主只用显式，不看快照）。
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

// SetDefaultModel 老盘兼容保留（新解析忽略全局）；空=不覆盖。
func (e *Engine) SetDefaultModel(model string) {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	e.defaultModel = model
}

// SetDefaultProviderID 老盘兼容保留（新解析忽略全局，主只用显式、子只用工种或父主）。
func (e *Engine) SetDefaultProviderID(id string) {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	e.defaultProviderID = id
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

// resolveBinding 主会话只有显式（底栏）：直接用 Thread.ProviderID/Model，不看工种/全局/快照层。
// 空显式为老数据迁移兜底走快照（新 Thread 建时必带显式，前端继承选中或底栏现值）。
func (e *Engine) resolveBinding(t session.Thread) (providers.Provider, string) {
	if t.ProviderID != "" {
		p, berr := e.providerByID(t.ProviderID)
		if berr == nil && p != nil {
			return p, t.Model
		}
		slog.Warn("Thread 绑定供应商解析失败回落快照", "thread", t.ID, "provider", t.ProviderID, "err", errText(berr))
	}
	return e.getProvider(), t.Model
}

// resolveSubBinding 子会话只有一个来源：设置 Subagents 页工种值；空则用主模型（父 Thread 显式）兜底。
// 忽略 SubThread 自身存的 ProviderID/Model（老数据兼容保留字段）、全局与快照层，不做多层打架。
func (e *Engine) resolveSubBinding(s session.SubThread) (providers.Provider, string) {
	kd := e.kindDefault(s.Kind)
	if kd.ProviderID != "" {
		p, kerr := e.providerByID(kd.ProviderID)
		if kerr == nil && p != nil {
			return p, kd.Model
		}
		slog.Warn("子会话工种供应商解析失败回落主模型", "sub", s.ID, "kind", string(s.Kind), "provider", kd.ProviderID, "err", errText(kerr))
	}
	e.mu.Lock()
	var pid, model string
	if parent, ok := e.threads[s.ParentThreadID]; ok && parent != nil {
		pid, model = parent.ProviderID, parent.Model
	}
	e.mu.Unlock()
	if pid != "" {
		if p, err := e.providerByID(pid); err == nil && p != nil {
			return p, model
		}
	}
	return e.getProvider(), model
}

// SetThreadProvider 只改主会话显式（底栏用）：子会话模型只走设置 Subagents，不允许底栏改。
// providerID 为空且 model 非空拒绝（无供应商有模型无意义）；全空视为清空回快照迁移态。
func (e *Engine) SetThreadProvider(threadID, providerID, model string) error {
	return e.SetThreadProviderWithEffort(threadID, providerID, model, nil)
}

// SetThreadProviderWithEffort 原子写主会话 provider/model 与思考强度（底栏三字段同传）。
// effort nil=不动强度，非 nil=规范化并校验白名单（空=清除回自动）；
// 全部校验在加锁改存量之前完成，非法/子会话/不存在整体拒绝，不落盘部分字段，只存一次盘。
func (e *Engine) SetThreadProviderWithEffort(threadID, providerID, model string, effort *string) error {
	if providerID == "" && model != "" {
		return fmt.Errorf("provider 为空时 model 须为空")
	}
	normEffort := ""
	if effort != nil {
		normEffort = providers.NormalizeEffort(*effort)
		if !providers.ValidEffort(normEffort) {
			return fmt.Errorf("思考强度非法 %q，应为空或 off|none|minimal|low|medium|high|xhigh|max", normEffort)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.threads[threadID]; ok {
		t.ProviderID = providerID
		t.Model = model
		if effort != nil {
			t.ThinkingEffort = normEffort
		}
		e.saveThreadLocked(t)
		return nil
	}
	if _, ok := e.subThreads[threadID]; ok {
		return fmt.Errorf("子会话模型请在设置 Subagents 配，底栏不改子会话")
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}

// SetThreadThinkingEffort 只改主会话思考强度（底栏用）：子会话拒绝，强度走设置 Subagents 工种默认。
// effort 先规范化再校验白名单；合法（空=清除回自动）写入会话存量并落盘。
func (e *Engine) SetThreadThinkingEffort(threadID, effort string) error {
	effort = providers.NormalizeEffort(effort)
	if !providers.ValidEffort(effort) {
		return fmt.Errorf("思考强度非法 %q，应为空或 off|none|minimal|low|medium|high|xhigh|max", effort)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.threads[threadID]; ok {
		t.ThinkingEffort = effort
		e.saveThreadLocked(t)
		return nil
	}
	if _, ok := e.subThreads[threadID]; ok {
		return fmt.Errorf("子会话思考强度请在设置 Subagents 配")
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
