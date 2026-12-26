package engine

import (
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
)

// inflight.go：把 Thread/SubThread 的「在途状态」——WakeQueue（排队等父空闲消费的回调）、
// BgJobs（后台 exec 登记）与 PendingSteer（跑中转向待注入队列）——的持久变更接进事件流。
// 此前这些是无事件追加：状态落了盘却没有任何路径告诉客户端，界面完全看不到队列与后台命令。
//
// 口径与其他持久变更一致：持 e.mu 改状态 → bumpRevLocked → 随该次 save 落盘 → 再发事件
// （客户端拿到的 rev 不得大于盘上的 rev）。前端不需要为它加分支：未知事件类型本来就会
// 触发一次单 Thread 全量快照（web/src/hooks/useLiveFeed.ts 的兜底 refreshIfBehind）。

// inflightSnapshotLocked 取该会话的在途计数（调用方须持 e.mu）：
//   - big 已载入时数组是权威，直接数数组（直改数组也立即生效）；
//   - 未载入时数组是 nil，只有轻头计数可信——绝不为取计数去载 big（明细搬进 thread_big 的初衷）。
func (e *Engine) inflightSnapshotLocked(id string) (wakeQueue, runningBg, pendingSteer int) {
	if t, ok := e.threads[id]; ok {
		if e.bigLoaded[id] {
			return len(t.WakeQueue), domain.CountRunningBgJobs(t.BgJobs), len(t.PendingSteer)
		}
		return t.WakeQueueCount, t.RunningBgJobs, t.PendingSteerCount
	}
	if s, ok := e.subThreads[id]; ok {
		if e.bigLoaded[id] {
			return 0, 0, len(s.PendingSteer)
		}
		return 0, 0, s.PendingSteerCount
	}
	return 0, 0, 0
}

// inflightChangedLocked 是在途状态每次持久变更的统一收口（Thread/SubThread 共用，调用方须持 e.mu）：
// bump 版本 → 落盘 meta（rev 随盘）→ 发布 thread.inflight_changed。
// 调用方不要在它之后再单独 save（盘已写），也必须在它之前把状态改完（计数取的是当前真值）。
// 持锁发布安全：EventBus.Publish 只写自己的回放窗口、不阻塞订阅者，也不回头拿 e.mu。
func (e *Engine) inflightChangedLocked(threadID string) {
	base, rev := e.bumpRevLocked(threadID)
	if t, ok := e.threads[threadID]; ok {
		e.saveThreadLocked(t)
	} else if s, ok := e.subThreads[threadID]; ok {
		e.saveSubThreadLocked(s)
	}
	wakeQ, bgRun, pendingSteer := e.inflightSnapshotLocked(threadID)
	if rev == 0 {
		// Thread 已不在（被删）：事件没有可对应的版本，不发。
		return
	}
	e.bus.Publish(events.Event{
		Type: events.EventThreadInflight, ThreadID: threadID, Rev: rev, BaseRev: base,
		Payload: map[string]any{"wakeQueueCount": wakeQ, "runningBgJobs": bgRun, "pendingSteerCount": pendingSteer},
	})
}
