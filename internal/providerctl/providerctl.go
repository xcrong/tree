// Package providerctl 是 transport.ProviderStore 的实现：供应商 CRUD/切换/默认绑定与落盘，
// 以及 providers ↔ apicontract DTO 的边界映射。cmd/tree 只做 wiring（组装只在 cmd 发生）。
//
// GET /api/providers 的数据源；POST /api/providers/current 在此 Build+热切换
// （不断事件泵，在跑 turn 保持旧实现）并写回 [defaults] 落盘；CRUD/SetDefaults
// 落盘 SaveConfigFile 到启动 cfgPath；更新 current 时重 Build+swap，删 current
// 拒绝。日志/展示永不吐明文（经 Redacted/KeySource）。
// 状态冲突（重复 ID/删空或仍被引用）一律 wrap apicontract.ErrConflict，不存在 wrap apicontract.ErrNotFound，
// HTTP 409/404 由 statusFor 按哨兵分流，不靠文案子串；
// BuildProvider 模型回落只服务 engine 历史/绑定解析，配置入口已严格校验。
package providerctl

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
)

// EngineHooks 是 Ctl 需要的引擎能力（缓存失效 + 工种默认注入 + 两个 LLM 开关热更新）。
// 用窄接口而非 *engine.Engine：providerctl 不反向 import engine。
type EngineHooks interface {
	InvalidateProviderCache(providerID string)
	SetKindProviderDefaults(map[domain.ThreadKind]providers.ProviderRef)
	SetLLMJudgeContinue(on bool)
	SetAutoThinkingEffort(on bool)
	SetRetryEnabled(on bool)
}

// Options 是组装层 wiring 用的构造参数。
type Options struct {
	Providers          []providers.CustomProvider
	Current, Model     string
	CfgPath            string
	Swap               func(providers.Provider)
	Hooks              EngineHooks
	DefaultProvider    string
	DefaultModel       string
	MasterDefault      providers.ProviderRef
	LLMJudgeContinue   bool
	AutoThinkingEffort bool
	Retry              providers.RetryConfig
	KindDefaults       map[string]providers.ProviderRef
	// Codemode 不归 providerctl 管，但它与供应商同处一份 config.toml；
	// saveLocked 是整文件写回，不带它就会在任意保存后静默丢掉用户手写的 [codemode] 段。
	Codemode providers.CodemodeConfig
	// Tools 同上：[tools].disabled 在整文件写回时须保留（未注入时从 cfgPath 读回）。
	Tools providers.ToolsConfig
	// ToolCatalog/ApplyDisabledTools 由 serve 注入引擎能力（providerctl 不得 import engine）：
	// 读已注册工具目录与热更新禁用名单，与请求构建/执行点同源。
	ToolCatalog        func() []apicontract.ToolInfo
	ApplyDisabledTools func([]string)
}

// Ctl 管 provider 列表与当前值（transport.ProviderStore 实现）。
type Ctl struct {
	// commitMu 串行化「落盘 + 锁外 activate + current/model 写回」整段提交：
	// c.mu 只护内存字段，激活必须在锁外调引擎（避与 engine.bindingMu 反序死锁），
	// 故用这把外层锁保证并发写操作的落盘顺序、快照顺序与内存写回顺序一致。
	// 锁序恒为 commitMu → c.mu / 引擎回调；引擎回调（resolver）只拿 c.mu，不拿 commitMu。
	commitMu           sync.Mutex
	mu                 sync.Mutex
	all                []providers.CustomProvider
	current            string
	model              string
	cfgPath            string
	swap               func(providers.Provider)
	hooks              EngineHooks
	defaultProvider    string
	defaultModel       string
	masterDefault      providers.ProviderRef
	llmJudgeContinue   bool
	autoThinkingEffort bool
	retry              providers.RetryConfig
	kindDefaults       map[string]providers.ProviderRef
	codemode           providers.CodemodeConfig
	tools              providers.ToolsConfig
	toolCatalog        func() []apicontract.ToolInfo
	applyDisabledTools func([]string)
}

