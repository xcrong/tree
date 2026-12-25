package engine

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// funcProvider 用单测内联函数驱动 Stream，按调用序切换行为。
type funcProvider struct {
	fn func(context.Context, providers.ChatReq, func(providers.StreamEvent)) (providers.Message, error)
}

func (p *funcProvider) Kind() string      { return "stub" }
func (p *funcProvider) ModelName() string { return "stub" }
func (p *funcProvider) Stream(ctx context.Context, req providers.ChatReq, cb func(providers.StreamEvent)) (providers.Message, error) {
	if isRecapReq(req) {
		return providers.Message{Role: "assistant"}, nil
	}
	return p.fn(ctx, req, cb)
}

// echoLastUserReq 回显请求里最后一段 user 文本，供断言跑中 steer 真被下一请求带上。
func echoLastUserReq(req providers.ChatReq) providers.Message {
	last := ""
	for _, m := range req.Messages {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Blocks {
			if b.Kind == "text" {
				last = b.Text
			}
		}
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "收到转向：" + last}}}
}

// failGateProvider 首轮阻塞在 gate 上（便于跑中插 steer），前 failCalls 次回非 ctx 错误耗尽
// attempt 重试，之后回显最后一条 user 文本（修好后由新 turn 消费）。
type failGateProvider struct {
	gate      chan struct{}
	entered   chan struct{}
	failCalls int64
	calls     atomic.Int64
}

func (p *failGateProvider) Kind() string      { return "stub" }
func (p *failGateProvider) ModelName() string { return "stub" }
func (p *failGateProvider) Stream(ctx context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	n := p.calls.Add(1)
	if n == 1 {
		close(p.entered)
		select {
		case <-ctx.Done():
			return providers.Message{}, ctx.Err()
		case <-p.gate:
		}
	}
	if n <= p.failCalls {
		return providers.Message{}, providers.Transient(errors.New("provider boom"))
	}
	return echoLastUserReq(req), nil
}

// cancelGateProvider 首轮进 Stream 后等 ctx 取消，之后的新 turn 回显最后一条 user 文本。
type cancelGateProvider struct {
	entered chan struct{}
	calls   atomic.Int64
}

func (p *cancelGateProvider) Kind() string      { return "stub" }
func (p *cancelGateProvider) ModelName() string { return "stub" }
func (p *cancelGateProvider) Stream(ctx context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if p.calls.Add(1) == 1 {
		close(p.entered)
		<-ctx.Done()
		return providers.Message{}, ctx.Err()
	}
	return echoLastUserReq(req), nil
}

// assertSteerConsumed 断言 steer user 消息之后确有 assistant 回复（块真被消费，而非停在流尾）。
func assertSteerConsumed(t *testing.T, th domain.Thread, steerText string) {
	t.Helper()
	if th.Status != domain.StatusSucceeded {
		t.Fatalf("末轮应成功收尾，实际 %s；消息=%+v", th.Status, th.Messages)
	}
	idx := -1
	for i, m := range th.Messages {
		if m.Role == "user" && len(m.Blocks) > 0 && m.Blocks[0].Kind == "text" && m.Blocks[0].Text == steerText {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatalf("未找到 steer 消息 %q；消息=%+v", steerText, th.Messages)
	}
	for _, m := range th.Messages[idx+1:] {
		if m.Role == "assistant" && len(m.Blocks) > 0 && m.Blocks[0].Kind == "text" && m.Blocks[0].Text == "收到转向："+steerText {
			return
		}
	}
	t.Fatalf("steer %q 后无回显回复，仍是孤儿消息；消息=%+v", steerText, th.Messages)
}

// 最小复现：跑中 steer 落盘后当前 turn provider 失败（重试耗尽）→ steer 块仍须被新 turn 消费，
// 且不落 Failed 终态、不重复唤醒父。
func TestSteerWhileRunningFailureStillConsumed(t *testing.T) {
	p := &failGateProvider{gate: make(chan struct{}), entered: make(chan struct{}), failCalls: 3}
	bus := events.NewEventBus()
	e := New(p, bus, tools.NewRegistry())
	e.SetRetryPolicy(RetryPolicy{Enabled: true, MaxRetries: 2, BaseDelay: time.Millisecond, MaxDelay: time.Second})
	th := e.CreateThread(context.Background(), "失败续消费", []domain.Workspace{{Path: t.TempDir()}})
	sub := subscribeEvents(t, bus)
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	<-p.entered
	if taskID, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "转向"}}); err != nil || taskID != "" {
		t.Fatalf("跑中 steer 应空挡落盘：taskID=%q err=%v", taskID, err)
	}
	close(p.gate)
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	assertSteerConsumed(t, done, "转向")
	// 不应有失败/中断终态事件（否则 UI 会看到假失败且父收到重复 done）。
drain:
	for {
		select {
		case ev := <-sub:
			if ev.Type == events.EventThreadFailed || ev.Type == events.EventThreadInterrupted {
				t.Fatalf("steer 续跑不应落失败/中断终态：%s %+v", ev.Type, ev)
			}
		default:
			break drain
		}
	}
}

