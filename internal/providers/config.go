package providers

import (
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/filewrite"
)

// ProviderKind 是自定义供应商协议种类。
type ProviderKind string

const (
	KindChat      ProviderKind = "chat"
	KindResponses ProviderKind = "responses"
	KindAnthropic ProviderKind = "anthropic"
	// KindAuto 空：未指定端点格式（模型档案空=跟随供应商默认；供应商空=必须由各模型档案指定）。
	KindAuto ProviderKind = ""
)

// NormalizeKind 规范化端点格式（trim+小写；真源，cmd 层 DTO 归一也走这里）。
func NormalizeKind(k ProviderKind) ProviderKind {
	return ProviderKind(strings.ToLower(strings.TrimSpace(string(k))))
}

// validKind 指定值须为空（自动）或 chat|responses|anthropic 之一。
func validKind(k ProviderKind) bool {
	switch NormalizeKind(k) {
	case KindAuto, KindChat, KindResponses, KindAnthropic:
		return true
	default:
		return false
	}
}

// CustomProvider 是用户自定义供应商配置。
// Key 三选一，优先级：api_key（明文） > api_key_file > api_key_env。
// 明文直写允许（抄 OpenCode），但 Build 时 warn，且 Redacted/日志永不吐明文。
// Model 是该供应商当前模型（必须命中 ModelProfiles 中某一档案 ID）：不写 providers 段，
// 由 [defaults].model 派生（当前供应商）或取档案首项（其余供应商），切换时随 [defaults] 落盘。
type CustomProvider struct {
	ID            string
	Kind          ProviderKind
	BaseURL       string
	Model         string
	APIKey        string
	APIKeyEnv     string
	APIKeyFile    string
	ModelProfiles []ModelProfile
}

// firstProfileID 取首张档案 ID（无档案回空）：模型未指定时的兜底。
func firstProfileID(profiles []ModelProfile) string {
	for _, p := range profiles {
		if id := strings.TrimSpace(p.ID); id != "" {
			return id
		}
	}
	return ""
}

// PickModel 选该供应商的当前模型：候选命中档案则用之，否则回落首张档案。
func (c CustomProvider) PickModel(candidates ...string) string {
	for _, m := range candidates {
		if m = strings.TrimSpace(m); m != "" && c.ProfileFor(m) != nil {
			return m
		}
	}
	return firstProfileID(c.ModelProfiles)
}

// DefaultContextTokens/DefaultMaxOutputTokens 是供应商未返回上下文/输出数据时
// 的唯一默认真源（模型档案 0=未知，运行时按这两个值兜底）。
const (
	DefaultContextTokens   = 300000
	DefaultMaxOutputTokens = 32000
)

// ModelProfile 是单模型结构化档案（落盘 config.toml 的 model_profiles）。
// Kind 是该模型支持的端点格式（chat|responses|anthropic）：空=跟随供应商默认 kind。
// 同一供应商可有多种端点格式的模型（如网关下某模型仅 responses、另一仅 chat），
// 故格式绑模型而非绑渠道；供应商级 kind 只作未指定模型的默认值。
// ThinkingOptions 第一项=该模型默认思考档位（可含 "on" 二进制档或网关自定义档位）；
// ParallelToolCalls/SystemPromptUpdates/Vision 为 *bool 三态：nil=未声明。
// Vision nil=未声明（运行时默认支持视觉）/ true=支持 / false=不支持；
// 支持视觉时允许把本地压缩归档的图像帧附加到模型请求，不按模型名猜测。
type ModelProfile struct {
	ID                  string
	Kind                ProviderKind
	ContextTokens       int
	MaxOutputTokens     int
	ThinkingOptions     []string
	ParallelToolCalls   *bool
	SystemPromptUpdates *bool
	Vision              *bool
}

// CloneBoolPtr 深拷 *bool（nil 原样）。
func CloneBoolPtr(b *bool) *bool {
	if b == nil {
		return nil
	}
	v := *b
	return &v
}

// Normalized 返回规范化副本：ID TrimSpace；档位逐个 NormalizeEffort（仅 trim+小写，
// 不按白名单过滤未知网关值）、去空、去重保序。Context/MaxOutput 原样保留
// （负数由 Validate 报错，此处不归零）。
func (p ModelProfile) Normalized() ModelProfile {
	out := ModelProfile{
		ID:                  strings.TrimSpace(p.ID),
		Kind:                NormalizeKind(p.Kind),
		ContextTokens:       p.ContextTokens,
		MaxOutputTokens:     p.MaxOutputTokens,
		ParallelToolCalls:   CloneBoolPtr(p.ParallelToolCalls),
		SystemPromptUpdates: CloneBoolPtr(p.SystemPromptUpdates),
		Vision:              CloneBoolPtr(p.Vision),
	}
	out.ThinkingOptions = dedupLevels(p.ThinkingOptions)
	return out
}

