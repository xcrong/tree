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
)

// ProviderKind 是自定义供应商协议种类。
type ProviderKind string

const (
	KindChat      ProviderKind = "chat"
	KindResponses ProviderKind = "responses"
	KindAnthropic ProviderKind = "anthropic"
)

// CustomProvider 是用户自定义供应商配置。
// Key 三选一，优先级：api_key（明文） > api_key_file > api_key_env。
// 明文直写允许（抄 OpenCode），但 Build 时 warn，且 Redacted/日志永不吐明文。
type CustomProvider struct {
	ID         string
	Kind       ProviderKind
	BaseURL    string
	Model      string
	Models     []string
	APIKey     string
	APIKeyEnv  string
	APIKeyFile string
}

// EffectiveModels 返回去重合并后的可用模型列表：Model 非空时保留第一位，
// 再按顺序追加 Models 中未出现过的非空项。
func (c CustomProvider) EffectiveModels() []string {
	seen := map[string]bool{}
	var out []string
	add := func(m string) {
		if strings.TrimSpace(m) == "" || seen[m] {
			return
		}
		seen[m] = true
		out = append(out, m)
	}
	add(c.Model)
	for _, m := range c.Models {
		add(m)
	}
	return out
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
	switch c.Kind {
	case KindChat, KindResponses, KindAnthropic:
	default:
		return fmt.Errorf("未知供应商种类 %q，应为 chat|responses|anthropic", c.Kind)
	}
	if strings.TrimSpace(c.BaseURL) == "" {
		return fmt.Errorf("供应商 %s BaseURL 为空", c.ID)
	}
	if len(c.EffectiveModels()) == 0 {
		return fmt.Errorf("供应商 %s Model 为空", c.ID)
	}
	if c.APIKey == "" && c.APIKeyFile == "" && c.APIKeyEnv == "" {
		return fmt.Errorf("供应商 %s 未配置 Key（三选一：api_key|api_key_file|api_key_env）", c.ID)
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

// Build 按 Kind 构造真 Provider（net/http+SSE，无 Fake）。
// 明文 api_key 命中时打一条启动 warn。
func (c CustomProvider) Build(client *http.Client) (Provider, error) {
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
	model := c.Model
	if model == "" {
		if eff := c.EffectiveModels(); len(eff) > 0 {
			model = eff[0]
		}
	}
	switch c.Kind {
	case KindChat:
		return NewChatProvider(base, model, key, client), nil
	case KindResponses:
		return NewResponsesProvider(base, model, key, client), nil
	case KindAnthropic:
		return NewAnthropicProvider(base, model, key, client), nil
	}
	return nil, fmt.Errorf("未知供应商种类 %q", c.Kind)
}

// ---- ~/.config/tree/config.toml ----
//
//	[providers.magpie]
//	kind = "responses"
//	base_url = "http://127.0.0.1:3425"
//	model = "group/great"
//	api_key = "..." | api_key_env = "..." | api_key_file = "..."
//
//	[defaults]
//	provider = "magpie"

type fileProvider struct {
	Kind       string   `toml:"kind"`
	BaseURL    string   `toml:"base_url"`
	Model      string   `toml:"model"`
	Models     []string `toml:"models,omitempty"`
	APIKey     string   `toml:"api_key,omitempty"`
	APIKeyEnv  string   `toml:"api_key_env,omitempty"`
	APIKeyFile string   `toml:"api_key_file,omitempty"`
}

type fileKindDefault struct {
	Provider string `toml:"provider,omitempty"`
	Model    string `toml:"model,omitempty"`
}

type fileDefaults struct {
	Provider string                     `toml:"provider"`
	Model    string                     `toml:"model,omitempty"`
	MaxIters int                        `toml:"max_iters,omitempty"`
	Kinds    map[string]fileKindDefault `toml:"kinds,omitempty"`
}

type fileConfig struct {
	Providers map[string]fileProvider `toml:"providers"`
	Defaults  fileDefaults            `toml:"defaults"`
}

// ProviderRef 是 defaults.kinds.<kind> 的供应商+模型引用。
type ProviderRef struct {
	Provider string
	Model    string
}

// Config 是完整配置文件（LoadConfigFileFull / SaveConfigFile 共用）。
// MaxIters 仅用于往返保留既有 [defaults] max_iters，不在核心契约内但避免写回丢失。
// DefaultProvider/DefaultModel 为子会话回落用（主会话只走底栏显式>快照，不看全局）；
// KindDefaults 为子会话工种默认（worker/scout/reviewer），主会话忽略。
type Config struct {
	Providers       []CustomProvider
	DefaultProvider string
	DefaultModel    string
	KindDefaults    map[string]ProviderRef
	MaxIters        int
}

var validKinds = map[string]bool{"worker": true, "scout": true, "reviewer": true}

// ValidateDefaultProvider 校验全局默认供应商存在性：空=未设跳过，列表为空跳过。
func ValidateDefaultProvider(provider string, provs []CustomProvider) error {
	provider = strings.TrimSpace(provider)
	if provider == "" || len(provs) == 0 {
		return nil
	}
	if _, err := Find(provs, provider); err != nil {
		return fmt.Errorf("defaults.provider 供应商 %s 不存在", provider)
	}
	return nil
}

// ValidateKindDefaults 校验 kind 默认绑定：kind 必须合法，provider 非空时
// 必须存在于已加载供应商中（供应商列表为空时跳过存在性校验，只查 kind 白名单）。
func ValidateKindDefaults(kd map[string]ProviderRef, provs []CustomProvider) error {
	for kind, ref := range kd {
		if !validKinds[kind] {
			return fmt.Errorf("defaults.kinds kind 非法 %q，应为 worker|scout|reviewer", kind)
		}
		if ref.Provider == "" {
			continue
		}
		if len(provs) == 0 {
			continue
		}
		if _, err := Find(provs, ref.Provider); err != nil {
			return fmt.Errorf("defaults.kinds.%s 供应商 %s 不存在", kind, ref.Provider)
		}
	}
	return nil
}

func normalizeProviderModel(c *CustomProvider) {
	if strings.TrimSpace(c.Model) == "" {
		for _, m := range c.Models {
			if strings.TrimSpace(m) != "" {
				c.Model = m
				break
			}
		}
	}
}

// DefaultConfigPath 返回 ~/.config/tree/config.toml。
func DefaultConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("取家目录失败: %w", err)
	}
	return filepath.Join(home, ".config", "tree", "config.toml"), nil
}

