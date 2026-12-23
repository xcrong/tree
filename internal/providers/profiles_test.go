package providers

import (
	"net/http"
	"testing"
)

// 结构化模型档案的协议侧行为：与 TestConfigProfilesRoundTrip（TOML 往返）
// 同属档案改版新增覆盖，独立文件避免 providers_test.go 超 1000 行。

// TestChatParallelToolCalls 档案 parallel=false 才发 parallel_tool_calls=false，nil 省略。
func TestChatParallelToolCalls(t *testing.T) {
	no := false
	mk := func(prof *bool) func(string, *http.Client) Provider {
		return func(base string, client *http.Client) Provider {
			p := NewChatProvider(base, "m", "k", client)
			p.ModelProfiles = []ModelProfile{{ID: "test-model", ParallelToolCalls: prof}}
			return p
		}
	}
	if got := captureStreamBody(t, mk(&no), baseReq()); got["parallel_tool_calls"] != false {
		t.Fatalf("档案 false 应发 parallel_tool_calls=false，实际 body=%v", got)
	}
	if got := captureStreamBody(t, mk(nil), baseReq()); got["parallel_tool_calls"] != nil {
		t.Fatalf("档案 nil 应省略 parallel_tool_calls，实际 body=%v", got)
	}
}

// TestResponsesParallelToolCalls 档案 parallel=false 才发 parallel_tool_calls=false，nil 省略。
func TestResponsesParallelToolCalls(t *testing.T) {
	no := false
	mk := func(prof *bool) func(string, *http.Client) Provider {
		return func(base string, client *http.Client) Provider {
			p := NewResponsesProvider(base, "m", "k", client)
			p.ModelProfiles = []ModelProfile{{ID: "test-model", ParallelToolCalls: prof}}
			return p
		}
	}
	if got := captureStreamBody(t, mk(&no), baseReq()); got["parallel_tool_calls"] != false {
		t.Fatalf("档案 false 应发 parallel_tool_calls=false，实际 body=%v", got)
	}
	if got := captureStreamBody(t, mk(nil), baseReq()); got["parallel_tool_calls"] != nil {
		t.Fatalf("档案 nil 应省略 parallel_tool_calls，实际 body=%v", got)
	}
}

// TestAnthropicProfileMaxTokens 档案 MaxOutputTokens 做 max_tokens：
// req 优先，其次档案，最后 4096；思考抬升受档案封顶，但须保证 max_tokens > budget_tokens。
func TestAnthropicProfileMaxTokens(t *testing.T) {
	mk := func(base string, client *http.Client) Provider {
		p := NewAnthropicProvider(base, "m", "k", client)
		p.ModelProfiles = []ModelProfile{{ID: "test-model", MaxOutputTokens: 8000}}
		return p
	}
	// 无 req.MaxTokens、无 effort：max_tokens 取档案值。
	if got := captureStreamBody(t, mk, baseReq()); got["max_tokens"] != float64(8000) {
		t.Fatalf("max_tokens 应取档案 8000，实际 body=%v", got)
	}
	// req.MaxTokens 优先于档案。
	req := baseReq()
	req.MaxTokens = 1234
	if got := captureStreamBody(t, mk, req); got["max_tokens"] != float64(1234) {
		t.Fatalf("req.MaxTokens 应优先，实际 body=%v", got)
	}
	// 档案上限 8000 ≤ high 预算 16384，封顶会违反 max_tokens > budget_tokens，
	// 故宁可超档案上限也要抬升到预算加 1024，保证请求合法。
	req = baseReq()
	req.ThinkingEffort = "high"
	if got := captureStreamBody(t, mk, req); got["max_tokens"] != float64(16384+1024) {
		t.Fatalf("封顶 ≤ budget 时应抬升到 17408，实际 body=%v", got)
	}
	// 无档案时回落 4096。
	plain := func(base string, client *http.Client) Provider {
		return NewAnthropicProvider(base, "m", "k", client)
	}
	if got := captureStreamBody(t, plain, baseReq()); got["max_tokens"] != float64(4096) {
		t.Fatalf("无档案应回落 4096，实际 body=%v", got)
	}
}

// TestChatResponsesMaxTokens 输出上限三协议同口径：req.MaxTokens 优先，其次档案
// MaxOutputTokens，都没有则 chat/responses 不发字段（走网关默认）。engine 压缩请求
// 靠 req.MaxTokens 做有界输出，chat/responses 曾整段忽略它（压缩可能无限输出）。
func TestChatResponsesMaxTokens(t *testing.T) {
	chat := func(base string, client *http.Client) Provider {
		p := NewChatProvider(base, "m", "k", client)
		p.ModelProfiles = []ModelProfile{{ID: "test-model", MaxOutputTokens: 8000}}
		return p
	}
	resp := func(base string, client *http.Client) Provider {
		p := NewResponsesProvider(base, "m", "k", client)
		p.ModelProfiles = []ModelProfile{{ID: "test-model", MaxOutputTokens: 8000}}
		return p
	}
	chatPlain := func(base string, client *http.Client) Provider { return NewChatProvider(base, "m", "k", client) }
	respPlain := func(base string, client *http.Client) Provider { return NewResponsesProvider(base, "m", "k", client) }

	req := baseReq()
	req.MaxTokens = 1234
	if got := captureStreamBody(t, chat, req); got["max_tokens"] != float64(1234) {
		t.Fatalf("chat req.MaxTokens 应发 max_tokens，实际 body=%v", got)
	}
	if got := captureStreamBody(t, resp, req); got["max_output_tokens"] != float64(1234) {
		t.Fatalf("responses req.MaxTokens 应发 max_output_tokens，实际 body=%v", got)
	}
	if got := captureStreamBody(t, chat, baseReq()); got["max_tokens"] != float64(8000) {
		t.Fatalf("chat 应回落档案 MaxOutputTokens，实际 body=%v", got)
	}
	if got := captureStreamBody(t, resp, baseReq()); got["max_output_tokens"] != float64(8000) {
		t.Fatalf("responses 应回落档案 MaxOutputTokens，实际 body=%v", got)
	}
	if got := captureStreamBody(t, chatPlain, baseReq()); got["max_tokens"] != nil {
		t.Fatalf("chat 无 req 无档案不应发 max_tokens，实际 body=%v", got)
	}
	if got := captureStreamBody(t, respPlain, baseReq()); got["max_output_tokens"] != nil {
		t.Fatalf("responses 无 req 无档案不应发 max_output_tokens，实际 body=%v", got)
	}
}
