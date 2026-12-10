// Package mcp 实现远程 MCP 客户端：仅 Streamable HTTP 传输，配置独立落
// ~/.config/tree/mcp.toml，协议层一律走官方 SDK，不自研 JSON-RPC/SSE。
//
// 配置形态：
//
//	[mcp_servers.exa]
//	url = "https://mcp.exa.ai/mcp"   # 内置预设，keyless 免费层
//	enabled = true
//
//	[mcp_servers.<id>]               # 可选 url/enabled/headers
//	url = "https://..."
//	enabled = true
//	headers = { "x-api-key" = "..." }
package mcp

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// builtinExaID 与 builtinExaURL 是内置 Exa 预设的固定标识与端点。
const (
	builtinExaID  = "exa"
	builtinExaURL = "https://mcp.exa.ai/mcp"
)

// serverIDRe 限定服务器 ID 字符集（同时保证注册工具名 mcp_<id>_<tool> 可预测）。
var serverIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// exaSectionText 是新建文件时手写的预设段（带注释），追加时复用同一文本。
const exaSectionText = `# MCP 服务器配置：每服务器一段 [mcp_servers.<id>]，url 须为 http/https，
# enabled 缺省视为 true，headers 为可选的自定义请求头（值经 0600 文件落盘，永不打印）。
# Exa 为内置预设（keyless 免费层，下发 web_search_exa/web_fetch_exa）；
# 已存在的 exa 段启动时永不覆盖，可改 url 或设 enabled = false 禁用。

[mcp_servers.exa]
url = "https://mcp.exa.ai/mcp"
enabled = true
`

// exaAppendText 是文件已存在但缺 exa 段时的追加文本。
const exaAppendText = `
# 内置 Exa 预设（keyless）：已存在 [mcp_servers.exa] 时本段不会出现。
[mcp_servers.exa]
url = "https://mcp.exa.ai/mcp"
enabled = true
`

// ServerConfig 是单个 MCP 服务器的解析结果（ID 为表段名）。
type ServerConfig struct {
	ID      string
	URL     string
	Enabled bool
	Headers map[string]string
}

// fileServer 是 mcp.toml 中 [mcp_servers.<id>] 段的落盘形态。
// Enabled 用指针区分「未写」与「写了 false」：未写缺省启用。
type fileServer struct {
	URL     string            `toml:"url"`
	Enabled *bool             `toml:"enabled,omitempty"`
	Headers map[string]string `toml:"headers,omitempty"`
}

type fileConfig struct {
	MCPServers map[string]fileServer `toml:"mcp_servers"`
}

// DefaultMCPConfigPath 返回 ~/.config/tree/mcp.toml。
func DefaultMCPConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("取家目录失败: %w", err)
	}
	return filepath.Join(home, ".config", "tree", "mcp.toml"), nil
}

// LoadMCPConfig 解析 mcp.toml，返回按 ID 排序的服务器列表。
// 整文件解析失败返回 error；单服务器 ID/URL 非法只 warn 跳过，不拖垮其他。
func LoadMCPConfig(path string) ([]ServerConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读 MCP 配置失败: %w", err)
	}
	var fc fileConfig
	if err := toml.Unmarshal(raw, &fc); err != nil {
		return nil, fmt.Errorf("解析 MCP 配置失败: %w", err)
	}
	out := make([]ServerConfig, 0, len(fc.MCPServers))
	for id, fs := range fc.MCPServers {
		if !serverIDRe.MatchString(id) {
			slog.Warn("MCP 服务器 ID 非法跳过", "id", id)
			continue
		}
		u, perr := url.Parse(strings.TrimSpace(fs.URL))
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			slog.Warn("MCP 服务器 URL 非法跳过", "id", id)
			continue
		}
		enabled := true
		if fs.Enabled != nil {
			enabled = *fs.Enabled
		}
		headers := make(map[string]string, len(fs.Headers))
		for k, v := range fs.Headers {
			headers[k] = v
		}
		out = append(out, ServerConfig{ID: id, URL: strings.TrimSpace(fs.URL), Enabled: enabled, Headers: headers})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// EnsureBuiltinExa 幂等地确保 [mcp_servers.exa] 段存在：
//   - 文件不存在：建目录（0700）并以手写带注释文本新建（0600）；
//   - 文件存在但缺 exa 段：追加该段（保证换行分隔），保留原文件其余内容；
//   - 已有 exa 段（哪怕 enabled=false 或改过 URL）：一律不覆盖，直接返回。
//
// 解析失败只报错返回，绝不覆盖原文件。
func EnsureBuiltinExa(path string) error {
	dir := filepath.Dir(path)
	if _, err := os.Stat(path); err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("读 MCP 配置失败: %w", err)
		}
		if dir != "" && dir != "." {
			if merr := os.MkdirAll(dir, 0o700); merr != nil {
				return fmt.Errorf("建配置目录失败: %w", merr)
			}
		}
		if werr := os.WriteFile(path, []byte(exaSectionText), 0o600); werr != nil {
			return fmt.Errorf("写 MCP 配置失败: %w", werr)
		}
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读 MCP 配置失败: %w", err)
	}
	var fc fileConfig
	if err := toml.Unmarshal(raw, &fc); err != nil {
		return fmt.Errorf("解析 MCP 配置失败: %w", err)
	}
	if _, ok := fc.MCPServers[builtinExaID]; ok {
		return nil
	}
	f, ferr := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if ferr != nil {
		return fmt.Errorf("追加 MCP 配置失败: %w", ferr)
	}
	defer f.Close()
	if cerr := f.Chmod(0o600); cerr != nil {
		return fmt.Errorf("改 MCP 配置权限失败: %w", cerr)
	}
	text := exaAppendText
	if len(raw) == 0 {
		text = strings.TrimPrefix(exaAppendText, "\n")
	} else if raw[len(raw)-1] != '\n' {
		text = "\n" + text
	}
	if _, werr := f.WriteString(text); werr != nil {
		return fmt.Errorf("追加 MCP 配置失败: %w", werr)
	}
	return nil
}

// LoadOrEnsure 先幂等写入内置 Exa 预设，再整文件解析。
func LoadOrEnsure(path string) ([]ServerConfig, error) {
	if err := EnsureBuiltinExa(path); err != nil {
		return nil, err
	}
	return LoadMCPConfig(path)
}
