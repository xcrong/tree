package serve

import "github.com/xcrong/tree/internal/mcp"

// MCP 厂商预置种子（启动层持有，internal/mcp 只做通用读写）：
// 默认写出 Exa 预设段，已存在的用户段启动时永不覆盖（可改 url 或 enabled=false 禁用）。
const exaMCPServerID = "exa"

// exaMCPSectionText 是新建 mcp.toml 时的预设全文（带注释）。
const exaMCPSectionText = `# MCP 服务器配置：每服务器一段 [mcp_servers.<id>]，url 须为 http/https，
# enabled 缺省视为 true，headers 为可选的自定义请求头（值经 0600 文件落盘，永不打印）。
# Exa 为内置预设（keyless 免费层，下发 web_search_exa/web_fetch_exa）；
# 已存在的 exa 段启动时永不覆盖，可改 url 或设 enabled = false 禁用。

[mcp_servers.exa]
url = "https://mcp.exa.ai/mcp"
enabled = true
`

// exaMCPAppendText 是配置文件已存在但缺 exa 段时的追加文本。
const exaMCPAppendText = `
# 内置 Exa 预设（keyless）：已存在 [mcp_servers.exa] 时本段不会出现。
[mcp_servers.exa]
url = "https://mcp.exa.ai/mcp"
enabled = true
`

// exaMCPReadOnlyTools 是 Exa 服务端无 Annotations 时按只读兜底的工具名。
var exaMCPReadOnlyTools = []string{
	"web_search_exa",
	"web_fetch_exa",
	"web_search_advanced_exa",
}

// ensureBuiltinExaMCP 幂等写入内置 Exa 预设后整文件解析（旧 LoadOrEnsure 的启动层等价物）。
func ensureBuiltinExaMCP(path string) ([]mcp.ServerConfig, error) {
	if err := mcp.EnsureSection(path, exaMCPServerID, exaMCPSectionText, exaMCPAppendText); err != nil {
		return nil, err
	}
	return mcp.LoadMCPConfig(path)
}
