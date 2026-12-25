package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// 最小复现：可恢复错误（断网/超时/5xx）连续失败超过旧固定 3 次预算后仍能恢复——
// 指数退避重试到成功，Thread 落 succeeded 而非 failed，并发出 thread.retrying 供 UI 展示重试进度。
func TestStreamRetryRecoversTransientFailure(t *testing.T) {
	var calls atomic.Int64
	prov := &funcProvider{fn: func(context.Context, providers.ChatReq, func(providers.StreamEvent)) (providers.Message, error) {
		if calls.Add(1) <= 5 {
			return providers.Message{}, providers.Transient(errors.New("dial tcp: no route to host"))
		}
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "恢复了"}}}, nil
	}}
	bus := events.NewEventBus()
	e := New(prov, bus, tools.NewRegistry())
	e.SetRetryPolicy(RetryPolicy{Enabled: true, MaxRetries: 10, BaseDelay: time.Millisecond, MaxDelay: time.Second})
	th := e.CreateThread(context.Background(), "断网恢复", []domain.Workspace{{Path: t.TempDir()}})
	sub := subscribeEvents(t, bus)
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 5*time.Second)
	if done.Summary != "恢复了" {
		t.Fatalf("应重试到成功，实际 summary=%q", done.Summary)
	}
	if got := calls.Load(); got != 6 {
		t.Fatalf("应 5 次失败 + 1 次成功共 6 次调用，实际 %d", got)
	}
	retrying := 0
	for {
		select {
		case ev := <-sub:
			if ev.Type == events.EventThreadRetrying {
				retrying++
				p, ok := ev.Payload.(events.RetryPayload)
				if !ok {
					t.Fatalf("thread.retrying payload 类型错: %T", ev.Payload)
				}
				if p.Attempt != retrying || p.MaxAttempts != 10 || p.DelayMs < 0 || p.Error == "" {
					t.Fatalf("thread.retrying payload 不对: %+v（第 %d 次）", p, retrying)
				}
			}
		default:
			if retrying != 5 {
				t.Fatalf("应发 5 次 thread.retrying，实际 %d", retrying)
			}
			return
		}
	}
}