// 最小复现：跑中 steer 落盘后 turn 被取消 → steer 块仍须被新 turn 消费，不落 cancelled 终态。
func TestSteerWhileRunningCancelStillConsumed(t *testing.T) {
	p := &cancelGateProvider{entered: make(chan struct{})}
	bus := events.NewEventBus()
	e := New(p, bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "取消续消费", []domain.Workspace{{Path: t.TempDir()}})
	sub := subscribeEvents(t, bus)
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	<-p.entered
	if taskID, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "转向"}}); err != nil || taskID != "" {
		t.Fatalf("跑中 steer 应空挡落盘：taskID=%q err=%v", taskID, err)
	}
	if err := e.Interrupt(th.ID); err != nil {
		t.Fatalf("interrupt 失败: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	assertSteerConsumed(t, done, "转向")
drain:
	for {
		select {
		case ev := <-sub:
			if ev.Type == events.EventThreadInterrupted {
				t.Fatalf("steer 续跑不应落中断终态：%+v", ev)
			}
		default:
			break drain
		}
	}
}

// 最小复现：工具批次未闭合时 steer 只入 PendingSteer，随后批次被打断取消 →
// 退出收尾 drain 的 steer 仍须被新 turn 消费。
func TestSteerPendingOnToolCancelStillConsumed(t *testing.T) {
	fastDone := make(chan struct{}, 1)
	reg := tools.NewRegistry()
	reg.Register(tools.ToolDef{
		Name:     "fast",
		ReadOnly: true,
		Handler: func(_ context.Context, _ string) (tools.Result, error) {
			fastDone <- struct{}{}
			return tools.Result{Output: "fast ok"}, nil
		},
	})
	reg.Register(tools.ToolDef{
		Name:     "block",
		ReadOnly: true,
		Handler: func(ctx context.Context, _ string) (tools.Result, error) {
			<-ctx.Done()
			return tools.Result{}, ctx.Err()
		},
	})
	var calls atomic.Int64
	prov := &funcProvider{fn: func(ctx context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
		if calls.Add(1) == 1 {
			return providers.Message{Role: "assistant", Blocks: []providers.Block{
				{Kind: "text", Text: "调工具"},
				{Kind: "toolcall", ToolID: "c1", Name: "fast", Args: "{}"},
				{Kind: "toolcall", ToolID: "c2", Name: "block", Args: "{}"},
			}}, nil
		}
		return echoLastUserReq(req), nil
	}}
	e := New(prov, events.NewEventBus(), reg)
	th := e.CreateThread(context.Background(), "批次内取消续消费", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	<-fastDone
	// 等 c1 结果落盘、c2 仍在执行：此时批次未闭合，steer 应入 PendingSteer。
	dead := time.Now().Add(2 * time.Second)
	for time.Now().Before(dead) {
		e.mu.Lock()
		h, _ := e.convLocked(th.ID)
		gotResult := len(*h.msgs) >= 3
		e.mu.Unlock()
		if gotResult {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if taskID, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "转向"}}); err != nil || taskID != "" {
		t.Fatalf("批次内 steer 应入队：taskID=%q err=%v", taskID, err)
	}
	e.mu.Lock()
	h, _ := e.convLocked(th.ID)
	queued := len(*h.pending)
	e.mu.Unlock()
	if queued != 1 {
		t.Fatalf("steer 应留在 PendingSteer 等待批次收口，实际 %d 条", queued)
	}
	if err := e.Interrupt(th.ID); err != nil {
		t.Fatalf("interrupt 失败: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	assertSteerConsumed(t, done, "转向")
}

// 续跑不是无限重试：steer 触发一次新 turn 后若仍失败，新 turn 的基线已含该 steer，
// 应干净落 Failed、恰好 2 个 turn 与 1 次失败终态事件。
func TestSteerContinuationDoesNotLoopForever(t *testing.T) {
	entered := make(chan struct{})
	gate := make(chan struct{})
	var calls atomic.Int64
	prov := &funcProvider{fn: func(ctx context.Context, _ providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
		if calls.Add(1) == 1 {
			close(entered)
			select {
			case <-ctx.Done():
				return providers.Message{}, ctx.Err()
			case <-gate:
			}
		}
		return providers.Message{}, providers.Transient(errors.New("always boom"))
	}}
	bus := events.NewEventBus()
	e := New(prov, bus, tools.NewRegistry())
	e.SetRetryPolicy(RetryPolicy{Enabled: true, MaxRetries: 2, BaseDelay: time.Millisecond, MaxDelay: time.Second})
	th := e.CreateThread(context.Background(), "续跑封顶", []domain.Workspace{{Path: t.TempDir()}})
	sub := subscribeEvents(t, bus)
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	<-entered
	if taskID, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "转向"}}); err != nil || taskID != "" {
		t.Fatalf("跑中 steer 应空挡落盘：taskID=%q err=%v", taskID, err)
	}
	close(gate)
	waitThread(t, e, th.ID, domain.StatusFailed, 10*time.Second)
	// 旧 turn 与续跑 turn 各耗尽 重试预算（1+2 次尝试）即停。
	if got := calls.Load(); got != 2*(2+1) {
		t.Fatalf("续跑不应无限循环：Stream 调用 %d 次，期望 %d", got, 2*(2+1))
	}
	failed := 0
	started := 0
	for {
		select {
		case ev := <-sub:
			switch ev.Type {
			case events.EventThreadFailed:
				failed++
			case events.EventTurnStarted:
				started++
			}
		default:
			if failed != 1 || started != 2 {
				t.Fatalf("应恰好 2 个 turn、1 次失败终态：started=%d failed=%d", started, failed)
			}
			return
		}
	}
}
