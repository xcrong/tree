package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// scriptedServer 按“是否已含 tool 结果”分发：首轮给 toolcall，后续给收尾文本。
// 任一工种的 httptest URL 都能跑通Thread→SubThread。
func scriptedServer(t *testing.T, kind providers.ProviderKind) *httptest.Server {
	t.Helper()
	frames := readFixture(t, string(kind)+".sse.jsonl")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		hasToolResult := strings.Contains(string(body), `"role":"tool"`) ||
			strings.Contains(string(body), `function_call_output`) ||
			strings.Contains(string(body), `tool_result`)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl, _ := w.(http.Flusher)
		write := func(event, data string) {
			if event != "" {
				_, _ = w.Write([]byte("event: " + event + "\n"))
			}
			_, _ = w.Write([]byte("data: " + data + "\n\n"))
			if fl != nil {
				fl.Flush()
			}
		}
		if !hasToolResult {
			for _, f := range frames {
				write(f.event, f.data)
			}
			return
		}
		switch kind {
		case providers.KindChat:
			write("", `{"choices":[{"delta":{"content":"收尾完成"}}]}`)
			write("", `[DONE]`)
		case providers.KindResponses:
			write("response.output_text.delta", `{"type":"response.output_text.delta","delta":"收尾完成"}`)
			write("response.completed", `{"type":"response.completed","response":{"usage":{"input_tokens":1,"output_tokens":1}}}`)
		case providers.KindAnthropic:
			write("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`)
			write("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"收尾完成"}}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

type frame struct {
	event string
	data  string
}

func readFixture(t *testing.T, name string) []frame {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "providers", "testdata", name))
	if err != nil {
		t.Fatalf("读 fixture 失败: %v", err)
	}
	var out []frame
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var f struct {
			Event string `json:"event"`
			Data  string `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			t.Fatalf("fixture 解析失败: %v", err)
		}
		out = append(out, frame{f.Event, f.Data})
	}
	return out
}

func buildProvider(t *testing.T, kind providers.ProviderKind, srv *httptest.Server) providers.Provider {
	t.Helper()
	// 上一棒 config 收紧：api_key_env 为空即报错；单测用 Setenv 给哑 key（不碰 providers）。
	t.Setenv("TREE_TEST_KEY_NONE", "dummy")
	c := providers.CustomProvider{ID: "t", Kind: kind, BaseURL: srv.URL, APIKeyEnv: "TREE_TEST_KEY_NONE",
		Model: "m", ModelProfiles: []providers.ModelProfile{{ID: "m"}}}
	p, err := c.Build(srv.Client())
	if err != nil {
		t.Fatalf("build 失败: %v", err)
	}
	return p
}

// waitFor 轮询条件直至成立或超时：时序敏感断言一律等事件/状态，
// 不 sleep 猜时序（AGENTS.md §5）。负向断言（不应发生）才用观察窗。
func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	dead := time.Now().Add(timeout)
	for time.Now().Before(dead) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待 %s 超时（%v）", what, timeout)
}

func waitThread(t *testing.T, e *Engine, id string, want domain.Status, timeout time.Duration) domain.Thread {
	t.Helper()
	dead := time.Now().Add(timeout)
	for time.Now().Before(dead) {
		if th, ok := e.GetThread(id); ok && th.Status == want {
			return th
		}
		time.Sleep(20 * time.Millisecond)
	}
	th, _ := e.GetThread(id)
	t.Fatalf("Thread %s 等待 %s 超时，当前 %+v", id, want, th)
	return th
}

func waitSub(t *testing.T, e *Engine, id string, want domain.Status, timeout time.Duration) domain.SubThread {
	t.Helper()
	dead := time.Now().Add(timeout)
	for time.Now().Before(dead) {
		if s, ok := e.GetSubThread(id); ok && s.Status == want {
			return s
		}
		time.Sleep(20 * time.Millisecond)
	}
	s, _ := e.GetSubThread(id)
	t.Fatalf("SubThread %s 等待 %s 超时，当前 %+v", id, want, s)
	return s
}

// 任一工种跑通Thread→SubThread，Summary 回抛。
func TestMainSubAllKinds(t *testing.T) {
	for _, kind := range []providers.ProviderKind{providers.KindChat, providers.KindResponses, providers.KindAnthropic} {
		t.Run(string(kind), func(t *testing.T) {
			srv := scriptedServer(t, kind)
			bus := events.NewEventBus()
			e := New(buildProvider(t, kind, srv), bus, tools.NewRegistry())
			dir := t.TempDir()

			main := e.CreateThread(context.Background(), "整理目录", []domain.Workspace{{Path: dir}})
			subscribeEvents(t, bus)
			if _, err := e.Prompt(context.Background(), main.ID, "开始"); err != nil {
				t.Fatalf("prompt 失败: %v", err)
			}
			done := waitThread(t, e, main.ID, domain.StatusSucceeded, 10*time.Second)
			if done.Summary == "" {
				t.Fatal("Thread Summary 为空")
			}

			child, _, err := e.SpawnSubThread(context.Background(), main.ID, "子任务", "子开始", domain.KindWorker)
			if err != nil {
				t.Fatalf("spawn 失败: %v", err)
			}
			cdone := waitSub(t, e, child.ID, domain.StatusSucceeded, 10*time.Second)
			if cdone.Summary == "" {
				t.Fatal("SubThread Summary 为空，回抛失败")
			}
		})
	}
}

// exec 无审批直跑；全程无 approval_required。
func TestExecRunsDirectly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		if strings.Contains(string(body), `"role":"tool"`) {
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"执行完毕\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_exec1\",\"function\":{\"name\":\"exec\",\"arguments\":\"{\\\"description\\\":\\\"打招呼\\\",\\\"cmd\\\":\\\"echo ok\\\"}\"}}]}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	bus := events.NewEventBus()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), bus, tools.NewRegistry())
	dir := t.TempDir()
	th := e.CreateThread(context.Background(), "跑命令", []domain.Workspace{{Path: dir}})
	subscribeEvents(t, bus)
	if _, err := e.Prompt(context.Background(), th.ID, "跑一下"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	if !strings.Contains(done.Summary, "执行完毕") {
		t.Fatalf("Summary 错误: %q", done.Summary)
	}
	if len(done.Diff) == 0 {
		t.Fatal("exec 前应写先存 Diff")
	}
	// Diff 本质是写审计（非文件快照）：须为含 call_id/name 的 JSON。
	var audit map[string]string
	if err := json.Unmarshal(done.Diff, &audit); err != nil {
		t.Fatalf("Diff 应为审计 JSON，实际 %q: %v", string(done.Diff), err)
	}
	if audit["call_id"] == "" || audit["name"] == "" {
		t.Fatalf("审计字段缺损（需 call_id/name 非空），实际 %v", audit)
	}
}

// Prompt 串行快拒：runLoop 全程持有Thread 锁时，第二次 Prompt 必须立即
// 返回“正在跑”，不得阻塞 UI 线程等一整个流式循环。
func TestPromptSecondFailsFastWhileRunning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	bus := events.NewEventBus()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "慢任务", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("首个 prompt 应受理: %v", err)
	}
	start := time.Now()
	_, err := e.Prompt(context.Background(), th.ID, "再来一句")
	el := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "正在跑") {
		t.Fatalf("串行中应快拒“正在跑”，实际 err=%v", err)
	}
	if el > 500*time.Millisecond {
		t.Fatalf("串行拒绝应立即返回，实际耗时 %v（疑似阻塞在Thread 锁上）", el)
	}
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
}

// Interrupt DFS 取消。
func TestInterruptCancels(t *testing.T) {
	entered := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		time.Sleep(3 * time.Second)
		w.WriteHeader(200)
	}))
	defer srv.Close()
	bus := events.NewEventBus()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "慢任务", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	<-entered // 确认已进 Stream 再中断
	if err := e.Interrupt(th.ID); err != nil {
		t.Fatal(err)
	}
	waitThread(t, e, th.ID, domain.StatusCancelled, 10*time.Second)
}

// 多轮 toolcall 后收尾应成功（无迭代上限）。
func TestRunLoopBeyond8ItersSucceeds(t *testing.T) {
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := int(n.Add(1))
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		if c <= 10 {
			_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_exec1","function":{"name":"exec","arguments":"{\"cmd\":\"echo ok\"}"}}]}}]}` + "\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"执行完毕\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	bus := events.NewEventBus()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "十轮任务", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 15*time.Second)
	if !strings.Contains(done.Summary, "执行完毕") {
		t.Fatalf("10 轮后应成功收尾，Summary=%q", done.Summary)
	}
}

// Prompt 空 Workspace 直接拒绝（含“绑定”二字供前端匹配），不追加消息、不跑 loop。
func TestPromptEmptyWorkspaceFailsFast(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "空Thread", nil)
	if _, err := e.Prompt(context.Background(), th.ID, "hi"); err == nil {
		t.Fatalf("空 Workspace 应拒，实际 err=%v", err)
	}
	got, _ := e.GetThread(th.ID)
	if len(got.Messages) != 0 {
		t.Fatalf("拒绝后不应追加消息，实际 %d 条", len(got.Messages))
	}
	if got.Status == domain.StatusRunning {
		t.Fatal("拒绝后不应进 running")
	}
}

// thinkOnceStub 首轮只回思考（零正文零调用），次轮回正文：
// 判官调用（loop-termination judge）直接回 DONE，避免污染计数。
type thinkOnceStub struct {
	n atomic.Int64
}

func (s *thinkOnceStub) Kind() string      { return "stub" }
func (s *thinkOnceStub) ModelName() string { return "stub" }
func (s *thinkOnceStub) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if isRecapReq(req) {
		return providers.Message{Role: "assistant"}, nil
	}
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, "loop-termination judge") {
				return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "DONE"}}}, nil
			}
		}
	}
	if s.n.Add(1) == 1 {
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "reasoning", Text: "先想一下"}}}, nil
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "收尾完成"}}}, nil
}

