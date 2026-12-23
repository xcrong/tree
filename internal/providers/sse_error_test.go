package providers

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// testLogCapture 捕获 provider 日志，便于断言级别/文案/字段。
type testLogCapture struct {
	mu      sync.Mutex
	records []slog.Record
}

func (c *testLogCapture) Enabled(context.Context, slog.Level) bool { return true }
func (c *testLogCapture) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, r.Clone())
	return nil
}
func (c *testLogCapture) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *testLogCapture) WithGroup(string) slog.Handler      { return c }
func (c *testLogCapture) has(msg string, minLevel slog.Level, wantAttrs map[string]string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.records {
		if r.Message != msg || r.Level < minLevel {
			continue
		}
		attrs := map[string]string{}
		r.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.String()
			return true
		})
		ok := true
		for k, v := range wantAttrs {
			if !strings.Contains(attrs[k], v) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func captureProviderLogs(t *testing.T) *testLogCapture {
	t.Helper()
	cap := &testLogCapture{}
	orig := slog.Default()
	slog.SetDefault(slog.New(cap))
	t.Cleanup(func() { slog.SetDefault(orig) })
	return cap
}

func sseDataServer(frames ...string) *httptest.Server {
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

// 回归：chat 非法 JSON 帧不得静默吞掉、当成功结束，须经 streamErr 上报并记 Warn+。
func TestChatStreamInvalidJSONFrame(t *testing.T) {
	srv := sseDataServer(`{not-json}`)
	defer srv.Close()
	logs := captureProviderLogs(t)
	p := NewChatProvider(srv.URL, "m", "k", srv.Client())
	var events []StreamEvent
	_, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) { events = append(events, e) })
	if err == nil || !strings.Contains(err.Error(), "chat SSE 解析失败") {
		t.Fatalf("非法帧应报 chat SSE 解析失败，实际 %v", err)
	}
	if !logs.has("chat SSE 解析失败", slog.LevelWarn, nil) {
		t.Fatalf("解码失败应至少记 Warn 日志，实际记录 %+v", logs.records)
	}
	for _, e := range events {
		if e.Type == "done" {
			t.Fatal("失败流不应下发 done")
		}
	}
}

// 回归：responses 非法 JSON 帧同上，须经 streamErr 上报。
func TestResponsesStreamInvalidJSONFrame(t *testing.T) {
	srv := sseDataServer(`{"type":"response.completed", broken`)
	defer srv.Close()
	logs := captureProviderLogs(t)
	p := NewResponsesProvider(srv.URL, "m", "k", srv.Client())
	_, err := p.Stream(context.Background(), baseReq(), nil)
	if err == nil || !strings.Contains(err.Error(), "responses SSE 解析失败") {
		t.Fatalf("非法帧应报 responses SSE 解析失败，实际 %v", err)
	}
	if !logs.has("responses SSE 解析失败", slog.LevelWarn, nil) {
		t.Fatalf("解码失败应至少记 Warn 日志，实际记录 %+v", logs.records)
	}
}

// 回归：response.failed 的 error 对象须落日志并上抛失败原因，不得再记「responses 成功」。
func TestResponsesStreamFailedEvent(t *testing.T) {
	srv := sseDataServer(`{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"server_error","message":"上游过载，请稍后重试","type":"server_error"}}}`)
	defer srv.Close()
	logs := captureProviderLogs(t)
	p := NewResponsesProvider(srv.URL, "m", "k", srv.Client())
	_, err := p.Stream(context.Background(), baseReq(), nil)
	if err == nil || !strings.Contains(err.Error(), "上游过载，请稍后重试") {
		t.Fatalf("response.failed 应上抛 error.message，实际 %v", err)
	}
	if !logs.has("responses 失败", slog.LevelWarn, map[string]string{
		"stopReason": "failed",
		"error":      "上游过载，请稍后重试",
	}) {
		t.Fatalf("应有带 stopReason=failed 与 error 对象的 Warn 日志，实际 %+v", logs.records)
	}
	for _, r := range logs.records {
		if r.Message == "responses 成功" {
			t.Fatal("response.failed 不得记 responses 成功")
		}
	}
}
