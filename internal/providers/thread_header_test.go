package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestStreamSendsThreadIDHeader 三协议一致：ThreadID 非空带 x-thread-id 头、空则不带。
// 同Thread各轮固定靠调用方填同一 th_ ID；此处只锁头部口径。
func TestStreamSendsThreadIDHeader(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("x-thread-id")
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
	}))
	defer srv.Close()

	provs := []struct {
		name string
		p    Provider
	}{
		{"chat", NewChatProvider(srv.URL, "m", "k", srv.Client())},
		{"responses", NewResponsesProvider(srv.URL, "m", "k", srv.Client())},
		{"anthropic", NewAnthropicProvider(srv.URL, "m", "k", srv.Client())},
	}
	for _, tc := range provs {
		req := baseReq()
		req.ThreadID = "th_42"
		if _, err := tc.p.Stream(context.Background(), req, nil); err != nil {
			t.Fatalf("%s stream 失败: %v", tc.name, err)
		}
		if got != "th_42" {
			t.Fatalf("%s 应带 x-thread-id=th_42，实际 %q", tc.name, got)
		}

		req.ThreadID = ""
		if _, err := tc.p.Stream(context.Background(), req, nil); err != nil {
			t.Fatalf("%s stream（无Thread）失败: %v", tc.name, err)
		}
		if got != "" {
			t.Fatalf("%s 空 ThreadID 不应带头，实际 %q", tc.name, got)
		}
	}
}
