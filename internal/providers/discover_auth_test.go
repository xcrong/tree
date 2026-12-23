package providers

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 发现路径须与请求路径同口径：供应商 kind 为空、模型档案自带 anthropic kind 时，
// /v1/models 应发 x-api-key 而非 Authorization: Bearer（否则 401 拉模型失败回配置）。
func TestFetchModelsFullUsesProfileKindAuth(t *testing.T) {
	cases := []struct {
		name    string
		cp      CustomProvider
		wantKey string // "x-api-key" 或 "authorization"
	}{
		{
			name: "供应商空kind+档案anthropic+当前模型",
			cp: CustomProvider{
				ID: "gw", BaseURL: "", APIKey: "secret",
				Model:         "claude-x",
				ModelProfiles: []ModelProfile{{ID: "claude-x", Kind: KindAnthropic}},
			},
			wantKey: "x-api-key",
		},
		{
			name: "供应商空kind+档案anthropic+未选模型（预览）",
			cp: CustomProvider{
				ID: "gw", APIKey: "secret",
				ModelProfiles: []ModelProfile{{ID: "claude-x", Kind: KindAnthropic}},
			},
			wantKey: "x-api-key",
		},
		{
			name: "档案kind覆盖供应商chat默认",
			cp: CustomProvider{
				ID: "gw", Kind: KindChat, APIKey: "secret",
				Model:         "claude-x",
				ModelProfiles: []ModelProfile{{ID: "claude-x", Kind: KindAnthropic}},
			},
			wantKey: "x-api-key",
		},
		{
			name: "档案空kind回落供应商anthropic默认",
			cp: CustomProvider{
				ID: "gw", Kind: KindAnthropic, APIKey: "secret",
				Model:         "claude-x",
				ModelProfiles: []ModelProfile{{ID: "claude-x"}},
			},
			wantKey: "x-api-key",
		},
		{
			name: "档案chat用Bearer",
			cp: CustomProvider{
				ID: "gw", APIKey: "secret",
				Model:         "gpt-x",
				ModelProfiles: []ModelProfile{{ID: "gpt-x", Kind: KindChat}},
			},
			wantKey: "authorization",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotXKey, gotAuth, gotVersion string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotXKey = r.Header.Get("x-api-key")
				gotAuth = r.Header.Get("authorization")
				gotVersion = r.Header.Get("anthropic-version")
				w.Header().Set("Content-Type", "application/json")
				if tc.wantKey == "x-api-key" {
					if gotXKey != "secret" {
						w.WriteHeader(http.StatusUnauthorized)
						_, _ = w.Write([]byte(`{"error":"missing x-api-key"}`))
						return
					}
				} else if gotAuth != "Bearer secret" {
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"error":"missing bearer"}`))
					return
				}
				_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
			}))
			defer srv.Close()
			cp := tc.cp
			cp.BaseURL = srv.URL
			infos, err := FetchModelsFull(cp)
			if err != nil {
				t.Fatalf("FetchModelsFull 鉴权失败: %v (x-api-key=%q authorization=%q)", err, gotXKey, gotAuth)
			}
			if len(infos) != 1 || infos[0].ID != "m1" {
				t.Fatalf("模型列表解析错误: %+v", infos)
			}
			if tc.wantKey == "x-api-key" {
				if gotXKey != "secret" || gotAuth != "" || gotVersion != "2023-06-01" {
					t.Fatalf("anthropic 发现应只发 x-api-key + anthropic-version，实际 x-api-key=%q authorization=%q version=%q", gotXKey, gotAuth, gotVersion)
				}
			} else if gotAuth != "Bearer secret" || gotXKey != "" {
				t.Fatalf("chat 发现应发 Bearer，实际 x-api-key=%q authorization=%q", gotXKey, gotAuth)
			}
		})
	}
}