// New 组装 Ctl：kindDefaults nil 归一成空 map，避免各调用点重复判空。
func New(o Options) *Ctl {
	kd := o.KindDefaults
	if kd == nil {
		kd = map[string]providers.ProviderRef{}
	}
	// 零值 Retry（未配置）归一为默认策略，避免落盘校验（BaseDelayMs 0）失败。
	retry := o.Retry
	if retry == (providers.RetryConfig{}) {
		retry = providers.DefaultRetryConfig()
	}
	// Tools 未注入时从盘上读回，避免整文件写回吞掉用户手写的 [tools].disabled；
	// 显式传入（含空名单）则以此为真源，允许设置页清空禁用名单。
	toolsCfg := o.Tools
	if toolsCfg.Disabled == nil && o.CfgPath != "" {
		toolsCfg = providers.LoadToolsConfig(o.CfgPath)
	}
	return &Ctl{
		all: o.Providers, current: o.Current, model: o.Model, cfgPath: o.CfgPath,
		swap: o.Swap, hooks: o.Hooks,
		defaultProvider: o.DefaultProvider, defaultModel: o.DefaultModel,
		masterDefault: o.MasterDefault, llmJudgeContinue: o.LLMJudgeContinue,
		autoThinkingEffort: o.AutoThinkingEffort, retry: retry, kindDefaults: kd,
		codemode:    o.Codemode,
		tools:       toolsCfg,
		toolCatalog: o.ToolCatalog, applyDisabledTools: o.ApplyDisabledTools,
	}
}

// defaultRefDTO 把 defaults.master / defaults.kinds.<kind> 引用映射为传输 DTO（未设回 nil）。
func defaultRefDTO(ref providers.ProviderRef) *apicontract.KindDefaultDTO {
	if ref.Provider == "" {
		return nil
	}
	return &apicontract.KindDefaultDTO{Provider: ref.Provider, Model: ref.Model, ThinkingEffort: ref.ThinkingEffort}
}

// kindDefaultsDTO 把 kind 默认映射为传输 DTO（GetDefaults/SetDefaults 共用唯一映射）。
func kindDefaultsDTO(kd map[string]providers.ProviderRef) map[string]apicontract.KindDefaultDTO {
	if len(kd) == 0 {
		return nil
	}
	out := make(map[string]apicontract.KindDefaultDTO, len(kd))
	for k, v := range kd {
		out[k] = apicontract.KindDefaultDTO{Provider: v.Provider, Model: v.Model, ThinkingEffort: v.ThinkingEffort}
	}
	return out
}

func toProfileDTO(p providers.ModelProfile) apicontract.ModelProfileDTO {
	return apicontract.ModelProfileDTO{
		ID: p.ID, Kind: string(p.Kind), ContextTokens: p.ContextTokens, MaxOutputTokens: p.MaxOutputTokens,
		ThinkingOptions:   append([]string(nil), p.ThinkingOptions...),
		ParallelToolCalls: providers.CloneBoolPtr(p.ParallelToolCalls), SystemPromptUpdates: providers.CloneBoolPtr(p.SystemPromptUpdates),
		Vision: providers.CloneBoolPtr(p.Vision),
	}
}

func fromProfileDTO(d apicontract.ModelProfileDTO) providers.ModelProfile {
	return providers.ModelProfile{
		ID: strings.TrimSpace(d.ID), Kind: providers.NormalizeKind(providers.ProviderKind(d.Kind)), ContextTokens: d.ContextTokens, MaxOutputTokens: d.MaxOutputTokens,
		ThinkingOptions:   append([]string(nil), d.ThinkingOptions...),
		ParallelToolCalls: providers.CloneBoolPtr(d.ParallelToolCalls), SystemPromptUpdates: providers.CloneBoolPtr(d.SystemPromptUpdates),
		Vision: providers.CloneBoolPtr(d.Vision),
	}
}

func toProviderInfo(cp providers.CustomProvider, current, curModel string) apicontract.ProviderInfo {
	model := cp.Model
	if cp.ID == current && curModel != "" {
		model = curModel
	}
	var profiles []apicontract.ModelProfileDTO
	for _, p := range cp.ModelProfiles {
		profiles = append(profiles, toProfileDTO(p))
	}
	if profiles == nil {
		profiles = []apicontract.ModelProfileDTO{}
	}
	return apicontract.ProviderInfo{
		ID: cp.ID, Kind: string(cp.Kind), BaseURL: cp.BaseURL,
		KeySource: cp.KeySource(),
		Model:     model, ModelProfiles: profiles, Current: cp.ID == current,
	}
}

func (c *Ctl) ListProviders() []apicontract.ProviderInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]apicontract.ProviderInfo, 0, len(c.all))
	for _, cp := range c.all {
		out = append(out, toProviderInfo(cp, c.current, c.model))
	}
	return out
}

// findIdx 按 ID 找下标（调用方须持有 c.mu）；找不到回 -1。
func (c *Ctl) findIdx(id string) int {
	for i, p := range c.all {
		if p.ID == id {
			return i
		}
	}
	return -1
}

