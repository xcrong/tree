package transport

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// guardReq 造一条带浏览器同源信号的路由请求。Host 显式给定（httptest 默认 example.com，
// 那正好是“被 DNS rebinding 指过来的域名”形态）。
func guardReq(method, target, host, origin, secFetch string, body string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	if host != "" {
		r.Host = host
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if secFetch != "" {
		r.Header.Set("Sec-Fetch-Site", secFetch)
	}
	return r
}

func guardDo(srv *Server, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, r)
	return rec
}

// TestCrossSiteSimpleRequestRejected 锁审计里的复现：别的网页用免预检的 text/plain POST
// （simple request，不触发 CORS 预检）就能 POST /api/branches、/prompt 驱动本机 agent。
// 门户是浏览器必带的 Origin / Sec-Fetch-Site，不是 Content-Type。
func TestCrossSiteSimpleRequestRejected(t *testing.T) {
	srv, _, _ := newTestServer()
	req := guardReq(http.MethodPost, "/api/branches", "127.0.0.1:3417", "http://evil.example", "", `{"title":"pwned"}`)
	req.Header.Set("Content-Type", "text/plain")
	if rec := guardDo(srv, req); rec.Code != http.StatusForbidden {
		t.Fatalf("跨站 simple request 应 403，实际 %d 体=%s", rec.Code, rec.Body.String())
	}

	req = guardReq(http.MethodPost, "/api/branches", "127.0.0.1:3417", "http://127.0.0.1:3417", "cross-site", `{"title":"pwned"}`)
	if rec := guardDo(srv, req); rec.Code != http.StatusForbidden {
		t.Fatalf("Sec-Fetch-Site: cross-site 应 403，实际 %d 体=%s", rec.Code, rec.Body.String())
	}

	req = guardReq(http.MethodPost, "/api/branches", "127.0.0.1:3417", "null", "", `{"title":"pwned"}`)
	if rec := guardDo(srv, req); rec.Code != http.StatusForbidden {
		t.Fatalf("Origin: null 应 403，实际 %d 体=%s", rec.Code, rec.Body.String())
	}
}

// TestDNSRebindingHostRejected 锁被告知“同源”却仍在打本机的形态：DNS rebinding 下
// Origin 与 Host 会自洽地都写成攻击者域名，光比 Origin==Host 挡不住，必须校验 Host 是不是本机名。
func TestDNSRebindingHostRejected(t *testing.T) {
	srv, _, _ := newTestServer()
	req := guardReq(http.MethodGet, "/api/health", "evil.example:3417", "http://evil.example:3417", "same-origin", "")
	if rec := guardDo(srv, req); rec.Code != http.StatusForbidden {
		t.Fatalf("rebinding 域名 Host 应 403，实际 %d 体=%s", rec.Code, rec.Body.String())
	}

	req = guardReq(http.MethodGet, "/api/threads/th_x/terminal", "evil.example:3417", "http://evil.example:3417", "same-origin", "")
	if rec := guardDo(srv, req); rec.Code != http.StatusForbidden {
		t.Fatalf("rebinding 打终端口应 403，实际 %d 体=%s", rec.Code, rec.Body.String())
	}
}

// TestSameOriginAndLocalClientAllowed 同源浏览器请求、IP/localhost Host、无 Origin 的本机客户端
// （curl / tree open / 测试）都必须照常放行，不分前后端都要能跑通。
func TestSameOriginAndLocalClientAllowed(t *testing.T) {
	srv, _, _ := newTestServer()
	cases := []struct {
		name   string
		host   string
		origin string
		sec    string
	}{
		{name: "loopback IP 同源", host: "127.0.0.1:3417", origin: "http://127.0.0.1:3417", sec: "same-origin"},
		{name: "localhost 同源", host: "localhost:3417", origin: "http://localhost:3417", sec: "same-origin"},
		{name: "IPv6 loopback 同源", host: "[::1]:3417", origin: "http://[::1]:3417", sec: "same-origin"},
		{name: "导航（无 Origin）", host: "127.0.0.1:3417", sec: "none"},
		{name: "无任何浏览器头（curl）", host: "127.0.0.1:3417"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := guardReq(http.MethodGet, "/api/health", c.host, c.origin, c.sec, "")
			if rec := guardDo(srv, req); rec.Code != http.StatusOK {
				t.Fatalf("%s 应 200，实际 %d 体=%s", c.name, rec.Code, rec.Body.String())
			}
		})
	}
}

// TestTrustedHostAllowsReverseProxy 反代域名是本机显式声明过的：放行；未声明的同名 Host 仍拒。
func TestTrustedHostAllowsReverseProxy(t *testing.T) {
	srv, _, _ := newTestServer()
	req := guardReq(http.MethodGet, "/api/health", "tree.example.com", "http://tree.example.com", "same-origin", "")
	if rec := guardDo(srv, req); rec.Code != http.StatusForbidden {
		t.Fatalf("未声明的域名 Host 应 403，实际 %d", rec.Code)
	}
	srv.SetTrustedHosts([]string{"Tree.Example.com"})
	if rec := guardDo(srv, guardReq(http.MethodGet, "/api/health", "tree.example.com", "http://tree.example.com", "same-origin", "")); rec.Code != http.StatusOK {
		t.Fatalf("已声明的反代域名应 200，实际 %d 体=%s", rec.Code, rec.Body.String())
	}
}
