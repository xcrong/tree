package transport

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	cacheNoCache   = "no-cache"
	cacheImmutable = "public, max-age=31536000, immutable"
)

var (
	headsOpenRe  = regexp.MustCompile(`(?i)<head\b[^>]*>`)
	headsCloseRe = regexp.MustCompile(`(?i)</head\s*>`)
)

// 静态托管回退：磁盘 dist → 内嵌 dist → 可读提示页；两者并存按新旧裁决（见 useDisk）。
//
// 无内嵌（dev 构建，embed 恒 nil）磁盘优先：web/ 里 `bun run build` 后刷新即可，
// 不用重编 Go；release 构建（-tags release）把 web/dist 烤进二进制，cmd 组装时经
// SetEmbeddedFS 注入，单文件可分发；两者都缺才走提示页（200 text/html，不 500）。

// SetEmbeddedFS 注入内嵌的前端 dist（release 单二进制用；nil=无内嵌）。
// 注入后磁盘 web/dist 只在比二进制更新时才胜出，否则用内嵌（见 useDisk）。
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

// exeMtime 是当前二进制的 mtime，作内嵌 dist 的「烤入时刻」代理（embed.FS 不带 mtime）：
// 磁盘 dist 比它新 = 装好二进制后又 `bun run build` 过，属有意覆盖；相等或更旧 = 陈旧影子。
// 进程内不变，启动取一次；var 以便测试注入固定时刻。
var exeMtime = currentExeMtime()

func currentExeMtime() time.Time {
	exe, err := os.Executable()
	if err != nil {
		return time.Time{}
	}
	st, err := os.Stat(exe)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

// diskDistNewerThanBin 报告磁盘 dist 的 index.html 是否晚于二进制落盘（重编过）。
// exeMod 取不到（零值）时判否：宁可用内嵌，不再让陈旧磁盘 dist 压新包。
func diskDistNewerThanBin(dir string, exeMod time.Time) bool {
	if exeMod.IsZero() {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, "index.html"))
	return err == nil && !st.IsDir() && st.ModTime().After(exeMod)
}

// useDisk 决定静态请求走磁盘还是内嵌。无内嵌（dev 构建）或 --static 显式指定 → 磁盘；
// 有内嵌且自动发现 → 仅当磁盘 dist 比二进制新才用磁盘。反向（陈旧磁盘压新内嵌）会让
// 页面静默跑旧包：曾从仓库根目录 `ta start`，隔夜的 web/dist 盖住二进制里已含新逻辑的
// 前端，工具行不显 description 而无告警。
func (s *Server) useDisk() bool {
	if s.staticDir == "" {
		return false
	}
	if s.staticExplicit || !s.hasEmbedIndex() {
		return true
	}
	return diskDistNewerThanBin(s.staticDir, exeMtime)
}

// webBuildID 从实际要返回的 index.html 字节派生构建身份（sha256 前 12 位 hex）。
// 不用 internal/version 的应用版本：磁盘 web/dist 可独立重编而不重启后端。
func webBuildID(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:12]
}

// injectWebBuild 把同一 buildId 注入 index.html 的 <head>，不改磁盘文件。
func injectWebBuild(data []byte, id string) []byte {
	meta := []byte(`<meta name="web-build" content="` + id + `">`)
	insertAt := func(idx int) []byte {
		out := make([]byte, 0, len(data)+len(meta)+1)
		out = append(out, data[:idx]...)
		out = append(out, '\n')
		out = append(out, meta...)
		out = append(out, data[idx:]...)
		return out
	}
	if loc := headsOpenRe.FindIndex(data); loc != nil {
		return insertAt(loc[1])
	}
	if loc := headsCloseRe.FindIndex(data); loc != nil {
		return insertAt(loc[0])
	}
	return append(append([]byte{}, meta...), data...)
}

// indexFile 描述实际要服务的 index.html：磁盘带原 mtime，保 Last-Modified/条件请求语义。
type indexFile struct {
	data    []byte
	modTime time.Time
}

// indexFile 按需读取当前 index.html（按 useDisk 裁决来源，不缓存以免重编后滞后）。
func (s *Server) indexFile() (indexFile, bool) {
	if s.useDisk() {
		full := filepath.Join(s.staticDir, "index.html")
		data, err := os.ReadFile(full)
		if err != nil {
			return indexFile{}, false
		}
		var modTime time.Time
		if st, err := os.Stat(full); err == nil {
			modTime = st.ModTime()
		}
		return indexFile{data: data, modTime: modTime}, true
	}
	if s.hasEmbedIndex() {
		if data, err := fs.ReadFile(s.embedFS, "index.html"); err == nil {
			return indexFile{data: data}, true
		}
	}
	return indexFile{}, false
}

