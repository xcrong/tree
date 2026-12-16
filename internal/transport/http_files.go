package transport

import (
	"fmt"
	"net/http"
	"strconv"
)

// workspaceFileLister 是 @ 文件补全要的能力。走可选接口而非加进 ThreadStore：
// 这条只读补全口与 Thread 生命周期的其余能力无关，engine.Engine 直接满足它，
// 未实现的测试桩回 501 而不是编译失败。
type workspaceFileLister interface {
	ListWorkspaceFiles(threadID, query string, limit int) ([]string, error)
}

// listWorkspaceFiles 列该 Thread 工作区内的文件相对路径：GET /api/threads/{id}/files?q=&limit=
// 供 @ 补全（只读，不读文件内容）；不存在 404，无工作区回空列表（200）。
func (s *Server) listWorkspaceFiles(w http.ResponseWriter, r *http.Request) {
	lister, ok := s.eng.(workspaceFileLister)
	if !ok {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("/api/threads/{id}/files 未启用"))
		return
	}
	q := r.URL.Query().Get("q")
	// limit 非法/缺省交 0 给 Engine 走默认值（50），上限 200 由 Engine 钳。
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	files, err := lister.ListWorkspaceFiles(r.PathValue("id"), q, limit)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	out := make([]map[string]string, 0, len(files))
	for _, p := range files {
		out = append(out, map[string]string{"path": p})
	}
	writeJSON(w, http.StatusOK, out)
}
