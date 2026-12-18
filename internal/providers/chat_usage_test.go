package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 网关把 usage 与最后一个 delta/finish_reason 放进同一 chunk 时，choices 不能被吞掉：
// 丢 finish_reason=length 会让 msg.Truncated 失真，被截断的回复不再续跑。
func TestChatUsageChunkKeepsChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"content":"前"}}]}` + "\n\n"))
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"content":"尾"},"finish_reason":"length"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":3}}}` + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	p := NewChatProvider(srv.URL, "m", "k", srv.Client())
	var got Usage
	n := 0
	msg, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) {
		if e.Type == "usage" {
			got = e.Usage
			n++
		}
	})
	if err != nil {
		t.Fatalf("stream 失败: %v", err)
	}
	if msg.Text() != "前尾" {
		t.Fatalf("usage chunk 里的 delta 被丢弃: %q", msg.Text())
	}
	if !msg.Truncated {
		t.Fatal("usage chunk 里的 finish_reason=length 被丢弃，截断标志失真")
	}
	if n != 1 {
		t.Fatalf("usage 事件应只发 1 次，实际 %d 次", n)
	}
	if got.InputTokens != 10 || got.OutputTokens != 5 || got.CachedTokens != 3 {
		t.Fatalf("usage 口径错误: %+v", got)
	}
}

// usage 与 tool_calls arguments 增量同 chunk：参数增量必须照常拼进 toolcall。
func TestChatUsageChunkKeepsToolArgs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"read","arguments":"{\"path\":"}}]}}]}` + "\n\n"))
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\".\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":7,"completion_tokens":4}}` + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	p := NewChatProvider(srv.URL, "m", "k", srv.Client())
	msg, err := p.Stream(context.Background(), baseReq(), nil)
	if err != nil {
		t.Fatalf("stream 失败: %v", err)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 || calls[0].Args != `{"path":"."}` {
		t.Fatalf("usage chunk 里的工具参数增量被丢弃: %+v", calls)
	}
}