// LoadConfigFileFull 解析 TOML 全量（含 models 与 kind defaults）。
func LoadConfigFileFull(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("读配置失败: %w", err)
	}
	var fc fileConfig
	if err := toml.Unmarshal(raw, &fc); err != nil {
		return Config{}, fmt.Errorf("解析 TOML 失败: %w", err)
	}
	var out []CustomProvider
	for id, fp := range fc.Providers {
		c := CustomProvider{
			ID: id, Kind: ProviderKind(fp.Kind), BaseURL: fp.BaseURL, Model: fp.Model, Models: fp.Models,
			APIKey: fp.APIKey, APIKeyEnv: fp.APIKeyEnv, APIKeyFile: fp.APIKeyFile,
		}
		normalizeProviderModel(&c)
		if err := c.Validate(); err != nil {
			return Config{}, fmt.Errorf("供应商 %s 非法: %w", id, err)
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	kd := map[string]ProviderRef{}
	for kind, ref := range fc.Defaults.Kinds {
		kd[kind] = ProviderRef{Provider: ref.Provider, Model: ref.Model}
	}
	if err := ValidateKindDefaults(kd, out); err != nil {
		return Config{}, err
	}
	if err := ValidateDefaultProvider(fc.Defaults.Provider, out); err != nil {
		return Config{}, err
	}
	return Config{
		Providers: out, DefaultProvider: fc.Defaults.Provider,
		DefaultModel: fc.Defaults.Model, KindDefaults: kd, MaxIters: fc.Defaults.MaxIters,
	}, nil
}

// LoadConfigFile 解析 TOML，返回全部供应商 + 默认供应商 ID（转调 Full，旧签名不变）。
func LoadConfigFile(path string) ([]CustomProvider, string, error) {
	cfg, err := LoadConfigFileFull(path)
	if err != nil {
		return nil, "", err
	}
	return cfg.Providers, cfg.DefaultProvider, nil
}

// SaveConfigFile 用 go-toml Marshal 整文件写回（可接受丢失注释），0600 原子写：
// 同目录临时文件 + rename，目录不存在则 MkdirAll 0700。保存前逐个 Validate 并校验 KindDefaults。
// 供应商按 ID 排序写出，保证稳定输出。
func SaveConfigFile(path string, cfg Config) error {
	provs := append([]CustomProvider(nil), cfg.Providers...)
	for i := range provs {
		normalizeProviderModel(&provs[i])
		if err := provs[i].Validate(); err != nil {
			return fmt.Errorf("供应商 %s 非法: %w", provs[i].ID, err)
		}
	}
	sort.Slice(provs, func(i, j int) bool { return provs[i].ID < provs[j].ID })
	for i := 1; i < len(provs); i++ {
		if provs[i].ID == provs[i-1].ID {
			return fmt.Errorf("供应商 %s 重复", provs[i].ID)
		}
	}
	if err := ValidateKindDefaults(cfg.KindDefaults, provs); err != nil {
		return err
	}
	if err := ValidateDefaultProvider(cfg.DefaultProvider, provs); err != nil {
		return err
	}
	fc := fileConfig{
		Providers: map[string]fileProvider{},
		Defaults: fileDefaults{
			Provider: cfg.DefaultProvider, Model: cfg.DefaultModel, MaxIters: cfg.MaxIters,
		},
	}
	for _, c := range provs {
		fc.Providers[c.ID] = fileProvider{
			Kind: string(c.Kind), BaseURL: c.BaseURL, Model: c.Model, Models: c.Models,
			APIKey: c.APIKey, APIKeyEnv: c.APIKeyEnv, APIKeyFile: c.APIKeyFile,
		}
	}
	if len(cfg.KindDefaults) > 0 {
		fc.Defaults.Kinds = map[string]fileKindDefault{}
		for kind, ref := range cfg.KindDefaults {
			fc.Defaults.Kinds[kind] = fileKindDefault{Provider: ref.Provider, Model: ref.Model}
		}
	}
	raw, err := toml.Marshal(fc)
	if err != nil {
		return fmt.Errorf("编码 TOML 失败: %w", err)
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("建配置目录失败: %w", err)
		}
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("建临时配置失败: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("写临时配置失败: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("改配置权限失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("同步临时配置失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("关临时配置失败: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return fmt.Errorf("落盘配置失败: %w", err)
	}
	return nil
}

// LoadDefaultProviders 读默认路径；文件不存在则返回空（不报错）。
func LoadDefaultProviders() ([]CustomProvider, string, error) {
	p, err := DefaultConfigPath()
	if err != nil {
		return nil, "", err
	}
	if _, serr := os.Stat(p); os.IsNotExist(serr) {
		return nil, "", nil
	}
	return LoadConfigFile(p)
}

// Find 按 ID 取供应商。
func Find(all []CustomProvider, id string) (CustomProvider, error) {
	for _, c := range all {
		if c.ID == id {
			return c, nil
		}
	}
	return CustomProvider{}, fmt.Errorf("供应商 %s 不存在", id)
}
