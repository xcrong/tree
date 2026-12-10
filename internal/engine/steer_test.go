package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// 空闲 steer 同 prompt 路径：受理返 taskId，新 user 消息落盘，turn 成功收尾。
func TestSteerIdleStartsTurn(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "空闲转向", []session.Workspace{{Path: t.TempDir()}})
	taskID, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "转向"}})
	if err != nil {
		t.Fatalf("空闲 steer 应受理: %v", err)
	}
	if taskID == "" {
		t.Fatal("空闲 steer 应返 taskId")
	}
	done := waitThread(t, e, th.ID, session.StatusSucceeded, 10*time.Second)
	if len(done.Messages) != 2 { // user + assistant
		t.Fatalf("steer 后应为 user+assistant 两条消息，实际 %d 条", len(done.Messages))
	}
	if got := done.Messages[0].Blocks[0].Text; got != "转向" {
		t.Fatalf("首条应为 steer 文本，实际 %q", got)
	}
}

// 跑中连续 steer：cancel 旧 loop → 等锁放 → 新 turn。
// 旧 task 发 interrupted，新 task 发 turn_started，不死锁、不误删新 running。
func TestSteerWhileRunning(t *testing.T) {
	gate := &gateProvider{ch: make(chan struct{}), text: "收尾"}
	bus := transport.NewEventBus()
	e := New(gate, bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "跑中转向", []session.Workspace{{Path: t.TempDir()}})
	sub := bus.Subscribe()
	oldTask, err := e.Prompt(context.Background(), th.ID, "开始")
	if err != nil {
		t.Fatalf("首个 prompt 应受理: %v", err)
	}
	time.Sleep(200 * time.Millisecond) // 确保旧 loop 已持锁进 Stream

	task1, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "转向一"}})
	if err != nil {
		t.Fatalf("跑中 steer 应受理（非 409）: %v", err)
	}
	if task1 == "" || task1 == oldTask {
		t.Fatalf("跑中 steer 应返新 taskId，旧=%s 新=%s", oldTask, task1)
	}
	time.Sleep(200 * time.Millisecond) // 确保新 loop 已持锁进 Stream，再连打一次
	task2, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "转向二"}})
	if err != nil {
		t.Fatalf("连续 steer 应受理（不死锁）: %v", err)
	}
	if task2 == "" || task2 == task1 {
		t.Fatalf("连续 steer 应返更新 taskId，一=%s 二=%s", task1, task2)
	}
	close(gate.ch) // 放行末轮 Stream
	done := waitThread(t, e, th.ID, session.StatusSucceeded, 10*time.Second)
	if done.Status != session.StatusSucceeded {
		t.Fatalf("末轮应成功收尾，实际 %s", done.Status)
	}
	// 两次 steer 文本都应追加为 user 消息。
	var users []string
	for _, m := range done.Messages {
		if m.Role == "user" && len(m.Blocks) > 0 && m.Blocks[0].Kind == "text" {
			users = append(users, m.Blocks[0].Text)
		}
	}
	if len(users) != 3 || users[0] != "开始" || users[1] != "转向一" || users[2] != "转向二" {
		t.Fatalf("user 消息应为 开始/转向一/转向二，实际 %q", users)
	}
	// 事件序：旧 loop 发 interrupted 后新 loop 才发 turn_started。
	var interrupted, started []string
	timeout := time.After(5 * time.Second)
	for len(interrupted) < 2 || len(started) < 3 {
		select {
		case ev := <-sub:
			switch ev.Type {
			case transport.EventThreadInterrupted:
				interrupted = append(interrupted, ev.TaskID)
			case transport.EventTurnStarted:
				started = append(started, ev.TaskID)
			}
		case <-timeout:
			t.Fatalf("事件缺损：interrupted=%v turnStarted=%v", interrupted, started)
		}
	}
	if len(started) != 3 || started[0] != oldTask || started[1] != task1 || started[2] != task2 {
		t.Fatalf("新 turn 应按序启动，old=%s task1=%s task2=%s started=%v", oldTask, task1, task2, started)
	}
}

// steer 拒绝口径：归档 409（含已归档）、空块 400（含空）、不存在 404。
func TestSteerRejects(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "拒绝", []session.Workspace{{Path: t.TempDir()}})
	if err := e.ArchiveThread(th.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "x"}}); err == nil || !strings.Contains(err.Error(), "已归档") {
		t.Fatalf("归档 steer 应拒（已归档），实际 err=%v", err)
	}
	if err := e.ArchiveThread(th.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SteerBlocks(context.Background(), th.ID, nil); err == nil || !strings.Contains(err.Error(), "空") {
		t.Fatalf("空 blocks steer 应拒（含空），实际 err=%v", err)
	}
	if _, err := e.SteerBlocks(context.Background(), "th_404", []BlockInput{{Kind: "text", Text: "x"}}); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("不存在 steer 应 404，实际 err=%v", err)
	}
	got, _ := e.GetThread(th.ID)
	if len(got.Messages) != 0 {
		t.Fatalf("拒绝后不应追加消息，实际 %d 条", len(got.Messages))
	}
}
