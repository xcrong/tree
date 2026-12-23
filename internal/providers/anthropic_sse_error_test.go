package providers

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// anthropicSSETestServer 按 data 行流出各帧，不依赖其他协议测试的辅助函数。
func anthropicSSETestServer(frames ...string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		var b bytes.Buffer
		for _, f := range frames {
			b.WriteString("data: " + f + "\n\n")
		}
		_, _ = w.Write(b.Bytes())
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
	}))
}

// 回归：anthropic 非法 JSON 帧不得静默吞掉、当成功结束，须 Warn+ 并经 streamErr 同口径上抛。
func TestAnthropicStreamInvalidJSONFrame(t *testing.T) {
	srv := anthropicSSETestServer(`{not-json}`)
	defer srv.Close()
	logs := captureProviderLogs(t)
	p := NewAnthropicProvider(srv.URL, "m", "k", srv.Client())
	var events []StreamEvent
	_, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) { events = append(events, e) })
	if err == nil || !strings.Contains(err.Error(), "anthropic SSE 解析失败") {
		t.Fatalf("非法帧应报 anthropic SSE 解析失败，实际 %v", err)
	}
	if !logs.has("anthropic SSE 帧解码失败", slog.LevelWarn, nil) || !logs.has("anthropic SSE 解析失败", slog.LevelWarn, nil) {
		t.Fatalf("解码失败应至少记 Warn 日志并经 streamErr 上报，实际记录 %+v", logs.records)
	}
	for _, r := range logs.records {
		if r.Message == "anthropic 成功" {
			t.Fatal("非法帧不得记 anthropic 成功")
		}
	}
	for _, e := range events {
		if e.Type == "done" {
			t.Fatal("失败流不应下发 done")
		}
	}
}

// 正常空帧与 EOF 不得被误判为解码失败。
func TestAnthropicStreamEmptyFrameAndEOF(t *testing.T) {
	srv := anthropicSSETestServer(
		"",
		`{"type":"message_start","message":{"usage":{"input_tokens":3}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
		"[DONE]",
	)
	defer srv.Close()
	logs := captureProviderLogs(t)
	p := NewAnthropicProvider(srv.URL, "m", "k", srv.Client())
	var events []StreamEvent
	msg, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) { events = append(events, e) })
	if err != nil {
		t.Fatalf("正常流应成功结束，实际 %v", err)
	}
	if len(msg.Blocks) != 1 || msg.Blocks[0].Kind != "text" || msg.Blocks[0].Text != "ok" {
		t.Fatalf("正文解析错误: %+v", msg.Blocks)
	}
	var done bool
	for _, e := range events {
		if e.Type == "done" {
			done = true
		}
	}
	if !done {
		t.Fatal("正常流应下发 done")
	}
	if !logs.has("anthropic 成功", slog.LevelInfo, nil) || logs.has("anthropic SSE 解析失败", slog.LevelWarn, nil) {
		t.Fatalf("正常流日志口径错误，实际记录 %+v", logs.records)
	}
}
