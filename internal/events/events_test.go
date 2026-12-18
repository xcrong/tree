package events

import (
	"runtime"
	"testing"
	"time"
)

// 缺陷 1 最小复现：满缓冲订阅者不得阻塞 Publish。
// 旧实现里终端事件在 Publish 内对满通道同步等 5s，发布方是 runLoop（completed/failed/interrupted
// 之后紧接 wakeParent），一次慢客户端就把父唤醒链拖慢 5s；正常订阅者也跟着被拖。
func TestPublishTerminalDoesNotBlockOnSlowSubscriber(t *testing.T) {
	bus := NewEventBus()
	slow := bus.Subscribe()
	defer bus.Unsubscribe(slow)

	// 填满慢订阅者缓冲（非终端事件，满了直接丢）。
	for i := 0; i < subscriberBuffer; i++ {
		bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_fill", Payload: i})
	}
	// 慢订阅者已满后，再订阅一个正常消费者：它不应受慢订阅者影响。
	fast := bus.Subscribe()
	defer bus.Unsubscribe(fast)

	start := time.Now()
	bus.Publish(Event{Type: EventThreadCompleted, ThreadID: "th_a"})
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("满缓冲订阅者阻塞 Publish(terminal) %v（应远小于 5s）", elapsed)
	}

	select {
	case ev := <-fast:
		if ev.Type != EventThreadCompleted || ev.ThreadID != "th_a" {
			t.Fatalf("正常订阅者收到错误事件 %+v", ev)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("正常订阅者未收到终端事件")
	}
}

// 缺陷 1 契约：终端事件不得因订阅者慢而静默丢弃。
// 慢订阅者缓冲满时终端事件进覆盖式槽位（每 Thread 只留最新终态），
// 消费端腾出空间后补送——completed 的"全量兜底"假设才成立。
func TestTerminalEventDeliveredAfterSlowSubscriberDrains(t *testing.T) {
	bus := NewEventBus()
	slow := bus.Subscribe()
	defer bus.Unsubscribe(slow)

	for i := 0; i < subscriberBuffer; i++ {
		bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_fill", Payload: i})
	}
	// 三个终端事件都在缓冲满时到达：th_a 先 completed 后 failed（同 Thread 最新终态为准），th_b 独立成槽。
	bus.Publish(Event{Type: EventThreadCompleted, ThreadID: "th_a"})
	bus.Publish(Event{Type: EventThreadCompleted, ThreadID: "th_b"})
	bus.Publish(Event{Type: EventThreadFailed, ThreadID: "th_a"})

	for i := 0; i < subscriberBuffer; i++ {
		<-slow
	}
	deadline := time.After(2 * time.Second)
	last := map[string]EventType{}
	for last["th_a"] != EventThreadFailed || last["th_b"] != EventThreadCompleted {
		select {
		case ev := <-slow:
			if ev.ThreadID == "th_a" || ev.ThreadID == "th_b" {
				last[ev.ThreadID] = ev.Type
			}
		case <-deadline:
			t.Fatalf("慢订阅者腾空后未收到终端事件，已收到 %v", last)
		}
	}
}

// 缺陷 1 约束：Unsubscribe 之后不得再向该通道发送，且为补送起的 goroutine 必须退出。
func TestUnsubscribeStopsPendingTerminalDelivery(t *testing.T) {
	bus := NewEventBus()
	base := runtime.NumGoroutine()
	sub := bus.Subscribe()
	for i := 0; i < subscriberBuffer; i++ {
		bus.Publish(Event{Type: EventTaskUpdated, ThreadID: "th_fill", Payload: i})
	}
	bus.Publish(Event{Type: EventThreadCompleted, ThreadID: "th_a"})
	bus.Unsubscribe(sub)

	// 退订后槽位里的终端事件不得再落进通道：只应读到填满时那 1024 条。
	n := 0
	for {
		select {
		case <-sub:
			n++
			continue
		default:
		}
		break
	}
	if n != subscriberBuffer {
		t.Fatalf("退订后仍收到事件：读到 %d 条，期望 %d 条", n, subscriberBuffer)
	}
	for deadline := time.Now().Add(time.Second); runtime.NumGoroutine() > base && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if cur := runtime.NumGoroutine(); cur > base {
		t.Fatalf("Unsubscribe 后 goroutine 未退出：base=%d cur=%d", base, cur)
	}
}