// pickAndBuild 物化模型并构建真 provider（Switch/SetDefaults 共用骨架）：
// 依次以 model、fallback 为候选（空候选由 PickModel 跳过，与旧两处直调等价：
// Switch 传当前运行时模型，SetDefaults 传 ""），模型空回落档案首项；
// 构建失败回 ErrProviderBuild 包装（文案与旧两处逐字一致）。
func pickAndBuild(cp providers.CustomProvider, model, fallback string) (providers.CustomProvider, providers.Provider, error) {
	cp.Model = cp.PickModel(model, fallback)
	built, berr := cp.BuildFor(cp.Model, nil)
	if berr != nil {
		return cp, nil, fmt.Errorf("%w：供应商 %s 构建失败: %w", apicontract.ErrProviderBuild, cp.ID, berr)
	}
	return cp, built, nil
}

// activateLocked 热切换运行时快照并失效引擎缓存：
// swap 只换快照不断事件泵，失效缓存让绑定 Thread 下次解析走新对象。
// swap 判 nil：裸构造的 Ctl（无 swap 注入）不该 panic，与 CreateProvider 旧口径统一；
// 调用方在 c.mu 外调它（锁序与 engine.bindingMu 反序死锁规避），本助手自身不碰锁。
// 落盘失败的回滚仍由各调用点在 saveLocked 失败时自行处理，本助手只管成功后半段。
func (c *Ctl) activateLocked(built providers.Provider, id string) {
	if c.swap != nil {
		c.swap(built)
	}
	if c.hooks != nil {
		c.hooks.InvalidateProviderCache(id)
	}
}

// SwitchProvider 切底栏当前供应商+模型：换运行时快照（不断事件泵，在跑 turn 保持旧实现），
// 并把选择写回 [defaults].provider/model 落盘——重启由 LoadConfigFileFull 还原，
// 这也是全局模型唯一的持久化位置（providers 段没有 default_model）。
func (c *Ctl) SwitchProvider(id, model string) (apicontract.ProviderInfo, error) {
	c.commitMu.Lock()
	defer c.commitMu.Unlock()
	c.mu.Lock()
	idx := c.findIdx(id)
	if idx < 0 {
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, fmt.Errorf("%w %s", apicontract.ErrUnknownProvider, id)
	}
	cp := c.all[idx]
	if model = strings.TrimSpace(model); model != "" && cp.ProfileFor(model) == nil {
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, fmt.Errorf("%w：模型 %s 不在供应商 %s 的模型档案中", apicontract.ErrModelNotInProfiles, model, id)
	}
	// 模型未指定（或空）回落到该供应商当前模型，再回落首张档案。
	picked, built, berr := pickAndBuild(cp, model, c.pickCurrentModel(cp.ID))
	if berr != nil {
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, berr
	}
	cp = picked
	prevProvider, prevModel := c.defaultProvider, c.defaultModel
	prevAll := c.all[idx]
	c.all[idx] = cp
	c.defaultProvider, c.defaultModel = cp.ID, cp.Model
	if serr := c.saveLocked(); serr != nil {
		c.all[idx] = prevAll
		c.defaultProvider, c.defaultModel = prevProvider, prevModel
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, serr
	}
	// Thread 绑定（ProviderID 非空）清缓存后重建走配置钉死模型；无绑定 Thread 直接走快照。
	// 锁序（与 engine.bindingMu 反序死锁规避）：activate 与快照写回移出 c.mu 临界区，
	// 整段由 commitMu 串行化，并发切换不会交错写回旧值。
	// 回读的 out 才是返回值（current/model 此时才更新），故临界区内不再预先物化一份。
	actBuilt, actID := built, cp.ID
	c.mu.Unlock()
	c.activateLocked(actBuilt, actID)
	c.mu.Lock()
	slog.Info("供应商已切换", "info", cp.Redacted(), "saved", c.cfgPath)
	c.current, c.model = cp.ID, cp.Model
	out := toProviderInfo(cp, c.current, c.model)
	c.mu.Unlock()
	return out, nil
}

// pickCurrentModel 取该供应商当前的运行时模型（仅当前供应商有；空=未设）。
func (c *Ctl) pickCurrentModel(id string) string {
	if id == c.current {
		return c.model
	}
	return ""
}

// BuildProvider 按供应商+模型构建真 provider（供 engine resolver 按需调用，结果由 engine 按供应商+模型缓存）。
// 仅历史解析回落：唯一生产调用点是 cmd/tree/main.go 的 eng.SetProviderResolver(ctl.BuildProvider)，
// 经 engine.providerFor 解析 Thread 绑定/工种默认/历史模型名——这些模型可能已从档案删除，
// 故 PickModel 空模型先回落该供应商当前运行时模型、不命中档案再回落首张档案，保旧线程可跑；
// 用户可见配置入口（SwitchProvider/SetDefaults 的 ValidateDefaultModel+ValidateKindDefaults）
// 已严格拦截档案外模型并报错，不在此处静默猜选。端点格式按模型档案解析（档案 kind 优先于供应商默认）。
func (c *Ctl) BuildProvider(providerID, model string) (providers.Provider, error) {
	c.mu.Lock()
	cp, err := providers.Find(c.all, providerID)
	picked := ""
	if err == nil {
		picked = cp.PickModel(model, c.pickCurrentModel(cp.ID))
	}
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	p, berr := cp.BuildFor(picked, nil)
	if berr != nil {
		return nil, fmt.Errorf("%w：供应商 %s 构建失败: %w", apicontract.ErrProviderBuild, providerID, berr)
	}
	return p, nil
}

