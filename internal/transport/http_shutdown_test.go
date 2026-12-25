package transport

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestPostShutdownAuth 锁 /api/shutdown 的鉴权契约：token 空时 404；token 不匹配/缺失一律 401
// 且不触发回调；合法请求先回 200 再异步关闭。鉴权只看 token 不看来源 IP：
// --allow-remote 绑具体 LAN IP 时本机 ta stop 的来源也不是 loopback。
func TestPostShutdownAuth(t *testing.T) {
	bus := NewEventBus()
	srv := NewServer(newFakeStore(bus), bus, "")

	post := func(remote, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/shutdown", nil)
		req.RemoteAddr = remote
		if token != "" {
			req.Header.Set(shutdownTokenHeader, token)
		}
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		return w
	}

	if w := post("127.0.0.1:1234", ""); w.Code != http.StatusNotFound {
		t.Fatalf("token 未配置时应 404，实际 %d", w.Code)
	}

	triggered := make(chan struct{}, 1)
	srv.SetShutdown("s3cr3t-token", func() { triggered <- struct{}{} })
	for _, tc := range []struct {
		name, remote, token string
	}{
		{"token 错误", "127.0.0.1:1234", "wrong"},
		{"token 缺失", "127.0.0.1:1234", ""},
		{"远端来源 token 错误", "192.168.1.10:1234", "wrong"},
	} {
		if w := post(tc.remote, tc.token); w.Code != http.StatusUnauthorized {
			t.Errorf("%s 应 401，实际 %d", tc.name, w.Code)
		}
	}
	select {
	case <-triggered:
		t.Fatal("未授权请求触发了关闭回调")
	default:
	}

	if w := post("192.168.1.10:1234", "s3cr3t-token"); w.Code != http.StatusOK {
		t.Fatalf("合法请求应 200，实际 %d", w.Code)
	}
	select {
	case <-triggered:
	case <-time.After(2 * time.Second):
		t.Fatal("合法请求未触发关闭回调")
	}
}
