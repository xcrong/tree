package providers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// maxRetryAfterParse 是解析 Retry-After 的溢出上界（24h）：解析层不把超长配额窗口悄悄截短成
// 「可重试的短等待」，而是原样交给上层按重试策略的 MaxDelay 决断 fail-fast。
const maxRetryAfterParse = 24 * time.Hour

// HTTPStatusError 是 provider 返回非 200 状态的结构化错误：Error() 文案与旧口径逐字一致。
// 上层据此分类可重试性（408/429/5xx 可重试，其余 4xx 终态），并取 Retry-After 作权威等待。
type HTTPStatusError struct {
	URL        string
	Status     int
	Body       string
	RetryAfter time.Duration // 0 = 未提供
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("provider %s 返回 %d：%s", e.URL, e.Status, e.Body)
}

// TransientError 把传输层/流层瞬时错误标为可重试（连接失败、流中断、坏帧、空闲超时等）。
type TransientError struct{ Err error }

func (e *TransientError) Error() string { return e.Err.Error() }
func (e *TransientError) Unwrap() error { return e.Err }

// Transient 标注一个可重试的瞬时错误（nil 原样返回）。
func Transient(err error) error {
	if err == nil {
		return nil
	}
	return &TransientError{Err: err}
}

// IsRetryable 判错误类别是否可重试：只有显式标注的瞬时传输/流错误与 408/429/5xx 可重试；
// 其余 4xx 与未标注错误一律终态，立刻交给上层失败/压缩，不白烧重试预算。
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	var te *TransientError
	if errors.As(err, &te) {
		return true
	}
	var hs *HTTPStatusError
	if errors.As(err, &hs) {
		return retryableStatus(hs.Status)
	}
	return false
}

// RetryAfter 取 provider 显式给的等待时长（HTTP 429/5xx 响应的 Retry-After 头）：无则 0。
func RetryAfter(err error) time.Duration {
	var hs *HTTPStatusError
	if errors.As(err, &hs) {
		return hs.RetryAfter
	}
	return 0
}

// retryableStatus 是规范瞬时状态集：408 请求超时、429 限流、5xx 服务端错误。
func retryableStatus(status int) bool {
	return status == 408 || status == 429 || (status >= 500 && status < 600)
}

// parseRetryAfter 按 RFC 9110 解析整数秒或 HTTP-date：负数/过去时间钳 0，
// 超界（含溢出）钳 maxRetryAfterParse，无法解析返回 false 让调用方忽略该头。
func parseRetryAfter(ra string, now time.Time) (time.Duration, bool) {
	ra = strings.TrimSpace(ra)
	if ra == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(ra, 10, 64); err == nil {
		if secs <= 0 {
			return 0, true
		}
		if secs > int64(maxRetryAfterParse/time.Second) {
			return maxRetryAfterParse, true
		}
		return time.Duration(secs) * time.Second, true
	} else if errors.Is(err, strconv.ErrRange) {
		// 溢出：负号开头按 RFC 9110 负值钳 0（不能误判成超大配额窗口 24h fail-fast）。
		if strings.HasPrefix(ra, "-") {
			return 0, true
		}
		return maxRetryAfterParse, true
	}
	if t, err := http.ParseTime(ra); err == nil {
		wait := t.Sub(now)
		if wait <= 0 {
			return 0, true
		}
		if wait > maxRetryAfterParse {
			return maxRetryAfterParse, true
		}
		return wait, true
	}
	return 0, false
}