// kindPtrVal 解 Kind 指针（nil=空，创建/预览口径）。
func kindPtrVal(k *string) string {
	if k == nil {
		return ""
	}
	return string(providers.NormalizeKind(providers.ProviderKind(*k)))
}

// writeToCustom 把写请求 DTO 转成 CustomProvider：纯字段搬运，恒不失败。
func writeToCustom(w apicontract.ProviderWrite) providers.CustomProvider {
	id := strings.TrimSpace(w.ID)
	kindStr := kindPtrVal(w.Kind)
	base := strings.TrimSpace(w.BaseURL)
	var profiles []providers.ModelProfile
	if w.ModelProfiles != nil {
		for _, d := range *w.ModelProfiles {
			profiles = append(profiles, fromProfileDTO(d))
		}
	}
	return providers.CustomProvider{
		ID: id, Kind: providers.ProviderKind(kindStr), BaseURL: base,
		ModelProfiles: profiles,
		APIKey:        strings.TrimSpace(w.APIKey), APIKeyEnv: strings.TrimSpace(w.APIKeyEnv), APIKeyFile: strings.TrimSpace(w.APIKeyFile),
	}
}

// globalSelectionLocked 返回要落盘/展示的全局当前选择（底栏当前项）：
// 未记录时物化运行时 current/model，保证盘上 provider/model 总是自洽的一对。
func (c *Ctl) globalSelectionLocked() (string, string) {
	if strings.TrimSpace(c.defaultProvider) != "" {
		return c.defaultProvider, c.defaultModel
	}
	return c.current, c.model
}

func (c *Ctl) saveLocked() error {
	defProvider, defModel := c.globalSelectionLocked()
	provs := append([]providers.CustomProvider(nil), c.all...)
	cfg := providers.Config{
		Providers: provs, DefaultProvider: defProvider,
		DefaultModel: defModel, MasterDefault: c.masterDefault,
		LLMJudgeContinue:   c.llmJudgeContinue,
		AutoThinkingEffort: c.autoThinkingEffort,
		Retry:              c.retry,
		KindDefaults:       map[string]providers.ProviderRef{},
		// 原样写回（不重校验/不改值）：取值合法性由 SaveConfigFile 的 ValidateCodemode 兜底。
		Codemode: c.codemode,
		Tools:    c.tools,
	}
	for k, v := range c.kindDefaults {
		cfg.KindDefaults[k] = v
	}
	if err := providers.SaveConfigFile(c.cfgPath, cfg); err != nil {
		return err
	}
	return nil
}

func (c *Ctl) CreateProvider(w apicontract.ProviderWrite) (apicontract.ProviderInfo, error) {
	c.commitMu.Lock()
	defer c.commitMu.Unlock()
	c.mu.Lock()
	cp := writeToCustom(w)
	if cp.ID == "" {
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, fmt.Errorf("id 为空")
	}
	if c.findIdx(cp.ID) >= 0 {
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, fmt.Errorf("供应商 %s 已存在: %w", cp.ID, apicontract.ErrConflict)
	}
	// 模型不是可写配置：新建取档案首项兜底。
	cp.Model = cp.PickModel()
	if err := cp.Validate(); err != nil {
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, err
	}
	// 先 Build 探活再落盘：key 文件缺失/env 未设/baseURL 非法直接失败，不写坏盘。
	built, berr := cp.Build(nil)
	if berr != nil {
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, fmt.Errorf("%w：供应商 %s 构建失败: %w", apicontract.ErrProviderBuild, cp.ID, berr)
	}
	// 空 current（首启降级态）自动激活首个新建供应商，建完即可用；
	// 已有 current 时新建不抢占（切换仍走 SwitchProvider）。
	activate := c.current == ""
	prevCurrent, prevModel := c.current, c.model
	prevDefProv, prevDefModel := c.defaultProvider, c.defaultModel
	prevMaster := c.masterDefault
	c.all = append(c.all, cp)
	if activate {
		c.current, c.model = cp.ID, cp.Model
		c.defaultProvider, c.defaultModel = cp.ID, cp.Model
		// 新装开箱即用：首启自动激活时若主线程默认未设，一并播种，随 saveLocked 落盘。
		if c.masterDefault.Provider == "" {
			c.masterDefault = providers.ProviderRef{Provider: cp.ID, Model: cp.Model}
		}
	}
	if err := c.saveLocked(); err != nil {
		// 回滚内存追加与激活，防内存与落盘不一致。
		kept := c.all[:0]
		for _, p := range c.all {
			if p.ID != cp.ID {
				kept = append(kept, p)
			}
		}
		c.all = kept
		c.current, c.model = prevCurrent, prevModel
		c.defaultProvider, c.defaultModel = prevDefProv, prevDefModel
		c.masterDefault = prevMaster
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, err
	}
	out := toProviderInfo(cp, c.current, c.model)
	c.mu.Unlock()
	if activate {
		// 锁序与 Switch 同口径：swap 与缓存失效移出 c.mu 临界区。
		c.activateLocked(built, cp.ID)
	}
	slog.Info("供应商已创建", "info", cp.Redacted())
	return out, nil
}

