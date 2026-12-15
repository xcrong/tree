package main

import (
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/engine"
	"github.com/xcrong/tree/internal/providers"
)

// TestStartupKindDefaultsPreservesThinkingEffort 守冷启动回归：
// 曾手写循环只拷 Provider/Model、漏 ThinkingEffort，重启后新 spawn 的
// SubThread 思考强度回落父 Thread 值（设置页仍显示 xhigh，引擎为空静默漂移）。
func TestStartupKindDefaultsPreservesThinkingEffort(t *testing.T) {
	in := map[string]providers.ProviderRef{
		"worker":   {Provider: "a", Model: "wm", ThinkingEffort: "xhigh"},
		"scout":    {Provider: "b", Model: "sm", ThinkingEffort: ""},
		"reviewer": {Provider: "a", Model: "rm", ThinkingEffort: "low"},
	}
	want := map[domain.ThreadKind]engine.ProviderRef{
		domain.KindWorker:   {ProviderID: "a", Model: "wm", ThinkingEffort: "xhigh"},
		domain.KindScout:    {ProviderID: "b", Model: "sm", ThinkingEffort: ""},
		domain.KindReviewer: {ProviderID: "a", Model: "rm", ThinkingEffort: "low"},
	}
	got := startupKindDefaults(in)
	if len(got) != len(want) {
		t.Fatalf("len(got)=%d want %d: got=%v", len(got), len(want), got)
	}
	for k, w := range want {
		if g := got[k]; g != w {
			t.Errorf("kind %s: got %+v want %+v", k, g, w)
		}
	}
	if n := len(startupKindDefaults(nil)); n != 0 {
		t.Errorf("startupKindDefaults(nil) len=%d want 0", n)
	}
}
