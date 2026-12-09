// ProviderCtl 管 provider 列表/切换/CRUD/模型/默认绑定：transport.ProviderStore 实现。
//
// GET /api/providers 的数据源；POST /api/providers/current 在此 Build+热切换
// （不断事件泵，在跑 turn 保持旧实现，运行时不落盘旧语义）；CRUD/SetDefaults
// 落盘 SaveConfigFile 到启动 cfgPath；更新 current 时重 Build+swap，删 current
// 拒绝。日志/展示永不吐明文（经 Redacted/KeySource）。
package main

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/xcrong/tree/internal/engine"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/transport"
)

// ProviderCtl 管 provider 列表与当前值。
type ProviderCtl struct {
	mu              sync.Mutex
	all             []providers.CustomProvider
	current         string
	model           string
	cfgPath         string
	swap            func(providers.Provider)
	eng             *engine.Engine
	defaultProvider string
	defaultModel    string
	kindDefaults    map[string]providers.ProviderRef
	maxIters        int
}

func toProviderInfo(cp providers.CustomProvider, current, curModel string) transport.ProviderInfo {
	model := cp.Model
	if cp.ID == current && curModel != "" {
		model = curModel
	}
	models := cp.EffectiveModels()
	if models == nil {
		models = []string{}
	}
	return transport.ProviderInfo{
		ID: cp.ID, Kind: string(cp.Kind), BaseURL: cp.BaseURL,
		Models: models, KeySource: cp.KeySource(),
		Model: model, Current: cp.ID == current,
	}
}

func (c *ProviderCtl) ListProviders() []transport.ProviderInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]transport.ProviderInfo, 0, len(c.all))
	for _, cp := range c.all {
		out = append(out, toProviderInfo(cp, c.current, c.model))
	}
	return out
}

func (c *ProviderCtl) SwitchProvider(id, model string) (transport.ProviderInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp, err := providers.Find(c.all, id)
	if err != nil {
		return transport.ProviderInfo{}, fmt.Errorf("未知供应商 %s", id)
	}
	if model != "" {
		cp.Model = model
	}
	built, berr := cp.Build(nil)
	if berr != nil {
		return transport.ProviderInfo{}, fmt.Errorf("构建供应商 %s 失败: %w", id, berr)
	}
	c.swap(built)
	// POST current 只改运行时快照、不落盘（[defaults] 仍留盘上）：清掉引擎全局默认层，
	// 让本次快照立即生效（last-write-wins），重启后由 pickProvider 以落盘默认重新选定。
	// 绑定 Thread（ProviderID 非空、Model 空）清缓存后重建走配置钉死模型，不保留此处 model
	// 覆盖；覆盖只对无绑定回落快照的 Thread 生效（见 engine.InvalidateProviderCache 口径）。
	if c.eng != nil {
		c.eng.SetDefaultProviderID("")
		c.eng.InvalidateProviderCache(cp.ID)
	}
	slog.Info("供应商已切换", "info", cp.Redacted())
	c.current, c.model = cp.ID, cp.Model
	return toProviderInfo(cp, c.current, c.model), nil
}

// BuildProvider 按 ID 构建真 provider（供 engine resolver 按需调用，结果由 engine 缓存）。
func (c *ProviderCtl) BuildProvider(providerID string) (providers.Provider, error) {
	c.mu.Lock()
	cp, err := providers.Find(c.all, providerID)
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	p, berr := cp.Build(nil)
	if berr != nil {
		return nil, fmt.Errorf("构建供应商 %s 失败: %w", providerID, berr)
	}
	return p, nil
}

func writeToCustom(w transport.ProviderWrite) (providers.CustomProvider, error) {
	id := strings.TrimSpace(w.ID)
	kindStr := strings.TrimSpace(w.Kind)
	base := strings.TrimSpace(w.BaseURL)
	model := strings.TrimSpace(w.Model)
	var models []string
	for _, m := range w.Models {
		if strings.TrimSpace(m) != "" {
			models = append(models, m)
		}
	}
	if model == "" {
		for _, m := range models {
			model = m
			break
		}
	}
	cp := providers.CustomProvider{
		ID: id, Kind: providers.ProviderKind(kindStr), BaseURL: base,
		Model: model, Models: models,
		APIKey: strings.TrimSpace(w.APIKey), APIKeyEnv: strings.TrimSpace(w.APIKeyEnv), APIKeyFile: strings.TrimSpace(w.APIKeyFile),
	}
	return cp, nil
}

func (c *ProviderCtl) saveLocked() error {
	provs := append([]providers.CustomProvider(nil), c.all...)
	cfg := providers.Config{
		Providers: provs, DefaultProvider: c.defaultProvider,
		DefaultModel: c.defaultModel, KindDefaults: map[string]providers.ProviderRef{},
		MaxIters: c.maxIters,
	}
	for k, v := range c.kindDefaults {
		cfg.KindDefaults[k] = v
	}
	if err := providers.SaveConfigFile(c.cfgPath, cfg); err != nil {
		return err
	}
	return nil
}