func (c *Ctl) UpdateProvider(id string, w apicontract.ProviderWrite) (apicontract.ProviderInfo, error) {
	c.commitMu.Lock()
	defer c.commitMu.Unlock()
	c.mu.Lock()
	idx := c.findIdx(id)
	if idx < 0 {
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, fmt.Errorf("供应商 %s 不存在%w", id, apicontract.ErrNotFound)
	}
	cur := c.all[idx]
	// Kind 指针语义：nil=保持原默认；非 nil 按值覆盖（显式空=清除默认，逐模型指定）。
	if w.Kind != nil {
		cur.Kind = providers.NormalizeKind(providers.ProviderKind(*w.Kind))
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
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, err
	}
	// 先 Build 探活再落盘：失败则内存与磁盘都不动，避免坏配置落盘后重启选中即炸。
	built, berr := cur.Build(nil)
	if berr != nil {
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, fmt.Errorf("%w：供应商 %s 构建失败: %w", apicontract.ErrProviderBuild, cur.ID, berr)
	}
	prev := c.all[idx]
	prevModel, prevDefault, prevDefProv := c.model, c.defaultModel, c.defaultProvider
	c.all[idx] = cur
	// 当前供应商的模型可能因档案增删而变：同步 c.model；仅默认供应商本身才同步 defaultModel，
	// 默认未记录时由落盘时 globalSelectionLocked 成对回落 (current, model)。
	if cur.ID == c.current {
		c.model = cur.Model
	}
	if strings.TrimSpace(c.defaultProvider) != "" && cur.ID == c.defaultProvider {
		c.defaultModel = cur.Model
	}
	if err := c.saveLocked(); err != nil {
		// 回滚三字段必须与 c.all[idx]=prev 同处临界区：锁外改它们会与并发
		// SwitchProvider/ListProviders 读到半回滚状态（数据竞争）。
		c.all[idx] = prev
		c.model, c.defaultModel, c.defaultProvider = prevModel, prevDefault, prevDefProv
		c.mu.Unlock()
		return apicontract.ProviderInfo{}, err
	}
	// 更新 current 时 swap 已探活对象；无论是否 current 都按供应商失效其下全部模型缓存，
	// 否则绑定 Thread 仍走 Update 前的旧对象（resolver 永不更换）。
	// 锁序（与 engine.bindingMu 反序死锁规避）：swap 与失效调用移出 c.mu 临界区。
	swapCur := cur.ID == c.current
	invID := cur.ID
	out := toProviderInfo(cur, c.current, c.model)
	hooksRef := c.hooks
	c.mu.Unlock()
	if swapCur {
		c.activateLocked(built, invID)
		slog.Info("供应商已更新并切换", "info", cur.Redacted())
	} else {
		if hooksRef != nil {
			hooksRef.InvalidateProviderCache(invID)
		}
		slog.Info("供应商已更新", "info", cur.Redacted())
	}
	return out, nil
}

