package engine

import (
	"context"
	"testing"

	"github.com/xcrong/tree/internal/events"
)

// subscribeEvents 是测试专用的通道适配：按游标订阅 bus，并把事件泵进带缓冲的通道，
// 供用例用 select/超时/非阻塞排空的方式读事件（生产代码只用 SubscribeSince + Next）。
// 用例结束时关订阅并等泵退出；缓冲满那么丢（与 SSE 客户端满了就落后一样，发布方不受影响）。
func subscribeEvents(t *testing.T, bus *events.EventBus) <-chan events.Event {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	// 订阅在起泵前同步完成：调用后发布的事件一条不漏。
	sub, _ := bus.SubscribeSince(bus.Head())
	ch := make(chan events.Event, 1024)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer sub.Close()
		for {
			ev, gap, ok := sub.Next(ctx)
			if !ok {
				if ctx.Err() != nil {
					return // 用例已结束
				}
				if gap {
					// 窗口落后：重新从当前 head 订，别让读者静默死掉。
					sub.Close()
					sub, _ = bus.SubscribeSince(bus.Head())
					continue
				}
				return
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return ch
}
