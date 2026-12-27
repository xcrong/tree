package transport

import (
	"net"
	"sync"
	"time"
)

// 前端日志通道限速：坏页面/异常循环可无限 POST /api/client-log，故按全局令牌桶 +
// 每来源（remote addr host）令牌桶双上限丢弃超限请求；超限时只按窗口汇总一条日志，
// 不为每条丢弃刷屏。不信任 X-Forwarded-For（可伪造），反代场景仍由全局桶兜底。
const (
	clientLogGlobalRate  = 20.0 // 全局持续 20 条/秒
	clientLogGlobalBurst = 60.0 // 全局瞬时容忍 60 条
	clientLogSourceRate  = 1.0  // 每来源持续 ≈60 条/分钟（与前端 30s 去重同量级）
	clientLogSourceBurst = 20.0 // 每来源瞬时容忍 20 条
	clientLogSourcesMax  = 512  // 来源表上限，防 IP 漂移撑爆内存
	clientLogReportEvery = 30 * time.Second
)

type logTokenBucket struct {
	tokens float64
	last   time.Time
}

func (b *logTokenBucket) allow(now time.Time, rate, burst float64) bool {
	if b.last.IsZero() {
		b.tokens = burst
	} else if dt := now.Sub(b.last); dt > 0 {
		b.tokens += dt.Seconds() * rate
		if b.tokens > burst {
			b.tokens = burst
		}
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

type clientLogLimiter struct {
	mu         sync.Mutex
	global     logTokenBucket
	sources    map[string]*logTokenBucket
	dropped    int
	lastReport time.Time
}

func newClientLogLimiter() *clientLogLimiter {
	return &clientLogLimiter{sources: make(map[string]*logTokenBucket)}
}

// admit 放行返回 (true, 0)；超限丢弃返回 (false, 本汇总窗口累计丢弃数)，
// 仅到达上报窗口时 dropped>0，由调用方打一条汇总日志。
func (l *clientLogLimiter) admit(source string, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.global.allow(now, clientLogGlobalRate, clientLogGlobalBurst) {
		b := l.sources[source]
		if b == nil {
			if len(l.sources) >= clientLogSourcesMax {
				for k, sb := range l.sources {
					if now.Sub(sb.last) > time.Minute {
						delete(l.sources, k)
					}
				}
				if len(l.sources) >= clientLogSourcesMax {
					l.sources = make(map[string]*logTokenBucket)
				}
			}
			b = &logTokenBucket{}
			l.sources[source] = b
		}
		if b.allow(now, clientLogSourceRate, clientLogSourceBurst) {
			return true, 0
		}
	}
	l.dropped++
	if l.lastReport.IsZero() || now.Sub(l.lastReport) >= clientLogReportEvery {
		n := l.dropped
		l.dropped, l.lastReport = 0, now
		return false, n
	}
	return false, 0
}

// clientLogSource 取 remote addr 的 host 段作来源键（忽略端口，避免短连接端口漂移）。
func clientLogSource(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil && host != "" {
		return host
	}
	return remoteAddr
}
