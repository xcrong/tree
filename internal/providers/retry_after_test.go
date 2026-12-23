package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Retry-After 按 RFC 9110：整数秒与 HTTP-date，负值/过去时间钳 0，超大值钳上限，非法回退 backoff。
func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2025, 10, 21, 7, 28, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		ra   string
		want time.Duration
		ok   bool
	}{
		{"整数秒", "5", 5 * time.Second, true},
		{"零秒", "0", 0, true},
		{"负数钳零", "-30", 0, true},
		{"超大秒钳上限", "600", maxRetryAfterWait, true},
		{"溢出整数钳上限", "9999999999999999999999999", maxRetryAfterWait, true},
		{"HTTP-date 未来", now.Add(7 * time.Second).Format(http.TimeFormat), 7 * time.Second, true},
		{"HTTP-date 过去钳零", now.Add(-10 * time.Second).Format(http.TimeFormat), 0, true},
		{"HTTP-date 过远钳上限", now.Add(2 * time.Hour).Format(http.TimeFormat), maxRetryAfterWait, true},
		{"RFC850 HTTP-date", now.Add(3 * time.Second).UTC().Format(time.RFC850), 3 * time.Second, true},
		{"非法值回退 backoff", "soon", 0, false},
		{"空值回退 backoff", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseRetryAfter(tc.ra, now)
			if ok != tc.ok {
				t.Fatalf("parseRetryAfter(%q) ok=%v, want %v", tc.ra, ok, tc.ok)
			}
			if ok && (got < tc.want-500*time.Millisecond || got > tc.want+500*time.Millisecond) {
				t.Fatalf("parseRetryAfter(%q)=%s, want ~%s", tc.ra, got, tc.want)
			}
		})
	}
}

// 集成口径：429 的 HTTP-date 被真正用于退避，而非落回默认 500ms backoff。
func TestPostSSEHTTPDateRetryAfter(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", time.Now().Add(2*time.Second).Truncate(time.Second).UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte("rate limited"))
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte("data: {}\n\n"))
	}))
	defer srv.Close()
	start := time.Now()
	resp, err := postSSE(context.Background(), srv.Client(), srv.URL, nil, nil)
	if err != nil {
		t.Fatalf("postSSE 失败: %v", err)
	}
	defer resp.Body.Close()
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("HTTP-date Retry-After 未被采用（回退了 500ms backoff？）: %s", elapsed)
	}
	if calls.Load() != 2 {
		t.Fatalf("应重试 1 次共 2 次请求，实际 %d", calls.Load())
	}
}

// 超大 Retry-After 应钳到 60s，不得阻塞到 10min 总超时；用短 ctx 验证退避 > ctx 超时即退出。
func TestPostSSEHugeRetryAfterClamped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := postSSE(ctx, srv.Client(), srv.URL, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "context") {
		t.Fatalf("超长退避中应随 ctx 退出，实际 %v", err)
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("超大 Retry-After 未按上界退避并迅速响应取消: %s", elapsed)
	}
}
