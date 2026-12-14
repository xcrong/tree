package engine

import (
	"fmt"
	"log/slog"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

// ProviderRef 是 engine 内的供应商+模型引用（工种默认绑定用）。
type ProviderRef struct {
	ProviderID     string
	Model          string
	ThinkingEffort string
}

// providerModelKey 是缓存键：同一供应商下不同模型可走不同端点协议实现，必须分开缓存。
type providerModelKey struct {
	providerID string
	model      string
}

// SetProviderResolver 注入按供应商+模型构建真 provider 的能力（main 侧注入）；
// 构建结果在 Engine 内按供应商+模型缓存，缓存随 resolver 更换而清空。
// 注意 resolver 指针永不更换时仍须靠 InvalidateProviderCache 逐供应商失效，
// 否则 Update 改 BaseURL/Key/工种后绑定Thread仍走旧对象（见下）。
func (e *Engine) SetProviderResolver(fn func(providerID, model string) (providers.Provider, error)) {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	e.resolver = fn
	e.providerCache = map[providerModelKey]providers.Provider{}
}

// InvalidateProviderCache 按供应商逐出其下全部模型缓存（Update/Delete/Switch 成功后各调一次）。
// 选按供应商精准失效而非全清；Delete 后该 ID 重建报错，父回快照、SubThread 回工种或父 Thread 模型，即“删掉的 ID 不可再解析”。
// Switch 换运行时快照并写回 [defaults] 落盘（重启还原），做展示与老空 Thread 迁移兜底（新 Thread 只用显式，不看快照）。
func (e *Engine) InvalidateProviderCache(providerID string) {
	if providerID == "" {
		return
	}
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	for k := range e.providerCache {
		if k.providerID == providerID {
			delete(e.providerCache, k)
		}
	}
}

// SetKindProviderDefaults 设置各工种的默认供应商绑定（拷贝入参 map）。
func (e *Engine) SetKindProviderDefaults(m map[domain.ThreadKind]ProviderRef) {
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	e.kindDefaults = make(map[domain.ThreadKind]ProviderRef, len(m))
	for k, v := range m {
		e.kindDefaults[k] = v
	}
}

func (e *Engine) kindDefault(kind domain.ThreadKind) ProviderRef {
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

// providerByID 按供应商 ID 取缓存或经 resolver 构建（模型空=供应商当前模型口径）；
// 保留此入口供旧调用/测试，内部解析统一走 providerFor（带模型才选对端点实现）。
func (e *Engine) providerByID(id string) (providers.Provider, error) {
	return e.providerFor(id, "")
}

// providerFor 按供应商+模型取缓存或经 resolver 构建（每个供应商+模型只构建一次）；
// resolver 未注入/报错返回 error。缓存键带模型，不同端点格式的模型互不遮蔽。
// 锁序（与 ProviderCtl.c.mu 反序死锁规避）：resolver 构建可能回调抢 c.mu，
// 故构建全程不持 bindingMu；构建完加锁双重检查后插入（并发重复构建一次可接受）。
func (e *Engine) providerFor(id, model string) (providers.Provider, error) {
	key := providerModelKey{providerID: id, model: model}
	e.bindingMu.Lock()
	resolver := e.resolver
	if p, ok := e.providerCache[key]; ok {
		e.bindingMu.Unlock()
		return p, nil
	}
	e.bindingMu.Unlock()
	if resolver == nil {
		return nil, fmt.Errorf("未注入 provider resolver")
	}
	p, err := resolver(id, model)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("provider resolver 返回空")
	}
	e.bindingMu.Lock()
	defer e.bindingMu.Unlock()
	if q, ok := e.providerCache[key]; ok {
		return q, nil
	}
	if e.providerCache == nil {
		e.providerCache = map[providerModelKey]providers.Provider{}
	}
	e.providerCache[key] = p
	return p, nil
}

// resolveBinding Thread只有显式（底栏）：直接用 Thread.ProviderID/Model，不看工种/全局/快照层。
// 空显式为老数据迁移兜底走快照（新 Thread 建时必带显式，前端继承选中或底栏现值）。
func (e *Engine) resolveBinding(t domain.Thread) (providers.Provider, string) {
	if t.ProviderID != "" {
		p, berr := e.providerFor(t.ProviderID, t.Model)
		if berr == nil && p != nil {
			return p, t.Model
		}
		slog.Warn("Thread 绑定供应商解析失败回落快照", "thread", t.ID, "provider", t.ProviderID, "err", errText(berr))
	}
	return e.getProvider(), t.Model
}

// resolveSubBinding SubThread 只有一个来源：设置 SubThreads 页工种值；空则用父 Thread 模型（父 Thread 显式）兜底。
// 忽略 SubThread 自身存的 ProviderID/Model（老数据兼容保留字段）、全局与快照层，不做多层打架。
func (e *Engine) resolveSubBinding(s domain.SubThread) (providers.Provider, string) {
	kd := e.kindDefault(s.Kind)
	if kd.ProviderID != "" {
		p, kerr := e.providerFor(kd.ProviderID, kd.Model)
		if kerr == nil && p != nil {
			return p, kd.Model
		}
		slog.Warn("SubThread 工种供应商解析失败回落父 Thread 模型", "sub", s.ID, "kind", string(s.Kind), "provider", kd.ProviderID, "err", errText(kerr))
	}
	e.mu.Lock()
	var pid, model string
	if parent, ok := e.threads[s.ParentThreadID]; ok && parent != nil {
		pid, model = parent.ProviderID, parent.Model
	}
	e.mu.Unlock()
	if pid != "" {
		if p, err := e.providerFor(pid, model); err == nil && p != nil {
			return p, model
		}
	}
	return e.getProvider(), model
}

// SetThreadProvider 只改Thread显式（底栏用）：SubThread模型只走设置 SubThreads，不允许底栏改。
// providerID 为空且 model 非空拒绝（无供应商有模型无意义）；全空视为清空回快照迁移态。
func (e *Engine) SetThreadProvider(threadID, providerID, model string) error {
	return e.SetThreadProviderWithEffort(threadID, providerID, model, nil)
}

// SetThreadProviderWithEffort 原子写Thread provider/model 与思考强度（底栏三字段同传）。
// effort nil=不动强度，非 nil=规范化并校验白名单（空=清除回自动）；
// 全部校验在加锁改存量之前完成，非法/SubThread/不存在整体拒绝，不落盘部分字段，只存一次盘。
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
		return fmt.Errorf("SubThread 模型请在设置 SubThreads 配，底栏不改 SubThread")
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}

// SetThreadThinkingEffort 只改Thread思考强度（底栏用）：SubThread拒绝，强度走设置 SubThreads 工种默认。
// effort 先规范化再校验白名单；合法（空=清除回自动）写入Thread存量并落盘。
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
		return fmt.Errorf("SubThread 思考强度请在设置 SubThreads 配")
	}
	return fmt.Errorf("Thread %s 不存在", threadID)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
