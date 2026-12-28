package transport

import (
	"fmt"
	"net/http"

	"github.com/xcrong/tree/internal/apicontract"
)

// getTools 读工具开关状态：GET /api/config/tools -> apicontract.ToolsState。
// 未接 SetToolsStore 时 501（main 必须组装）；Tools/Disabled 恒为数组，含未注册禁用名。
func (s *Server) getTools(w http.ResponseWriter, r *http.Request) {
	if !s.requireTools(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, s.tools.ToolsState())
}

// setTools 写 [tools].disabled 并热生效：PUT /api/config/tools {"disabled":["..."]} -> 最新 ToolsState。
// 严格拒未知字段；disabled 必填（空数组=全部放行），归一由实现层单点处理。
func (s *Server) setTools(w http.ResponseWriter, r *http.Request) {
	if !s.requireTools(w, r) {
		return
	}
	var req struct {
		Disabled *[]string `json:"disabled"`
	}
	if !decodeStrictBody(w, r, &req) {
		return
	}
	if req.Disabled == nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("disabled 字段必填"))
		return
	}
	out, err := s.tools.SetToolsDisabled(*req.Disabled)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	if out.Tools == nil {
		out.Tools = []apicontract.ToolInfo{}
	}
	if out.Disabled == nil {
		out.Disabled = []string{}
	}
	writeJSON(w, http.StatusOK, out)
}
