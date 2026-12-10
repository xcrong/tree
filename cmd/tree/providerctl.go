// ProviderCtl 管 provider 列表/切换/CRUD/模型/默认绑定：transport.ProviderStore 实现。
//
// GET /api/providers 的数据源；POST /api/providers/current 在此 Build+热切换
// （不断事件泵，在跑 turn 保持旧实现）并写回 [defaults] 落盘；CRUD/SetDefaults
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
}

func toProfileDTO(p providers.ModelProfile) transport.ModelProfileDTO {
	return transport.ModelProfileDTO{
		ID: p.ID, ContextTokens: p.ContextTokens, MaxOutputTokens: p.MaxOutputTokens,
		ThinkingOptions:   append([]string(nil), p.ThinkingOptions...),
		ParallelToolCalls: cloneBool(p.ParallelToolCalls), SystemPromptUpdates: cloneBool(p.SystemPromptUpdates),
	}
}

// cloneBool 深拷 *bool（nil 原样），避免与 providers 内部实现耦合。
func cloneBool(b *bool) *bool {
	if b == nil {
		return nil
	}
	v := *b
	return &v
}

func fromProfileDTO(d transport.ModelProfileDTO) providers.ModelProfile {
	return providers.ModelProfile{
		ID: strings.TrimSpace(d.ID), ContextTokens: d.ContextTokens, MaxOutputTokens: d.MaxOutputTokens,
		ThinkingOptions:   append([]string(nil), d.ThinkingOptions...),
		ParallelToolCalls: cloneBool(d.ParallelToolCalls), SystemPromptUpdates: cloneBool(d.SystemPromptUpdates),
	}
}