func (c *ProviderCtl) syncEngineKindDefaultsLocked() {
	if c.eng == nil {
		return
	}
	m := make(map[session.ThreadKind]engine.ProviderRef, len(c.kindDefaults))
	for k, v := range c.kindDefaults {
		m[session.ThreadKind(k)] = engine.ProviderRef{ProviderID: v.Provider, Model: v.Model}
	}
	c.eng.SetKindProviderDefaults(m)
	c.eng.SetDefaultProviderID(c.defaultProvider)
	c.eng.SetDefaultModel(c.defaultModel)
}

func (c *ProviderCtl) CreateProvider(w transport.ProviderWrite) (transport.ProviderInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp, _ := writeToCustom(w)
	if cp.ID == "" {
		return transport.ProviderInfo{}, fmt.Errorf("id 为空")
	}
	for _, p := range c.all {
		if p.ID == cp.ID {
			return transport.ProviderInfo{}, fmt.Errorf("供应商 %s 已存在", cp.ID)
		}
	}
	if err := cp.Validate(); err != nil {
		return transport.ProviderInfo{}, err
	}
	// 先 Build 探活再落盘：key 文件缺失/env 未设/baseURL 非法直接失败，不写坏盘。
	if _, berr := cp.Build(nil); berr != nil {
		return transport.ProviderInfo{}, fmt.Errorf("构建供应商 %s 失败: %w", cp.ID, berr)
	}
	c.all = append(c.all, cp)
	if err := c.saveLocked(); err != nil {
		// 回滚内存追加，防内存与落盘不一致。
		kept := c.all[:0]
		for _, p := range c.all {
			if p.ID != cp.ID {
				kept = append(kept, p)
			}
		}
		c.all = kept
		return transport.ProviderInfo{}, err
	}
	slog.Info("供应商已创建", "info", cp.Redacted())
	return toProviderInfo(cp, c.current, c.model), nil
}

func (c *ProviderCtl) UpdateProvider(id string, w transport.ProviderWrite) (transport.ProviderInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := -1
	for i, p := range c.all {
		if p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return transport.ProviderInfo{}, fmt.Errorf("供应商 %s 不存在", id)
	}
	cur := c.all[idx]
	if strings.TrimSpace(w.Kind) != "" {
		cur.Kind = providers.ProviderKind(strings.TrimSpace(w.Kind))
	}
	if strings.TrimSpace(w.BaseURL) != "" {
		cur.BaseURL = strings.TrimSpace(w.BaseURL)
	}
	if strings.TrimSpace(w.Model) != "" {
		cur.Model = strings.TrimSpace(w.Model)
	}
	if w.Models != nil {
		var cleaned []string
		for _, m := range w.Models {
			if strings.TrimSpace(m) != "" {
				cleaned = append(cleaned, m)
			}
		}
		cur.Models = cleaned
		if strings.TrimSpace(cur.Model) == "" && len(cleaned) > 0 {
			cur.Model = cleaned[0]
		}
	}
	// 三 Key 全空=保持原样；任一非空则整体替换。
	if strings.TrimSpace(w.APIKey) != "" || strings.TrimSpace(w.APIKeyEnv) != "" || strings.TrimSpace(w.APIKeyFile) != "" {
		cur.APIKey = strings.TrimSpace(w.APIKey)
		cur.APIKeyEnv = strings.TrimSpace(w.APIKeyEnv)
		cur.APIKeyFile = strings.TrimSpace(w.APIKeyFile)
	}
	if err := cur.Validate(); err != nil {
		return transport.ProviderInfo{}, err
	}
	// 先 Build 探活再落盘：失败则内存与磁盘都不动，避免坏配置落盘后重启选中即炸。
	built, berr := cur.Build(nil)
	if berr != nil {
		return transport.ProviderInfo{}, fmt.Errorf("构建供应商 %s 失败: %w", cur.ID, berr)
	}
	prev := c.all[idx]
	c.all[idx] = cur
	if err := c.saveLocked(); err != nil {
		c.all[idx] = prev
		return transport.ProviderInfo{}, err
	}
	// 更新 current 时 swap 已探活对象；无论是否 current 都按 ID 失效引擎缓存，
	// 否则绑定 Thread 仍走 Update 前的旧对象（resolver 永不更换）。
	if cur.ID == c.current {
		c.swap(built)
		c.model = cur.Model
		slog.Info("供应商已更新并切换", "info", cur.Redacted())
	} else {
		slog.Info("供应商已更新", "info", cur.Redacted())
	}
	if c.eng != nil {
		c.eng.InvalidateProviderCache(cur.ID)
	}
	return toProviderInfo(cur, c.current, c.model), nil
}

