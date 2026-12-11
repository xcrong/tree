package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 回归：默认流式客户端不得带全局 Timeout（会掐 SSE body 流）。
func TestStreamClientNoGlobalTimeout(t *testing.T) {
	c := httpClientOrDefault(nil)
	if c.Timeout != 0 {
		t.Fatalf("流式客户端全局 Timeout 应为 0，实际 %s", c.Timeout)
	}
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("默认 Transport 应为 *http.Transport，实际 %T", c.Transport)
	}
	if tr.ResponseHeaderTimeout != streamHeaderTimeout {
		t.Fatalf("首字节超时应为 %s，实际 %s", streamHeaderTimeout, tr.ResponseHeaderTimeout)
	}
	// 非 nil 沿用（httptest 客户端不强制改写）。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	if got := httpClientOrDefault(srv.Client()); got != srv.Client() {
		t.Fatal("非 nil 客户端应原样沿用")
	}
}

// 回归：空闲 stall 应报空闲超时，而非等全局 Timeout 才掐。
func TestScanIdleTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		// 首字节后 stall：什么都不发，靠空闲超时兜底。
		time.Sleep(500 * time.Millisecond)
	}))
	defer srv.Close()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	start := time.Now()
	err = scanSSECtx(context.Background(), resp.Body, 100*time.Millisecond, func(sseEvent) {})
	if err == nil || !strings.Contains(err.Error(), "空闲超时") {
		t.Fatalf("stall 应报空闲超时，实际 %v", err)
	}
	if elapsed := time.Since(start); elapsed > 400*time.Millisecond {
		t.Fatalf("空闲超时应快速返回，实际 %s", elapsed)
	}
}

// 稳定 trickle（每 50ms 一帧）不得被空闲超时误杀：有数据就重置。
func TestScanSteadyStreamSurvives(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl, _ := w.(http.Flusher)
		for i := 0; i < 5; i++ {
			_, _ = w.Write([]byte("data: {\"a\":1}\n\n"))
			fl.Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	defer srv.Close()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	n := 0
	err = scanSSECtx(context.Background(), resp.Body, 500*time.Millisecond, func(se sseEvent) { n++ })
	if err != nil {
		t.Fatalf("稳定流不应超时: %v", err)
	}
	if n != 5 {
		t.Fatalf("应收到 5 帧，实际 %d", n)
	}
}

// 总上限：父无 deadline 时给 10min；父更紧时尊重父。
func TestWithStreamTimeout(t *testing.T) {
	ctx, cancel := withStreamTimeout(context.Background())
	defer cancel()
	dl, ok := ctx.Deadline()
	if !ok {
		t.Fatal("无父 deadline 时应加总上限")
	}
	if time.Until(dl) > streamTotalTimeout+time.Second {
		t.Fatalf("总上限应约 %s，实际 %s", streamTotalTimeout, time.Until(dl))
	}
	short, scancel := context.WithTimeout(context.Background(), time.Second)
	defer scancel()
	ctx2, cancel2 := withStreamTimeout(short)
	defer cancel2()
	dl2, ok := ctx2.Deadline()
	if !ok {
		t.Fatal("父有 deadline 时应保留")
	}
	if time.Until(dl2) > 2*time.Second {
		t.Fatalf("父更紧时应尊重父，实际 %s", time.Until(dl2))
	}
}

// 回归：心跳保活（":" 行/空行）不得重置空闲计时——网关靠心跳撑住的 stall
// 照样要在 idleTimeout 内判死，不能拖到 total 上限（th_157 现场：edit 后
// provider Stream 被 hold 5 分钟+，全靠心跳续命）。
func TestScanHeartbeatDoesNotResetIdle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl, _ := w.(http.Flusher)
		// 只发心跳和空行，不发任何 data：旧口径下 idle 被无限续命。
		for i := 0; i < 20; i++ {
			_, _ = w.Write([]byte(": heartbeat\n\n"))
			fl.Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	defer srv.Close()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	start := time.Now()
	err = scanSSECtx(context.Background(), resp.Body, 150*time.Millisecond, func(sseEvent) {})
	if err == nil || !strings.Contains(err.Error(), "空闲超时") {
		t.Fatalf("纯心跳流应报空闲超时，实际 %v", err)
	}
	if elapsed := time.Since(start); elapsed > 600*time.Millisecond {
		t.Fatalf("空闲超时应快速返回，实际 %s", elapsed)
	}
}
