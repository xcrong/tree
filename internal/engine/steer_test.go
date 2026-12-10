package engine

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// gapProvider 首轮阻塞在 gate 上（ctx 取消会立刻返回 ctx.Err，供区分硬打断与空挡插入）；
// 放行回「第一答」；后续轮回显请求里最后一条 user 文本，证明空挡插入已被下一轮带上。
type gapProvider struct {
	gate  chan struct{}
	calls atomic.Int64
}

func (g *gapProvider) Kind() string      { return "stub" }
func (g *gapProvider) ModelName() string { return "stub" }
func (g *gapProvider) Stream(ctx context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if g.calls.Add(1) == 1 {
		select {
		case <-ctx.Done():
			return providers.Message{}, ctx.Err()
		case <-g.gate:
		}
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "第一答"}}}, nil
	}
	last := ""
	for _, m := range req.Messages {
		if m.Role == "user" {
			last = m.Text()
		}
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "收到转向：" + last}}}, nil
}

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

// 跑中 steer 空挡插入：不 cancel 当前 turn（阻塞中的 Stream 不因 ctx 取消返回、不发 interrupted、
// 不起新 task），只追加 user 消息；放行后 loop 在迭代边界续跑并把 steer 带进下一请求。
func TestSteerWhileRunningGapInsert(t *testing.T) {
	gate := &gapProvider{gate: make(chan struct{})}
	bus := transport.NewEventBus()
	e := New(gate, bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "跑中转向", []session.Workspace{{Path: t.TempDir()}})
	sub := bus.Subscribe()
	oldTask, err := e.Prompt(context.Background(), th.ID, "开始")
	if err != nil {
		t.Fatalf("首个 prompt 应受理: %v", err)
	}
	time.Sleep(200 * time.Millisecond) // 确保旧 loop 已进 Stream 并阻塞在 gate 上

	for _, txt := range []string{"转向一", "转向二"} {
		taskID, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: txt}})
		if err != nil {
			t.Fatalf("跑中 steer %q 应受理: %v", txt, err)
		}
		if taskID != "" {
			t.Fatalf("空挡插入不应起新 task，实际 taskID=%q（旧=%s）", taskID, oldTask)
		}
	}
	time.Sleep(300 * time.Millisecond) // gate 未放：若被硬打断，此刻早已 interrupted 并换轮

	// 阻塞期间：仍是同一轮在跑，无 interrupted，只有一条 turn_started。
	if got, _ := e.GetThread(th.ID); got.Status != session.StatusRunning {
		t.Fatalf("空挡插入期间应保持 running，实际 %s", got.Status)
	}
	var interrupted, started []string
drain:
	for {
		select {
		case ev := <-sub:
			switch ev.Type {
			case transport.EventThreadInterrupted:
				interrupted = append(interrupted, ev.TaskID)
			case transport.EventTurnStarted:
				started = append(started, ev.TaskID)
			}
		default:
			break drain
		}
	}
	if len(interrupted) != 0 || len(started) != 1 || started[0] != oldTask {
		t.Fatalf("阻塞期间不应打断/另起轮次：interrupted=%v started=%v", interrupted, started)
	}

	close(gate.gate) // 放行首轮 Stream；空挡检查应发现两条 steer 并续跑第二轮
	done := waitThread(t, e, th.ID, session.StatusSucceeded, 10*time.Second)
	if done.Status != session.StatusSucceeded {
		t.Fatalf("末轮应成功收尾，实际 %s", done.Status)
	}
	var users, assistants []string
	for _, m := range done.Messages {
		if len(m.Blocks) == 0 || m.Blocks[0].Kind != "text" {
			continue
		}
		switch m.Role {
		case "user":
			users = append(users, m.Blocks[0].Text)
		case "assistant":
			assistants = append(assistants, m.Blocks[0].Text)
		}
	}
	if len(users) != 3 || users[0] != "开始" || users[1] != "转向一" || users[2] != "转向二" {
		t.Fatalf("user 消息应为 开始/转向一/转向二，实际 %q", users)
	}
	// 第二轮回复回显最后一条 user：证明 steer 已被下一请求消费（而非只落盘没人读）。
	if len(assistants) != 2 || assistants[0] != "第一答" || assistants[1] != "收到转向：转向二" {
		t.Fatalf("应续跑第二轮并带上 steer，实际 assistants=%q", assistants)
	}
	// 全程无 interrupted、只一条 turn_started。
drainAll:
	for {
		select {
		case ev := <-sub:
			switch ev.Type {
			case transport.EventThreadInterrupted:
				interrupted = append(interrupted, ev.TaskID)
			case transport.EventTurnStarted:
				started = append(started, ev.TaskID)
			}
		default:
			break drainAll
		}
	}
	if len(interrupted) != 0 || len(started) != 1 {
		t.Fatalf("空挡插入全程不应打断/另起轮次：interrupted=%v started=%v", interrupted, started)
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
