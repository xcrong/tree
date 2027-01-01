package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/logging"
)

// ---------- 在线更新（Updater 未注入时 501，由 main 组装） ----------

// getVersion 查更新：GET /api/version（?force=1 强制刷新，默认读 20 分钟缓存）。
func (s *Server) getVersion(w http.ResponseWriter, r *http.Request) {
	if !s.requireUpdater(w, r) {
		return
	}
	force := r.URL.Query().Get("force") == "1"
	info, err := s.upd.CheckUpdate(r.Context(), force)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// postUpdate 启动更新：POST /api/update。事件驱动口径——请求只负责启动，立即回 202；
// 下载/校验/替换/重启全在后端独立完成（不绑请求 context，前端断开不取消），
// 进度与结果经 SSE update.progress 推前端，断开重连查 GET /api/update/progress。
func (s *Server) postUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireUpdater(w, r) {
		return
	}
	upd := s.upd
	go func() {
		res, err := upd.PerformUpdate(context.Background())
		if err == nil && res.Updated {
			upd.ScheduleRestart()
		}
	}()
	writeJSON(w, http.StatusAccepted, UpdateResult{Message: "更新已开始"})
}

// getUpdateProgress 查更新进度：GET /api/update/progress。POST /api/update 在途期间
// 前端轮询它画下载进度条；无在途更新回 phase=idle。
func (s *Server) getUpdateProgress(w http.ResponseWriter, r *http.Request) {
	if !s.requireUpdater(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, s.upd.UpdateProgress())
}

// postRollback 回滚到上版：POST /api/rollback。无 .backup 回 409 中文错。
func (s *Server) postRollback(w http.ResponseWriter, r *http.Request) {
	if !s.requireUpdater(w, r) {
		return
	}
	res, err := s.upd.Rollback(r.Context())
	if err != nil {
		if errors.Is(err, ErrNoBackup) {
			writeErr(w, r, http.StatusConflict, err)
			return
		}
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, res)
	if res.Updated {
		s.upd.ScheduleRestart()
	}
}

// ---------- SSE 游标与快照游标头 ----------

// ssePingInterval 是 SSE 空闲心跳间隔（比常见的 30s 代理超时留余量，防代理掐线）。
const ssePingInterval = 25 * time.Second

// formatCursor 把游标格式化为线上形式 "<epoch>-<seq>"（SSE 帧的 id: 与 X-Event-Cursor 同形）。
func formatCursor(c Cursor) string { return fmt.Sprintf("%s-%d", c.Epoch, c.Seq) }

// parseCursor 解 "<epoch>-<seq>"；任何不合法形态（空/无分隔/seq 非数字）都按零值处理：
// 零值游标就是「不可续传」，服务端先发 resync 帧，不用单独的错误路径。
func parseCursor(s string) Cursor {
	s = strings.TrimSpace(s)
	i := strings.LastIndex(s, "-")
	if i <= 0 || i == len(s)-1 {
		return Cursor{}
	}
	seq, err := strconv.ParseUint(s[i+1:], 10, 64)
	if err != nil {
		return Cursor{}
	}
	return Cursor{Epoch: s[:i], Seq: seq}
}

// sseCursor 取本次连接想要续传的游标：Last-Event-ID 头（EventSource 自动带）优先，
// 其次查询参数 since=<epoch>-<seq>（自建客户端/测试），都没有就是零值。
func sseCursor(r *http.Request) Cursor {
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		return parseCursor(v)
	}
	if v := r.URL.Query().Get("since"); v != "" {
		return parseCursor(v)
	}
	return Cursor{}
}

// resyncReason 说明为何不可续传（只作前端日志/提示，不参与逻辑）。
// 判定与 EventBus.SubscribeSince 同源：零值游标 / epoch 变了（服务端重启）/ 其余视为被窗口淘汰。
func resyncReason(c, head Cursor) string {
	switch {
	case c.Seq == 0:
		// 零值游标（含 <epoch>-0）= 未知游标，按不可续传处理，与 SubscribeSince 同语义。
		return "unknown"
	case c.Epoch != head.Epoch:
		return "epoch"
	default:
		return "evicted"
	}
}

// resyncFrame 是 resync 控制帧的 data 载荷：cursor 是本次订阅的起点，
// 前端据此全量刷新状态并记住新游标（与快照头的坐标系一致）。
type resyncFrame struct {
	Cursor string `json:"cursor"`
	Reason string `json:"reason"`
}

// writeSSEResync 写一帧具名事件 event: resync（全流唯一的具名事件，业务事件仍是默认 message）。
// 同时带 id: 行：否则浏览器记住的 Last-Event-ID 会停在上一帧业务事件上，
// 「连接内 gap resync → 随后断线重连」会回过期的游标再吃一帧 resync。
func writeSSEResync(w io.Writer, flusher http.Flusher, cur Cursor, reason string) {
	raw, err := json.Marshal(resyncFrame{Cursor: formatCursor(cur), Reason: reason})
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "id: %s\nevent: resync\ndata: %s\n\n", formatCursor(cur), raw)
	flusher.Flush()
}

