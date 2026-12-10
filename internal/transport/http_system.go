package transport

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// ---------- 在线更新（Updater 未注入时 501，由 main 组装） ----------

// getVersion 查更新：GET /api/version（?force=1 强制刷新，默认读 20 分钟缓存）。
func (s *Server) getVersion(w http.ResponseWriter, r *http.Request) {
	if s.upd == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("在线更新未启用"))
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

// postUpdate 执行更新：POST /api/update。无更新回 200 {alreadyUpToDate:true}
// （不 500）；真正更新成功后先写 200 再异步 ScheduleRestart（500ms 后原地重启，
// 不让重启掐掉响应）。
func (s *Server) postUpdate(w http.ResponseWriter, r *http.Request) {
	if s.upd == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("在线更新未启用"))
		return
	}
	res, err := s.upd.PerformUpdate(r.Context())
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, res)
	if res.Updated {
		go s.upd.ScheduleRestart()
	}
}

// postRollback 回滚到上版：POST /api/rollback。无 .backup 回 409 中文错。
func (s *Server) postRollback(w http.ResponseWriter, r *http.Request) {
	if s.upd == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("在线更新未启用"))
		return
	}
	res, err := s.upd.Rollback(r.Context())
	if err != nil {
		if strings.Contains(err.Error(), "备份") {
			writeErr(w, r, http.StatusConflict, err)
			return
		}
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, res)
	if res.Updated {
		go s.upd.ScheduleRestart()
	}
}

// events 是全局 SSE 流：data: {type,threadId?,parentThreadId?,branchId?,taskId?,callId?,payload,at}。
// 心跳 25s 防代理掐线；客户端断开即退订（bus.Unsubscribe 只摘除不 close）。
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, r, http.StatusInternalServerError, fmt.Errorf("SSE 不可用"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	sub := s.bus.Subscribe()
	defer s.bus.Unsubscribe(sub)
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-sub:
			raw, err := json.Marshal(fromEvent(ev))
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
