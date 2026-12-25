package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Retry-After 按 RFC 9110：整数秒与 HTTP-date，负值/过去时间钳 0，超界钳 24h，非法回退。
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
		{"超上限钳 24h", "9999999", maxRetryAfterParse, true},
		{"溢出负整数钳零", "-9999999999999999999999999", 0, true},
		{"溢出整数钳 24h", "9999999999999999999999999", maxRetryAfterParse, true},
		{"HTTP-date 未来", now.Add(7 * time.Second).Format(http.TimeFormat), 7 * time.Second, true},
		{"HTTP-date 过去钳零", now.Add(-10 * time.Second).Format(http.TimeFormat), 0, true},
		{"HTTP-date 过远钳 24h", now.Add(48 * time.Hour).Format(http.TimeFormat), maxRetryAfterParse, true},
		{"RFC850 HTTP-date", now.Add(3 * time.Second).UTC().Format(time.RFC850), 3 * time.Second, true},
		{"非法值回退", "soon", 0, false},
		{"空值回退", "", 0, false},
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

// 429 的 Retry-After（HTTP-date）随 HTTPStatusError 上抛给 engine（provider 层不再自己睡），
// 并保持可重试分类；只发一次请求。
func TestPostSSECarriesRetryAfter(t *testing.T) {
	var calls atomic.Int32
	want := time.Now().Add(2 * time.Second).Truncate(time.Second).UTC()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", want.Format(http.TimeFormat))
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("rate limited"))
	}))
	defer srv.Close()
	_, err := postSSE(context.Background(), srv.Client(), srv.URL, nil, nil)
	if err == nil {
		t.Fatal("429 应返回错误")
	}
	if calls.Load() != 1 {
		t.Fatalf("provider 层不应重试，实际请求 %d 次", calls.Load())
	}
	if !IsRetryable(err) {
		t.Fatalf("429 应判可重试: %v", err)
	}
	ra := RetryAfter(err)
	if ra < 500*time.Millisecond || ra > 3*time.Second {
		t.Fatalf("Retry-After 应随错误上抛约 2s，实际 %s（err=%v）", ra, err)
	}
	if !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("错误文案应带状态码与截断 body: %v", err)
	}
}

// 超大 Retry-After 不阻塞（provider 层不睡）、原样上抛给 engine 按 MaxDelay 判 fail-fast。
func TestPostSSEHugeRetryAfterNoSleep(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	start := time.Now()
	_, err := postSSE(context.Background(), srv.Client(), srv.URL, nil, nil)
	if err == nil || !IsRetryable(err) {
		t.Fatalf("503 应判可重试，实际 %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("postSSE 不应自己等 Retry-After: %s", elapsed)
	}
	if ra := RetryAfter(err); ra != time.Hour {
		t.Fatalf("Retry-After 应原样上抛 3600s，实际 %s", ra)
	}
}

// response.failed 的 error 对象分类：只有服务端瞬时类可重试重放，确定性错误终态。
func TestResponseErrRetryable(t *testing.T) {
	for _, tc := range []struct {
		name string
		obj  any
		want bool
	}{
		{"server_error 可重试", map[string]any{"type": "server_error", "message": "boom"}, true},
		{"overloaded 可重试", map[string]any{"type": "overloaded_error"}, true},
		{"rate_limit 可重试", map[string]any{"code": "rate_limit_exceeded"}, true},
		{"服务端 500 码可重试", map[string]any{"code": "internal_server_error"}, true},
		{"invalid_request 终态", map[string]any{"type": "invalid_request_error", "code": "bad_param"}, false},
		{"content_policy 终态", map[string]any{"code": "content_policy_violation"}, false},
		{"insufficient_quota 终态", map[string]any{"code": "insufficient_quota"}, false},
		{"context_length 终态（交压缩）", map[string]any{"code": "context_length_exceeded"}, false},
		{"无 type/code 兑底可重试", map[string]any{"message": "gateway"}, true},
		{"字符串错误可重试", "gateway down", true},
		{"nil 可重试", nil, true},
	} {
		if got := responseErrRetryable(tc.obj); got != tc.want {
			t.Errorf("%s: responseErrRetryable=%v, want %v", tc.name, got, tc.want)
		}
	}
}

// 瞬时传输错误可重试、未标注错误终态。
func TestIsRetryableClassification(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"408 可重试", &HTTPStatusError{Status: 408}, true},
		{"429 可重试", &HTTPStatusError{Status: 429}, true},
		{"500 可重试", &HTTPStatusError{Status: 500}, true},
		{"529 可重试", &HTTPStatusError{Status: 529}, true},
		{"400 终态", &HTTPStatusError{Status: 400}, false},
		{"401 终态", &HTTPStatusError{Status: 401}, false},
		{"403 终态", &HTTPStatusError{Status: 403}, false},
		{"413 终态（交压缩）", &HTTPStatusError{Status: 413}, false},
		{"422 终态", &HTTPStatusError{Status: 422}, false},
		{"瞬时传输错误可重试", Transient(errors.New("dial tcp: no route to host")), true},
		{"SSE 解析失败可重试", Transient(errors.New("chat SSE 解析失败: unexpected EOF")), true},
		{"未标注错误终态", errors.New("provider boom"), false},
		{"nil 终态", nil, false},
	} {
		if got := IsRetryable(tc.err); got != tc.want {
			t.Errorf("%s: IsRetryable=%v, want %v", tc.name, got, tc.want)
		}
	}
}
