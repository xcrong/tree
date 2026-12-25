package engine

import (
	"context"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// 版本号契约：草稿保存不推进 Rev；一次 prompt 走完 Rev 单调递增、
// 每个持久事件的 BaseRev 接上一次的 Rev（前端凭此判断打补丁还是拉快照），
// 且事件发出时 rev 已随 meta.json 落盘（盘上 rev 不落后于事件）。
func TestRevBumpsOnPersistentEventsOnly(t *testing.T) {
	dir := t.TempDir()
	bus := events.NewEventBus()
	e := New(&stubText{text: "ok"}, bus, tools.NewRegistry())
	e.SetStoreDir(dir)
	sub := subscribeEvents(t, bus)

	th := e.CreateThread(context.Background(), "版本号", []domain.Workspace{{Path: dir}})
	if th.Rev != 1 {
		t.Fatalf("thread.created 应把 Rev 推到 1，实际 %d", th.Rev)
	}
	// 草稿每敲一下就会打一次，绝不能推进版本（否则事件的 rev 链被高频扰动）。
	if err := e.SetDraft(th.ID, `{"type":"doc","content":[]}`); err != nil {
		t.Fatalf("SetDraft 失败: %v", err)
	}
	if got, _ := e.GetThread(th.ID); got.Rev != th.Rev {
		t.Fatalf("草稿保存不得推进 Rev：%d → %d", th.Rev, got.Rev)
	}

	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)

	// 持久事件：BaseRev 接上一次的 Rev，Rev = BaseRev+1。
	// 流式增量（task_updated）与 tool_started 不进事件流的持久清单，不参与版本号。
	prevRev := uint64(0)
	seen := 0
	sawAssistantAppended := false
	timeout := time.After(5 * time.Second)
	for done := false; !done; {
		select {
		case ev := <-sub:
			if ev.ThreadID != th.ID || ev.Type == events.EventTaskUpdated || ev.Type == events.EventToolStarted {
				continue
			}
			if ev.BaseRev != prevRev || ev.Rev != prevRev+1 {
				t.Fatalf("事件 %s 的 rev 链断了：base=%d rev=%d，上一次 rev=%d", ev.Type, ev.BaseRev, ev.Rev, prevRev)
			}
			if ev.Type == events.EventAssistantAppended {
				sawAssistantAppended = true
				p, ok := ev.Payload.(events.AppendPayload)
				if !ok || len(p.Messages) != 1 || p.Messages[0].Role != "assistant" || p.Total < 1 {
					t.Fatalf("assistant_appended 载荷不对：%+v", ev.Payload)
				}
			}
			prevRev = ev.Rev
			seen++
			done = ev.Type == events.EventThreadCompleted
		case <-timeout:
			t.Fatalf("等 thread.completed 超时，已收 %d 条持久事件（rev=%d）", seen, prevRev)
		}
	}
	if !sawAssistantAppended {
		t.Fatal("assistant 落盘边界缺少 thread.assistant_appended 持久事件")
	}
	if seen < 4 {
		t.Fatalf("应至少收到 thread.created/turn_started/assistant_appended/completed 四条持久事件，实际 %d", seen)
	}

	// 盘上 rev 与最后一个事件一致：先 bump → 落盘 → 发事件，客户端拿到的 rev 不得大于盘上的。
	e2 := New(nil, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	disk, ok := e2.GetThread(th.ID)
	if !ok {
		t.Fatal("盘上找不到该 Thread")
	}
	if disk.Rev != prevRev {
		t.Fatalf("盘上 Rev 应为 %d，实际 %d", prevRev, disk.Rev)
	}
}
