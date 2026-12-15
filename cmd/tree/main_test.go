package main

import (
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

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
