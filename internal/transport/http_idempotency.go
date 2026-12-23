package transport

import (
	"bytes"
	"net/http"
	"strings"
	"sync"
	"time"
)

// 命令幂等（客户端重试不能把同一条消息发两次）：
//
// 客户端在命令请求（prompt/steer/compact/fork）带 Idempotency-Key 时，
// 服务端按 (method, path, key) 缓存 (status, body) 十分钟（上限 1024 条，满了汰最旧）；
// 重复请求直接回放缓存、不再执行 handler。没带这个头的请求行为完全不变。
//
// 为何不缓存响应头：快照类响应带 X-Event-Cursor（首次请求时刻的事件游标），
// 若连同头一起回放十分钟，重试会拿到过期游标而漏事件；回放只重发状态码与体，
// 游标由客户端下次快照/SSE resync 重新对齐。
//
// 为何 archive 不挂幂等包装：它是目标态切换（archived true/false），
// 同 key 的归档→取消归档若回放首次「无操作成功」会吞掉反向切换（见 routes）。
//
// 为何键里要带 method+path：同一个 key 被客户端复用到别的路由上是另一回事（不同命令），
// 不能拿另一条命令的响应去回放。
//
// 为何只缓存 2xx：失败响应意味着没执行（404/400/409）或结果未知（5xx），
// 把失败冻十分钟会让「条件变了之后重试」永远失败（如先归档后发→409，取消归档后重试仍 409）。
//
// 已知边界：两个同 key 请求并发到达时可能双双未命中缓存而各执行一次（未做 in-flight 去重）；
// 客户端重试本质上是超时后的串行重发，不是并发风暴。
const (
	idempotencyTTL     = 10 * time.Minute
	idempotencyMaxKeys = 1024
)

// idemEntry 是一条已执行命令的响应快照（只存状态码与体，不存会过期的响应头）。
type idemEntry struct {
	status int
	body   []byte
	at     time.Time // 写入时间（TTL 与“汰最旧”都看它）
}

// idemCache 是幂等键缓存（零值不可用，用 newIdemCache）。
type idemCache struct {
	mu    sync.Mutex
	items map[string]idemEntry
}

func newIdemCache() *idemCache { return &idemCache{items: map[string]idemEntry{}} }

// get 取未过期的缓存项（过期的顺手摘掉）。
func (c *idemCache) get(key string, now time.Time) (idemEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[key]
	if !ok {
		return idemEntry{}, false
	}
	if now.Sub(e.at) >= idempotencyTTL {
		delete(c.items, key)
		return idemEntry{}, false
	}
	return e, true
}

// put 写入缓存：先清过期，再超容就汰最旧（at 最小）。
func (c *idemCache) put(key string, e idemEntry, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, v := range c.items {
		if now.Sub(v.at) >= idempotencyTTL {
			delete(c.items, k)
		}
	}
	if _, exists := c.items[key]; !exists && len(c.items) >= idempotencyMaxKeys {
		oldest := ""
		var oldestAt time.Time
		for k, v := range c.items {
			if oldest == "" || v.at.Before(oldestAt) {
				oldest, oldestAt = k, v.at
			}
		}
		if oldest != "" {
			delete(c.items, oldest)
		}
	}
	c.items[key] = e
}

// idempotent 包装命令 handler：带 Idempotency-Key 时按 (method, path, key) 缓存并回放响应，
// 不带时原样透传给 handler（零改变）。
func (s *Server) idempotent(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" {
			h(w, r)
			return
		}
		ck := r.Method + " " + r.URL.Path + " " + key
		now := time.Now()
		if e, ok := s.idem.get(ck, now); ok {
			// 回放：只重发状态码与体（不回放 X-Event-Cursor 等过期头），handler 不再跑。
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(e.status)
			_, _ = w.Write(e.body)
			return
		}
		// 首次：先收进缓冲，跑完再写回真实连接（既得到响应体待缓存，也照常回给客户端）。
		cw := &captureWriter{hdr: http.Header{}}
		h(cw, r)
		if cw.status == 0 {
			cw.status = http.StatusOK
		}
		if cw.status >= 200 && cw.status < 300 {
			// at 用「写进缓存」的时刻（不是请求进来的时刻）：compact 这种长命令跑 2 分钟，
			// 用开始时间会让实际缓存期短一大截。
			nowPut := time.Now()
			s.idem.put(ck, idemEntry{status: cw.status, body: append([]byte(nil), cw.body.Bytes()...), at: nowPut}, nowPut)
		}
		for k, vs := range cw.hdr {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(cw.status)
		_, _ = w.Write(cw.body.Bytes())
	}
}

// captureWriter 是只缓冲不发送的 ResponseWriter（idempotent 的首次执行用）。
type captureWriter struct {
	hdr    http.Header
	status int
	body   bytes.Buffer
}

func (c *captureWriter) Header() http.Header { return c.hdr }

func (c *captureWriter) WriteHeader(status int) {
	if c.status == 0 {
		c.status = status
	}
}

func (c *captureWriter) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	return c.body.Write(b)
}
