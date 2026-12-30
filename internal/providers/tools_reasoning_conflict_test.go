package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// toolsConflictMessage 是 OpenAI 系模型（codex 等）带 function tools 且开思考时的报错原文：
// chat 直连是 400 body，网关把 responses 回落到 chat upstream 时是 response.failed.message。
const toolsConflictMessage = "On this model, function tools conflict with the requested 'reasoning_effort' in Chat Completions. To disable reasoning in Chat, set 'reasoning_effort' to 'none'. For reasoning across tool turns, check whether /v1/responses supports your model and settings."

const chatToolsConflictBody = `{"error":{"message":"` + toolsConflictMessage + `","type":"invalid_request_error","param":"reasoning_effort"}}`

// 档案声明 none 时，chat 的关闭档必须显式发 reasoning_effort=none：
// 省略字段会被网关按默认开思考，带工具直接 400。
func TestChatReasoningEffortNoneExplicit(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	p := NewChatProvider(srv.URL, "m", "k", srv.Client())
	p.ModelProfiles = []ModelProfile{{ID: "test-model", ThinkingOptions: []string{"none", "high"}}}
	if _, err := p.Stream(context.Background(), baseReq(), nil); err != nil {
		t.Fatalf("stream 失败: %v", err)
	}
	if got["reasoning_effort"] != "none" {
		t.Fatalf("档案首档 none 应显式发 reasoning_effort=none，实际 body=%v", got)
	}
}

// 400「function tools 与 reasoning_effort 冲突」：自动降级 none 重试并记住结论，
// 后续带工具请求不再撞 400；无工具请求不受记忆影响。
func TestChatToolsReasoningConflictFallback(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		if body["tools"] != nil && body["reasoning_effort"] != "none" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(chatToolsConflictBody))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	p := NewChatProvider(srv.URL, "m", "k", srv.Client())
	p.ModelProfiles = []ModelProfile{{ID: "test-model", ThinkingOptions: []string{"low", "high"}}}

	req := baseReq()
	req.ThinkingEffort = "high"
	msg, err := p.Stream(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("冲突降级重试后应成功: %v", err)
	}
	if msg.Text() != "ok" {
		t.Fatalf("正文错误: %q", msg.Text())
	}
	if len(bodies) != 2 || bodies[0]["reasoning_effort"] != "high" || bodies[1]["reasoning_effort"] != "none" {
		t.Fatalf("首次应发 high、重试应发 none（共 2 请求），实际 %d %v", len(bodies), bodies)
	}

	// 同一 provider 再次带工具：结论已记住，直接发 none，不再先撞 400。
	if _, err := p.Stream(context.Background(), req, nil); err != nil {
		t.Fatalf("第二次 stream 失败: %v", err)
	}
	if len(bodies) != 3 || bodies[2]["reasoning_effort"] != "none" {
		t.Fatalf("记忆后应直接发 none（累计 3 请求），实际 %d %v", len(bodies), bodies[2]["reasoning_effort"])
	}

	// 无工具请求不受记忆影响：仍按档案档位发 high。
	noTools := req
	noTools.Tools = nil
	if _, err := p.Stream(context.Background(), noTools, nil); err != nil {
		t.Fatalf("无工具 stream 失败: %v", err)
	}
	if len(bodies) != 4 || bodies[3]["reasoning_effort"] != "high" {
		t.Fatalf("无工具请求应仍发 high（累计 4 请求），实际 %d %v", len(bodies), bodies[3]["reasoning_effort"])
	}
}

// 其他 400 不命中冲突文案：原样上抛，不重试。
func TestChatOther400NoRetry(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid max_tokens"}}`))
	}))
	defer srv.Close()
	p := NewChatProvider(srv.URL, "m", "k", srv.Client())
	p.ModelProfiles = []ModelProfile{{ID: "test-model", ThinkingOptions: []string{"high"}}}
	req := baseReq()
	req.ThinkingEffort = "high"
	if _, err := p.Stream(context.Background(), req, nil); err == nil || !strings.Contains(err.Error(), "invalid max_tokens") {
		t.Fatalf("非冲突 400 应原样上抛，实际 err=%v", err)
	}
	if requests != 1 {
		t.Fatalf("非冲突 400 不应重试，实际请求 %d 次", requests)
	}
}