// 不可重试错误（HTTP 400 等终态）立即失败，不白烧重试预算。
func TestStreamRetryFailFastNonRetryable(t *testing.T) {
	var calls atomic.Int64
	prov := &funcProvider{fn: func(context.Context, providers.ChatReq, func(providers.StreamEvent)) (providers.Message, error) {
		calls.Add(1)
		return providers.Message{}, &providers.HTTPStatusError{URL: "http://x", Status: 400, Body: "invalid_request_error"}
	}}
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	e.SetRetryPolicy(RetryPolicy{Enabled: true, MaxRetries: 10, BaseDelay: time.Millisecond, MaxDelay: time.Second})
	th := e.CreateThread(context.Background(), "终态快败", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	waitThread(t, e, th.ID, domain.StatusFailed, 5*time.Second)
	if got := calls.Load(); got != 1 {
		t.Fatalf("不可重试错误应只发一次，实际 %d 次", got)
	}
}

// Retry-After 等待超过策略 MaxDelay（如数小时配额窗口）直接 fail-fast，不挂住 Thread。
func TestStreamRetryFailFastOverMaxDelay(t *testing.T) {
	var calls atomic.Int64
	prov := &funcProvider{fn: func(context.Context, providers.ChatReq, func(providers.StreamEvent)) (providers.Message, error) {
		calls.Add(1)
		return providers.Message{}, &providers.HTTPStatusError{URL: "http://x", Status: 429, Body: "quota", RetryAfter: time.Hour}
	}}
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	e.SetRetryPolicy(RetryPolicy{Enabled: true, MaxRetries: 10, BaseDelay: time.Millisecond, MaxDelay: time.Minute})
	th := e.CreateThread(context.Background(), "长等待快败", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	waitThread(t, e, th.ID, domain.StatusFailed, 5*time.Second)
	if got := calls.Load(); got != 1 {
		t.Fatalf("超过 MaxDelay 的等待应直接失败不重试，实际 %d 次调用", got)
	}
}

// context 穿透（即使被标成瞬时错误）不进重试预算：交给 handleProviderFailure 的强制压缩。
func TestStreamRetrySkipsContextOverflow(t *testing.T) {
	var calls atomic.Int64
	prov := &funcProvider{fn: func(context.Context, providers.ChatReq, func(providers.StreamEvent)) (providers.Message, error) {
		calls.Add(1)
		return providers.Message{}, providers.Transient(errors.New("prompt is too long: 200001 tokens > 200000 maximum"))
	}}
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	e.SetRetryPolicy(RetryPolicy{Enabled: true, MaxRetries: 10, BaseDelay: time.Millisecond, MaxDelay: time.Second})
	th := e.CreateThread(context.Background(), "穿透直通", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	waitThread(t, e, th.ID, domain.StatusFailed, 5*time.Second)
	if got := calls.Load(); got != 1 {
		t.Fatalf("context 穿透不应进重试，实际 %d 次调用", got)
	}
}

// usageEventInputs 收集事件流里 task_updated(usage) 的 InputTokens 列表，静默 100ms 即视为发完。
// 用来锁定失败 attempt 的 usage 不得发给前端（否则前端按轮累加同样虚高）。
func usageEventInputs(t *testing.T, sub <-chan events.Event) []int {
	t.Helper()
	var out []int
	for {
		select {
		case ev := <-sub:
			if ev.Type == events.EventTaskUpdated {
				if p, ok := ev.Payload.(providers.StreamEvent); ok && p.Type == "usage" {
					out = append(out, p.Usage.InputTokens)
				}
			}
		case <-time.After(100 * time.Millisecond):
			return out
		}
	}
}

// 最小复现：失败 attempt 已流出的 usage 不得累加到 Thread/LastInputTokens，也不得发给前端。
func TestStreamRetryUsageNotDoubleCounted(t *testing.T) {
	var calls atomic.Int64
	prov := &funcProvider{fn: func(_ context.Context, _ providers.ChatReq, sink func(providers.StreamEvent)) (providers.Message, error) {
		if calls.Add(1) == 1 {
			sink(providers.StreamEvent{Type: "usage", Usage: providers.Usage{InputTokens: 999, OutputTokens: 99}})
			return providers.Message{}, providers.Transient(errors.New("connection reset by peer"))
		}
		sink(providers.StreamEvent{Type: "usage", Usage: providers.Usage{InputTokens: 100, OutputTokens: 5}})
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "好了"}}}, nil
	}}
	bus := events.NewEventBus()
	e := New(prov, bus, tools.NewRegistry())
	e.SetRetryPolicy(RetryPolicy{Enabled: true, MaxRetries: 3, BaseDelay: time.Millisecond, MaxDelay: time.Second})
	th := e.CreateThread(context.Background(), "用量不重计", []domain.Workspace{{Path: t.TempDir()}})
	sub := subscribeEvents(t, bus)
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 5*time.Second)
	if done.Usage.InputTokens != 100 || done.Usage.OutputTokens != 5 {
		t.Fatalf("只应计成功轮一次用量，实际 in=%d out=%d", done.Usage.InputTokens, done.Usage.OutputTokens)
	}
	if done.LastInputTokens != 100 {
		t.Fatalf("LastInputTokens 应为成功轮真值 100，实际 %d", done.LastInputTokens)
	}
	if got := usageEventInputs(t, sub); len(got) != 1 || got[0] != 100 {
		t.Fatalf("前端只应收到成功轮一次 usage 事件，实际 %v", got)
	}
}