// webBuild 返回与 index.html meta 一致的 buildId；无 dist/embed 时为空串。
func (s *Server) webBuild() string {
	f, ok := s.indexFile()
	if !ok {
		return ""
	}
	return webBuildID(f.data)
}

// serveIndex 注入 buildId 后以 ServeContent 输出 index.html，保留 mtime 与条件请求。
func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request, f indexFile) {
	id := webBuildID(f.data)
	w.Header().Set("Cache-Control", cacheNoCache)
	w.Header().Set("ETag", `"`+id+`"`)
	http.ServeContent(w, r, "index.html", f.modTime, bytes.NewReader(injectWebBuild(f.data, id)))
}

func (s *Server) serveIndexFile(w http.ResponseWriter, r *http.Request) {
	f, ok := s.indexFile()
	if !ok {
		hintPage(w, r)
		return
	}
	s.serveIndex(w, r, f)
}

// isAssetPath 判断清洗后的相对路径是否属于 /assets/*（带 hash 的构建产物）。
func isAssetPath(p string) bool {
	return p == "assets" || strings.HasPrefix(p, "assets/")
}

// isHashedAsset 判断是否为带构建 hash 的静态产物，可长缓存不可变。
func isHashedAsset(p string) bool {
	return strings.HasPrefix(p, "assets/")
}

func (s *Server) staticOrHint(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("未知接口 %s", r.URL.Path))
		return
	}
	if s.useDisk() {
		p := strings.TrimPrefix(filepath.Clean("/"+strings.TrimPrefix(r.URL.Path, "/")), "/")
		full := filepath.Join(s.staticDir, p)
		// 路径逃逸守卫：必须落在 staticDir 内。
		if rel, err := filepath.Rel(s.staticDir, full); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			writeErr(w, r, http.StatusBadRequest, fmt.Errorf("非法路径"))
			return
		}
		if p == "index.html" {
			s.serveIndexFile(w, r)
			return
		}
		if st, err := os.Stat(full); err == nil && !st.IsDir() {
			if isHashedAsset(p) {
				w.Header().Set("Cache-Control", cacheImmutable)
			} else {
				w.Header().Set("Cache-Control", cacheNoCache)
			}
			http.ServeFile(w, r, full)
			return
		}
		// 缺失的 /assets/* 一律 404：回退 index 会让浏览器把 HTML 当模块执行，
		// 只报 import 失败而掩盖真正原因（构建版本已过期）。
		if isAssetPath(p) {
			http.NotFound(w, r)
			return
		}
		// SPA 回退：前端路由深链直接刷新的兜底。
		s.serveIndexFile(w, r)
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
// （SPA 深链刷新兜底，唯 /assets/* 缺失 404），内嵌根无 index.html 时退提示页。
// p 为已 Clean 的相对路径（""=根，Clean 后不可能逃出根）。
func (s *Server) serveEmbed(w http.ResponseWriter, r *http.Request, p string) {
	if p != "" {
		if data, err := fs.ReadFile(s.embedFS, p); err == nil {
			if isHashedAsset(p) {
				w.Header().Set("Cache-Control", cacheImmutable)
			} else {
				w.Header().Set("Cache-Control", cacheNoCache)
			}
			http.ServeContent(w, r, p, time.Time{}, bytes.NewReader(data))
			return
		}
		if isAssetPath(p) {
			http.NotFound(w, r)
			return
		}
	}
	f, ok := s.indexFile()
	if !ok {
		hintPage(w, r)
		return
	}
	s.serveIndex(w, r, f)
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
<p>自查：<a href="/api/health">/api/health</a> 应返回 <code>{"ok":true,"webBuild":""}</code>；Branch 列表 <code><a href="/api/branches">/api/branches</a></code>，单个 Branch <code>/api/branches/{branchId}</code>，Branch 下建 Thread <code>POST /api/branches/{branchId}/threads</code>，Thread/SubThread 走 <code>/api/threads/{id}</code>（共用 <code>th_</code> 序列），事件流 <code>/api/events</code>（SSE，统一 <code>thread.*</code>）。名词：Branch / Thread / SubThread，标题键为 <code>title</code>（统一 <code>th_</code>）。</p>
</body></html>`, r.Host)
}
