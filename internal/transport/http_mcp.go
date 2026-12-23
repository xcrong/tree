package transport

import (
	"net/http"

	"github.com/xcrong/tree/internal/mcp"
)

// MCPToolDTO 是 GET /api/mcp/servers 中单个远程工具的回包。
type MCPToolDTO struct {
	RegisteredName string `json:"registeredName"`
	RemoteName     string `json:"remoteName"`
	Description    string `json:"description,omitempty"`
	ReadOnly       bool   `json:"readOnly"`
}

// MCPServerDTO 是 GET /api/mcp/servers 中单个服务器的回包（HTTP 契约真源在 transport 侧）。
type MCPServerDTO struct {
	ID        string       `json:"id"`
	URL       string       `json:"url"`
	Enabled   bool         `json:"enabled"`
	Connected bool         `json:"connected"`
	Error     string       `json:"error,omitempty"`
	Tools     []MCPToolDTO `json:"tools"`
}

// MCPStore 是 MCP 状态读取函数：main 组装时传 mcpMgr.ListServerStatuses，
// nil=未启用，列表端点回空列表。用函数注入替代单实现接口（测试桩同样传函数）。
type MCPStore func() []mcp.ServerStatus

// SetMCP 接上 MCP 状态（main 组装时调一次，nil=未启用）。
func (s *Server) SetMCP(m MCPStore) { s.mcpStore = m }

// listMCPServers 返回 {"servers":[...]}：未设置 mcpStore 时空列表（不 404），
// 前端据此渲染「暂无服务器」；已设置时逐字段拷成 MCPServerDTO 后下发。
func (s *Server) listMCPServers(w http.ResponseWriter, _ *http.Request) {
	servers := []MCPServerDTO{}
	if s.mcpStore != nil {
		if got := s.mcpStore(); got != nil {
			servers = toMCPServerDTOs(got)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

// toMCPServerDTOs 把下层状态快照按值拷成 HTTP DTO：保留 Tools 的 nil/空切片区分，
// 避免 mcp 内部结构或 tag 变动静默改写 JSON 契约。
func toMCPServerDTOs(in []mcp.ServerStatus) []MCPServerDTO {
	out := make([]MCPServerDTO, 0, len(in))
	for _, s := range in {
		dto := MCPServerDTO{
			ID: s.ID, URL: s.URL, Enabled: s.Enabled, Connected: s.Connected, Error: s.Error,
		}
		if s.Tools != nil {
			dto.Tools = make([]MCPToolDTO, 0, len(s.Tools))
			for _, t := range s.Tools {
				dto.Tools = append(dto.Tools, MCPToolDTO{
					RegisteredName: t.RegisteredName, RemoteName: t.RemoteName,
					Description: t.Description, ReadOnly: t.ReadOnly,
				})
			}
		}
		out = append(out, dto)
	}
	return out
}
