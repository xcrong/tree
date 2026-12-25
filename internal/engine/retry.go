package engine

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/xcrong/tree/internal/providers"
)

// RetryPolicy 是 provider 调用的可恢复错误重试策略（session 级，统一由 engine 持有，
// 启动按 [defaults] 注入）：provider 层只分类错误，退避/预算/等待全在这里一处。
type RetryPolicy struct {
	Enabled    bool
	MaxRetries int           // 首次失败后的最大重试次数（0=只发一次）
	BaseDelay  time.Duration // 指数退避的基数
	MaxDelay   time.Duration // 单次等待上限（0=无上限）：超限 fail-fast，不等数小时配额窗口
}

const (
	// retryBackoffCap 是单次退避封顶：覆盖 ~2 分钟级的断网窗口（20 次重试）又不让重试间隔长到像卡死。
	retryBackoffCap = 8 * time.Second
	// retryJitterRatio 是向下 jitter 幅度（0~25%）：打散多端/多 Thread 同时重试的惊群。
	retryJitterRatio = 0.25
)

// DefaultRetryPolicy 是未配置时的重试策略：开启、最多 20 次重试、500ms 起指数退避封顶 8s、
// 单次等待上限 5min（超限 fail-fast）。20 次重试总窗口约 2.5 分钟，覆盖 WiFi 断线/切热点。
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		Enabled:    true,
		MaxRetries: 20,
		BaseDelay:  500 * time.Millisecond,
		MaxDelay:   5 * time.Minute,
	}
}

// SetRetryPolicy 热更新重试策略（启动按 [defaults] 注入）：在跑的这次 Stream 及其退避循环
// 已在入口快照策略、不热更，下一次迭代或新 turn 生效。
func (e *Engine) SetRetryPolicy(p RetryPolicy) {
	e.retryCfg.Store(p)
}

// SetRetryEnabled 热开关自动重试（providerctl 落盘 [defaults].retry_enabled 后经 hooks 调用）：
// 其余字段保持当前值，只改开关。
func (e *Engine) SetRetryEnabled(on bool) {
	p := e.retryPolicy()
	p.Enabled = on
	e.retryCfg.Store(p)
}

// retryPolicy 取当前重试策略快照（atomic.Value 未注入时回落默认）。
func (e *Engine) retryPolicy() RetryPolicy {
	if p, ok := e.retryCfg.Load().(RetryPolicy); ok {
		return p
	}
	return DefaultRetryPolicy()
}

// retryBlockedByOverflow 判错误是否属于 context 穿透：它不进重试预算，直接交给
// handleProviderFailure 的强制压缩（重试同一超长请求只会同样失败）。
// 排除 ctx deadline/cancel 类错误：其文案带 context 字眼，但那是传输层超时，属于可重试。
func retryBlockedByOverflow(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	return isContextOverflow(err)
}

// retryWait 计算第 attempt 次重试（0-based：attempt=0 是首次失败后的等待）的等待时长：
//   - 指数退避：base×2^attempt，封顶 8s，再乘向下 jitter（1 - rand×0.25）；
//   - provider 显式 Retry-After（>0）优先于退避，但仍受 MaxDelay 上限约束；
//   - 超过策略 MaxDelay（>0 时）返回 ok=false：fail-fast，不拿长等待挂住 Thread。
func retryWait(p RetryPolicy, attempt int, err error) (time.Duration, bool) {
	wait := retryBackoffDelay(p.BaseDelay, attempt+1)
	if ra := providers.RetryAfter(err); ra > 0 {
		wait = ra
	}
	if p.MaxDelay > 0 && wait > p.MaxDelay {
		return wait, false
	}
	return wait, true
}

// retryBackoffDelay 计算第 attempt 次重试（1-based）的退避：base×2^(attempt-1) 封顶 8s，
// 向下 jitter 0~25%（只缩短不放大，上限可预期）。
func retryBackoffDelay(base time.Duration, attempt int) time.Duration {
	if base <= 0 {
		base = 500 * time.Millisecond
	}
	d := base
	for i := 1; i < attempt && d < retryBackoffCap; i++ {
		d *= 2
	}
	if d > retryBackoffCap || d <= 0 {
		d = retryBackoffCap
	}
	return time.Duration(float64(d) * (1 - rand.Float64()*retryJitterRatio))
}

// sleepCtx 等 wait 或 ctx 取消：返回 false 表示等待中被取消（调用方须当场收尾）。
func sleepCtx(ctx context.Context, wait time.Duration) bool {
	if wait <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