func (c *Ctl) DeleteProvider(id string) error {
	c.commitMu.Lock()
	defer c.commitMu.Unlock()
	c.mu.Lock()
	idx := c.findIdx(id)
	if idx < 0 {
		c.mu.Unlock()
		return fmt.Errorf("供应商 %s 不存在%w", id, apicontract.ErrNotFound)
	}
	// 五条拒绝同时 wrap ErrProviderInUse 与 ErrConflict：http 层按 errors.Is 判 409，
	// 状态码不依赖中文文案子串（同是 DELETE 拒绝不能一半 409 一半 400）。
	if id == c.current {
		c.mu.Unlock()
		return fmt.Errorf("当前供应商 %s 不可删，请先切换: %w: %w", id, apicontract.ErrProviderInUse, apicontract.ErrConflict)
	}
	if len(c.all) <= 1 {
		c.mu.Unlock()
		return fmt.Errorf("至少保留一个供应商，删空拒绝: %w: %w", apicontract.ErrProviderInUse, apicontract.ErrConflict)
	}
	// 删前查引用：全局默认/master 默认/kind 默认仍指它则拒绝，先改默认再删。
	if strings.TrimSpace(c.defaultProvider) == id {
		c.mu.Unlock()
		return fmt.Errorf("供应商 %s 被全局默认引用，先改默认再删: %w: %w", id, apicontract.ErrProviderInUse, apicontract.ErrConflict)
	}
	if strings.TrimSpace(c.masterDefault.Provider) == id {
		c.mu.Unlock()
		return fmt.Errorf("供应商 %s 被 defaults.master 引用，先改默认再删: %w: %w", id, apicontract.ErrProviderInUse, apicontract.ErrConflict)
	}
	for kind, ref := range c.kindDefaults {
		if strings.TrimSpace(ref.Provider) == id {
			c.mu.Unlock()
			return fmt.Errorf("供应商 %s 被 defaults.kinds.%s 引用，先改默认再删: %w: %w", id, kind, apicontract.ErrProviderInUse, apicontract.ErrConflict)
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
		c.mu.Unlock()
		return err
	}
	slog.Info("供应商已删除", "id", id)
	// 删后逐出该 ID 缓存：providerFor 下次重建即报错（删掉的 ID 不可再解析）；失效调用移出 c.mu 临界区防与 engine.bindingMu 反序死锁。
	hooksDel := c.hooks
	c.mu.Unlock()
	if hooksDel != nil {
		hooksDel.InvalidateProviderCache(id)
	}
	return nil
}

func fetchModelsFor(cp providers.CustomProvider) apicontract.ProviderModelsResult {
	configured := make([]string, 0, len(cp.ModelProfiles))
	for _, p := range cp.ModelProfiles {
		configured = append(configured, p.ID)
	}
	infos, ferr := providers.FetchModelsFull(cp)
	if ferr != nil {
		slog.Warn("拉模型列表失败回配置", "id", cp.ID, "err", logging.ErrText(ferr, 200))
		return apicontract.ProviderModelsResult{Models: configured, Source: "configured", Error: logging.ErrText(ferr, 200)}
	}
	models := make([]string, 0, len(infos))
	details := make([]apicontract.ModelDetailDTO, 0, len(infos))
	for _, info := range infos {
		models = append(models, info.ID)
		// 供应商未返回上下文/输出数据时填唯一默认真源（300k/32k）；
		// Vision 保留三态：没说模态 → nil（默认支持），明确模态 → true/false。
		ctxTokens := info.ContextTokens
		if ctxTokens <= 0 {
			ctxTokens = providers.DefaultContextTokens
		}
		maxOut := info.MaxOutputTokens
		if maxOut <= 0 {
			maxOut = providers.DefaultMaxOutputTokens
		}
		details = append(details, apicontract.ModelDetailDTO{
			Model: info.ID, DisplayName: info.DisplayName, Reasoning: info.Reasoning, ReasoningLevels: info.ReasoningLevels,
			ContextTokens: ctxTokens, MaxOutputTokens: maxOut,
			InputModalities: info.InputModalities, OutputModalities: info.OutputModalities,
			ToolCall: providers.CloneBoolPtr(info.ToolCall), Free: info.Free, NativeEndpoints: info.Endpoints,
			Vision: providers.VisionFromModalities(info.InputModalities),
		})
	}
	return apicontract.ProviderModelsResult{Models: models, Source: "upstream", Details: details}
}

func (c *Ctl) FetchProviderModels(id string) (apicontract.ProviderModelsResult, error) {
	c.mu.Lock()
	cp, err := providers.Find(c.all, id)
	c.mu.Unlock()
	if err != nil {
		return apicontract.ProviderModelsResult{}, fmt.Errorf("供应商 %s 不存在%w", id, apicontract.ErrNotFound)
	}
	return fetchModelsFor(cp), nil
}

// PreviewProviderModels 用表单未落盘值直拉上游（新建先拉后存）；上游失败回
// configured+error 且不报错，与 FetchProviderModels 的兜底同口径。
// 编辑已存供应商且密钥框留空（=保持原样）时，回退存档 key，与写路径同语义；
// 否则 ResolveKey 失败回 configured+error预览不可用（新建无存档可退则保持原行为）。
func (c *Ctl) PreviewProviderModels(w apicontract.ProviderWrite) (apicontract.ProviderModelsResult, error) {
	cp := writeToCustom(w)
	if strings.TrimSpace(cp.BaseURL) == "" {
		return apicontract.ProviderModelsResult{}, fmt.Errorf("baseUrl 为空")
	}
	if strings.TrimSpace(cp.APIKey) == "" && strings.TrimSpace(cp.APIKeyEnv) == "" && strings.TrimSpace(cp.APIKeyFile) == "" && strings.TrimSpace(cp.ID) != "" {
		c.mu.Lock()
		if stored, serr := providers.Find(c.all, cp.ID); serr == nil {
			cp.APIKey, cp.APIKeyEnv, cp.APIKeyFile = stored.APIKey, stored.APIKeyEnv, stored.APIKeyFile
		}
		c.mu.Unlock()
	}
	return fetchModelsFor(cp), nil
}

func (c *Ctl) GetDefaults() apicontract.DefaultsInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	defProvider, defModel := c.globalSelectionLocked()
	retryEnabled := c.retry.Enabled
	return apicontract.DefaultsInfo{
		Provider: defProvider, Model: defModel,
		Master:             defaultRefDTO(c.masterDefault),
		LLMJudgeContinue:   c.llmJudgeContinue,
		AutoThinkingEffort: c.autoThinkingEffort,
		RetryEnabled:       &retryEnabled,
		Kinds:              kindDefaultsDTO(c.kindDefaults),
		ValidEfforts:       domain.ValidEfforts(),
	}
}

