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

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// scriptedServer 按“是否已含 tool 结果”分发：首轮给 toolcall，后续给收尾文本。
// 任一工种的 httptest URL 都能跑通主会话→子会话。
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
	c := providers.CustomProvider{ID: "t", Kind: kind, BaseURL: srv.URL, APIKeyEnv: "TREE_TEST_KEY_NONE", Model: "m"}
	p, err := c.Build(srv.Client())
	if err != nil {
		t.Fatalf("build 失败: %v", err)
	}
	return p
}

func waitThread(t *testing.T, e *Engine, id string, want session.Status, timeout time.Duration) session.Thread {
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

func waitSub(t *testing.T, e *Engine, id string, want session.Status, timeout time.Duration) session.SubThread {
	t.Helper()
	dead := time.Now().Add(timeout)
	for time.Now().Before(dead) {
		if s, ok := e.GetSubThread(id); ok && s.Status == want {
			return s
		}
		time.Sleep(20 * time.Millisecond)
	}
	s, _ := e.GetSubThread(id)
	t.Fatalf("子会话 %s 等待 %s 超时，当前 %+v", id, want, s)
	return s
}

// 任一工种跑通主会话→子会话，Summary 回抛。
func TestMainSubAllKinds(t *testing.T) {
	for _, kind := range []providers.ProviderKind{providers.KindChat, providers.KindResponses, providers.KindAnthropic} {
		t.Run(string(kind), func(t *testing.T) {
			srv := scriptedServer(t, kind)
			bus := transport.NewEventBus()
			e := New(buildProvider(t, kind, srv), bus, tools.NewRegistry())
			dir := t.TempDir()

			main := e.CreateThread(context.Background(), "整理目录", []session.Workspace{{Path: dir}})
			sub := bus.Subscribe()
			if _, err := e.Prompt(context.Background(), main.ID, "开始"); err != nil {
				t.Fatalf("prompt 失败: %v", err)
			}
			done := waitThread(t, e, main.ID, session.StatusSucceeded, 10*time.Second)
			if done.Summary == "" {
				t.Fatal("主会话 Summary 为空")
			}
			assertNoApproval(t, sub)

			child, _, err := e.SpawnSubThread(context.Background(), main.ID, "子任务", "子开始", session.KindWorker)
			if err != nil {
				t.Fatalf("spawn 失败: %v", err)
			}
			cdone := waitSub(t, e, child.ID, session.StatusSucceeded, 10*time.Second)
			if cdone.Summary == "" {
				t.Fatal("子会话 Summary 为空，回抛失败")
			}
		})
	}
}

// exec 无审批直跑；Approve 任意 callID 均为 no-op nil；全程无 approval_required。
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
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_exec1\",\"function\":{\"name\":\"exec\",\"arguments\":\"{\\\"cmd\\\":\\\"echo ok\\\"}\"}}]}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	bus := transport.NewEventBus()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), bus, tools.NewRegistry())
	dir := t.TempDir()
	th := e.CreateThread(context.Background(), "跑命令", []session.Workspace{{Path: dir}})
	sub := bus.Subscribe()
	if _, err := e.Prompt(context.Background(), th.ID, "跑一下"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	// Approve 形式 no-op：任意 callID 返回 nil
	if err := e.Approve(context.Background(), "任意不存在的call", true); err != nil {
		t.Fatalf("Approve 应为 no-op nil: %v", err)
	}
	done := waitThread(t, e, th.ID, session.StatusSucceeded, 10*time.Second)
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
	assertNoApproval(t, sub)
}

// assertNoApproval 排空订阅通道，断言全程无 approval_required。
func assertNoApproval(t *testing.T, sub <-chan transport.Event) {
	t.Helper()
	for {
		select {
		case ev := <-sub:
			if ev.Type == transport.EventApprovalRequired {
				t.Fatalf("不应再发送 approval_required: %+v", ev)
			}
		default:
			return
		}
	}
}

// Prompt 串行快拒：runLoop 全程持有会话锁时，第二次 Prompt 必须立即
// 返回“正在跑”，不得阻塞 UI 线程等一整个流式循环。
func TestPromptSecondFailsFastWhileRunning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	bus := transport.NewEventBus()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "慢任务", []session.Workspace{{Path: t.TempDir()}})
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
		t.Fatalf("串行拒绝应立即返回，实际耗时 %v（疑似阻塞在会话锁上）", el)
	}
	waitThread(t, e, th.ID, session.StatusSucceeded, 10*time.Second)
}

