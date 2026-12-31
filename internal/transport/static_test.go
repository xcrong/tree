package transport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// TestStaticEmbedFallback 无磁盘 dist 时走内嵌：精确命中、SPA 回退、
// /api/ 照常（未知接口 404 JSON，不被 SPA 吞掉）；内嵌缺 index 则回提示页。
func TestStaticEmbedFallback(t *testing.T) {
	srv, _, _ := newTestServer()
	if srv.staticDir != "" {
		t.Skip("本地已有 web/dist，内嵌回退场景不适用")
	}
	srv.SetEmbeddedFS(fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><h1>tree</h1>")},
		"assets/app.js": {Data: []byte("console.log(1)")},
	})
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	if rec := get("/"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "tree</h1>") {
		t.Fatalf("根应走内嵌 index：码=%d 体=%s", rec.Code, rec.Body.String())
	}
	rec := get("/assets/app.js")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "console.log") {
		t.Fatalf("静态应精确命中：码=%d 体=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("js 应有正确 MIME：%q", ct)
	}
	if rec := get("/threads/th_1"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "tree</h1>") {
		t.Fatalf("前端路由应回退 index：码=%d 体=%s", rec.Code, rec.Body.String())
	}
	if rec := get("/api/nope"); rec.Code != 404 {
		t.Fatalf("/api 未知接口应 404：码=%d 体=%s", rec.Code, rec.Body.String())
	}

	bare, _, _ := newTestServer()
	if bare.staticDir != "" {
		t.Skip("本地已有 web/dist，内嵌回退场景不适用")
	}
	bare.SetEmbeddedFS(fstest.MapFS{})
	rec2 := httptest.NewRecorder()
	bare.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec2.Code != 200 {
		t.Fatalf("内嵌缺 index 应回提示页：码=%d 体=%s", rec2.Code, rec2.Body.String())
	}
}

// TestStaticDiskVsEmbedFreshness 锁死磁盘/内嵌新旧裁决：有内嵌时只认比二进制新的
// 磁盘 dist（装好后有意重编），陈旧磁盘 dist 不得压住烤进二进制的新前端；--static 显式除外。
func TestStaticDiskVsEmbedFreshness(t *testing.T) {
	old := exeMtime
	defer func() { exeMtime = old }()

	writeDisk := func(dir, tag string, mod time.Time) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><h1>"+tag+"</h1>"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "assets/app.js"), []byte("console.log('"+tag+"')"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(dir, "index.html"), mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	embed := fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><h1>embed</h1>")},
		"assets/app.js": {Data: []byte("console.log('embed')")},
	}
	body := func(srv *Server, target string) string {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec.Body.String()
	}

	now := time.Now()
	cases := []struct {
		name     string
		tag      string
		mod      time.Time
		exe      time.Time
		explicit bool
		want     string
	}{
		{"陈旧磁盘 dist 让位内嵌", "stale-disk", now.Add(-time.Hour), now, false, "embed"},
		{"比二进制新的磁盘 dist 胜出", "fresh-disk", now.Add(time.Hour), now, false, "fresh-disk"},
		{"mtime 相等判陈旧让位内嵌", "same-disk", now, now, false, "embed"},
		{"--static 显式恒用磁盘", "explicit-disk", now.Add(-time.Hour), now, true, "explicit-disk"},
		{"取不到二进制 mtime 宁可内嵌", "no-exe", now.Add(-time.Hour), time.Time{}, false, "embed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, _ := newTestServer()
			dir := t.TempDir()
			writeDisk(dir, tc.tag, tc.mod)
			srv.staticDir = dir
			srv.staticExplicit = tc.explicit
			srv.SetEmbeddedFS(embed)
			exeMtime = tc.exe
			if got := body(srv, "/"); !strings.Contains(got, tc.want) {
				t.Fatalf("index 应来自 %s：%s", tc.want, got)
			}
			if got := body(srv, "/assets/app.js"); !strings.Contains(got, tc.want) {
				t.Fatalf("asset 应来自 %s：%s", tc.want, got)
			}
		})
	}
}

