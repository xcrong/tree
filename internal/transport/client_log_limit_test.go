package transport

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestPostClientLogRateLimit 锁前端日志通道双上限：同一来源超每来源上限后 429，
// 另一来源仍可放行；超限请求不解析 body 也不记常规日志（仅按窗口汇总）。
func TestPostClientLogRateLimit(t *testing.T) {
	srv, _, _ := newTestServer()
	body := `{"level":"warn","event":"api.http_error","message":"bad"}`
	send := func(remote string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/client-log", strings.NewReader(body))
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec.Code
	}

	var okA, limitedA int
	for i := 0; i < 25; i++ {
		switch code := send("192.0.2.10:5555"); code {
		case http.StatusNoContent:
			okA++
		case http.StatusTooManyRequests:
			limitedA++
		default:
			t.Fatalf("意外状态码 %d", code)
		}
	}
	if okA != int(clientLogSourceBurst) || limitedA != 25-int(clientLogSourceBurst) {
		t.Fatalf("来源 A 放行/超限 = %d/%d，期望 %d/%d", okA, limitedA, int(clientLogSourceBurst), 25-int(clientLogSourceBurst))
	}
	if got := send("192.0.2.11:6666"); got != http.StatusNoContent {
		t.Fatalf("另一来源应仍放行，实际 %d", got)
	}
}

// TestClientLogLimiterGlobalAndSummary 验全局桶独立生效、超限丢弃按窗口汇总上报一次。
func TestClientLogLimiterGlobalAndSummary(t *testing.T) {
	l := newClientLogLimiter()
	now := time.Now()
	// 逐个来源铺开，使全局桶耗尽而每来源仍在 burst 内。
	for i := 0; i < int(clientLogGlobalBurst); i++ {
		if ok, dropped := l.admit(fmt.Sprintf("10.0.0.%d", i), now); !ok || dropped != 0 {
			t.Fatalf("第 %d 条应放行，ok=%v dropped=%d", i, ok, dropped)
		}
	}
	var reports int
	for i := 0; i < 10; i++ {
		if ok, dropped := l.admit("10.0.1.1", now); ok {
			t.Fatal("全局桶耗尽后应拒绝")
		} else if dropped > 0 {
			reports++
			if dropped != 1 {
				t.Fatalf("首次汇总丢弃数应为 1，实际 %d", dropped)
			}
		}
	}
	if reports != 1 {
		t.Fatalf("同一窗口只应汇总上报一次，实际 %d", reports)
	}
	// 令牌补充后恢复放行。
	if ok, _ := l.admit("10.0.1.1", now.Add(2*time.Second)); !ok {
		t.Fatal("令牌补充后应恢复放行")
	}
}
