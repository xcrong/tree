package transport

import (
	"net/http"

	"github.com/xcrong/tree/internal/mcp"
)

// MCPStore 是 MCP 服务器状态只读能力：main 侧的 *mcp.Manager 直接实现
// （仿 ProviderStore + SetProviders 模式，只读一期不暴露写口）。
type MCPStore interface {
	ListServerStatuses() []mcp.ServerStatus
}

// SetMCP 接上 MCP 状态（main 组装时调一次，nil=未启用，列表端点回空列表）。
func (s *Server) SetMCP(m MCPStore) { s.mcpStore = m }

// listMCPServers 返回 {"servers":[...]}：未设置 manager 时空列表（不 404），
// 前端据此渲染「暂无服务器」；已设置时透出 id/url/enabled/connected/error/tools。
func (s *Server) listMCPServers(w http.ResponseWriter, _ *http.Request) {
	servers := []mcp.ServerStatus{}
	if s.mcpStore != nil {
		if got := s.mcpStore.ListServerStatuses(); got != nil {
			servers = got
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}