// 纯思考尾必须同 turn 续跑而非空成功罢工：首轮思考后应再调一轮并以正文收尾。
func TestThinkingOnlyContinuesSameTurn(t *testing.T) {
	stub := &thinkOnceStub{}
	e := New(stub, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "思考尾", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	if done.Summary != "收尾完成" {
		t.Fatalf("思考尾应续跑后以正文收尾，Summary=%q calls=%d", done.Summary, stub.n.Load())
	}
	if stub.n.Load() != 2 {
		t.Fatalf("同 turn 应调 2 轮 provider，实际 %d", stub.n.Load())
	}
}

// unknownToolOnceStub 首轮回网关未知工具代偿正文（零调用），次轮回正文。
type unknownToolOnceStub struct {
	n atomic.Int64
}

func (s *unknownToolOnceStub) Kind() string      { return "stub" }
func (s *unknownToolOnceStub) ModelName() string { return "stub" }
func (s *unknownToolOnceStub) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if isRecapReq(req) {
		return providers.Message{Role: "assistant"}, nil
	}
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, "loop-termination judge") {
				return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "DONE"}}}, nil
			}
		}
	}
	if s.n.Add(1) == 1 {
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "(The model asked for a tool this Thread doesn't have.)"}}}, nil
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "收尾完成"}}}, nil
}

