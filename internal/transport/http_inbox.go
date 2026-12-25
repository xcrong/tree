package transport

import "net/http"

// listInbox 返回未读顶层 Thread 摘要列表（按 DoneAt 倒序，形状与 listBranchThreads 同为数组 + X-Event-Cursor）。
func (s *Server) listInbox(w http.ResponseWriter, _ *http.Request) {
	cur := s.snapshotCursor()
	out := make([]threadSummaryDTO, 0)
	for _, t := range s.eng.ListInbox() {
		out = append(out, toThreadSummary(t))
	}
	writeSnapshot(w, http.StatusOK, cur, out)
}

// markSeen 清单条 Thread 未读：不存在 404，已读 no-op 仍 200（与 archive 的写 JSON 口径一致）。
func (s *Server) markSeen(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.eng.MarkThreadSeen(id); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// markAllSeen 清空全部未读顶层 Thread，逐条落盘并发 thread.seen。
func (s *Server) markAllSeen(w http.ResponseWriter, r *http.Request) {
	if _, err := s.eng.MarkAllThreadsSeen(); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}
