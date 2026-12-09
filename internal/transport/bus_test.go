package transport

import (
	"testing"
	"time"
)

// 订阅者阻塞时 Publish 不卡死（直接丢弃）。
func TestBusPublishNonBlocking(t *testing.T) {
	b := NewEventBus()
	sub := b.Subscribe() // 永不消费，填满后应照常丢弃
	t.Cleanup(func() { b.Unsubscribe(sub) })
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 300; i++ {
			b.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_1"})
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Publish 被阻塞的订阅者卡死")
	}
}

// 订阅能收到 thread.created。
func TestBusSubscribeReceives(t *testing.T) {
	b := NewEventBus()
	sub := b.Subscribe()
	t.Cleanup(func() { b.Unsubscribe(sub) })
	b.Publish(Event{Type: EventThreadCreated, ThreadID: "th_1", BranchID: "br_1"})
	select {
	case ev := <-sub:
		if ev.ThreadID != "th_1" || ev.BranchID != "br_1" || ev.Type != EventThreadCreated {
			t.Fatalf("事件错误: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("收不到事件")
	}
}
