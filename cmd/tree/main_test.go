package main

import (
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

// TestInitialProviderDegradesWithoutUsableProvider 守 issue #6：无可用供应商不得阻塞启动。
// 空列表与构建失败都应降级为 nil provider + 空 current（引擎发消息时报无 provider），
// 让服务照常起来、用户进设置页补配；健康配置则正常选中构建。
func TestInitialProviderDegradesWithoutUsableProvider(t *testing.T) {
	if p, id, model := initialProvider(nil, ""); p != nil || id != "" || model != "" {
		t.Fatalf("空列表应降级 nil/空/空，实际 p=%v id=%q model=%q", p, id, model)
	}
	broken := []providers.CustomProvider{{
		ID: "a", Kind: providers.KindChat, BaseURL: "http://x", Model: "m1",
		ModelProfiles: []providers.ModelProfile{{ID: "m1"}},
	}}
	if p, id, model := initialProvider(broken, "a"); p != nil || id != "" || model != "" {
		t.Fatalf("构建失败应降级 nil/空/空，实际 p=%v id=%q model=%q", p, id, model)
	}
	ok := []providers.CustomProvider{{
		ID: "a", Kind: providers.KindChat, BaseURL: "http://x", APIKey: "k", Model: "m1",
		ModelProfiles: []providers.ModelProfile{{ID: "m1"}},
	}}
	if p, id, model := initialProvider(ok, "a"); p == nil || id != "a" || model != "m1" {
		t.Fatalf("健康配置应正常构建，实际 p=%v id=%q model=%q", p, id, model)
	}
}

// TestKindDefaultsByThreadKindPreservesThinkingEffort 守冷启动回归：
// 曾手写循环只拷 Provider/Model、漏 ThinkingEffort，重启后新 spawn 的
// SubThread 思考强度回落父 Thread 值（设置页仍显示 xhigh，引擎为空静默漂移）。
func TestKindDefaultsByThreadKindPreservesThinkingEffort(t *testing.T) {
	in := map[string]providers.ProviderRef{
		"worker":   {Provider: "a", Model: "wm", ThinkingEffort: "xhigh"},
		"scout":    {Provider: "b", Model: "sm", ThinkingEffort: ""},
		"reviewer": {Provider: "a", Model: "rm", ThinkingEffort: "low"},
	}
	want := map[domain.ThreadKind]providers.ProviderRef{
		domain.KindWorker:   {Provider: "a", Model: "wm", ThinkingEffort: "xhigh"},
		domain.KindScout:    {Provider: "b", Model: "sm", ThinkingEffort: ""},
		domain.KindReviewer: {Provider: "a", Model: "rm", ThinkingEffort: "low"},
	}
	got := providers.KindDefaultsByThreadKind(in)
	if len(got) != len(want) {
		t.Fatalf("len(got)=%d want %d: got=%v", len(got), len(want), got)
	}
	for k, w := range want {
		if g := got[k]; g != w {
			t.Errorf("kind %s: got %+v want %+v", k, g, w)
		}
	}
	if n := len(providers.KindDefaultsByThreadKind(nil)); n != 0 {
		t.Errorf("KindDefaultsByThreadKind(nil) len=%d want 0", n)
	}
}
