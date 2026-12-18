package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 官方 Anthropic 流式协议把 input/cache 计数放在 message_start.message.usage，
// message_delta.usage 常只带 output_tokens。合并后 InputTokens 才不是 0
// （engine 只认 usage 真值驱动阈值自动压缩与容量树，0 等于永久失效）。
func TestAnthropicUsageFromMessageStart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		frames := []struct{ event, data string }{
			{"message_start", `{"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":100,"cache_read_input_tokens":40,"cache_creation_input_tokens":10,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
			{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":7}}`},
		}
		fl, _ := w.(http.Flusher)
		for _, f := range frames {
			_, _ = w.Write([]byte("event: " + f.event + "\n"))
			_, _ = w.Write([]byte("data: " + f.data + "\n\n"))
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	defer srv.Close()
	p := NewAnthropicProvider(srv.URL, "m", "k", srv.Client())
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
	if n != 1 {
		t.Fatalf("usage 事件应只发 1 次，实际 %d 次", n)
	}
	if got.InputTokens != 150 || got.CachedTokens != 40 || got.OutputTokens != 7 {
		t.Fatalf("message_start 的 input/cache 未并入: %+v", got)
	}
	if msg.Text() != "hi" {
		t.Fatalf("正文解析回归: %q", msg.Text())
	}
}

// 整条流只在 message_start 给过 usage（无 message_delta usage）时，收尾仍要补贴一次，
// 否则返回值与前端都拿不到输入 token。
func TestAnthropicUsageOnlyInMessageStart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		frames := []struct{ event, data string }{
			{"message_start", `{"type":"message_start","message":{"id":"msg_2","usage":{"input_tokens":80,"cache_read_input_tokens":20,"output_tokens":1}}}`},
			{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`},
			{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`},
			{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		}
		fl, _ := w.(http.Flusher)
		for _, f := range frames {
			_, _ = w.Write([]byte("event: " + f.event + "\n"))
			_, _ = w.Write([]byte("data: " + f.data + "\n\n"))
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	defer srv.Close()
	p := NewAnthropicProvider(srv.URL, "m", "k", srv.Client())
	var got Usage
	n := 0
	if _, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) {
		if e.Type == "usage" {
			got = e.Usage
			n++
		}
	}); err != nil {
		t.Fatalf("stream 失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("收尾应补贴 1 次 usage，实际 %d 次", n)
	}
	if got.InputTokens != 100 || got.CachedTokens != 20 {
		t.Fatalf("收尾补贴 usage 口径错误: %+v", got)
	}
}
