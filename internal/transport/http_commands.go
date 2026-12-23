package transport

import (
	"net/http"
)

// listCommands 列该 Thread 的可用斜杠命令：GET /api/threads/{id}/commands。
// 供输入框 / 补全（只读，不触发展开）；不存在 404，未知命令的展开错误仍走 prompt 400。
func (s *Server) listCommands(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cmds, err := s.eng.ListCommands(id)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	out := make([]map[string]string, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, map[string]string{"name": c.Name, "description": c.Description})
	}
	writeJSON(w, http.StatusOK, out)
}

// compactRequest 是 POST /api/threads/{id}/compact 的可选请求体：{"mode":"local|snapshot|soft"}。
// 空 body / {} 等价默认 local（由 Engine 规范化）。
type compactRequest struct {
	Mode string `json:"mode,omitempty"`
}

// compactThread 手动压缩：默认无 LLM 本地归档，soft 才走 LLM 摘要。
// 成功回 {mode, before, after}；失败统一走 statusFor 映射中文错。
func (s *Server) compactThread(w http.ResponseWriter, r *http.Request) {
	var req compactRequest
	if !decodeOptionalBody(w, r, &req) {
		return
	}
	mode, before, after, err := s.eng.CompactManual(r.PathValue("id"), req.Mode)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"mode": mode, "before": before, "after": after})
}
