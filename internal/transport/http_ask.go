package transport

import (
	"encoding/json"
	"net/http"
)

// answerAsk 受理 ask_user 回答：{askId, optionIndex} 点选或 {askId, freeText} 自由输入。
// optionIndex 缺省 -1（自由输入）；校验与状态机在 engine.AnswerAsk，错误口径同 statusFor。
func (s *Server) answerAsk(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		AskID       string `json:"askId"`
		OptionIndex *int   `json:"optionIndex"`
		FreeText    string `json:"freeText"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	optionIndex := -1
	if req.OptionIndex != nil {
		optionIndex = *req.OptionIndex
	}
	if err := s.eng.AnswerAsk(id, req.AskID, optionIndex, req.FreeText); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}