func (c *ProviderCtl) DeleteProvider(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := -1
	for i, p := range c.all {
		if p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("供应商 %s 不存在", id)
	}
	if id == c.current {
		return fmt.Errorf("当前供应商 %s 不可删，请先切换", id)
	}
	if len(c.all) <= 1 {
		return fmt.Errorf("至少保留一个供应商，删空拒绝")
	}
	// 删前查引用：全局默认/kind 默认仍指它则拒绝，先改默认再删。
	if strings.TrimSpace(c.defaultProvider) == id {
		return fmt.Errorf("供应商 %s 被全局默认引用，先改默认再删", id)
	}
	for kind, ref := range c.kindDefaults {
		if strings.TrimSpace(ref.Provider) == id {
			return fmt.Errorf("供应商 %s 被 defaults.kinds.%s 引用，先改默认再删", id, kind)
		}
	}
	removed := c.all[idx]
	c.all = append(c.all[:idx], c.all[idx+1:]...)
	if err := c.saveLocked(); err != nil {
		// 回滚。
		restored := make([]providers.CustomProvider, 0, len(c.all)+1)
		restored = append(restored, c.all[:idx]...)
		restored = append(restored, removed)
		restored = append(restored, c.all[idx:]...)
		c.all = restored
		return err
	}
	slog.Info("供应商已删除", "id", id)
	// 删后逐出该 ID 缓存：providerByID 下次重建报错回落快照，即删掉的 ID 不可再解析。
	if c.eng != nil {
		c.eng.InvalidateProviderCache(id)
	}
	return nil
}

func (c *ProviderCtl) FetchProviderModels(id string) (transport.ProviderModelsResult, error) {
	c.mu.Lock()
	cp, err := providers.Find(c.all, id)
	c.mu.Unlock()
	if err != nil {
		return transport.ProviderModelsResult{}, fmt.Errorf("供应商 %s 不存在", id)
	}
	configured := cp.EffectiveModels()
	if configured == nil {
		configured = []string{}
	}
	models, ferr := providers.FetchModels(cp)
	if ferr != nil {
		slog.Warn("拉模型列表失败回配置", "id", id, "err", logging.ErrText(ferr, 200))
		return transport.ProviderModelsResult{Models: configured, Source: "configured", Error: logging.ErrText(ferr, 200)}, nil
	}
	if models == nil {
		models = []string{}
	}
	return transport.ProviderModelsResult{Models: models, Source: "upstream"}, nil
}

func (c *ProviderCtl) GetDefaults() transport.DefaultsInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := transport.DefaultsInfo{Provider: c.defaultProvider, Model: c.defaultModel}
	if len(c.kindDefaults) > 0 {
		out.Kinds = make(map[string]transport.KindDefaultDTO, len(c.kindDefaults))
		for k, v := range c.kindDefaults {
			out.Kinds[k] = transport.KindDefaultDTO{Provider: v.Provider, Model: v.Model}
		}
	}
	return out
}

func (c *ProviderCtl) SetDefaults(d transport.DefaultsInfo) (transport.DefaultsInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kd := map[string]providers.ProviderRef{}
	for k, v := range d.Kinds {
		kd[k] = providers.ProviderRef{Provider: strings.TrimSpace(v.Provider), Model: strings.TrimSpace(v.Model)}
	}
	if err := providers.ValidateKindDefaults(kd, c.all); err != nil {
		return transport.DefaultsInfo{}, err
	}
	if err := providers.ValidateDefaultProvider(strings.TrimSpace(d.Provider), c.all); err != nil {
		return transport.DefaultsInfo{}, err
	}
	prevProvider, prevModel, prevKD := c.defaultProvider, c.defaultModel, c.kindDefaults
	c.defaultProvider = strings.TrimSpace(d.Provider)
	c.defaultModel = strings.TrimSpace(d.Model)
	c.kindDefaults = kd
	if err := c.saveLocked(); err != nil {
		c.defaultProvider, c.defaultModel, c.kindDefaults = prevProvider, prevModel, prevKD
		return transport.DefaultsInfo{}, err
	}
	c.syncEngineKindDefaultsLocked()
	slog.Info("默认绑定已更新", "provider", c.defaultProvider, "model", c.defaultModel, "kinds", len(c.kindDefaults))
	out := transport.DefaultsInfo{Provider: c.defaultProvider, Model: c.defaultModel}
	if len(c.kindDefaults) > 0 {
		out.Kinds = make(map[string]transport.KindDefaultDTO, len(c.kindDefaults))
		for k, v := range c.kindDefaults {
			out.Kinds[k] = transport.KindDefaultDTO{Provider: v.Provider, Model: v.Model}
		}
	}
	return out, nil
}
