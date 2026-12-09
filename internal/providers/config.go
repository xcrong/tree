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
	APIKey     string
	APIKeyEnv  string
	APIKeyFile string
}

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
	if strings.TrimSpace(c.Model) == "" {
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
	switch c.Kind {
	case KindChat:
		return NewChatProvider(base, c.Model, key, client), nil
	case KindResponses:
		return NewResponsesProvider(base, c.Model, key, client), nil
	case KindAnthropic:
		return NewAnthropicProvider(base, c.Model, key, client), nil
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
	Kind       string `toml:"kind"`
	BaseURL    string `toml:"base_url"`
	Model      string `toml:"model"`
	APIKey     string `toml:"api_key"`
	APIKeyEnv  string `toml:"api_key_env"`
	APIKeyFile string `toml:"api_key_file"`
}

type fileDefaults struct {
	Provider string `toml:"provider"`
}

type fileConfig struct {
	Providers map[string]fileProvider `toml:"providers"`
	Defaults  fileDefaults            `toml:"defaults"`
}

// DefaultConfigPath 返回 ~/.config/tree/config.toml。
func DefaultConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("取家目录失败: %w", err)
	}
	return filepath.Join(home, ".config", "tree", "config.toml"), nil
}

// LoadConfigFile 解析 TOML，返回全部供应商 + 默认供应商 ID。
func LoadConfigFile(path string) ([]CustomProvider, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("读配置失败: %w", err)
	}
	var fc fileConfig
	if err := toml.Unmarshal(raw, &fc); err != nil {
		return nil, "", fmt.Errorf("解析 TOML 失败: %w", err)
	}
	var out []CustomProvider
	for id, fp := range fc.Providers {
		c := CustomProvider{
			ID: id, Kind: ProviderKind(fp.Kind), BaseURL: fp.BaseURL, Model: fp.Model,
			APIKey: fp.APIKey, APIKeyEnv: fp.APIKeyEnv, APIKeyFile: fp.APIKeyFile,
		}
		if err := c.Validate(); err != nil {
			return nil, "", fmt.Errorf("供应商 %s 非法: %w", id, err)
		}
		out = append(out, c)
	}
	// 按 ID 排序返回：map 迭代随机，调用方（ProviderIDs/选择器/单测）依赖稳定顺序。
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, fc.Defaults.Provider, nil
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
