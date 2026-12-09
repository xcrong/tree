package transport

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 安全说明：本服务只监听 127.0.0.1，且已有 exec 任意命令执行能力，
// 该只读列目录接口不新增能力边界；仍只做单层读取（os.ReadDir 一层），
// 不做递归、不读文件内容。

// maxFSDirs 单次最多返回的子目录数，多余截断并在响应加 truncated:true。
const maxFSDirs = 500

type fsDirEntry struct {
	Name        string `json:"name"`
	HasChildren bool   `json:"hasChildren"`
}

type fsListResult struct {
	Path      string       `json:"path"`
	Dirs      []fsDirEntry `json:"dirs"`
	Truncated bool         `json:"truncated,omitempty"`
}

// fsRoots 纯信息接口：GET /api/fs/roots -> {home, cwd}。
// home 取 os.UserHomeDir（失败回 ""），cwd 取 os.Getwd（失败回 ""）。
func (s *Server) fsRoots(w http.ResponseWriter, _ *http.Request) {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	writeJSON(w, http.StatusOK, map[string]string{"home": home, "cwd": cwd})
}

// fsList 只读列子目录：GET /api/fs/list?path=<绝对路径> ->
// {path, dirs:[{name, hasChildren}]}。
// 只列子目录不列文件（目录选择器用），按名称排序；hasChildren 供前端
// 懒加载展开用（子目录不可读按 false）；超 500 项截断并加 truncated:true。
func (s *Server) fsList(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" || !filepath.IsAbs(p) {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("path 须为绝对路径"))
		return
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		ferr := fmt.Errorf("目录不存在或不可读")
		writeErr(w, r, statusFor(ferr), ferr)
		return
	}
	dirs := make([]fsDirEntry, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue // 只列可见子目录，隐藏目录（如 .git）不下发
		}
		dirs = append(dirs, fsDirEntry{Name: e.Name(), HasChildren: hasSubDir(filepath.Join(p, e.Name()))})
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].Name < dirs[j].Name })
	truncated := false
	if len(dirs) > maxFSDirs {
		dirs = dirs[:maxFSDirs]
		truncated = true
	}
	out := fsListResult{Path: p, Dirs: dirs, Truncated: truncated}
	if out.Dirs == nil {
		out.Dirs = []fsDirEntry{}
	}
	writeJSON(w, http.StatusOK, out)
}

// hasSubDir 该目录下是否还有子目录（供懒加载展开用，读失败按 false）。
func hasSubDir(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() {
			return true
		}
	}
	return false
}
