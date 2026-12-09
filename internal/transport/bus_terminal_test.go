package transport

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// 终端事件满缓冲并发：填满 1024 缓冲后多 goroutine 并发 Publish 终端事件，
// Publish 不持锁阻塞（拷贝快照+锁外发送），整体须在 10s 内完成；
// 并发 Unsubscribe 只摘除不 close，不应 panic（send on closed）。
func TestBusTerminalFullConcurrent(t *testing.T) {
	b := NewEventBus()
	sub := b.Subscribe()
	// 填满缓冲：非终端增量直接丢弃，不阻塞。
	for i := 0; i < 1200; i++ {
		b.Publish(Event{Type: EventTaskUpdated, ThreadID: "fill"})
	}
	// 后台持续消费，避免终端重试打满 5s。
	recv := make(chan Event, 4096)
	stop := make(chan struct{})
	var cg sync.WaitGroup
	cg.Add(1)
	go func() {
		defer cg.Done()
		for {
			select {
			case ev := <-sub:
				select {
				case recv <- ev:
				default:
				}
			case <-stop:
				return
			}
		}
	}()
	// 并发发布终端事件 + 并发订阅/退订。
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b.Publish(Event{Type: EventThreadCompleted, ThreadID: fmt.Sprintf("th_%d", i)})
		}(i)
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := b.Subscribe()
			time.Sleep(10 * time.Millisecond)
			b.Unsubscribe(s)
			// 摘除后继续 Publish 不应 panic。
			b.Publish(Event{Type: EventTaskUpdated, ThreadID: "after-unsub"})
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("终端并发 Publish 被阻塞（持锁发送或重试卡死）")
	}
	close(stop)
	cg.Wait()
	// 至少收到一个终端事件。
	got := false
	timeout := time.After(2 * time.Second)
	for !got {
		select {
		case ev := <-recv:
			if ev.Type == EventThreadCompleted {
				got = true
			}
		case <-timeout:
			t.Fatal("满缓冲下终端事件丢失")
		}
	}
}
