package providers

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 上游发完一段可解析 JSON 后异常断连，Body 读错误必须按拉取失败处理，
// 不能把截断结果当完整 upstream 模型列表返回。
func TestFetchModelsFullBodyReadError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "100000")
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
		w.(http.Flusher).Flush()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer srv.Close()
	infos, err := FetchModelsFull(CustomProvider{ID: "gw", BaseURL: srv.URL, APIKey: "secret"})
	if err == nil {
		t.Fatalf("Body 读取失败应返回 error，实际拿到列表 %+v", infos)
	}
	if len(infos) != 0 {
		t.Fatalf("失败时不应返回截断模型列表: %+v", infos)
	}
}
