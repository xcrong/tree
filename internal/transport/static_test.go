package transport

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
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
	if rec2.Code != 200 || !strings.Contains(rec2.Body.String(), "web/dist") {
		t.Fatalf("内嵌缺 index 应回提示页：码=%d 体=%s", rec2.Code, rec2.Body.String())
	}
}
