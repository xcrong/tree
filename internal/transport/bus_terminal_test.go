package transport

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

// 并发发布 + 并发订阅/退订：Publish 不往任何订阅者上同步等，Close 退订不 panic，
// 整体须在限定时间内跑完。
//
// 慢订阅者只是在游标窗口上落后（丢了就让 SSE 发 resync），发布方永远不等。
// 这条用例锁的是并发安全与「慢客户端拖不死发布方」。
func TestBusConcurrentPublishSubscribeClose(t *testing.T) {
	b := NewEventBus()
	slow, _ := b.SubscribeSince(b.Head()) // 永不 Next：一直落后在窗口上
	for i := 0; i < 1200; i++ {
		b.Publish(Event{Type: EventTaskUpdated, ThreadID: "fill"})
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				b.Publish(Event{Type: EventThreadCompleted, ThreadID: fmt.Sprintf("th_%d", i)})
			}
		}(i)
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				cur, _ := b.SubscribeSince(b.Head())
				time.Sleep(time.Millisecond)
				cur.Close()
				// 退订后继续 Publish 不应 panic。
				b.Publish(Event{Type: EventTaskUpdated, ThreadID: "after-close"})
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("并发 Publish/Subscribe/Close 被慢订阅者拖住")
	}
	slow.Close()
}

// 并发下事件流仍按 Seq 严格递增（游标订阅的回放语义不能乱）。
func TestBusConcurrentPublishKeepsSeqOrder(t *testing.T) {
	b := NewEventBus()
	b.Publish(Event{Type: EventTaskUpdated, ThreadID: "priming"}) // Seq=0 游标不可续传，先从 Seq=1 起
	start := b.Head()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				b.Publish(Event{Type: EventTaskUpdated, ThreadID: fmt.Sprintf("th_%d", i), Payload: j})
			}
		}(i)
	}
	wg.Wait()
	sub, resync := b.SubscribeSince(start)
	defer sub.Close()
	if resync {
		t.Fatal("窗口内的游标不该判 resync")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	want := start.Seq + 1
	for i := 0; i < 400; i++ {
		ev, gap, ok := sub.Next(ctx)
		if !ok || gap {
			t.Fatalf("第 %d 条取不到: ok=%v gap=%v", i, ok, gap)
		}
		if ev.Seq != want {
			t.Fatalf("回放 Seq 应严格递增：想要 %d，实际 %d", want, ev.Seq)
		}
		want++
	}
}