func (c *Ctl) SetDefaults(d apicontract.DefaultsInfo) (apicontract.DefaultsInfo, error) {
	c.commitMu.Lock()
	defer c.commitMu.Unlock()
	c.mu.Lock()
	// SetDefaults 多处提前返回与尾部失效均手动管锁无 defer。
	kd := map[string]providers.ProviderRef{}
	for k, v := range d.Kinds {
		kd[k] = providers.ProviderRef{Provider: strings.TrimSpace(v.Provider), Model: strings.TrimSpace(v.Model), ThinkingEffort: providers.NormalizeEffort(v.ThinkingEffort)}
	}
	if err := providers.ValidateKindDefaults(kd, c.all); err != nil {
		c.mu.Unlock()
		return apicontract.DefaultsInfo{}, err
	}
	master := providers.ProviderRef{}
	if d.Master != nil {
		master = providers.ProviderRef{
			Provider: strings.TrimSpace(d.Master.Provider), Model: strings.TrimSpace(d.Master.Model),
			ThinkingEffort: providers.NormalizeEffort(d.Master.ThinkingEffort),
		}
	}
	if err := providers.ValidateMasterDefault(master, c.all); err != nil {
		c.mu.Unlock()
		return apicontract.DefaultsInfo{}, err
	}
	provider := strings.TrimSpace(d.Provider)
	model := strings.TrimSpace(d.Model)
	if err := providers.ValidateDefaultProvider(provider, c.all); err != nil {
		c.mu.Unlock()
		return apicontract.DefaultsInfo{}, err
	}
	if err := providers.ValidateDefaultModel(provider, model, c.all); err != nil {
		c.mu.Unlock()
		return apicontract.DefaultsInfo{}, err
	}
	// 全局选择变了就换运行时快照：底栏/设置两条路同源，重启后由 [defaults] 还原。
	needSwap := provider != "" && (provider != c.defaultProvider || model != c.defaultModel)
	var built providers.Provider
	cur, prevModel := providers.CustomProvider{}, c.model
	swapIdx := -1
	var prevAll providers.CustomProvider
	if needSwap {
		swapIdx = c.findIdx(provider)
		if swapIdx < 0 {
			c.mu.Unlock()
			return apicontract.DefaultsInfo{}, fmt.Errorf("供应商 %s 不存在%w", provider, apicontract.ErrNotFound)
		}
		cp := c.all[swapIdx]
		// 模型空=物化成档案首项，落盘即自描述；有值已校验必命中档案。
		picked, b, berr := pickAndBuild(cp, model, "")
		if berr != nil {
			c.mu.Unlock()
			return apicontract.DefaultsInfo{}, berr
		}
		cur, built = picked, b
		prevAll = c.all[swapIdx]
		model = cur.Model
	}
	prevProvider, prevDefaultModel, prevKD := c.defaultProvider, c.defaultModel, c.kindDefaults
	prevMaster := c.masterDefault
	prevJudge := c.llmJudgeContinue
	prevAuto := c.autoThinkingEffort
	prevRetry := c.retry
	c.defaultProvider, c.defaultModel = provider, model
	c.masterDefault = master
	c.llmJudgeContinue = d.LLMJudgeContinue
	c.autoThinkingEffort = d.AutoThinkingEffort
	if d.RetryEnabled != nil {
		c.retry.Enabled = *d.RetryEnabled
	}
	c.kindDefaults = kd
	if needSwap {
		c.all[swapIdx] = cur
	}
	if err := c.saveLocked(); err != nil {
		c.defaultProvider, c.defaultModel, c.kindDefaults = prevProvider, prevDefaultModel, prevKD
		c.masterDefault = prevMaster
		c.llmJudgeContinue = prevJudge
		c.autoThinkingEffort = prevAuto
		c.retry = prevRetry
		if needSwap {
			c.all[swapIdx] = prevAll
			c.model = prevModel
		}
		c.mu.Unlock()
		return apicontract.DefaultsInfo{}, err
	}
	needSwapBuilt, needSwapID := built, ""
	needSwapCurID, needSwapCurModel := "", ""
	if needSwap {
		needSwapBuilt, needSwapID = built, cur.ID
		needSwapCurID, needSwapCurModel = cur.ID, cur.Model
	}
	kdCopy := make(map[string]providers.ProviderRef, len(c.kindDefaults))
	for k, v := range c.kindDefaults {
		kdCopy[k] = v
	}
	judgeVal := c.llmJudgeContinue
	autoVal := c.autoThinkingEffort
	retryVal := c.retry.Enabled
	hooksRef := c.hooks
	c.mu.Unlock()
	if needSwap {
		c.activateLocked(needSwapBuilt, needSwapID)
		c.mu.Lock()
		c.current, c.model = needSwapCurID, needSwapCurModel
		c.mu.Unlock()
	}
	if hooksRef != nil {
		hooksRef.SetKindProviderDefaults(providers.KindDefaultsByThreadKind(kdCopy))
		if judgeVal != prevJudge {
			hooksRef.SetLLMJudgeContinue(judgeVal)
		}
		if autoVal != prevAuto {
			hooksRef.SetAutoThinkingEffort(autoVal)
		}
		if retryVal != prevRetry.Enabled {
			hooksRef.SetRetryEnabled(retryVal)
		}
	}
	c.mu.Lock()
	slog.Info("默认绑定已更新", "provider", c.defaultProvider, "model", c.defaultModel, "master", c.masterDefault.Provider, "llmJudge", c.llmJudgeContinue, "autoThinkingEffort", c.autoThinkingEffort, "retryEnabled", c.retry.Enabled, "kinds", len(c.kindDefaults))
	retryEnabled := c.retry.Enabled
	out := apicontract.DefaultsInfo{
		Provider: c.defaultProvider, Model: c.defaultModel,
		Master:             defaultRefDTO(c.masterDefault),
		LLMJudgeContinue:   c.llmJudgeContinue,
		AutoThinkingEffort: c.autoThinkingEffort,
		RetryEnabled:       &retryEnabled,
		Kinds:              kindDefaultsDTO(c.kindDefaults),
		ValidEfforts:       domain.ValidEfforts(),
	}
	c.mu.Unlock()
	return out, nil
}

