package transport

import "net/http"

// contextDTO 是 GET /api/threads/{id}/context 的响应体（全小写键）。
// Messages 为 len(req.Messages) 真值（0 也是真实条数），恒下发；
// Model/ProviderID 是绑定解析结果，解析不到时为空串，按省略下发（前端 ContextInfo 两字段本就可选）。
type contextDTO struct {
	Used        int    `json:"used"`
	Limit       int    `json:"limit"`
	LimitSource string `json:"limitSource"`
	Threshold   int    `json:"threshold"`
	Messages    int    `json:"messages"`
	Model       string `json:"model,omitempty"`
	ProviderID  string `json:"providerId,omitempty"`
}

// threadContext 返回该 Thread 的上下文用量：used 为服务端 usage 真值（上轮 InputTokens），
// 首轮前/压缩后为 0（前端按无真值展示）；不做本地估算拆解；不存在回 404，其余 Engine 错按 statusFor 映射。
func (s *Server) threadContext(w http.ResponseWriter, r *http.Request) {
	u, err := s.eng.ContextUsage(r.PathValue("id"))
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, contextDTO{
		Used:        u.Used,
		Limit:       u.Limit,
		LimitSource: u.LimitSource,
		Threshold:   u.Threshold,
		Messages:    u.Messages,
		Model:       u.Model,
		ProviderID:  u.ProviderID,
	})
}
