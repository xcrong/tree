package engine

import (
	"fmt"
	"log/slog"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

// ProviderRef 是工种默认绑定的供应商+模型引用：真源 providers.ProviderRef（不再各持一份同形结构）。
type ProviderRef = providers.ProviderRef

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
// 选按供应商精准失效而非全清；Delete 后该 ID 重建报错，父 Thread 无可用 provider（runLoop 判该 turn 失败）、
// SubThread 回工种或父 Thread 模型，即“删掉的 ID 不可再解析”。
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

// SetKindProviderDefaults 设置各工种的默认供应商绑定（拷贝入参 map），
// 并把 SubThread 展示快照对齐新默认（防设置页改默认后侧栏仍显示 spawn 时的旧值）。
func (e *Engine) SetKindProviderDefaults(m map[domain.ThreadKind]ProviderRef) {
	e.bindingMu.Lock()
	e.kindDefaults = make(map[domain.ThreadKind]ProviderRef, len(m))
	for k, v := range m {
		e.kindDefaults[k] = v
	}
	e.bindingMu.Unlock()
	// 锁序 e.mu → bindingMu（与 spawn/refresh 一致），先放 bindingMu 再拿 e.mu，不反序。
	e.mu.Lock()
	// 全部子单快照的刷新合成一个状态库事务（N 次 save → 1 次提交）。
	if err := e.withTxLocked(func() error {
		e.refreshSubSnapshotsLocked("")
		return nil
	}); err != nil {
		slog.Warn("工种默认刷新子单快照落盘失败", "err", errText(err))
	}
	e.mu.Unlock()
}

// subSnapshotRef 是 SubThread 展示/创建快照的口径：工种默认 → 父 Thread 显式 → 空。
// 与 resolveSubBinding 的解析优先级同源（工种默认优先，其次父 Thread 显式）。
func subSnapshotRef(kd providers.ProviderRef, parent *domain.Thread) (providerID, model string) {
	if kd.Provider != "" {
		return kd.Provider, kd.Model
	}
	if parent != nil && parent.ProviderID != "" {
		return parent.ProviderID, parent.Model
	}
	return "", ""
}

// refreshSubSnapshotsLocked 把全部（parentThreadID 为空）或指定父的 SubThread 展示快照
// 对齐当前解析口径，并落盘变更项（调用方须持有 e.mu；kindDefault 内部取 bindingMu）。
// 快照只服务侧栏展示（运行解析仍走 resolveSubBinding），刷新保证展示不落后于运行真值。
func (e *Engine) refreshSubSnapshotsLocked(parentThreadID string) {
	for _, s := range e.subThreads {
		if parentThreadID != "" && s.ParentThreadID != parentThreadID {
			continue
		}
		pid, model := subSnapshotRef(e.kindDefault(s.Kind), e.threads[s.ParentThreadID])
		if s.ProviderID == pid && s.Model == model {
			continue
		}
		s.ProviderID, s.Model = pid, model
		e.saveSubThreadLocked(s)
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

// providerFor 按供应商+模型取缓存或经 resolver 构建（每个供应商+模型只构建一次）；
// resolver 未注入/报错返回 error。缓存键带模型，不同端点格式的模型互不遮蔽。
// 锁序（与 providerctl.Ctl 的 mu 反序死锁规避）：resolver 构建可能回调抢 c.mu，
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

// resolveBinding Thread只有一个来源：底栏显式绑定（直接按 Thread.ProviderID/Model 取），
// 不看工种默认、全局与运行时快照。空绑定或解析失败一律回 nil：调用方（runLoop 的 prov==nil 分支）
// 判该 turn 失败并报“未配置可用供应商”，绝不静默换成别的供应商去跑。
func (e *Engine) resolveBinding(t domain.Thread) (providers.Provider, string) {
	if t.ProviderID == "" {
		return nil, t.Model
	}
	p, berr := e.providerFor(t.ProviderID, t.Model)
	if berr == nil && p != nil {
		return p, t.Model
	}
	slog.Warn("Thread 绑定供应商解析失败", "thread", t.ID, "provider", t.ProviderID, "err", errText(berr))
	return nil, t.Model
}

// resolveSubBinding SubThread 只有两个来源：设置 SubThreads 页工种值；空则用父 Thread 显式绑定兜底。
// 忽略 SubThread 自身存的 ProviderID/Model（只是侧栏展示快照，见 refreshSubSnapshotsLocked）。
// 两源都解析不出回 nil（runLoop 的 prov==nil 分支照常判该 turn 失败并报「未配置可用供应商」），
// 绝不静默回落到全局运行时快照（不猜）。
func (e *Engine) resolveSubBinding(s domain.SubThread) (providers.Provider, string) {
	kd := e.kindDefault(s.Kind)
	if kd.Provider != "" {
		p, kerr := e.providerFor(kd.Provider, kd.Model)
		if kerr == nil && p != nil {
			return p, kd.Model
		}
		slog.Warn("SubThread 工种供应商解析失败回落父 Thread 模型", "sub", s.ID, "kind", string(s.Kind), "provider", kd.Provider, "err", errText(kerr))
	}
	e.mu.Lock()
	var pid, model string
	if parent, ok := e.threads[s.ParentThreadID]; ok && parent != nil {
		pid, model = parent.ProviderID, parent.Model
	}
	e.mu.Unlock()
	if pid != "" {
		p, err := e.providerFor(pid, model)
		if err == nil && p != nil {
			return p, model
		}
		slog.Warn("SubThread 父 Thread 供应商解析失败", "sub", s.ID, "parent", s.ParentThreadID, "provider", pid, "err", errText(err))
	}
	return nil, model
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
		v, verr := domain.ValidateEffort(*effort)
		if verr != nil {
			return verr
		}
		normEffort = v
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.threads[threadID]; ok {
		t.ProviderID = providerID
		t.Model = model
		if effort != nil {
			t.ThinkingEffort = normEffort
		}
		// 父 Thread 绑定与全部子单展示快照合成一个状态库事务（1 + N 次 save → 1 次提交）。
		if err := e.withTxLocked(func() error {
			e.saveThreadLocked(t)
			// 子单兜底父显式模型：父绑定变了，同步刷新子单展示快照。
			e.refreshSubSnapshotsLocked(t.ID)
			return nil
		}); err != nil {
			e.saveConvLocked(t.ID, err, "Thread")
		}
		return nil
	}
	if _, ok := e.subThreads[threadID]; ok {
		return fmt.Errorf("SubThread 模型请在设置 SubThreads 配，底栏不改 SubThread")
	}
	return fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
