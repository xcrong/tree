package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// reasoning_done 协议回归：思考块结束必须在正文/工具增量之前单独下发全量思考，
// 前端才能立即把走马灯换成折叠思考块，而不是等整个 assistant 消息落盘。
func sseServer(t *testing.T, frames []struct{ event, data string }) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl, _ := w.(http.Flusher)
		for _, f := range frames {
			if f.event != "" {
				_, _ = w.Write([]byte("event: " + f.event + "\n"))
			}
			_, _ = w.Write([]byte("data: " + f.data + "\n\n"))
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func eventTypes(events []StreamEvent, want ...string) []StreamEvent {
	wantSet := make(map[string]bool, len(want))
	for _, w := range want {
		wantSet[w] = true
	}
	var out []StreamEvent
	for _, e := range events {
		if wantSet[e.Type] {
			out = append(out, e)
		}
	}
	return out
}

func TestChatReasoningDoneBeforeText(t *testing.T) {
	srv := sseServer(t, []struct{ event, data string }{
		{"", `{"choices":[{"delta":{"reasoning_content":"先"}}]}`},
		{"", `{"choices":[{"delta":{"reasoning_content":"想"}}]}`},
		{"", `{"choices":[{"delta":{"content":"答"}}]}`},
		{"", `[DONE]`},
	})
	p := NewChatProvider(srv.URL, "m", "k", srv.Client())
	var events []StreamEvent
	_, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) { events = append(events, e) })
	if err != nil {
		t.Fatalf("chat stream 失败: %v", err)
	}
	got := eventTypes(events, "reasoning_delta", "reasoning_done", "text_delta")
	if len(got) != 4 {
		t.Fatalf("期望 2 delta + 1 done + 1 text，实际 %+v", got)
	}
	if got[2].Type != "reasoning_done" || got[2].Text != "先想" {
		t.Fatalf("思考结束应下发全量 reasoning_done，实际 %+v", got[2])
	}
	if got[3].Type != "text_delta" || got[3].Text != "答" {
		t.Fatalf("reasoning_done 必须在正文之前，实际顺序 %+v", got)
	}
}

func TestChatReasoningDoneBeforeToolArgs(t *testing.T) {
	srv := sseServer(t, []struct{ event, data string }{
		{"", `{"choices":[{"delta":{"reasoning_content":"想"}}]}`},
		{"", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"exec","arguments":"{\"cmd\":\"ls\"}"}}]}}]}`},
		{"", `[DONE]`},
	})
	p := NewChatProvider(srv.URL, "m", "k", srv.Client())
	var events []StreamEvent
	_, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) { events = append(events, e) })
	if err != nil {
		t.Fatalf("chat stream 失败: %v", err)
	}
	got := eventTypes(events, "reasoning_delta", "reasoning_done", "tool_args_delta")
	if len(got) != 3 {
		t.Fatalf("期望 1 delta + 1 done + 1 tool_args，实际 %+v", got)
	}
	if got[1].Type != "reasoning_done" || got[1].Text != "想" {
		t.Fatalf("工具参数前应先下发 reasoning_done，实际 %+v", got)
	}
	if got[2].Type != "tool_args_delta" {
		t.Fatalf("reasoning_done 必须在工具参数之前，实际顺序 %+v", got)
	}
}

func TestAnthropicReasoningDoneOnBlockStop(t *testing.T) {
	srv := sseServer(t, []struct{ event, data string }{
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"先"}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"想"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text"}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"答"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":1}`},
	})
	p := NewAnthropicProvider(srv.URL, "m", "k", srv.Client())
	var events []StreamEvent
	_, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) { events = append(events, e) })
	if err != nil {
		t.Fatalf("anthropic stream 失败: %v", err)
	}
	got := eventTypes(events, "reasoning_delta", "reasoning_done", "text_delta")
	if len(got) != 4 {
		t.Fatalf("期望 2 delta + 1 done + 1 text，实际 %+v", got)
	}
	if got[2].Type != "reasoning_done" || got[2].Text != "先想" {
		t.Fatalf("content_block_stop 应下发全量 reasoning_done，实际 %+v", got[2])
	}
	if got[3].Type != "text_delta" || got[3].Text != "答" {
		t.Fatalf("reasoning_done 必须在正文之前，实际顺序 %+v", got)
	}
}

func TestResponsesReasoningSummaryDoneBeforeText(t *testing.T) {
	srv := sseServer(t, []struct{ event, data string }{
		{"response.output_item.added", `{"type":"response.output_item.added","item":{"type":"reasoning","id":"rs_1","summary":[]}}`},
		{"response.reasoning_summary_text.delta", `{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","delta":"先"}`},
		{"response.reasoning_summary_text.delta", `{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","delta":"想"}`},
		{"response.output_item.done", `{"type":"response.output_item.done","item":{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"先想"}]}}`},
		{"response.output_text.delta", `{"type":"response.output_text.delta","item_id":"msg_1","delta":"答"}`},
		{"response.completed", `{"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":2}}}`},
	})
	p := NewResponsesProvider(srv.URL, "m", "k", srv.Client())
	var events []StreamEvent
	_, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) { events = append(events, e) })
	if err != nil {
		t.Fatalf("responses stream 失败: %v", err)
	}
	got := eventTypes(events, "reasoning_summary_delta", "reasoning_summary_done", "text_delta")
	if len(got) != 4 {
		t.Fatalf("期望 2 delta + 1 done + 1 text，实际 %+v", got)
	}
	if got[2].Type != "reasoning_summary_done" || got[2].Text != "先想" {
		t.Fatalf("reasoning item done 应下发全量 summary_done，实际 %+v", got[2])
	}
	if got[3].Type != "text_delta" || got[3].Text != "答" {
		t.Fatalf("summary_done 必须在正文之前，实际顺序 %+v", got)
	}
}
