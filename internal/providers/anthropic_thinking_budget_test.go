package providers

import (
	"net/http"
	"testing"
)

// thinking=enabled 时 Anthropic 要求 max_tokens > budget_tokens；档案
// max_output_tokens 更小也不能把 max_tokens 压到 budget 以下（否则请求被拒）。
func TestAnthropicThinkingMaxTokensAboveBudget(t *testing.T) {
	cases := []struct {
		name            string
		maxOutputTokens int
		budget          int
		wantAboveBudget bool
		wantMaxTokens   float64
	}{
		{
			name:            "档案上限小于high预算",
			maxOutputTokens: 4096,
			budget:          16384,
			wantAboveBudget: true,
			wantMaxTokens:   16384 + 1024,
		},
		{
			name:            "档案上限等于high预算",
			maxOutputTokens: 16384,
			budget:          16384,
			wantAboveBudget: true,
			wantMaxTokens:   16384 + 1024,
		},
		{
			name:            "档案上限大于预算仍受封顶",
			maxOutputTokens: 20000,
			budget:          16384,
			wantAboveBudget: true,
			wantMaxTokens:   20000,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mk := func(base string, client *http.Client) Provider {
				p := NewAnthropicProvider(base, "test-model", "k", client)
				p.ModelProfiles = []ModelProfile{{ID: "test-model", MaxOutputTokens: tc.maxOutputTokens, ThinkingOptions: []string{"high"}}}
				return p
			}
			req := baseReq()
			req.ThinkingEffort = "high"
			got := captureStreamBody(t, mk, req)
			th, _ := got["thinking"].(map[string]any)
			if th == nil || th["type"] != "enabled" || th["budget_tokens"] != float64(tc.budget) {
				t.Fatalf("thinking 配置错误: %v", got)
			}
			mt, ok := got["max_tokens"].(float64)
			if !ok {
				t.Fatalf("max_tokens 缺失: %v", got)
			}
			if tc.wantAboveBudget && mt <= float64(tc.budget) {
				t.Fatalf("max_tokens(%v) 必须 > budget_tokens(%d)，否则 Anthropic 拒绝请求", mt, tc.budget)
			}
			if mt != tc.wantMaxTokens {
				t.Fatalf("max_tokens 应为 %v，实际 %v", tc.wantMaxTokens, mt)
			}
		})
	}
}