// responses 档案声明 none 时，关闭档显式发 reasoning.effort=none。
func TestResponsesReasoningNoneExplicit(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"))
	}))
	defer srv.Close()
	p := NewResponsesProvider(srv.URL, "m", "k", srv.Client())
	p.ModelProfiles = []ModelProfile{{ID: "test-model", ThinkingOptions: []string{"none", "high"}}}
	if _, err := p.Stream(context.Background(), baseReq(), nil); err != nil {
		t.Fatalf("stream 失败: %v", err)
	}
	r, ok := got["reasoning"].(map[string]any)
	if !ok || r["effort"] != "none" {
		t.Fatalf("档案首档 none 应显式发 reasoning.effort=none，实际 body=%v", got)
	}
}

// responses 的 response.failed 冲突（网关回落到 chat upstream）：自动降级 effort=none 重试并记住。
func TestResponsesToolsReasoningConflictFallback(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		effort := ""
		if r0, ok := body["reasoning"].(map[string]any); ok {
			effort, _ = r0["effort"].(string)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		if body["tools"] != nil && effort != "none" {
			_, _ = w.Write([]byte("data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"invalid_prompt\",\"message\":\"zaiwen: " + toolsConflictMessage + " (HTTP 400, invalid_request_error)\"}}}\n\n"))
			return
		}
		_, _ = w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n"))
		_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"))
	}))
	defer srv.Close()
	p := NewResponsesProvider(srv.URL, "m", "k", srv.Client())
	p.ModelProfiles = []ModelProfile{{ID: "test-model", ThinkingOptions: []string{"low", "high"}}}

	req := baseReq()
	req.ThinkingEffort = "high"
	effortOf := func(body map[string]any) string {
		if r0, ok := body["reasoning"].(map[string]any); ok {
			s, _ := r0["effort"].(string)
			return s
		}
		return ""
	}
	msg, err := p.Stream(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("冲突降级重试后应成功: %v", err)
	}
	if msg.Text() != "ok" {
		t.Fatalf("正文错误: %q", msg.Text())
	}
	if len(bodies) != 2 || effortOf(bodies[0]) != "high" || effortOf(bodies[1]) != "none" {
		t.Fatalf("首次应发 high、重试应发 none（共 2 请求），实际 %d %v", len(bodies), bodies)
	}

	// 再次带工具：结论已记住，直接发 none（只 1 个请求）。
	if _, err := p.Stream(context.Background(), req, nil); err != nil {
		t.Fatalf("第二次 stream 失败: %v", err)
	}
	if len(bodies) != 3 || effortOf(bodies[2]) != "none" {
		t.Fatalf("记忆后应直接发 none（累计 3 请求），实际 %d %v", len(bodies), effortOf(bodies[2]))
	}

	// 无工具请求不受记忆影响：仍发 high。
	noTools := req
	noTools.Tools = nil
	if _, err := p.Stream(context.Background(), noTools, nil); err != nil {
		t.Fatalf("无工具 stream 失败: %v", err)
	}
	if len(bodies) != 4 || effortOf(bodies[3]) != "high" {
		t.Fatalf("无工具请求应仍发 high（累计 4 请求），实际 %d %v", len(bodies), effortOf(bodies[3]))
	}
}

// 冲突发生但已向 sink 下发过增量：不再重试，避免前端重复收到半截增量。
func TestResponsesConflictNoRetryAfterEmitted(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("data: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"半截思考\"}\n\n"))
		_, _ = w.Write([]byte("data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"invalid_prompt\",\"message\":\"" + toolsConflictMessage + "\"}}}\n\n"))
	}))
	defer srv.Close()
	p := NewResponsesProvider(srv.URL, "m", "k", srv.Client())
	p.ModelProfiles = []ModelProfile{{ID: "test-model", ThinkingOptions: []string{"high"}}}
	req := baseReq()
	req.ThinkingEffort = "high"
	if _, err := p.Stream(context.Background(), req, func(StreamEvent) {}); err == nil {
		t.Fatal("已下发增量后冲突应上抛错误")
	}
	if requests != 1 {
		t.Fatalf("已下发增量后不应重试，实际请求 %d 次", requests)
	}
}
