package events

import (
	"context"
	"testing"
	"time"
)

// nextCtx 是测试用的带超时取事件：超时=挂死，直接失败。
func nextCtx(t *testing.T, sub *Subscription) (Event, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ev, gap, ok := sub.Next(ctx)
	if gap {
		t.Fatal("Next 意外报 gap（窗口不应淘汰这些事件）")
	}
	if !ok {
		t.Fatal("Next 未拿到事件（ok=false）")
	}
	return ev, gap
}

// 游标续传（SSE 断线重连的地基）：订阅后发布的事件，用断线前的旧游标
// SubscribeSince 能原样拿到中间那条，且信封（V/Seq/Epoch）由 Publish 填全。
func TestSubscribeSinceResumesFromCursor(t *testing.T) {
	bus := NewEventBus()
	c0 := bus.Head()
	if c0.Seq != 0 || c0.Epoch != bus.Epoch() || c0.Epoch == "" {
		t.Fatalf("空总线游标不对: %+v", c0)
	}

	// 空总线的 <epoch>-0 属零值游标，不可续传（与 Cursor 零值语义一致）。
	if _, resync := bus.SubscribeSince(c0); !resync {
		t.Fatal("空总线 <epoch>-0 游标不该可续传")
	}
	bus.Publish(Event{Type: EventTurnStarted, ThreadID: "th_1"})
	c0 = bus.Head()

	// 实时订阅：订阅时还没有事件，随后发布的两条按 Seq 递增送达。
	live, resync := bus.SubscribeSince(c0)
	defer live.Close()
	if resync {
		t.Fatal("首条之后的当前游标不该判不可续传")
	}
	bus.Publish(Event{Type: EventTurnStarted, ThreadID: "th_1"})
	bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_1", Payload: 1})
	c1 := bus.Head()
	if c1.Seq != 3 {
		t.Fatalf("发布三条后 head 应为 3，实际 %d", c1.Seq)
	}
	// 断线：订阅抛弃，之后又发生一条事件。
	live.Close()
	bus.Publish(Event{Type: EventThreadCompleted, ThreadID: "th_1"})

	// 重连：带断线前游标 c1，应只拿到丢失的那一条。
	sub, resync := bus.SubscribeSince(c1)
	defer sub.Close()
	if resync {
		t.Fatal("同 epoch 且在窗口内的游标不该判不可续传")
	}
	ev, _ := nextCtx(t, sub)
	if ev.Type != EventThreadCompleted || ev.ThreadID != "th_1" {
		t.Fatalf("续传事件不对: %+v", ev)
	}
	if ev.Seq != 4 || ev.Epoch != bus.Epoch() || ev.V != EventSchemaV {
		t.Fatalf("信封未填全: V=%d Seq=%d Epoch=%q", ev.V, ev.Seq, ev.Epoch)
	}

	// 没有新事件时 Next 阻塞到 ctx 结束（ok=false, gap=false）。
	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, gap, ok := sub.Next(short); ok || gap {
		t.Fatalf("无新事件应阻塞到 ctx 结束，实际 ok=%v gap=%v", ok, gap)
	}

	// Epoch 不同（进程重启）的游标一律不可续传。
	if _, resync := bus.SubscribeSince(Cursor{Epoch: "deadbeefdeadbeef", Seq: c1.Seq}); !resync {
		t.Fatal("旧 epoch 的游标应判不可续传")
	}
}

// <epoch>-0 是零序号游标（首条事件 Seq 从 1 起），不可作为续传起点：
// 即便 Epoch 与当前运行相同、且总线尚无事件，也必须判 resync。
func TestSubscribeSinceZeroSeqNeedsResync(t *testing.T) {
	bus := NewEventBus()
	sub, resync := bus.SubscribeSince(Cursor{Epoch: bus.Epoch(), Seq: 0})
	defer sub.Close()
	if !resync {
		t.Fatal("<epoch>-0 游标应判不可续传（resync=true）")
	}
	if start := sub.Start(); start != bus.Head() {
		t.Fatalf("resync 订阅起点应为当前 head=%+v，实际 %+v", bus.Head(), start)
	}
}

// 窗口淘汰：订阅者落后超过窗口容量后 Next 报 gap（ok=false），且被淘汰的游标判不可续传。
// 这是 SSE 只发增量、不发全量的代价定义：丢了增量就必须让前端 resync 全量刷新。
func TestSlowSubscriberGetsGapAfterWindowEviction(t *testing.T) {
	bus := NewEventBus()
	start := bus.Head()
	sub, resync := bus.SubscribeSince(start)
	defer sub.Close()
	if !resync {
		t.Fatal("空总线 <epoch>-0 游标不该可续传")
	}

	for i := 0; i < windowCap+1; i++ {
		bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_1", Payload: i})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, gap, ok := sub.Next(ctx); ok || !gap {
		t.Fatalf("落后超过窗口容量应报 gap（ok=false, gap=true），实际 ok=%v gap=%v", ok, gap)
	}

	// 被淘汰的游标：不可续传（SSE 只能发 resync）；刚好在窗口边界内的仍可续传。
	if _, resync := bus.SubscribeSince(start); !resync {
		t.Fatal("落后窗口基址的游标应判不可续传")
	}
	edge := Cursor{Epoch: start.Epoch, Seq: 1}
	sub2, resync := bus.SubscribeSince(edge)
	defer sub2.Close()
	if resync {
		t.Fatal("窗口最旧事件之前的那个游标仍可续传，不该判 resync")
	}
	if ev, _ := nextCtx(t, sub2); ev.Seq != 2 {
		t.Fatalf("续传应从游标的下一条开始，实际 Seq=%d", ev.Seq)
	}
}

// Close 之后不再收到事件（订阅不自己起 goroutine，Close 只唤醒阻塞中的 Next）。
func TestCloseStopsDelivery(t *testing.T) {
	bus := NewEventBus()
	sub, _ := bus.SubscribeSince(bus.Head())
	bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_1"})
	sub.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, gap, ok := sub.Next(ctx); ok || gap {
		t.Fatalf("Close 后 Next 应 ok=false，实际 ok=%v gap=%v", ok, gap)
	}
}

// 慢订阅者不得阻塞 Publish：游标窗口照旧推进，正常订阅者不受影响。
// 发布方是 runLoop（completed/failed/interrupted 之后紧接 wakeParent），一次慢客户端
// 就能把整条父唤醒链拖住——这条语义必须永远成立。
func TestPublishDoesNotBlockOnSlowSubscriber(t *testing.T) {
	bus := NewEventBus()
	slow, _ := bus.SubscribeSince(bus.Head()) // 永不调用 Next：只会落后在窗口上
	defer slow.Close()

	start := time.Now()
	for i := 0; i < windowCap+100; i++ {
		bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_fill", Payload: i})
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("慢订阅者把 Publish 拖了 %v（应远小于 2s）", elapsed)
	}

	// 正常消费者（游标 = 当前 head）不受慢订阅者影响。
	fast, _ := bus.SubscribeSince(bus.Head())
	defer fast.Close()
	bus.Publish(Event{Type: EventThreadCompleted, ThreadID: "th_a"})
	ev, _ := nextCtx(t, fast)
	if ev.Type != EventThreadCompleted || ev.ThreadID != "th_a" {
		t.Fatalf("正常订阅者收到错误事件 %+v", ev)
	}
}