// TestStaticBuildIdentityAndCache 锁死静态语义与构建身份契约：
// 缺失 asset 404（不再回退 index）、index/SPA 回退注入 buildId 且 no-cache、
// asset immutable、health.webBuild 与 meta 一致；磁盘与内嵌两条分支都验。
func TestStaticBuildIdentityAndCache(t *testing.T) {
	indexHTML := []byte("<!doctype html><html><head><title>tree</title></head><body></body></html>")
	asset := []byte("console.log('ok')")
	metaRe := regexp.MustCompile(`<meta name="web-build" content="([0-9a-f]{12})">`)

	cases := []struct {
		name  string
		setup func(*Server, string)
	}{
		{"disk", func(s *Server, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "index.html"), indexHTML, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "assets/app.js"), asset, 0o644); err != nil {
				t.Fatal(err)
			}
			s.staticDir = dir
		}},
		{"embed", func(s *Server, _ string) {
			s.SetEmbeddedFS(fstest.MapFS{
				"index.html":    {Data: indexHTML},
				"assets/app.js": {Data: asset},
			})
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, _ := newTestServer()
			srv.staticDir = "" // 隔离本地 web/dist，只验指定来源
			tc.setup(srv, t.TempDir())
			get := func(target string, hdr http.Header) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, target, nil)
				if hdr != nil {
					req.Header = hdr
				}
				rec := httptest.NewRecorder()
				srv.Handler().ServeHTTP(rec, req)
				return rec
			}

			// 1. 缺失 /assets/* → 404，且 body 不是 index.html
			if rec := get("/assets/nope.js", nil); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "<html") {
				t.Fatalf("缺失 asset 应 404 且非 index：码=%d 体=%s", rec.Code, rec.Body.String())
			}

			// 2. 根路径 index → no-cache + 注入 buildId meta
			root := get("/", nil)
			if root.Code != http.StatusOK || root.Header().Get("Cache-Control") != "no-cache" {
				t.Fatalf("index 应 200 + no-cache：码=%d 头=%v", root.Code, root.Header())
			}
			m := metaRe.FindStringSubmatch(root.Body.String())
			if m == nil {
				t.Fatalf("index 应含 web-build meta：%s", root.Body.String())
			}
			build := m[1]

			// 3. 命中 /assets/* → immutable
			if rec := get("/assets/app.js", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
				t.Fatalf("asset 应 200 + immutable：码=%d 头=%v", rec.Code, rec.Header())
			}

			// 4. /api/health 的 webBuild 与 index meta 一致且非空
			var health struct {
				OK       bool   `json:"ok"`
				WebBuild string `json:"webBuild"`
			}
			h := get("/api/health", nil)
			if err := json.Unmarshal(h.Body.Bytes(), &health); err != nil {
				t.Fatalf("health 非 JSON：%v", err)
			}
			if !health.OK || health.WebBuild != build {
				t.Fatalf("health 应与 index meta 一致：%+v vs %s", health, build)
			}

			// 5. SPA 深链仍回退 index（同 buildId）
			deep := get("/threads/th_1", nil)
			if deep.Code != http.StatusOK || deep.Header().Get("Cache-Control") != "no-cache" || !strings.Contains(deep.Body.String(), build) {
				t.Fatalf("SPA 深链应回退注入 meta 的 index：码=%d 体=%s", deep.Code, deep.Body.String())
			}

			// 6. 磁盘 index 保留原 mtime 的条件请求语义
			if tc.name == "disk" {
				lm := root.Header().Get("Last-Modified")
				if lm == "" {
					t.Fatalf("磁盘 index 应保留 Last-Modified")
				}
				if cond := get("/", http.Header{"If-Modified-Since": []string{lm}}); cond.Code != http.StatusNotModified {
					t.Fatalf("条件请求应 304：码=%d", cond.Code)
				}
			}
		})
	}
}