// Interrupt DFS 取消。
func TestInterruptCancels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(3 * time.Second)
		w.WriteHeader(200)
	}))
	defer srv.Close()
	bus := transport.NewEventBus()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "慢任务", []session.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := e.Interrupt(th.ID); err != nil {
		t.Fatal(err)
	}
	waitThread(t, e, th.ID, session.StatusCancelled, 10*time.Second)
}

// DefaultMaxIters 默认 32：0 或缺省回落默认，maxRetries 保持 2 不动。
func TestDefaultMaxIters(t *testing.T) {
	if DefaultMaxIters != 32 {
		t.Fatalf("DefaultMaxIters = %d, want 32", DefaultMaxIters)
	}
	if got := NormalizeMaxIters(0); got != 32 {
		t.Fatalf("NormalizeMaxIters(0) = %d, want 32", got)
	}
	if got := NormalizeMaxIters(-1); got != 32 {
		t.Fatalf("NormalizeMaxIters(-1) = %d, want 32", got)
	}
	bus := transport.NewEventBus()
	e := New(nil, bus, tools.NewRegistry())
	if got := e.MaxIters(); got != 32 {
		t.Fatalf("New 默认 MaxIters = %d, want 32", got)
	}
	e.SetMaxIters(0)
	if got := e.MaxIters(); got != 32 {
		t.Fatalf("SetMaxIters(0) 后 = %d, want 回落 32", got)
	}
	e.SetMaxIters(10)
	if got := e.MaxIters(); got != 10 {
		t.Fatalf("SetMaxIters(10) 后 = %d, want 10", got)
	}
}

// 超过旧 8 轮的任务不再迭代超限：10 轮 toolcall 后收尾应成功。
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
	bus := transport.NewEventBus()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), bus, tools.NewRegistry())
	if got := e.MaxIters(); got <= 8 {
		t.Fatalf("默认上限应 >8，实际 %d", got)
	}
	th := e.CreateThread(context.Background(), "十轮任务", []session.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	done := waitThread(t, e, th.ID, session.StatusSucceeded, 15*time.Second)
	if !strings.Contains(done.Summary, "执行完毕") {
		t.Fatalf("10 轮后应成功收尾，Summary=%q", done.Summary)
	}
}

// Prompt 空 Workspace 直接拒绝（含“绑定”二字供前端匹配），不追加消息、不跑 loop。
func TestPromptEmptyWorkspaceFailsFast(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "空会话", nil)
	if _, err := e.Prompt(context.Background(), th.ID, "hi"); err == nil || !strings.Contains(err.Error(), "绑定") {
		t.Fatalf("空 Workspace 应拒（绑定），实际 err=%v", err)
	}
	got, _ := e.GetThread(th.ID)
	if len(got.Messages) != 0 {
		t.Fatalf("拒绝后不应追加消息，实际 %d 条", len(got.Messages))
	}
	if got.Status == session.StatusRunning {
		t.Fatal("拒绝后不应进 running")
	}
}

// 超限时错误信息带上当前上限值。
func TestMaxItersExceededMentionsLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_exec1","function":{"name":"exec","arguments":"{\"cmd\":\"echo ok\"}"}}]}}]}` + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	bus := transport.NewEventBus()
	sub := bus.Subscribe()
	e := New(providers.NewChatProvider(srv.URL, "m", "k", srv.Client()), bus, tools.NewRegistry())
	e.SetMaxIters(3)
	th := e.CreateThread(context.Background(), "必超限", []session.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatal(err)
	}
	waitThread(t, e, th.ID, session.StatusFailed, 10*time.Second)
	dead := time.Now().Add(2 * time.Second)
	for {
		select {
		case ev := <-sub:
			if ev.Type == transport.EventThreadFailed {
				s, _ := ev.Payload.(string)
				if !strings.Contains(s, "3") || !strings.Contains(s, "迭代超限") {
					t.Fatalf("超限信息应含上限值，实际 %q", s)
				}
				return
			}
		default:
		}
		if time.Now().After(dead) {
			t.Fatal("未收到带上限值的 ThreadFailed 事件")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
