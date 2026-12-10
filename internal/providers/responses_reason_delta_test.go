package providers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 最小复现：网关以 response.reasoning_summary_text.delta 逐片推思考增量。
// 期望 sink 收到逐片 reasoning_summary_delta，收尾不再重发全量。
func TestResponsesStreamReasoningSummaryDeltaIncremental(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		frames := []struct{ event, data string }{
			{"response.output_item.added", `{"type":"response.output_item.added","item":{"type":"reasoning","id":"rs_1","summary":[]}}`},
			{"response.reasoning_summary_text.delta", `{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","delta":"先"}`},
			{"response.reasoning_summary_text.delta", `{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","delta":"想一下"}`},
			// done 带全量摘要：已有增量时不得双拼，收尾也不得重发。
			{"response.output_item.done", `{"type":"response.output_item.done","item":{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"先想一下"}]}}`},
			{"response.output_text.delta", `{"type":"response.output_text.delta","item_id":"msg_1","delta":"hi"}`},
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
	var deltas []string
	msg, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) {
		if e.Type == "reasoning_summary_delta" {
			deltas = append(deltas, e.Text)
		}
	})
	if err != nil {
		t.Fatalf("stream 失败: %v", err)
	}
	if strings.Join(deltas, "") != "先想一下" {
		t.Fatalf("增量未逐片透出，实际 deltas=%q", deltas)
	}
	if len(deltas) != 2 {
		t.Fatalf("收尾重发全量导致 double，期望 2 片实际 %d 片 %q", len(deltas), deltas)
	}
	found := ""
	for _, b := range msg.Blocks {
		if b.Kind == "reasoning_summary" {
			found += b.Text
		}
	}
	if found != "先想一下" {
		t.Fatalf("reasoning_summary 拼接错误: %q blocks=%+v", found, msg.Blocks)
	}
}

// 兜底：没流过增量、只有 done 全量时，收尾补发一次全量。
func TestResponsesStreamReasoningSummaryDoneFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		frames := []struct{ event, data string }{
			{"response.output_item.done", `{"type":"response.output_item.done","item":{"type":"reasoning","id":"rs_9","summary":[{"type":"summary_text","text":"兜底全量"}]}}`},
			{"response.completed", `{"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":1}}}`},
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
	var deltas []string
	msg, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) {
		if e.Type == "reasoning_summary_delta" {
			deltas = append(deltas, e.Text)
		}
	})
	if err != nil {
		t.Fatalf("stream 失败: %v", err)
	}
	if len(deltas) != 1 || deltas[0] != "兜底全量" {
		t.Fatalf("无增量时收尾应补发一次全量，实际 %q", deltas)
	}
	found := ""
	for _, b := range msg.Blocks {
		if b.Kind == "reasoning_summary" {
			found += b.Text
		}
	}
	if found != "兜底全量" {
		t.Fatalf("兜底摘要缺失: %q blocks=%+v", found, msg.Blocks)
	}
}