// ToolsState 读工具开关状态：c.tools.Disabled 是持久名单真源，ToolCatalog 提供已注册工具；
// Disabled 含未注册名（如尚未连接的 MCP 工具），不局限于目录。
func (c *Ctl) ToolsState() apicontract.ToolsState {
	c.mu.Lock()
	disabled := append([]string(nil), c.tools.Disabled...)
	catalog := c.toolCatalog
	c.mu.Unlock()
	return toolsStateOf(disabled, catalog)
}

// toolsStateOf 把禁用名单与目录合成为 ToolsState（读写路径共用唯一映射）。
func toolsStateOf(disabled []string, catalog func() []apicontract.ToolInfo) apicontract.ToolsState {
	on := make(map[string]bool, len(disabled))
	for _, name := range disabled {
		on[name] = true
	}
	var tools []apicontract.ToolInfo
	if catalog != nil {
		tools = catalog()
	}
	if tools == nil {
		tools = []apicontract.ToolInfo{}
	}
	for i := range tools {
		tools[i].Disabled = on[tools[i].Name]
	}
	if disabled == nil {
		disabled = []string{}
	}
	return apicontract.ToolsState{Tools: tools, Disabled: disabled}
}

// SetToolsDisabled 保存 [tools].disabled 并热生效：归一复用 providers.NormalizeToolsDisabled
// 单点真源；落盘成功后才调 ApplyDisabledTools（失败回滚内存，盘上/内存/引擎保持一致）。
func (c *Ctl) SetToolsDisabled(names []string) (apicontract.ToolsState, error) {
	c.commitMu.Lock()
	defer c.commitMu.Unlock()
	c.mu.Lock()
	normalized := providers.NormalizeToolsDisabled(names)
	if normalized == nil {
		normalized = []string{}
	}
	prev := c.tools
	c.tools = providers.ToolsConfig{Disabled: normalized}
	if err := c.saveLocked(); err != nil {
		c.tools = prev
		c.mu.Unlock()
		return apicontract.ToolsState{}, err
	}
	apply := c.applyDisabledTools
	c.mu.Unlock()
	if apply != nil {
		apply(normalized)
	}
	return c.ToolsState(), nil
}