// 成功轮无 usage 时，不得沿用失败轮 lastUsage，也不得发出失败轮 usage 事件。
func TestStreamRetryUsageStaleNotCarried(t *testing.T) {
	var calls atomic.Int64
	prov := &funcProvider{fn: func(_ context.Context, _ providers.ChatReq, sink func(providers.StreamEvent)) (providers.Message, error) {
		if calls.Add(1) == 1 {
			sink(providers.StreamEvent{Type: "usage", Usage: providers.Usage{InputTokens: 100, OutputTokens: 5}})
			return providers.Message{}, providers.Transient(errors.New("connection reset by peer"))
		}
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "好了"}}}, nil
	}}
	bus := events.NewEventBus()
	e := New(prov, bus, tools.NewRegistry())
	e.SetRetryPolicy(RetryPolicy{Enabled: true, MaxRetries: 3, BaseDelay: time.Millisecond, MaxDelay: time.Second})
	th := e.CreateThread(context.Background(), "不沿用失败轮", []domain.Workspace{{Path: t.TempDir()}})
	sub := subscribeEvents(t, bus)
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 5*time.Second)
	if done.Usage.InputTokens != 0 || done.Usage.OutputTokens != 0 {
		t.Fatalf("失败轮 usage 不应入账，实际 in=%d out=%d", done.Usage.InputTokens, done.Usage.OutputTokens)
	}
	if done.LastInputTokens != 0 {
		t.Fatalf("成功轮无 usage 不应沿用失败轮 100，实际 %d", done.LastInputTokens)
	}
	if got := usageEventInputs(t, sub); len(got) != 0 {
		t.Fatalf("成功轮无 usage 不应发 usage 事件，实际 %v", got)
	}
}

// RetryPayload 的 JSON 键必须小写（前端 useLiveFeed 按 attempt/maxAttempts/delayMs 解析）。
func TestRetryPayloadJSONKeys(t *testing.T) {
	b, err := json.Marshal(events.RetryPayload{Attempt: 1, MaxAttempts: 20, DelayMs: 500, Error: "boom"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, k := range []string{`"attempt":1`, `"maxAttempts":20`, `"delayMs":500`, `"error":"boom"`} {
		if !strings.Contains(s, k) {
			t.Fatalf("RetryPayload JSON 缺键 %s: %s", k, s)
		}
	}
}

// retryWait 口径锁定：指数退避封顶 8s、向下 jitter 在 [0.75,1] 内、Retry-After 权威、超 MaxDelay 返回 false。
func TestRetryWaitPolicy(t *testing.T) {
	p := RetryPolicy{Enabled: true, MaxRetries: 20, BaseDelay: 500 * time.Millisecond, MaxDelay: 5 * time.Minute}
	prev := time.Duration(0)
	for attempt := 0; attempt < 10; attempt++ {
		wait, ok := retryWait(p, attempt, errors.New("boom"))
		if !ok {
			t.Fatalf("attempt=%d 不应判超上限: %s", attempt, wait)
		}
		if wait <= 0 || wait > retryBackoffCap {
			t.Fatalf("attempt=%d 等待越界: %s", attempt, wait)
		}
		// 无 Retry-After 时，前 4 次应严格递增（指数退避），后续被 8s 封顶。
		if attempt < 4 && wait <= prev {
			t.Fatalf("前几次退避应指数增长: attempt=%d wait=%s prev=%s", attempt, wait, prev)
		}
		prev = wait
	}
	// Retry-After 覆盖退避。
	if wait, ok := retryWait(p, 0, &providers.HTTPStatusError{Status: 429, RetryAfter: 3 * time.Second}); !ok || wait != 3*time.Second {
		t.Fatalf("Retry-After 应权威覆盖: wait=%s ok=%v", wait, ok)
	}
	// 超 MaxDelay fail-fast。
	if _, ok := retryWait(p, 0, &providers.HTTPStatusError{Status: 429, RetryAfter: time.Hour}); ok {
		t.Fatal("Retry-After 超 MaxDelay 应判不重试")
	}
	// MaxDelay=0 模拟无上限。
	uncapped := RetryPolicy{Enabled: true, MaxRetries: 1, BaseDelay: time.Millisecond, MaxDelay: 0}
	if _, ok := retryWait(uncapped, 0, &providers.HTTPStatusError{Status: 429, RetryAfter: time.Hour}); !ok {
		t.Fatal("MaxDelay=0 应视为无上限")
	}
}
