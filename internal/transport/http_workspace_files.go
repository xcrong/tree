package transport

import (
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/xcrong/tree/internal/apicontract"
)

// workspaceFS 是页面内只读文件浏览要的能力（engine.Engine 直接满足；
// 走可选接口，未实现的测试桩回 501 而非编译失败）。
type workspaceFS interface {
	ListWorkspaceDir(threadID, relPath string, hidden bool, limit int) (apicontract.WorkspaceDir, error)
	ReadWorkspaceFile(threadID, relPath string) (apicontract.WorkspaceFile, error)
	ResolveWorkspaceFile(threadID, relPath string) (string, error)
	StatWorkspacePath(threadID, relPath string) (apicontract.WorkspacePathInfo, error)
	StatWorkspacePaths(threadID string, relPaths []string) (apicontract.WorkspacePathBatch, error)
}

func (s *Server) requireWorkspaceFS(w http.ResponseWriter, r *http.Request) (workspaceFS, bool) {
	fsvc, ok := s.eng.(workspaceFS)
	if !ok {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("工作区文件浏览未启用"))
		return nil, false
	}
	return fsvc, true
}

// getWorkspaceDir GET /api/threads/{id}/fs?path=&hidden=&limit=：列相对工作区根的一个目录。
func (s *Server) getWorkspaceDir(w http.ResponseWriter, r *http.Request) {
	fsvc, ok := s.requireWorkspaceFS(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := 0
	if raw := q.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	dir, err := fsvc.ListWorkspaceDir(r.PathValue("id"), q.Get("path"), q.Get("hidden") == "1", limit)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, dir)
}

// getWorkspaceFile GET /api/threads/{id}/file?path=：读工作区内单个文件（text|image|binary|too_large）。
func (s *Server) getWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	fsvc, ok := s.requireWorkspaceFS(w, r)
	if !ok {
		return
	}
	file, err := fsvc.ReadWorkspaceFile(r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, file)
}

// getWorkspacePath GET /api/threads/{id}/path?path=：判相对路径或允许的绝对路径是 file|dir|missing|denied
// （家目录/临时目录之外的绝对路径回 denied；缺失与拒绝不算错）。
// 供前端点路径 chip 时决定开文件 Tab、开目录浏览还是提示/退化。
func (s *Server) getWorkspacePath(w http.ResponseWriter, r *http.Request) {
	fsvc, ok := s.requireWorkspaceFS(w, r)
	if !ok {
		return
	}
	info, err := fsvc.StatWorkspacePath(r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// maxWorkspacePathBatch 是批量路径判定的单请求上限（前端按 64 条分块，这是服务端硬限）。
const maxWorkspacePathBatch = 200

// postWorkspacePaths POST /api/threads/{id}/paths {paths:[...]}：批量判 file|dir|missing。
// 一条消息里的路径 chip 一次探完，前端据此把确认缺失的 chip 退化成普通文本（不再高亮、不可点）。
func (s *Server) postWorkspacePaths(w http.ResponseWriter, r *http.Request) {
	fsvc, ok := s.requireWorkspaceFS(w, r)
	if !ok {
		return
	}
	var req struct {
		Paths []string `json:"paths"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if len(req.Paths) > maxWorkspacePathBatch {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("paths 数量超过上限 %d", maxWorkspacePathBatch))
		return
	}
	batch, err := fsvc.StatWorkspacePaths(r.PathValue("id"), req.Paths)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, batch)
}

// getWorkspaceFileRaw GET /api/threads/{id}/file-raw?path=：原字节（图片 viewer 与下载）。
// 与 JSON 端点共用 resolveWorkspacePath 的安全边界；按扩展名给 Content-Type，
// 再上 nosniff + sandbox CSP，避免工作区里的 HTML/SVG 在应用源上当作活动文档执行。
func (s *Server) getWorkspaceFileRaw(w http.ResponseWriter, r *http.Request) {
	fsvc, ok := s.requireWorkspaceFS(w, r)
	if !ok {
		return
	}
	full, err := fsvc.ResolveWorkspaceFile(r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	f, err := os.Open(full)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	ctype := mime.TypeByExtension(filepath.Ext(full))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	http.ServeContent(w, r, filepath.Base(full), fi.ModTime(), f)
}
