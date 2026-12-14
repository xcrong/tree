package transport

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// 静态托管三级回退：磁盘 web/dist → 内嵌 dist → 可读提示页。
//
// 磁盘优先保证开发期即改即得（web/ 里 `bun run build` 后重启后端即可，
// 不用重编 Go）；release 构建（-tags release）把 web/dist 烤进二进制，
// cmd 组装时经 SetEmbeddedFS 注入，单文件可分发；两者都缺才走提示页
// （200 text/html，不 500）。

// SetEmbeddedFS 注入内嵌的前端 dist（release 单二进制用；nil=无内嵌）。
// 磁盘 web/dist 仍优先命中，内嵌只做兜底。cmd 组装时调一次即可。
func (s *Server) SetEmbeddedFS(fsys fs.FS) { s.embedFS = fsys }

// hasEmbedIndex 内嵌 FS 根下是否有可用的 index.html。
func (s *Server) hasEmbedIndex() bool {
	if s.embedFS == nil {
		return false
	}
	fi, err := fs.Stat(s.embedFS, "index.html")
	return err == nil && !fi.IsDir()
}

func hasIndex(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "index.html"))
	return err == nil && !st.IsDir()
}

// resolveStaticDir 找 web/dist：cli 显式优先（无 index.html 则视为缺失，
// 调用方走内嵌/提示页）；默认按 cwd/web/dist → 二进制旁 web/dist → 二进制旁 dist。
func resolveStaticDir(cli string) string {
	if cli != "" {
		if hasIndex(cli) {
			return cli
		}
		return ""
	}
	cands := []string{"web/dist"}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		cands = append(cands, filepath.Join(dir, "web/dist"), filepath.Join(dir, "dist"))
	}
	for _, c := range cands {
		if hasIndex(c) {
			return c
		}
	}
	return ""
}

func (s *Server) staticOrHint(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("未知接口 %s", r.URL.Path))
		return
	}
	if s.staticDir != "" {
		p := strings.TrimPrefix(filepath.Clean("/"+strings.TrimPrefix(r.URL.Path, "/")), "/")
		full := filepath.Join(s.staticDir, p)
		// 路径逃逸守卫：必须落在 staticDir 内。
		if rel, err := filepath.Rel(s.staticDir, full); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			writeErr(w, r, http.StatusBadRequest, fmt.Errorf("非法路径"))
			return
		}
		if st, err := os.Stat(full); err == nil && !st.IsDir() {
			http.ServeFile(w, r, full)
			return
		}
		// SPA 回退：前端路由深链直接刷新的兜底。
		http.ServeFile(w, r, filepath.Join(s.staticDir, "index.html"))
		return
	}
	if s.hasEmbedIndex() {
		// URL 空间一律斜杠：filepath.Clean 在 Windows 下产反斜杠，
		// fs.ReadFile 认不到会误回退 index（Windows 发版挂点）。
		p := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(r.URL.Path, "/")), "/")
		s.serveEmbed(w, r, p)
		return
	}
	hintPage(w, r)
}

// serveEmbed 从内嵌 FS 取文件：精确命中直回，目录/缺失回退 index.html
// （SPA 深链刷新兜底），内嵌根无 index.html 时退提示页。
// p 为已 Clean 的相对路径（""=根，Clean 后不可能逃出根）。
func (s *Server) serveEmbed(w http.ResponseWriter, r *http.Request, p string) {
	if p != "" {
		if data, err := fs.ReadFile(s.embedFS, p); err == nil {
			http.ServeContent(w, r, p, time.Time{}, bytes.NewReader(data))
			return
		}
	}
	data, err := fs.ReadFile(s.embedFS, "index.html")
	if err != nil {
		hintPage(w, r)
		return
	}
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(data))
}

// hintPage 是 dist 缺失时的可读提示（200 text/html，不 500）：
// web/ 是另一条并行活的地盘，后端只提示怎么联调，不替前端占位。
func hintPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh"><meta charset="utf-8">
<title>tree Web UI 未构建</title>
<body style="font-family:system-ui,sans-serif;max-width:640px;margin:8vh auto;padding:0 20px">
<h1>tree Web UI 未构建</h1>
<p>静态目录 <code>web/dist</code> 不存在（<code>%s</code>）。后端 API 正常，前端在另一条线开发中。</p>
<ol>
<li>开发联调：进 <code>web/</code> 跑 <code>bun run dev</code>，把 proxy 指到本服务。</li>
<li>构建：<code>bun run build</code> 产出 <code>web/dist</code> 后重启本服务。</li>
</ol>
<p>自查：<a href="/api/health">/api/health</a> 应返回 <code>{"ok":true}</code>；Branch 列表 <code><a href="/api/branches">/api/branches</a></code>，单个 Branch <code>/api/branches/{branchId}</code>，Branch 下建 Thread <code>POST /api/branches/{branchId}/threads</code>，Thread/SubThread 走 <code>/api/threads/{id}</code>（共用 <code>th_</code> 序列），事件流 <code>/api/events</code>（SSE，统一 <code>thread.*</code>）。名词：Branch / Thread / SubThread，标题键为 <code>title</code>（统一 <code>th_</code>）。</p>
</body></html>`, r.Host)
}