// normalizedModelProfiles 返回规范化副本列表（空回 nil）。
func normalizedModelProfiles(in []ModelProfile) []ModelProfile {
	if len(in) == 0 {
		return nil
	}
	out := make([]ModelProfile, 0, len(in))
	for _, p := range in {
		out = append(out, p.Normalized())
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ProfileFor 精确匹配 ID 取档案，找不到回 nil。
func (c CustomProvider) ProfileFor(model string) *ModelProfile {
	return profileForModel(c.ModelProfiles, model)
}

// EffectiveKindFor 取模型的生效端点格式：档案 kind 非空优先，否则供应商默认 kind，都空回空。
func (c CustomProvider) EffectiveKindFor(model string) ProviderKind {
	if pr := c.ProfileFor(model); pr != nil && NormalizeKind(pr.Kind) != KindAuto {
		return NormalizeKind(pr.Kind)
	}
	return NormalizeKind(c.Kind)
}

// normalizeProviderProfiles 就地规范化 ModelProfiles。
func normalizeProviderProfiles(c *CustomProvider) {
	c.ModelProfiles = normalizedModelProfiles(c.ModelProfiles)
}

// KeySource 是 keySource 的导出别名（脱敏展示用，不含明文）。
func (c CustomProvider) KeySource() string { return c.keySource() }

// keySource 说明当前 Key 来源（脱敏展示用，不含明文）。
func (c CustomProvider) keySource() string {
	switch {
	case c.APIKey != "":
		return "api_key"
	case c.APIKeyFile != "":
		return "api_key_file:" + c.APIKeyFile
	case c.APIKeyEnv != "":
		return "api_key_env:" + c.APIKeyEnv
	default:
		return "none"
	}
}

// Validate 校验配置完整性（不触碰密钥明文，只查来源存在性）。
func (c CustomProvider) Validate() error {
	if c.ID == "" {
		return fmt.Errorf("供应商 ID 为空")
	}
	// 供应商 kind 只是默认值：可空（“自动”）或合法三值；非空指定值非法仍报错。
	if !validKind(c.Kind) {
		return fmt.Errorf("未知供应商种类 %q，应为空或 chat|responses|anthropic", c.Kind)
	}
	// 供应商默认空时每个模型档案必须自带 kind，否则生效格式无法确定。
	for _, p := range c.ModelProfiles {
		if NormalizeKind(c.Kind) == KindAuto && NormalizeKind(p.Kind) == KindAuto {
			return fmt.Errorf("供应商 %s 模型档案 %s 未指定端点格式 kind（供应商默认 kind 为空时每个模型必须指定）", c.ID, strings.TrimSpace(p.ID))
		}
	}
	if strings.TrimSpace(c.BaseURL) == "" {
		return fmt.Errorf("供应商 %s BaseURL 为空", c.ID)
	}
	if c.APIKey == "" && c.APIKeyFile == "" && c.APIKeyEnv == "" {
		return fmt.Errorf("供应商 %s 未配置 Key（三选一：api_key|api_key_file|api_key_env）", c.ID)
	}
	if len(c.ModelProfiles) == 0 {
		return fmt.Errorf("供应商 %s 未配置模型档案（model_profiles 为空）", c.ID)
	}
	if strings.TrimSpace(c.Model) != "" && profileForModel(c.ModelProfiles, c.Model) == nil {
		return fmt.Errorf("供应商 %s 模型 %q 不在模型档案中", c.ID, c.Model)
	}
	seenProfiles := map[string]bool{}
	for _, p := range c.ModelProfiles {
		pid := strings.TrimSpace(p.ID)
		if pid == "" {
			return fmt.Errorf("供应商 %s model_profiles 档案 ID 为空", c.ID)
		}
		if seenProfiles[pid] {
			return fmt.Errorf("供应商 %s model_profiles 档案重复 %s%w", c.ID, pid, apicontract.ErrConflict)
		}
		seenProfiles[pid] = true
		if !validKind(p.Kind) {
			return fmt.Errorf("供应商 %s model_profiles[%s] kind 非法 %q，应为空或 chat|responses|anthropic", c.ID, pid, p.Kind)
		}
		if p.ContextTokens < 0 {
			return fmt.Errorf("供应商 %s model_profiles[%s] context_tokens 为负 %d", c.ID, pid, p.ContextTokens)
		}
		if p.MaxOutputTokens < 0 {
			return fmt.Errorf("供应商 %s model_profiles[%s] max_output_tokens 为负 %d", c.ID, pid, p.MaxOutputTokens)
		}
		for _, opt := range p.ThinkingOptions {
			n := NormalizeEffort(opt)
			if n == "" {
				return fmt.Errorf("供应商 %s model_profiles[%s] thinking_options 含空项", c.ID, pid)
			}
			if len([]rune(n)) > 32 {
				return fmt.Errorf("供应商 %s model_profiles[%s] thinking_options 档位过长 %q", c.ID, pid, opt)
			}
			if strings.ContainsAny(n, " \t\n\r,") {
				return fmt.Errorf("供应商 %s model_profiles[%s] thinking_options 档位非法 %q", c.ID, pid, opt)
			}
		}
	}
	return nil
}

// ResolveKey 按 api_key > api_key_file > api_key_env 优先级解出密钥。
// 返回 plain=true 表示命中明文直写，调用方应 warn。
func (c CustomProvider) ResolveKey() (key string, plain bool, err error) {
	if c.APIKey != "" {
		return c.APIKey, true, nil
	}
	if c.APIKeyFile != "" {
		raw, rerr := os.ReadFile(c.APIKeyFile)
		if rerr != nil {
			return "", false, fmt.Errorf("供应商 %s 读 api_key_file 失败: %w", c.ID, rerr)
		}
		if k := strings.TrimSpace(string(raw)); k != "" {
			return k, false, nil
		}
		return "", false, fmt.Errorf("供应商 %s api_key_file 为空", c.ID)
	}
	if strings.TrimSpace(c.APIKeyEnv) != "" {
		name := strings.TrimSpace(c.APIKeyEnv)
		v := os.Getenv(name)
		if strings.TrimSpace(v) == "" {
			return "", false, fmt.Errorf("供应商 %s api_key_env %q 为空", c.ID, c.APIKeyEnv)
		}
		return v, false, nil
	}
	return "", false, fmt.Errorf("供应商 %s 未配置 Key（三选一：api_key|api_key_file|api_key_env）", c.ID)
}

// Redacted 脱敏展示，不泄露密钥。
func (c CustomProvider) Redacted() string {
	return fmt.Sprintf("CustomProvider{ID:%s Kind:%s BaseURL:%s Model:%s key:%s}",
		c.ID, c.Kind, c.BaseURL, c.Model, c.keySource())
}

// Build 按生效 Kind（供应商默认，除非 BuildFor 指定模型）构造真 Provider（net/http+SSE，无 Fake）。
// 明文 api_key 命中时打一条启动 warn。
func (c CustomProvider) Build(client *http.Client) (Provider, error) {
	return c.BuildFor(c.Model, client)
}

// BuildFor 按指定模型的生效端点格式构造真 Provider（档案 kind 非空优先于供应商默认）。
// model 空时沿用 c.Model（供应商当前模型）；生效格式为空（供应商默认与档案都未指定）报错。
func (c CustomProvider) BuildFor(model string, client *http.Client) (Provider, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	key, plain, err := c.ResolveKey()
	if err != nil {
		return nil, err
	}
	if plain {
		slog.Warn("供应商使用明文 api_key", "id", c.ID, "hint", "建议改用 api_key_env 或 api_key_file")
	}
	base := strings.TrimRight(c.BaseURL, "/")
	model = strings.TrimSpace(model)
	if model == "" {
		model = strings.TrimSpace(c.Model)
	}
	if pr := c.ProfileFor(model); pr == nil {
		return nil, fmt.Errorf("供应商 %s 模型 %s 不在模型档案中", c.ID, model)
	}
	kind := c.EffectiveKindFor(model)
	switch kind {
	case KindChat:
		p := NewChatProvider(base, model, key, client)
		p.ModelProfiles = normalizedModelProfiles(c.ModelProfiles)
		return p, nil
	case KindResponses:
		p := NewResponsesProvider(base, model, key, client)
		p.ModelProfiles = normalizedModelProfiles(c.ModelProfiles)
		return p, nil
	case KindAnthropic:
		p := NewAnthropicProvider(base, model, key, client)
		p.ModelProfiles = normalizedModelProfiles(c.ModelProfiles)
		return p, nil
	}
	return nil, fmt.Errorf("供应商 %s 模型 %s 未指定生效端点格式 kind（档案 kind 为空时须设供应商默认 kind）", c.ID, model)
}

// ---- ~/.config/tree/config.toml ----
//
//	[providers.magpie]
//	kind = "chat"                # 供应商默认端点格式（可空=自动，逐模型在档案指定）
//	base_url = "http://127.0.0.1:3425"
//	api_key = "..." | api_key_env = "..." | api_key_file = "..."
//	[[providers.magpie.model_profiles]]
//	id = "group/great"
//	kind = "responses"           # 该模型端点格式（空=跟随供应商默认）
//	context_tokens = 300000    # 供应商未返回时的默认
//	max_output_tokens = 32000  # 供应商未返回时的默认
//	thinking_options = ["low", "medium", "high"]
//	parallel_tool_calls = false
//	vision = false             # nil=未声明（默认支持）；false=明确不支持；true=明确支持
//
//	[defaults]
//	provider = "magpie"   # 底栏当前选择，重启恢复
//	model = "group/great" # 须命中该供应商 model_profiles 的 id
//	llm_judge_continue = false # 实验性 LLM 二判续跑（默认关，设置页通用可开）
//	auto_thinking_effort = false # 每 turn 自动判定思考强度（默认关，设置页通用可开）
//	retry_enabled = true # 可恢复错误自动重试（默认开，设置页通用可关）
//	retry_max_retries = 20 # 最大重试次数（0=只发一次）
//	retry_base_delay_ms = 500 # 指数退避基数
//	retry_max_delay_ms = 300000 # 单次等待上限（0=无上限）：超限 fail-fast
//
//	[defaults.master] # 主线程默认（仅影响新建 Thread；可选，空=回落 [defaults] 当前选择）
//	provider = "magpie"
//	model = "group/great"
//	thinking_effort = "high"
//
//	[defaults.kinds.worker] # SubThread工种默认（可选）
//	provider = "magpie"
//	model = "group/great"
//	thinking_effort = "high"
//

type fileModelProfile struct {
	ID                  string   `toml:"id"`
	Kind                string   `toml:"kind,omitempty"`
	ContextTokens       int      `toml:"context_tokens,omitempty"`
	MaxOutputTokens     int      `toml:"max_output_tokens,omitempty"`
	ThinkingOptions     []string `toml:"thinking_options,omitempty"`
	ParallelToolCalls   *bool    `toml:"parallel_tool_calls,omitempty"`
	SystemPromptUpdates *bool    `toml:"system_prompt_updates,omitempty"`
	Vision              *bool    `toml:"vision,omitempty"`
}

// toFile 转落盘形态（Load/Save 共用唯一映射，加字段只改这里）。
func (p ModelProfile) toFile() fileModelProfile {
	return fileModelProfile{
		ID: p.ID, Kind: string(NormalizeKind(p.Kind)), ContextTokens: p.ContextTokens, MaxOutputTokens: p.MaxOutputTokens,
		ThinkingOptions:   p.ThinkingOptions,
		ParallelToolCalls: CloneBoolPtr(p.ParallelToolCalls), SystemPromptUpdates: CloneBoolPtr(p.SystemPromptUpdates),
		Vision: CloneBoolPtr(p.Vision),
	}
}

// profileFromFile 由落盘形态还原档案（LoadConfigFileFull 用，字段归一由 Normalized 负责）。
func profileFromFile(f fileModelProfile) ModelProfile {
	return ModelProfile{
		ID: f.ID, Kind: ProviderKind(f.Kind), ContextTokens: f.ContextTokens, MaxOutputTokens: f.MaxOutputTokens,
		ThinkingOptions:   f.ThinkingOptions,
		ParallelToolCalls: CloneBoolPtr(f.ParallelToolCalls), SystemPromptUpdates: CloneBoolPtr(f.SystemPromptUpdates),
		Vision: CloneBoolPtr(f.Vision),
	}
}

type fileProvider struct {
	Kind          string             `toml:"kind,omitempty"`
	BaseURL       string             `toml:"base_url"`
	APIKey        string             `toml:"api_key,omitempty"`
	APIKeyEnv     string             `toml:"api_key_env,omitempty"`
	APIKeyFile    string             `toml:"api_key_file,omitempty"`
	ModelProfiles []fileModelProfile `toml:"model_profiles,omitempty"`
}

type fileKindDefault struct {
	Provider       string `toml:"provider,omitempty"`
	Model          string `toml:"model,omitempty"`
	ThinkingEffort string `toml:"thinking_effort,omitempty"`
}

// fileDefaults 是全局配置：provider/model 记住底栏最后一次选择（重启恢复），
// master 是主线程默认（仅影响新建 Thread），kinds 是SubThread工种默认，
// llm_judge_continue 是实验性 LLM 二判续跑开关（缺省 false=关）。
// auto_thinking_effort 是每 turn 自动判定思考强度开关（缺省 false=关）。
// retry_* 是可恢复错误重试策略（指针字段：缺省用 DefaultRetryConfig，显式 0 与缺省可区分）。
// providers 段不再有 default_model，模型只此一处落盘。
type fileDefaults struct {
	Provider           string                     `toml:"provider,omitempty"`
	Model              string                     `toml:"model,omitempty"`
	LLMJudgeContinue   bool                       `toml:"llm_judge_continue,omitempty"`
	AutoThinkingEffort bool                       `toml:"auto_thinking_effort,omitempty"`
	RetryEnabled       *bool                      `toml:"retry_enabled,omitempty"`
	RetryMaxRetries    *int                       `toml:"retry_max_retries,omitempty"`
	RetryBaseDelayMs   *int                       `toml:"retry_base_delay_ms,omitempty"`
	RetryMaxDelayMs    *int                       `toml:"retry_max_delay_ms,omitempty"`
	Master             *fileKindDefault           `toml:"master,omitempty"`
	Kinds              map[string]fileKindDefault `toml:"kinds,omitempty"`
}

// CodemodeConfig 是 [codemode] 段：mode=on|only（only 隐藏 direct 声明，强制经脚本调用），
// inlineBudget 是 <codemode> section 内联 TS 声明的估算 token 预算（默认 0）。
type CodemodeConfig struct {
	Mode         string
	InlineBudget int
}

// ValidateCodemode 校验 [codemode] 取值：空=默认 on/inlineBudget=0。
func ValidateCodemode(c CodemodeConfig) error {
	if c.Mode != "" && c.Mode != "on" && c.Mode != "only" {
		return fmt.Errorf("codemode.mode 非法 %q，应为 on|only", c.Mode)
	}
	if c.InlineBudget < 0 {
		return fmt.Errorf("codemode.inline_budget 不能为负: %d", c.InlineBudget)
	}
	return nil
}

type fileCodemode struct {
	Mode         string `toml:"mode,omitempty"`
	InlineBudget int    `toml:"inline_budget,omitempty"`
}

// ToolsConfig 是 [tools] 段：disabled 列出被配置禁用的工具名。
// 关掉即拒：下一次请求不下发、codemode 发现面不列出，既有调用在执行点明确拒绝。
type ToolsConfig struct {
	Disabled []string
}

type fileTools struct {
	Disabled []string `toml:"disabled,omitempty"`
}

// NormalizeToolsDisabled 归一 [tools].disabled（trim/去空/去重/排序）。
// 唯一归一点：config 加载/保存与 providerctl.SetToolsDisabled 共用，避免两套规则漂移。
// 未知工具名不在此校验：config 层不认识运行期注册表（分层门禁禁止 providers→tools），
// 由 engine.SetDisabledTools 结合 registry 统一 warn，未知名仍按名禁用。
func NormalizeToolsDisabled(names []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

type fileConfig struct {
	Providers map[string]fileProvider `toml:"providers"`
	Defaults  fileDefaults            `toml:"defaults"`
	Codemode  fileCodemode            `toml:"codemode,omitempty"`
	Tools     fileTools               `toml:"tools,omitempty"`
}

// ProviderRef 是 defaults.kinds.<kind> 的供应商+模型引用。
type ProviderRef struct {
	Provider       string
	Model          string
	ThinkingEffort string
}

// RetryConfig 是 [defaults] 的 provider 可恢复错误重试策略（engine 持有并执行）。
// 默认：开启、最多 20 次重试、500ms 起指数退避（单次封顶 8s）、单次等待上限 5min（超限 fail-fast）。
type RetryConfig struct {
	Enabled     bool
	MaxRetries  int
	BaseDelayMs int
	MaxDelayMs  int // 0 = 无上限
}

// DefaultRetryConfig 是未配置时的重试策略真源（与 engine.DefaultRetryPolicy 同口径）。
func DefaultRetryConfig() RetryConfig {
	return RetryConfig{Enabled: true, MaxRetries: 20, BaseDelayMs: 500, MaxDelayMs: 300000}
}

// Validate 校验重试策略取值：次数/上限非负，退避基数必须为正（否则永不停歇）。
func (c RetryConfig) Validate() error {
	if c.MaxRetries < 0 {
		return fmt.Errorf("defaults.retry_max_retries 不能为负: %d", c.MaxRetries)
	}
	if c.BaseDelayMs <= 0 {
		return fmt.Errorf("defaults.retry_base_delay_ms 必须为正: %d", c.BaseDelayMs)
	}
	if c.MaxDelayMs < 0 {
		return fmt.Errorf("defaults.retry_max_delay_ms 不能为负: %d", c.MaxDelayMs)
	}
	return nil
}

// normalized 把零值整体当缺省归一到 DefaultRetryConfig（未配置该段的 Config 构造点兼容）。
func (c RetryConfig) normalized() RetryConfig {
	if c == (RetryConfig{}) {
		return DefaultRetryConfig()
	}
	return c
}

// Config 是完整配置文件（LoadConfigFileFull / SaveConfigFile 共用）。
// DefaultProvider/DefaultModel 是底栏全局当前选择（重启恢复用）；MasterDefault 为主线程默认（仅影响新建 Thread）；
// KindDefaults 为SubThread工种默认；LLMJudgeContinue 是实验性 LLM 二判续跑开关（默认 false）；
// AutoThinkingEffort 是每 turn 自动判定思考强度开关（默认 false）；Retry 是可恢复错误重试策略。
type Config struct {
	Providers          []CustomProvider
	DefaultProvider    string
	DefaultModel       string
	MasterDefault      ProviderRef
	LLMJudgeContinue   bool
	AutoThinkingEffort bool
	Retry              RetryConfig
	KindDefaults       map[string]ProviderRef
	Codemode           CodemodeConfig
	Tools              ToolsConfig
}

// threadKindList 返回 "worker|explorer|reviewer"（错误文案用，由 domain 白名单派生）。
func threadKindList() string {
	ks := domain.AllThreadKinds()
	out := make([]string, 0, len(ks))
	for _, k := range ks {
		out = append(out, string(k))
	}
	return strings.Join(out, "|")
}

// ValidateDefaultProvider 校验全局默认供应商存在性：空=未设跳过，列表为空跳过。
func ValidateDefaultProvider(provider string, provs []CustomProvider) error {
	provider = strings.TrimSpace(provider)
	if provider == "" || len(provs) == 0 {
		return nil
	}
	if _, err := Find(provs, provider); err != nil {
		return fmt.Errorf("defaults.provider 供应商 %s 不存在%w", provider, apicontract.ErrNotFound)
	}
	return nil
}

// ValidateDefaultModel 校验全局当前模型：空=未设跳过；非空则须同时设 defaults.provider
// 且命中该供应商的模型档案（模型只此一处落盘，错配直接报错，不静默猜）。
func ValidateDefaultModel(provider, model string, provs []CustomProvider) error {
	provider, model = strings.TrimSpace(provider), strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	if provider == "" {
		return fmt.Errorf("defaults.model %q 需同时设置 defaults.provider", model)
	}
	cp, err := Find(provs, provider)
	if err != nil {
		return fmt.Errorf("defaults.provider 供应商 %s 不存在%w", provider, apicontract.ErrNotFound)
	}
	if cp.ProfileFor(model) == nil {
		return fmt.Errorf("defaults.model %q 不在供应商 %s 的模型档案中", model, provider)
	}
	return nil
}

// ValidateMasterDefault 校验 defaults.master 绑定：provider 空=未设跳过；
// 非空须存在于已加载供应商，model 非空须命中该供应商模型档案，effort 走 domain 白名单。
func ValidateMasterDefault(ref ProviderRef, provs []CustomProvider) error {
	if strings.TrimSpace(ref.Provider) == "" {
		return nil
	}
	if _, verr := domain.ValidateEffort(ref.ThinkingEffort); verr != nil {
		return fmt.Errorf("defaults.master thinking_effort：%w", verr)
	}
	cp, err := Find(provs, ref.Provider)
	if err != nil {
		return fmt.Errorf("defaults.master 供应商 %s 不存在%w", ref.Provider, apicontract.ErrNotFound)
	}
	if model := strings.TrimSpace(ref.Model); model != "" && cp.ProfileFor(model) == nil {
		return fmt.Errorf("defaults.master 模型 %q 不在供应商 %s 的模型档案中", model, ref.Provider)
	}
	return nil
}

// KindDefaultsByThreadKind 把 defaults.kinds 的字符串键映射为 domain.ThreadKind（engine 注入用唯一转换点）。
func KindDefaultsByThreadKind(kd map[string]ProviderRef) map[domain.ThreadKind]ProviderRef {
	out := make(map[domain.ThreadKind]ProviderRef, len(kd))
	for k, v := range kd {
		out[domain.ThreadKind(k)] = v
	}
	return out
}

// ValidateKindDefaults 校验 kind 默认绑定：kind 必须合法，provider 非空时
// 必须存在于已加载供应商中（供应商列表为空时跳过存在性校验，只查 kind 白名单）；
// ref.Model 非空时必须命中该供应商的模型档案，错配直接报错，不静默回落。
func ValidateKindDefaults(kd map[string]ProviderRef, provs []CustomProvider) error {
	for kind, ref := range kd {
		if !domain.ValidThreadKind(domain.ThreadKind(kind)) {
			return fmt.Errorf("defaults.kinds kind 非法 %q，应为 %s", kind, threadKindList())
		}
		if _, verr := domain.ValidateEffort(ref.ThinkingEffort); verr != nil {
			return fmt.Errorf("defaults.kinds.%s thinking_effort：%w", kind, verr)
		}
		if ref.Provider == "" {
			continue
		}
		if len(provs) == 0 {
			continue
		}
		cp, err := Find(provs, ref.Provider)
		if err != nil {
			return fmt.Errorf("defaults.kinds.%s 供应商 %s 不存在%w", kind, ref.Provider, apicontract.ErrNotFound)
		}
		if model := strings.TrimSpace(ref.Model); model != "" && cp.ProfileFor(model) == nil {
			return fmt.Errorf("defaults.kinds.%s 模型 %q 不在供应商 %s 的模型档案中", kind, model, ref.Provider)
		}
	}
	return nil
}

// DefaultConfigPath 返回 ~/.config/tree/config.toml。
func DefaultConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("取家目录失败: %w", err)
	}
	return filepath.Join(home, ".config", "tree", "config.toml"), nil
}

// hasDeprecatedDefaultModelKey 只在 TOML 键位识别废弃的 providers.*.default_model，
// 避免注释、base_url、模型 ID 或值中的同名串误报告警。
func hasDeprecatedDefaultModelKey(raw []byte) bool {
	var parsed map[string]any
	if err := toml.Unmarshal(raw, &parsed); err != nil {
		return false
	}
	return anyKeyInTree(parsed["providers"], "default_model")
}

func anyKeyInTree(v any, key string) bool {
	switch node := v.(type) {
	case map[string]any:
		if _, ok := node[key]; ok {
			return true
		}
		for _, child := range node {
			if anyKeyInTree(child, key) {
				return true
			}
		}
	case []map[string]any:
		for _, child := range node {
			if anyKeyInTree(child, key) {
				return true
			}
		}
	case []any:
		for _, child := range node {
			if anyKeyInTree(child, key) {
				return true
			}
		}
	}
	return false
}

// LoadConfigFileFull 解析 TOML 全量（含模型档案与 kind defaults）。
// providers 段的旧键 default_model/model/models/thinking_effort/model_efforts 无对应字段，
// 直接忽略（模型只由 [defaults].model 或档案首项派生），下次保存即从盘上消失。
// 无档案的旧配置由 Validate 报错提示重配。
func LoadConfigFileFull(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("读配置失败: %w", err)
	}
	if hasDeprecatedDefaultModelKey(raw) {
		slog.Warn("旧键 providers.*.default_model 已废弃忽略，模型以 [defaults].model 或档案首项为准", "path", path)
	}
	var fc fileConfig
	if err := toml.Unmarshal(raw, &fc); err != nil {
		return Config{}, fmt.Errorf("解析 TOML 失败: %w", err)
	}
	defProvider := strings.TrimSpace(fc.Defaults.Provider)
	defModel := strings.TrimSpace(fc.Defaults.Model)
	var out []CustomProvider
	for id, fp := range fc.Providers {
		var profiles []ModelProfile
		for _, fp2 := range fp.ModelProfiles {
			profiles = append(profiles, profileFromFile(fp2))
		}
		c := CustomProvider{
			ID: id, Kind: NormalizeKind(ProviderKind(fp.Kind)), BaseURL: fp.BaseURL,
			APIKey: fp.APIKey, APIKeyEnv: fp.APIKeyEnv, APIKeyFile: fp.APIKeyFile, ModelProfiles: profiles,
		}
		normalizeProviderProfiles(&c)
		// 模型派生：当前供应商用 [defaults].model，其余用档案首项（都没写进 providers 段）。
		candidates := []string{}
		if id == defProvider {
			candidates = append(candidates, defModel)
		}
		c.Model = c.PickModel(candidates...)
		if err := c.Validate(); err != nil {
			return Config{}, fmt.Errorf("供应商 %s 非法: %w", id, err)
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	kd := map[string]ProviderRef{}
	for kind, ref := range fc.Defaults.Kinds {
		nk := string(domain.NormalizeThreadKind(domain.ThreadKind(kind)))
		if nk != kind {
			// 旧盘工种改名遗留键（scout→explorer）：归一后再过白名单，避免升级后整份配置加载失败。
			if _, exists := fc.Defaults.Kinds[nk]; exists {
				slog.Warn("defaults.kinds 旧工种键与当前键并存，忽略旧键", "legacy", kind, "kind", nk, "path", path)
				continue
			}
			slog.Warn("defaults.kinds 旧工种键已迁移为当前工种", "legacy", kind, "kind", nk, "path", path)
		}
		kd[nk] = ProviderRef{Provider: ref.Provider, Model: ref.Model, ThinkingEffort: NormalizeEffort(ref.ThinkingEffort)}
	}
	if err := ValidateKindDefaults(kd, out); err != nil {
		return Config{}, err
	}
	if err := ValidateDefaultProvider(defProvider, out); err != nil {
		return Config{}, err
	}
	if defModel != "" {
		if err := ValidateDefaultModel(defProvider, defModel, out); err != nil {
			slog.Warn("defaults.model 不在供应商模型档案中已忽略，回落档案首项", "model", defModel, "provider", defProvider, "path", path)
			defModel = ""
		}
	}
	var master ProviderRef
	if fc.Defaults.Master != nil {
		m := fc.Defaults.Master
		master = ProviderRef{Provider: strings.TrimSpace(m.Provider), Model: strings.TrimSpace(m.Model), ThinkingEffort: NormalizeEffort(m.ThinkingEffort)}
	}
	if err := ValidateMasterDefault(master, out); err != nil {
		return Config{}, err
	}
	// 迁移播种：老配置未设 [defaults.master] 时归一到 [defaults].provider/model，
	// model 空取该供应商派生 Model（[defaults].model 或档案首项），不改文件也能新建可跑 Thread。
	if master.Provider == "" && defProvider != "" {
		if cp, err := Find(out, defProvider); err == nil {
			master = ProviderRef{Provider: defProvider, Model: cp.Model}
		}
	}
	cm := CodemodeConfig{Mode: fc.Codemode.Mode, InlineBudget: fc.Codemode.InlineBudget}
	if err := ValidateCodemode(cm); err != nil {
		return Config{}, err
	}
	toolsCfg := ToolsConfig{Disabled: NormalizeToolsDisabled(fc.Tools.Disabled)}
	// retry_* 缺省用 DefaultRetryConfig；显式 0（如 retry_max_retries=0 关重试）原样保留。
	retry := DefaultRetryConfig()
	if fc.Defaults.RetryEnabled != nil {
		retry.Enabled = *fc.Defaults.RetryEnabled
	}
	if fc.Defaults.RetryMaxRetries != nil {
		retry.MaxRetries = *fc.Defaults.RetryMaxRetries
	}
	if fc.Defaults.RetryBaseDelayMs != nil {
		retry.BaseDelayMs = *fc.Defaults.RetryBaseDelayMs
	}
	if fc.Defaults.RetryMaxDelayMs != nil {
		retry.MaxDelayMs = *fc.Defaults.RetryMaxDelayMs
	}
	if err := retry.Validate(); err != nil {
		return Config{}, err
	}
	return Config{
		Providers: out, DefaultProvider: defProvider,
		DefaultModel: defModel, MasterDefault: master, KindDefaults: kd,
		LLMJudgeContinue:   fc.Defaults.LLMJudgeContinue,
		AutoThinkingEffort: fc.Defaults.AutoThinkingEffort,
		Retry:              retry,
		Codemode:           cm,
		Tools:              toolsCfg,
	}, nil
}

// LoadToolsConfig 单独读 [tools] 段：供整文件写回（如设置页保存供应商）时保留
// 用户手写的禁用名单；文件缺失/解析失败回零值，不阻断保存。
func LoadToolsConfig(path string) ToolsConfig {
	if path == "" {
		return ToolsConfig{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ToolsConfig{}
	}
	var fc struct {
		Tools fileTools `toml:"tools,omitempty"`
	}
	if err := toml.Unmarshal(raw, &fc); err != nil {
		return ToolsConfig{}
	}
	return ToolsConfig{Disabled: NormalizeToolsDisabled(fc.Tools.Disabled)}
}

// SaveConfigFile 用 go-toml Marshal 整文件写回（可接受丢失注释），0600 原子写：
// 同目录临时文件 + rename，目录不存在则 MkdirAll 0700。保存前逐个 Validate 并校验 KindDefaults。
// 供应商按 ID 排序写出，保证稳定输出。
func SaveConfigFile(path string, cfg Config) error {
	provs := append([]CustomProvider(nil), cfg.Providers...)
	for i := range provs {
		normalizeProviderProfiles(&provs[i])
		if err := provs[i].Validate(); err != nil {
			return fmt.Errorf("供应商 %s 非法: %w", provs[i].ID, err)
		}
	}
	sort.Slice(provs, func(i, j int) bool { return provs[i].ID < provs[j].ID })
	for i := 1; i < len(provs); i++ {
		if provs[i].ID == provs[i-1].ID {
			return fmt.Errorf("供应商 %s 重复%w", provs[i].ID, apicontract.ErrConflict)
		}
	}
	if err := ValidateKindDefaults(cfg.KindDefaults, provs); err != nil {
		return err
	}
	if err := ValidateDefaultProvider(cfg.DefaultProvider, provs); err != nil {
		return err
	}
	if err := ValidateDefaultModel(cfg.DefaultProvider, cfg.DefaultModel, provs); err != nil {
		return err
	}
	if err := ValidateMasterDefault(cfg.MasterDefault, provs); err != nil {
		return err
	}
	if err := ValidateCodemode(cfg.Codemode); err != nil {
		return err
	}
	retry := cfg.Retry.normalized()
	if err := retry.Validate(); err != nil {
		return err
	}
	fc := fileConfig{
		Providers: map[string]fileProvider{},
		Defaults: fileDefaults{
			Provider: cfg.DefaultProvider, Model: cfg.DefaultModel,
			LLMJudgeContinue:   cfg.LLMJudgeContinue,
			AutoThinkingEffort: cfg.AutoThinkingEffort,
			RetryEnabled:       &retry.Enabled,
			RetryMaxRetries:    &retry.MaxRetries,
			RetryBaseDelayMs:   &retry.BaseDelayMs,
			RetryMaxDelayMs:    &retry.MaxDelayMs,
		},
		Codemode: fileCodemode{Mode: cfg.Codemode.Mode, InlineBudget: cfg.Codemode.InlineBudget},
		Tools:    fileTools{Disabled: NormalizeToolsDisabled(cfg.Tools.Disabled)},
	}
	if cfg.MasterDefault.Provider != "" {
		fc.Defaults.Master = &fileKindDefault{
			Provider: cfg.MasterDefault.Provider, Model: cfg.MasterDefault.Model,
			ThinkingEffort: NormalizeEffort(cfg.MasterDefault.ThinkingEffort),
		}
	}
	for _, c := range provs {
		var fps []fileModelProfile
		for _, p := range c.ModelProfiles {
			fps = append(fps, p.toFile())
		}
		fc.Providers[c.ID] = fileProvider{
			Kind: string(NormalizeKind(c.Kind)), BaseURL: c.BaseURL,
			APIKey: c.APIKey, APIKeyEnv: c.APIKeyEnv, APIKeyFile: c.APIKeyFile,
			ModelProfiles: fps,
		}
	}
	if len(cfg.KindDefaults) > 0 {
		fc.Defaults.Kinds = map[string]fileKindDefault{}
		for kind, ref := range cfg.KindDefaults {
			fc.Defaults.Kinds[kind] = fileKindDefault{Provider: ref.Provider, Model: ref.Model, ThinkingEffort: NormalizeEffort(ref.ThinkingEffort)}
		}
	}
	raw, err := toml.Marshal(fc)
	if err != nil {
		return fmt.Errorf("编码 TOML 失败: %w", err)
	}
	if err := filewrite.WriteAtomic(path, raw, 0o700); err != nil {
		return fmt.Errorf("落盘配置失败: %w", err)
	}
	return nil
}

// Find 按 ID 取供应商。
func Find(all []CustomProvider, id string) (CustomProvider, error) {
	for _, c := range all {
		if c.ID == id {
			return c, nil
		}
	}
	return CustomProvider{}, fmt.Errorf("供应商 %s 不存在%w", id, apicontract.ErrNotFound)
}