// 未知工具代偿文案也必须同 turn 续跑：网关吞掉调用后只剩一句英文提示，
// 若走二判会因无具体任务判 DONE 罢工，故走直通续跑让模型用实有工具重试。
func TestUnknownToolTextContinuesSameTurn(t *testing.T) {
	stub := &unknownToolOnceStub{}
	e := New(stub, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "未知工具", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	if done.Summary != "收尾完成" {
		t.Fatalf("未知工具提示后应续跑收尾，Summary=%q calls=%d", done.Summary, stub.n.Load())
	}
	if stub.n.Load() != 2 {
		t.Fatalf("同 turn 应调 2 轮 provider，实际 %d", stub.n.Load())
	}
}

// thread.interrupted 的 Payload 必须是真实终态字符串（cancelled|paused|suspended，与 domain.Status 同值）：
// 前端据 payload 区分用户取消、手动暂停与系统暂停，缺失会被一律乐观成 cancelled。
func TestInterruptedEventCarriesTerminalPayload(t *testing.T) {
	bus := events.NewEventBus()
	e := New(&stubText{text: "ok"}, bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "终态载荷", nil)
	sub := subscribeEvents(t, bus)
	e.finishCancel(th.ID)
	select {
	case ev := <-sub:
		if ev.Type != events.EventThreadInterrupted || ev.Payload != string(domain.StatusCancelled) {
			t.Fatalf("用户取消应发 thread.interrupted/cancelled，实际 %s payload=%v", ev.Type, ev.Payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 thread.interrupted")
	}
	e.restarting.Store(true)
	e.finishCancel(th.ID)
	select {
	case ev := <-sub:
		if ev.Type != events.EventThreadInterrupted || ev.Payload != string(domain.StatusSuspended) {
			t.Fatalf("重启收尾应发 thread.interrupted/suspended，实际 %s payload=%v", ev.Type, ev.Payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 thread.interrupted（重启）")
	}
}