// snapshotCursor 在**读状态之前**取快照游标（X-Event-Cursor 的值）。
// 顺序不能反：先读状态再取 Head 会把「读完之后、取 Head 之前」的变更算进游标，
// 前端拿着这个游标续传就永远漏掉那几条事件。
func (s *Server) snapshotCursor() Cursor { return s.bus.Head() }

// writeSnapshot 写快照响应并带上游标头 X-Event-Cursor：
// 前端拿快照 + 游标后，用游标续传 /api/events，两边在同一个坐标系里（不漏事件）。
func writeSnapshot(w http.ResponseWriter, status int, cur Cursor, v any) {
	w.Header().Set("X-Event-Cursor", formatCursor(cur))
	writeJSON(w, status, v)
}

// events 是全局 SSE 流。
//
// 帧格式：业务事件是默认 message 事件，带 id: <epoch>-<seq>（EventSource 自动回带
// Last-Event-ID 给断线续传）：
//
//	id: <epoch>-<seq>
//	data: {"v":1,"seq":..,"epoch":"..","rev":..,"baseRev":..,"type":"thread.*",...,"payload":..,"at":".."}
//
// 游标不可续传（首次连接 / 服务端重启 / 落后窗口）时先写一帧具名 event: resync，
// 随后从当前 head 起实时推送；订阅者太慢被窗口淘汰（Next 报 gap）时在同一连接内
// 再发一帧 resync 并重新 SubscribeSince，不断连接。
// 空闲 25s 发 : ping 心跳防代理掐线；客户端断开即 Close 订阅。
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, r, http.StatusInternalServerError, fmt.Errorf("SSE 不可用"))
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	cur := sseCursor(r)
	sub, resync := s.bus.SubscribeSince(cur)
	defer func() { sub.Close() }() // 闭包取最新的 sub（gap 后会换一个）
	if resync {
		// 报订阅的实际起点（不是另外取的 head）：两者之间发布的事件本订阅不投递。
		start := sub.Start()
		writeSSEResync(w, flusher, start, resyncReason(cur, start))
	}
	for {
		// 单次等待只限时 25s：超时即发 : ping 心跳（事件流中断才会真返回）。
		waitCtx, cancel := context.WithTimeout(r.Context(), ssePingInterval)
		ev, gap, ok := sub.Next(waitCtx)
		cancel()
		if !ok {
			if gap {
				// 订阅太慢被窗口淘汰：同一连接内 resync 后从当前 head 重新订阅，不断连接。
				sub.Close()
				sub, _ = s.bus.SubscribeSince(s.bus.Head())
				writeSSEResync(w, flusher, sub.Start(), "evicted")
				continue
			}
			if r.Context().Err() != nil {
				return // 客户端断开
			}
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
			continue
		}
		raw, err := json.Marshal(fromEvent(ev))
		if err != nil {
			continue
		}
		_, _ = fmt.Fprintf(w, "id: %s\ndata: %s\n\n", formatCursor(Cursor{Epoch: ev.Epoch, Seq: ev.Seq}), raw)
		flusher.Flush()
	}
}

// postClientLog 接收前端日志（web/src/log.ts）：校验后写入统一落盘日志，
// event=frontend.<name>（如 frontend.api.http_error），detail/path 作附加字段；
// 非法 level/event 回落 warn/frontend_log，字段截断，body 上限 8KB，密钥禁止经此通道上传。
// 全局 + 每来源限速（见 client_log_limit.go）：超限丢弃回 429 并按窗口汇总一条告警，
// 前端忽略本通道响应状态，故不破坏既有契约。
func (s *Server) postClientLog(w http.ResponseWriter, r *http.Request) {
	if ok, dropped := s.clientLogs.admit(clientLogSource(r.RemoteAddr), time.Now()); !ok {
		if dropped > 0 {
			slog.Warn("前端日志超限已丢弃", "event", "frontend_log_throttled",
				"dropped", dropped, "window", clientLogReportEvery.String())
		}
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	var body struct {
		Level   string `json:"level"`
		Event   string `json:"event"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
		Path    string `json:"path"`
	}
	if !decodeJSONBody(w, r, &body, 8<<10, false) {
		return
	}
	level := slog.LevelWarn
	switch strings.ToLower(strings.TrimSpace(body.Level)) {
	case "debug":
		level = slog.LevelDebug
	case "info":
		level = slog.LevelInfo
	case "error":
		level = slog.LevelError
	}
	event := strings.TrimSpace(body.Event)
	if !validClientLogEvent(event) {
		event = "frontend_log"
	}
	msg := logging.HeadRunes(strings.TrimSpace(body.Message), 500)
	if msg == "" {
		msg = "frontend log"
	}
	slog.Log(r.Context(), level, msg,
		"event", "frontend."+event,
		"detail", logging.HeadRunes(body.Detail, 2000),
		"path", logging.HeadRunes(body.Path, 300),
	)
	w.WriteHeader(http.StatusNoContent)
}

func validClientLogEvent(v string) bool {
	if v == "" || len(v) > 64 {
		return false
	}
	for _, c := range v {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-' {
			continue
		}
		return false
	}
	return true
}