func toProviderInfo(cp providers.CustomProvider, current, curModel string) transport.ProviderInfo {
	model := cp.Model
	if cp.ID == current && curModel != "" {
		model = curModel
	}
	var profiles []transport.ModelProfileDTO
	for _, p := range cp.ModelProfiles {
		profiles = append(profiles, toProfileDTO(p))
	}
	if profiles == nil {
		profiles = []transport.ModelProfileDTO{}
	}
	return transport.ProviderInfo{
		ID: cp.ID, Kind: string(cp.Kind), BaseURL: cp.BaseURL,
		KeySource: cp.KeySource(),
		Model:     model, ModelProfiles: profiles, Current: cp.ID == current,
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

// SwitchProvider 切底栏当前供应商+模型：换运行时快照（不断事件泵，在跑 turn 保持旧实现），
// 并把选择写回 [defaults].provider/model 落盘——重启由 LoadConfigFileFull 还原，
// 这也是全局模型唯一的持久化位置（providers 段没有 default_model）。
func (c *ProviderCtl) SwitchProvider(id, model string) (transport.ProviderInfo, error) {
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
		return transport.ProviderInfo{}, fmt.Errorf("%w %s", transport.ErrUnknownProvider, id)
	}
	cp := c.all[idx]
	if model = strings.TrimSpace(model); model != "" && cp.ProfileFor(model) == nil {
		return transport.ProviderInfo{}, fmt.Errorf("%w：模型 %s 不在供应商 %s 的模型档案中", transport.ErrModelNotInProfiles, model, id)
	}
	// 模型未指定（或空）回落到该供应商当前模型，再回落首张档案。
	cp.Model = cp.PickModel(model, c.pickCurrentModel(cp.ID))
	built, berr := cp.Build(nil)
	if berr != nil {
		return transport.ProviderInfo{}, fmt.Errorf("构建供应商 %s 失败: %w", id, berr)
	}
	prevProvider, prevModel := c.defaultProvider, c.defaultModel
	prevAll := c.all[idx]
	c.all[idx] = cp
	c.defaultProvider, c.defaultModel = cp.ID, cp.Model
	if serr := c.saveLocked(); serr != nil {
		c.all[idx] = prevAll
		c.defaultProvider, c.defaultModel = prevProvider, prevModel
		return transport.ProviderInfo{}, serr
	}
	c.swap(built)
	// 主会话绑定（ProviderID 非空）清缓存后重建走配置钉死模型；无绑定主会话直接走快照。
	if c.eng != nil {
		c.eng.InvalidateProviderCache(cp.ID)
	}
	slog.Info("供应商已切换", "info", cp.Redacted(), "saved", c.cfgPath)
	c.current, c.model = cp.ID, cp.Model
	return toProviderInfo(cp, c.current, c.model), nil
}

// pickCurrentModel 取该供应商当前的运行时模型（仅当前供应商有；空=未设）。
func (c *ProviderCtl) pickCurrentModel(id string) string {
	if id == c.current {
		return c.model
	}
	return ""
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
	var profiles []providers.ModelProfile
	if w.ModelProfiles != nil {
		for _, d := range *w.ModelProfiles {
			profiles = append(profiles, fromProfileDTO(d))
		}
	}
	cp := providers.CustomProvider{
		ID: id, Kind: providers.ProviderKind(kindStr), BaseURL: base,
		ModelProfiles: profiles,
		APIKey:        strings.TrimSpace(w.APIKey), APIKeyEnv: strings.TrimSpace(w.APIKeyEnv), APIKeyFile: strings.TrimSpace(w.APIKeyFile),
	}
	return cp, nil
}

// globalSelectionLocked 返回要落盘/展示的全局当前选择（底栏当前项）：
// 未记录时物化运行时 current/model，保证盘上 provider/model 总是自洽的一对。
func (c *ProviderCtl) globalSelectionLocked() (string, string) {
	if strings.TrimSpace(c.defaultProvider) != "" {
		return c.defaultProvider, c.defaultModel
	}
	return c.current, c.model
}

func (c *ProviderCtl) saveLocked() error {
	defProvider, defModel := c.globalSelectionLocked()
	provs := append([]providers.CustomProvider(nil), c.all...)
	cfg := providers.Config{
		Providers: provs, DefaultProvider: defProvider,
		DefaultModel: defModel, KindDefaults: map[string]providers.ProviderRef{},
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
		m[session.ThreadKind(k)] = engine.ProviderRef{ProviderID: v.Provider, Model: v.Model, ThinkingEffort: v.ThinkingEffort}
	}
	c.eng.SetKindProviderDefaults(m)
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
	// 模型不是可写配置：新建取档案首项兜底。
	cp.Model = cp.PickModel()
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
	// ModelProfiles 指针语义：nil=保持原样，非 nil=整体替换（空数组=清空档案，
	// 后续 Validate 会因无档案报错，防坏配置落盘）。
	if w.ModelProfiles != nil {
		var profiles []providers.ModelProfile
		for _, d := range *w.ModelProfiles {
			profiles = append(profiles, fromProfileDTO(d))
		}
		cur.ModelProfiles = profiles
		// 模型不是可写配置：档案变化后重算（当前供应商保留运行时选择，命中不了回落首张档案）。
		cur.Model = cur.PickModel(c.pickCurrentModel(cur.ID))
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
	prevModel, prevDefault, prevDefProv := c.model, c.defaultModel, c.defaultProvider
	c.all[idx] = cur
	// 当前供应商的模型可能因档案增删而变：同步 [defaults].model，防盘上留下已不存在的模型。
	// 老盘无 [defaults].provider 时一并物化，避免内存出现 (provider="",model!="") 半对。
	if cur.ID == c.current {
		c.model, c.defaultModel = cur.Model, cur.Model
		if strings.TrimSpace(c.defaultProvider) == "" {
			c.defaultProvider = cur.ID
		}
	}
	if err := c.saveLocked(); err != nil {
		c.all[idx] = prev
		c.model, c.defaultModel, c.defaultProvider = prevModel, prevDefault, prevDefProv
		return transport.ProviderInfo{}, err
	}
	// 更新 current 时 swap 已探活对象；无论是否 current 都按 ID 失效引擎缓存，
	// 否则绑定 Thread 仍走 Update 前的旧对象（resolver 永不更换）。
	if cur.ID == c.current {
		c.swap(built)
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
	configured := make([]string, 0, len(cp.ModelProfiles))
	for _, p := range cp.ModelProfiles {
		configured = append(configured, p.ID)
	}
	infos, ferr := providers.FetchModelsFull(cp)
	if ferr != nil {
		slog.Warn("拉模型列表失败回配置", "id", id, "err", logging.ErrText(ferr, 200))
		return transport.ProviderModelsResult{Models: configured, Source: "configured", Error: logging.ErrText(ferr, 200)}, nil
	}
	models := make([]string, 0, len(infos))
	details := make([]transport.ModelDetailDTO, 0, len(infos))
	for _, info := range infos {
		models = append(models, info.ID)
		details = append(details, transport.ModelDetailDTO{
			Model: info.ID, Reasoning: info.Reasoning, ReasoningLevels: info.ReasoningLevels,
			ContextTokens: info.ContextTokens, MaxOutputTokens: info.MaxOutputTokens,
		})
	}
	return transport.ProviderModelsResult{Models: models, Source: "upstream", Details: details}, nil
}

func (c *ProviderCtl) GetDefaults() transport.DefaultsInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	defProvider, defModel := c.globalSelectionLocked()
	out := transport.DefaultsInfo{Provider: defProvider, Model: defModel}
	if len(c.kindDefaults) > 0 {
		out.Kinds = make(map[string]transport.KindDefaultDTO, len(c.kindDefaults))
		for k, v := range c.kindDefaults {
			out.Kinds[k] = transport.KindDefaultDTO{Provider: v.Provider, Model: v.Model, ThinkingEffort: v.ThinkingEffort}
		}
	}
	return out
}

func (c *ProviderCtl) SetDefaults(d transport.DefaultsInfo) (transport.DefaultsInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kd := map[string]providers.ProviderRef{}
	for k, v := range d.Kinds {
		kd[k] = providers.ProviderRef{Provider: strings.TrimSpace(v.Provider), Model: strings.TrimSpace(v.Model), ThinkingEffort: providers.NormalizeEffort(v.ThinkingEffort)}
	}
	if err := providers.ValidateKindDefaults(kd, c.all); err != nil {
		return transport.DefaultsInfo{}, err
	}
	provider := strings.TrimSpace(d.Provider)
	model := strings.TrimSpace(d.Model)
	if err := providers.ValidateDefaultProvider(provider, c.all); err != nil {
		return transport.DefaultsInfo{}, err
	}
	if err := providers.ValidateDefaultModel(provider, model, c.all); err != nil {
		return transport.DefaultsInfo{}, err
	}
	// 全局选择变了就换运行时快照：底栏/设置两条路同源，重启后由 [defaults] 还原。
	needSwap := provider != "" && (provider != c.defaultProvider || model != c.defaultModel)
	var built providers.Provider
	cur, prevModel := providers.CustomProvider{}, c.model
	swapIdx := -1
	var prevAll providers.CustomProvider
	if needSwap {
		swapIdx = -1
		for i, p := range c.all {
			if p.ID == provider {
				swapIdx = i
				break
			}
		}
		if swapIdx < 0 {
			return transport.DefaultsInfo{}, fmt.Errorf("供应商 %s 不存在", provider)
		}
		cp := c.all[swapIdx]
		// 模型空=物化成档案首项，落盘即自描述；有值已校验必命中档案。
		cp.Model = cp.PickModel(model)
		b, berr := cp.Build(nil)
		if berr != nil {
			return transport.DefaultsInfo{}, fmt.Errorf("构建供应商 %s 失败: %w", provider, berr)
		}
		cur, built = cp, b
		prevAll = c.all[swapIdx]
		model = cp.Model
	}
	prevProvider, prevDefaultModel, prevKD := c.defaultProvider, c.defaultModel, c.kindDefaults
	c.defaultProvider, c.defaultModel = provider, model
	c.kindDefaults = kd
	if needSwap {
		c.all[swapIdx] = cur
	}
	if err := c.saveLocked(); err != nil {
		c.defaultProvider, c.defaultModel, c.kindDefaults = prevProvider, prevDefaultModel, prevKD
		if needSwap {
			c.all[swapIdx] = prevAll
			c.model = prevModel
		}
		return transport.DefaultsInfo{}, err
	}
	if needSwap {
		c.swap(built)
		c.current, c.model = cur.ID, cur.Model
		if c.eng != nil {
			c.eng.InvalidateProviderCache(cur.ID)
		}
	}
	c.syncEngineKindDefaultsLocked()
	slog.Info("默认绑定已更新", "provider", c.defaultProvider, "model", c.defaultModel, "kinds", len(c.kindDefaults))
	out := transport.DefaultsInfo{Provider: c.defaultProvider, Model: c.defaultModel}
	if len(c.kindDefaults) > 0 {
		out.Kinds = make(map[string]transport.KindDefaultDTO, len(c.kindDefaults))
		for k, v := range c.kindDefaults {
			out.Kinds[k] = transport.KindDefaultDTO{Provider: v.Provider, Model: v.Model, ThinkingEffort: v.ThinkingEffort}
		}
	}
	return out, nil
}
