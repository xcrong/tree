//go:build unix

package transport

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestTerminalTrustAllowRemote 锁 --allow-remote 与终端来源地址的关系：
// 显式同意网络暴露后，非 loopback 直连（VPN/局域网打开页面）也能升级终端 WS；
// 跨站 / 异源仍被拒——同源头是独立的一道闸，不随 allow-remote 放开。
func TestTerminalTrustAllowRemote(t *testing.T) {
	const url = "http://10.88.0.1:3417/api/threads/th_test/terminal?slot=tab%3Aterminal%3A1"
	cases := []struct {
		name        string
		origin      string
		secFetch    string
		remoteAddr  string
		allowRemote bool
		wantErr     bool
	}{
		{name: "allow-remote 放开非 loopback", origin: "http://10.88.0.1:3417", remoteAddr: "10.88.0.2:52000", allowRemote: true},
		{name: "allow-remote 无 Origin 放行", remoteAddr: "10.88.0.2:52001", allowRemote: true},
		{name: "allow-remote 仍拒跨站", origin: "http://10.88.0.1:3417", secFetch: "cross-site", remoteAddr: "10.88.0.2:52002", allowRemote: true, wantErr: true},
		{name: "allow-remote 仍拒异源", origin: "http://evil.example:3417", remoteAddr: "10.88.0.2:52003", allowRemote: true, wantErr: true},
		{name: "未开 allow-remote 非 loopback 仍拒", origin: "http://10.88.0.1:3417", remoteAddr: "10.88.0.2:52004", wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, url, nil)
			req.RemoteAddr = c.remoteAddr
			if c.origin != "" {
				req.Header.Set("Origin", c.origin)
			}
			if c.secFetch != "" {
				req.Header.Set("Sec-Fetch-Site", c.secFetch)
			}
			err := terminalTrustCheck(req, c.allowRemote)
			if (err != nil) != c.wantErr {
				t.Fatalf("terminalTrustCheck(%s) err=%v，wantErr=%v", c.name, err, c.wantErr)
			}
		})
	}
}

// TestTerminalAllowRemotePassesGate 走完整 mux：同一份非 loopback 请求，
// 未 SetAllowRemote 时被信任闸拒成 403，SetAllowRemote(true) 后过闸（落到 Thread 不存在的 404）。
func TestTerminalAllowRemotePassesGate(t *testing.T) {
	newReq := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "http://10.88.0.1:3417/api/threads/th_none/terminal?slot=tab%3Aterminal%3A1", nil)
		r.RemoteAddr = "10.88.0.2:52000"
		r.Header.Set("Origin", "http://10.88.0.1:3417")
		return r
	}
	srv, _, _ := newTestServer()
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, newReq())
	if w.Code != http.StatusForbidden {
		t.Fatalf("未开 allow-remote 状态码=%d，期望 403", w.Code)
	}
	srv.SetAllowRemote(true)
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, newReq())
	if w.Code == http.StatusForbidden {
		t.Fatalf("开 allow-remote 后仍被信任闸拒绝: %s", w.Body.String())
	}
}
