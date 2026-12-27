package transport

import (
	"net/http"
)

// /btw 侧问 HTTP 层：GET 列表 / POST 起问或追问 / POST cancel 取消。
// 记录落 sidecar（<storeDir>/<th_ID>/btw/<recordID>.json），不进主消息流、不 bump Thread.Rev；
// 答案增量与终态走 SSE 的 thread.btw_delta / thread.btw_record。

// btwAskRequest 是 POST /api/threads/{id}/btw 的请求体：recordId 空=新 topic，非空=该 topic 的 follow-up。
type btwAskRequest struct {
	Question string `json:"question"`
	RecordID string `json:"recordId"`
}

// btwCancelRequest 是 POST /api/threads/{id}/btw/cancel 的请求体。
type btwCancelRequest struct {
	RecordID string `json:"recordId"`
}

// listBtw 返回该 Thread 的全部侧问 topic（首轮创建时间升序；空历史回 {"records":[]} 不 404）。
func (s *Server) listBtw(w http.ResponseWriter, r *http.Request) {
	recs, err := s.eng.ListBtw(r.PathValue("id"))
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"records": recs})
}

// askBtw 起一轮侧问（recordId 空=新 topic，非空=再追加一轮），200 + 已 checkpoint 的 running 记录。
func (s *Server) askBtw(w http.ResponseWriter, r *http.Request) {
	var req btwAskRequest
	if !decodeBody(w, r, &req) {
		return
	}
	rec, err := s.eng.AskBtw(r.PathValue("id"), req.RecordID, req.Question)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

// cancelBtw 取消在跑的侧问（空 body 视为 recordId 空），回 {"cancelled": bool}。
func (s *Server) cancelBtw(w http.ResponseWriter, r *http.Request) {
	var req btwCancelRequest
	if !decodeOptionalBody(w, r, &req) {
		return
	}
	ok, err := s.eng.CancelBtw(r.PathValue("id"), req.RecordID)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": ok})
}
