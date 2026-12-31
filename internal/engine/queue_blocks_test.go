package engine

import (
	"context"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// QueueBlocks 跑中：提示词进 WakeQueue（单条 text 块），不进 PendingSteer、状态仍 running；
// 当前 turn 收尾后队列自动消费成独立 turn，请求里带排队的提示词。
func TestQueueBlocksInTurnEnqueuesWakeThenRunsAfterTurn(t *testing.T) {
	prov := &wakeQueueProvider{gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "queue 跑中", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), parent.ID, "开始"); err != nil {
		t.Fatalf("首个 prompt 应受理: %v", err)
	}
	select {
	case <-prov.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("首轮 Stream 未进入")
	}

	taskID, err := e.QueueBlocks(context.Background(), parent.ID, []BlockInput{{Kind: "text", Text: "排队提示词"}})
	if err != nil {
		t.Fatalf("跑中 QueueBlocks 应受理: %v", err)
	}
	if taskID != "" {
		t.Fatalf("跑中入队应回空 taskID，实际 %q", taskID)
	}
	got, ok := e.GetThread(parent.ID)
	if !ok {
		t.Fatal("Thread 丢失")
	}
	if len(got.WakeQueue) != 1 || got.WakeQueue[0].Kind != "text" || got.WakeQueue[0].Text != "排队提示词" {
		t.Fatalf("WakeQueue 应有 1 条 text 块排队提示词，实际 %+v", got.WakeQueue)
	}
	if len(got.PendingSteer) != 0 {
		t.Fatalf("跑中入队不得进 PendingSteer，实际 %d 条", len(got.PendingSteer))
	}
	if got.Status != domain.StatusRunning {
		t.Fatalf("入队后当前 turn 状态应仍 running，实际 %s", got.Status)
	}

	close(prov.gate)
	waitFor(t, "队列消费成新 turn", 10*time.Second, func() bool {
		cur, ok := e.GetThread(parent.ID)
		return ok && cur.Status == domain.StatusSucceeded && len(cur.WakeQueue) == 0 && len(prov.mainCalls()) >= 2
	})
	calls := prov.mainCalls()
	if len(calls) != 2 {
		t.Fatalf("应恰 2 次主请求（首轮 + 队列提示词各一 turn），实际 %d", len(calls))
	}
	found := false
	for _, m := range calls[1] {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Blocks {
			if b.Kind == "text" && b.Text == "排队提示词" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("第二个 turn 请求应带排队的提示词，实际 %+v", calls[1])
	}
}

// QueueBlocks 空闲：直接按 prompt 起新 turn，回非空 taskID，不占 WakeQueue。
func TestQueueBlocksIdleStartsTurn(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "queue 空闲", []domain.Workspace{{Path: t.TempDir()}})
	taskID, err := e.QueueBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "空闲提示词"}})
	if err != nil {
		t.Fatalf("空闲 QueueBlocks 应受理: %v", err)
	}
	if taskID == "" {
		t.Fatal("空闲 QueueBlocks 应回新 taskID")
	}
	waitFor(t, "空闲 queue 起 turn 并收尾", 10*time.Second, func() bool {
		cur, ok := e.GetThread(th.ID)
		if !ok || cur.Status != domain.StatusSucceeded {
			return false
		}
		for _, m := range cur.Messages {
			if m.Role != "user" {
				continue
			}
			for _, b := range m.Blocks {
				if b.Kind == "text" && b.Text == "空闲提示词" {
					return true
				}
			}
		}
		return false
	})
	cur, _ := e.GetThread(th.ID)
	if len(cur.WakeQueue) != 0 {
		t.Fatalf("空闲 queue 不得入 WakeQueue，实际 %+v", cur.WakeQueue)
	}
}

// /queue 跑中仅支持纯文本：单 text（含引用块元数据）直收，多 text 空行拼接，图片/引用混排回错。
func TestWakeBlockFromTexts(t *testing.T) {
	q := &domain.QuoteInfo{Text: "引文", Comment: "评论"}
	single, err := wakeBlockFromTexts("th_1", []domain.Block{{Kind: "text", Text: "引用提示", Quote: q}})
	if err != nil || single.Quote == nil || single.Text != "引用提示" {
		t.Fatalf("单 text 引用块应直收，实际 %+v err=%v", single, err)
	}
	joined, err := wakeBlockFromTexts("th_1", []domain.Block{{Kind: "text", Text: "A"}, {Kind: "text", Text: "B"}})
	if err != nil || joined.Kind != "text" || joined.Text != "A\n\nB" {
		t.Fatalf("多 text 块应空行拼接成单块，实际 %+v err=%v", joined, err)
	}
	if _, err := wakeBlockFromTexts("th_1", []domain.Block{{Kind: "image", Name: "att", Args: "image/png"}}); err == nil {
		t.Fatal("图片块应拒")
	}
	if _, err := wakeBlockFromTexts("th_1", []domain.Block{{Kind: "text", Text: "A"}, {Kind: "text", Text: "B", Quote: q}}); err == nil {
		t.Fatal("引用块混排应拒")
	}
}
