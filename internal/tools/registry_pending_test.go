package tools

import (
	"errors"
	"testing"
)

// 两次重叠 Start 会复用同一 pending 句柄；ResolvePending 对同一 p 双关必须安全。
func TestResolvePendingTwiceDoesNotPanic(t *testing.T) {
	r := NewRegistry()
	p := r.RegisterPending(ToolNamespace{Name: "mcp_docs", Aliases: []string{"docs"}})
	if len(r.PendingNamespaces()) != 1 {
		t.Fatal("RegisterPending 后应有 1 个 pending")
	}
	first := errors.New("first")
	second := errors.New("second")

	r.ResolvePending(p, first)
	r.ResolvePending(p, second)

	select {
	case <-p.Ready():
	default:
		t.Fatal("ResolvePending 后 Ready 应关闭")
	}
	if got := p.Err(); !errors.Is(got, first) {
		t.Fatalf("首次 ResolvePending 的结果应保留，want %v got %v", first, got)
	}
	if len(r.PendingNamespaces()) != 0 {
		t.Fatal("ResolvePending 后 pending 列表应为空")
	}
}
