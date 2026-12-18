package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 只发 added/done、不发 arguments 增量的网关：done 里的完整 arguments 必须兜底，
// 否则产出空参数的工具调用（下游以空参执行，报错难归因）。
func TestResponsesStreamArgsOnlyInItemDone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		frames := []struct{ event, data string }{
			{"response.output_item.added", `{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"list"}}`},
			{"response.output_item.done", `{"type":"response.output_item.done","item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"list","arguments":"{\"path\":\".\"}"}}`},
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
	msg, err := p.Stream(context.Background(), baseReq(), nil)
	if err != nil {
		t.Fatalf("stream 失败: %v", err)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("应产出 1 个 toolcall，实际 %+v", msg.Blocks)
	}
	if calls[0].Args != `{"path":"."}` {
		t.Fatalf("done 兜底 arguments 未生效: %q", calls[0].Args)
	}
}

// 增量已拼到完整 arguments 时，done 的 arguments 不得再叠加（防双拼出非法 JSON）。
func TestResponsesStreamArgsDeltaThenDoneNoDouble(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		frames := []struct{ event, data string }{
			{"response.output_item.added", `{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_2","call_id":"call_2","name":"list"}}`},
			{"response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","item_id":"fc_2","delta":"{\"path\":\".\"}"}`},
			{"response.output_item.done", `{"type":"response.output_item.done","item":{"type":"function_call","id":"fc_2","call_id":"call_2","name":"list","arguments":"{\"path\":\".\"}"}}`},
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
	msg, err := p.Stream(context.Background(), baseReq(), nil)
	if err != nil {
		t.Fatalf("stream 失败: %v", err)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 || calls[0].Args != `{"path":"."}` {
		t.Fatalf("增量+d错双拼: %+v", calls)
	}
}
