package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 乱序回归：delta 先于 added 到达时仍能对齐 call_id/name。
// 参考 testdata/responses.sse.jsonl 的正常顺序，本用例把首个 delta 提前。
func TestResponsesStreamOutOfOrderDeltaFirst(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		frames := []struct{ event, data string }{
			{"response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","item_id":"fc_9","delta":"{\"path\":"}`},
			{"response.output_item.added", `{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_9","call_id":"call_9","name":"list"}}`},
			{"response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","item_id":"fc_9","delta":"\".\"}"}`},
			{"response.completed", `{"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":2}}}`},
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
	p := NewResponsesProvider(srv.URL, "m", "k", srv.Client())
	var firstDeltaID string
	seen := 0
	msg, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) {
		if e.Type == "tool_args_delta" && seen == 0 {
			seen++
			firstDeltaID = e.ToolID
		}
	})
	if err != nil {
		t.Fatalf("乱序 stream 失败: %v", err)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("乱序应产出 1 个 toolcall，实际 %+v", msg.Blocks)
	}
	if calls[0].ToolID != "call_9" || calls[0].Name != "list" {
		t.Fatalf("乱序 call_id/name 对齐错误: %+v", calls[0])
	}
	if calls[0].Args != `{"path":"."}` {
		t.Fatalf("乱序 arguments 拼接错误: %q", calls[0].Args)
	}
	if firstDeltaID != "fc_9" {
		t.Fatalf("call_id 未到时应用 item_id 占位，实际首个 delta ToolID=%q", firstDeltaID)
	}
}

// 缺 call_id 回退关闭：added 永不到、只有 delta 时收尾跳过该 toolcall，不回退 item_id。
func TestResponsesStreamMissingCallIDSkipped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("event: response.function_call_arguments.delta\n"))
		_, _ = w.Write([]byte(`data: {"type":"response.function_call_arguments.delta","item_id":"fc_orphan","delta":"xyz"}` + "\n\n"))
		_, _ = w.Write([]byte("event: response.completed\n"))
		_, _ = w.Write([]byte(`data: {"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":1}}}` + "\n\n"))
	}))
	defer srv.Close()
	p := NewResponsesProvider(srv.URL, "m", "k", srv.Client())
	msg, err := p.Stream(context.Background(), baseReq(), nil)
	if err != nil {
		t.Fatalf("stream 失败: %v", err)
	}
	if len(msg.ToolCalls()) != 0 {
		t.Fatalf("缺 call_id 应跳过，实际 %+v", msg.ToolCalls())
	}
}
