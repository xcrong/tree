package engine

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// isRecapReq 按 TitlePrefix 同样口径识别轮末小结请求：测试桩对它回空文本，
// 不落状态、不计主请求次数（与生产里「小结不进上下文、失败静默」对齐）。
func isRecapReq(req providers.ChatReq) bool {
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, prompt.RecapPrefix) {
				return true
			}
		}
	}
	return false
}

// stubText 是开子新行为配套的最小 provider：New(nil) 会在子自动启动时撞 nil panic，
// 故单测一律用 stub（参考 loop_test httptest 思路的轻量版），直接回固定文本成功。
type stubText struct{ text string }

func (s *stubText) Kind() string      { return "stub" }
func (s *stubText) ModelName() string { return "stub" }
func (s *stubText) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if isRecapReq(req) {
		return providers.Message{Role: "assistant"}, nil
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.text}}}, nil
}

// gateProvider 首轮阻塞，供断言子 running/dispatch；放行后回固定文本。
// entered 非空时首次进入 Stream 即关闭，供测试等「迭代边界已过、provider 已阻塞」
// 的确定时点（在此之前入队的 steer 可能已被 prepareIteration 当场 drain，断言队列会竞态）。
type gateProvider struct {
	ch      chan struct{}
	text    string
	entered chan struct{}
	once    sync.Once
}

func (g *gateProvider) Kind() string      { return "stub" }
func (g *gateProvider) ModelName() string { return "stub" }
func (g *gateProvider) Stream(ctx context.Context, _ providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if g.entered != nil {
		g.once.Do(func() { close(g.entered) })
	}
	select {
	case <-ctx.Done():
		return providers.Message{}, ctx.Err()
	case <-g.ch:
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: g.text}}}, nil
}

// stubFailOnce 前 3 次失败（耗尽测试注入的重试预算：1+2 次尝试）、后续成功：
// 子失败→父被唤醒后成功。失败须标为可重试（providers.Transient），否则第一次失败即终态，测不到失败唤醒。
type stubFailOnce struct {
	n      atomic.Int64
	errMsg string
	okText string
}

func (s *stubFailOnce) Kind() string      { return "stub" }
func (s *stubFailOnce) ModelName() string { return "stub" }
func (s *stubFailOnce) Stream(_ context.Context, _ providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if s.n.Add(1) <= 3 {
		return providers.Message{}, providers.Transient(errTest(s.errMsg))
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.okText}}}, nil
}

type testErr string

func errTest(s string) error    { return testErr(s) }
func (e testErr) Error() string { return string(e) }

// TestBuildReqPassesParameters buildReq 必须把 registry Parameters 透传给 provider，
// 否则 LLM 看不到字段（exec+{} 惨案重演）。
func TestBuildReqPassesParameters(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "g", []domain.Workspace{{Path: t.TempDir()}})
	req := e.buildReq(th.ID)
	if req == nil {
		t.Fatal("buildReq 返回 nil")
	}
	byName := map[string]providers.ToolDef{}
	for _, td := range req.Tools {
		byName[td.Name] = td
	}
	for _, name := range []string{"read", "ls", "write", "exec", "spawn"} {
		td, ok := byName[name]
		if !ok {
			t.Fatalf("buildReq 缺工具 %s", name)
		}
		if td.Parameters == nil {
			t.Fatalf("buildReq 未透传 %s.Parameters", name)
		}
	}
	execProps, _ := byName["exec"].Parameters["properties"].(map[string]any)
	if _, ok := execProps["cmd"]; !ok {
		t.Fatalf("exec schema 缺 cmd，现有 %v", execProps)
	}
	spawnProps, _ := byName["spawn"].Parameters["properties"].(map[string]any)
	for _, f := range []string{"title", "task", "kind"} {
		if _, ok := spawnProps[f]; !ok {
			t.Fatalf("spawn schema 缺 %s，现有 %v", f, spawnProps)
		}
	}
}

// TestSpawnToolCreatesSubThread spawn 工具建SubThread并自动启动，回 {subthreadId,title,taskId}。
func TestSpawnToolCreatesSubThread(t *testing.T) {
	gate := &gateProvider{ch: make(chan struct{}), text: "子完成"}
	e := New(gate, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父目标", []domain.Workspace{{Path: t.TempDir()}})
	calls := []providers.Block{{Kind: "toolcall", ToolID: "call_spawn1", Name: "spawn", Args: `{"description":"派子任务，期望完成","title":"子任务","task":"做点事","kind":"worker"}`}}
	if ok := e.runTools(context.Background(), parent.ID, "task_1", calls); !ok {
		t.Fatal("spawn 工具应继续 loop（返回 true）")
	}
	p, _ := e.GetThread(parent.ID)
	if len(p.Children) != 1 {
		t.Fatalf("spawn 后父 Children = %v, want 1 个", p.Children)
	}
	child, ok := e.GetSubThread(p.Children[0])
	if !ok {
		t.Fatal("spawn 建的SubThread取不到")
	}
	if child.Status != domain.StatusRunning {
		t.Fatalf("spawn 应自动启动，子 Status = %s, want running", child.Status)
	}
	if child.Title != "子任务" {
		t.Fatalf("SubThread标题错误: %+v", child)
	}
	// 首条为 dispatch 指令块。
	if len(child.Messages) == 0 || child.Messages[0].Role != "user" {
		t.Fatalf("子首条应为 user dispatch，实际 %+v", child.Messages)
	}
	foundDispatch := false
	for _, blk := range child.Messages[0].Blocks {
		if blk.Kind == "dispatch" && blk.Text == "做点事" {
			foundDispatch = true
		}
	}
	if !foundDispatch {
		t.Fatalf("子首条缺 dispatch{做点事}，实际 %+v", child.Messages[0])
	}
	// toolresult 回 {subthreadId,title,taskId} 且非 Err。
	if len(p.Messages) == 0 {
		t.Fatal("spawn 后父应追加 toolresult")
	}
	last := p.Messages[len(p.Messages)-1]
	if last.Role != "tool" {
		t.Fatalf("最后一条应为 toolresult，实际 %+v", last)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(last.Blocks[0].Text), &got); err != nil {
		t.Fatalf("toolresult 非 JSON: %v %q", err, last.Blocks[0].Text)
	}
	if got["subthreadId"] != child.ID || got["title"] != "子任务" {
		t.Fatalf("toolresult = %v, want subthreadId=%s title=子任务", got, child.ID)
	}
	taskID, _ := got["taskId"].(string)
	if taskID == "" {
		t.Fatalf("toolresult 缺 taskId: %v", got)
	}
	if last.Blocks[0].IsErr {
		t.Fatalf("成功 spawn 的 toolresult 不应标错: %+v", got)
	}
	close(gate.ch)
	done := waitSub(t, e, child.ID, domain.StatusSucceeded, 10*time.Second)
	if done.Summary == "" {
		t.Fatal("子 Summary 为空")
	}
}

// TestSpawnTitleFallback title 为空按 task 截断 30 字，再空回 DefaultThreadTitle。
func TestSpawnTitleFallback(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}})
	calls := []providers.Block{{Kind: "toolcall", ToolID: "c1", Name: "spawn", Args: `{"description":"派整理任务","task":"帮我整理目录结构"}`}}
	e.runTools(context.Background(), parent.ID, "task_1", calls)
	p, _ := e.GetThread(parent.ID)
	if len(p.Children) != 1 {
		t.Fatalf("Children = %v", p.Children)
	}
	child, _ := e.GetSubThread(p.Children[0])
	if child.Title != "帮我整理目录结构" {
		t.Fatalf("空 title 应按 task 截断，实际 title=%q", child.Title)
	}
}

// TestSpawnToolDeniedAsToolResult SubThread禁开子/explorer/缺 task/非法工种的拒绝都回成
// toolresult（IsErr），不炸 loop（runTools 仍返回 true）。
func TestSpawnToolDeniedAsToolResult(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	dir := t.TempDir()
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: dir}})
	deep, _, err := e.SpawnSubThread(context.Background(), parent.ID, "深子", "深任务", domain.KindWorker)
	if err != nil {
		t.Fatalf("建SubThread失败: %v", err)
	}
	waitSub(t, e, deep.ID, domain.StatusSucceeded, 10*time.Second)
	explorerParent := e.CreateThread(context.Background(), "侦察父", []domain.Workspace{{Path: dir}})
	// Thread explorer：同包直接置 Kind，测工种禁令。
	e.mu.Lock()
	e.threads[explorerParent.ID].Kind = domain.KindExplorer
	e.mu.Unlock()
	cases := []struct {
		name     string
		threadID string
		args     string
	}{
		{"SubThread禁开子", deep.ID, `{"title":"再深","task":"再做"}`},
		{"explorer禁开子", explorerParent.ID, `{"title":"再分","task":"再做"}`},
		{"缺task", parent.ID, `{"title":"x","kind":"worker"}`},
		{"空task", parent.ID, `{"title":"x","task":"  "}`},
		{"非法kind", parent.ID, `{"title":"x","task":"y","kind":"boss"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := []providers.Block{{Kind: "toolcall", ToolID: "call_" + tc.name, Name: "spawn", Args: tc.args}}
			if ok := e.runTools(context.Background(), tc.threadID, "task_x", calls); !ok {
				t.Fatal("拒绝也应继续 loop（返回 true），不炸")
			}
			var last domain.Message
			if th, ok := e.GetThread(tc.threadID); ok {
				last = th.Messages[len(th.Messages)-1]
			} else if s, ok := e.GetSubThread(tc.threadID); ok {
				last = s.Messages[len(s.Messages)-1]
			} else {
				t.Fatalf("Thread %s 不存在", tc.threadID)
			}
			if last.Role != "tool" || !last.Blocks[0].IsErr {
				t.Fatalf("拒绝应回 IsErr toolresult，实际 %+v", last)
			}
		})
	}
}

// TestSpawnIsReadOnly spawn 按读处理：不写 Diff，不拿 repo 写锁。
func TestSpawnIsReadOnly(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	if !e.isReadOnly("spawn") {
		t.Fatal("isReadOnly(spawn) 应为 true")
	}
	th := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}})
	calls := []providers.Block{{Kind: "toolcall", ToolID: "c1", Name: "spawn", Args: `{"description":"派子任务","title":"子","task":"做点事"}`}}
	e.runTools(context.Background(), th.ID, "task_1", calls)
	got, _ := e.GetThread(th.ID)
	if len(got.Diff) != 0 {
		t.Fatalf("spawn 不应写先存 Diff，实际 %q", got.Diff)
	}
}

// TestBuildReqHidesSpawnFromSubThread：SubThread/explorer/reviewer 收到的工具定义里没有 spawn
// （调了也注定被拒，不如不下发）；父 Thread worker 保留。
func TestBuildReqHidesSpawnFromSubThread(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	dir := t.TempDir()
	parent := e.CreateThread(context.Background(), "父目标", []domain.Workspace{{Path: dir}})
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子任务", "做点事", domain.KindWorker)
	if err != nil {
		t.Fatalf("spawn 失败: %v", err)
	}
	hasSpawn := func(id string) bool {
		req := e.buildReq(id)
		if req == nil {
			t.Fatalf("buildReq(%s) 返回 nil", id)
		}
		for _, td := range req.Tools {
			if td.Name == "spawn" {
				return true
			}
		}
		return false
	}
	if !hasSpawn(parent.ID) {
		t.Fatal("父 Thread worker 应看到 spawn 工具")
	}
	if hasSpawn(child.ID) {
		t.Fatal("SubThread不应看到 spawn 工具")
	}
	// 主 explorer 同样隐藏（CanSpawnSubThread 禁止 explorer 再开子）。
	explorer := e.CreateThread(context.Background(), "侦察", []domain.Workspace{{Path: dir}})
	e.mu.Lock()
	e.threads[explorer.ID].Kind = domain.KindExplorer
	e.mu.Unlock()
	if hasSpawn(explorer.ID) {
		t.Fatal("explorer 不应看到 spawn 工具")
	}
	// Thread标识：父/子各自填自身 th_ ID（同Thread固定、SubThread独立），供请求头 x-thread-id。
	if req := e.buildReq(parent.ID); req == nil || req.ThreadID != parent.ID {
		t.Fatalf("父 Thread 的 ThreadID 应为 %q，实际 %+v", parent.ID, req)
	}
	if req := e.buildReq(child.ID); req == nil || req.ThreadID != child.ID {
		t.Fatalf("Sub父 Thread 的 ThreadID 应为自身 %q，实际 %+v", child.ID, req)
	}
}

// TestWakeParentOnChildDone 子成功/失败后父被唤醒：父多出 wake 消息且跑过新 turn。
func TestWakeParentOnChildDone(t *testing.T) {
	t.Run("成功唤醒", func(t *testing.T) {
		e := New(&stubText{text: "子收尾"}, events.NewEventBus(), tools.NewRegistry())
		parent := e.CreateThread(context.Background(), "父目标", []domain.Workspace{{Path: t.TempDir()}})
		child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子任务", "做点事", domain.KindWorker)
		if err != nil {
			t.Fatalf("spawn 失败: %v", err)
		}
		waitSub(t, e, child.ID, domain.StatusSucceeded, 10*time.Second)
		// 父被唤醒跑新 turn 至成功。
		done := waitThread(t, e, parent.ID, domain.StatusSucceeded, 10*time.Second)
		found := false
		for _, m := range done.Messages {
			for _, blk := range m.Blocks {
				if strings.Contains(blk.Text, "SubThread "+child.ID) && strings.Contains(blk.Text, "completed") {
					if blk.Kind != "done" {
						t.Fatalf("wake 块 Kind 应为 done，实际 %q", blk.Kind)
					}
					if blk.Name != child.ID {
						t.Fatalf("wake 块 Name 应为 SubThread ID %q，实际 %q", child.ID, blk.Name)
					}
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("父应多出 wake 已完成消息，实际 %+v", done.Messages)
		}
	})
	t.Run("失败唤醒", func(t *testing.T) {
		e := New(&stubFailOnce{errMsg: "boom", okText: "父收尾"}, events.NewEventBus(), tools.NewRegistry())
		e.SetRetryPolicy(RetryPolicy{Enabled: true, MaxRetries: 2, BaseDelay: time.Millisecond, MaxDelay: time.Second})
		parent := e.CreateThread(context.Background(), "父目标", []domain.Workspace{{Path: t.TempDir()}})
		child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子任务", "做点事", domain.KindWorker)
		if err != nil {
			t.Fatalf("spawn 失败: %v", err)
		}
		waitSub(t, e, child.ID, domain.StatusFailed, 10*time.Second)
		dead := time.Now().Add(10 * time.Second)
		for {
			p, _ := e.GetThread(parent.ID)
			hasWake := false
			for _, m := range p.Messages {
				for _, blk := range m.Blocks {
					if strings.Contains(blk.Text, "SubThread "+child.ID) && strings.Contains(blk.Text, "failed") {
						if blk.Kind != "done" {
							t.Fatalf("wake 块 Kind 应为 done，实际 %q", blk.Kind)
						}
						if blk.Name != child.ID {
							t.Fatalf("wake 块 Name 应为 SubThread ID %q，实际 %q", child.ID, blk.Name)
						}
						hasWake = true
					}
				}
			}
			if hasWake && p.Status == domain.StatusSucceeded {
				return
			}
			if time.Now().After(dead) {
				t.Fatalf("父应被失败唤醒且跑过新 turn 至 succeeded，实际 %+v", p)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

// stubTitle 按请求内容分流：标题请求（带 llmTitlePrefix）回 title，其余回 text，
// 并计数标题调用（断言SubThread不触发 LLM 起名）。errTitle 时标题请求失败测回退。
type stubTitle struct {
	text        string
	title       string
	errTitle    bool
	titleCalls  atomic.Int64
	lastReq     atomic.Value // string：最近一条标题请求的全文（断言输出语言指令）
	lastThread  atomic.Value // string：最近一条标题请求的 ThreadID（断言标识随 Thread）
	lastSession atomic.Value // string：最近一条标题请求的 SessionID（派生会话标识）
}

func (s *stubTitle) Kind() string      { return "stub" }
func (s *stubTitle) ModelName() string { return "stub" }
func (s *stubTitle) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, llmTitlePrefix) {
				s.titleCalls.Add(1)
				s.lastReq.Store(b.Text)
				s.lastThread.Store(req.ThreadID)
				s.lastSession.Store(req.SessionID)
				if s.errTitle {
					return providers.Message{}, context.DeadlineExceeded
				}
				return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.title}}}, nil
			}
		}
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.text}}}, nil
}

// TestLLMTitleForMainThread Thread runLoop 起手并行 LLM 精修（保持 NewThread 等 LLM 回来再更新）；
// 失败回退截断；SubThread沿用父给的名字且不调 LLM。
func TestLLMTitleForMainThread(t *testing.T) {
	waitTitle := func(t *testing.T, e *Engine, id, want string) domain.Thread {
		t.Helper()
		dead := time.Now().Add(10 * time.Second)
		for time.Now().Before(dead) {
			if th, ok := e.GetThread(id); ok && th.Title == want {
				return th
			}
			time.Sleep(20 * time.Millisecond)
		}
		th, _ := e.GetThread(id)
		t.Fatalf("Thread %s 等待标题 %q 超时，当前 %+v", id, want, th)
		return th
	}
	t.Run("LLM起名", func(t *testing.T) {
		stub := &stubTitle{text: "收到这就去整理", title: "桌面整理"}
		e := New(stub, events.NewEventBus(), tools.NewRegistry())
		th := e.CreateThread(context.Background(), "", []domain.Workspace{{Path: t.TempDir()}})
		if th.Title != domain.DefaultThreadTitle {
			t.Fatalf("空标题应回退 %q，实际 %q", domain.DefaultThreadTitle, th.Title)
		}
		if _, err := e.Prompt(context.Background(), th.ID, "帮我把桌面文件按类型整理到文件夹"); err != nil {
			t.Fatal(err)
		}
		// runLoop 起手并行 LLM 精修覆盖：最终须为 LLM 标题（期间保持 NewThread）。
		waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
		done := waitTitle(t, e, th.ID, "桌面整理")
		if done.Title != "桌面整理" {
			t.Fatalf("Thread标题应为 LLM 生成，实际 %q", done.Title)
		}
		if stub.titleCalls.Load() != 1 {
			t.Fatalf("标题请求应恰调 1 次，实际 %d", stub.titleCalls.Load())
		}
	})
	t.Run("失败回掤截断", func(t *testing.T) {
		stub := &stubTitle{text: "收到", title: "用不上", errTitle: true}
		e := New(stub, events.NewEventBus(), tools.NewRegistry())
		th := e.CreateThread(context.Background(), "", []domain.Workspace{{Path: t.TempDir()}})
		if _, err := e.Prompt(context.Background(), th.ID, "帮我把桌面文件按类型整理到文件夹"); err != nil {
			t.Fatal(err)
		}
		waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
		done := waitTitle(t, e, th.ID, "帮我把桌面文件按类型整理到文件夹")
		if done.Title != "帮我把桌面文件按类型整理到文件夹" {
			t.Fatalf("失败应回退截断标题，实际 %q", done.Title)
		}
	})
	t.Run("SubThread不用LLM", func(t *testing.T) {
		stub := &stubTitle{text: "子收尾", title: "不该用"}
		e := New(stub, events.NewEventBus(), tools.NewRegistry())
		parent := e.CreateThread(context.Background(), "父目标", []domain.Workspace{{Path: t.TempDir()}})
		child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "", "清掉 node_modules", domain.KindWorker)
		if err != nil {
			t.Fatalf("spawn 失败: %v", err)
		}
		done := waitSub(t, e, child.ID, domain.StatusSucceeded, 10*time.Second)
		if done.Title != "清掉 node_modules" {
			t.Fatalf("SubThread标题应沿用派生命名，实际 %q", done.Title)
		}
		if stub.titleCalls.Load() != 0 {
			t.Fatalf("SubThread不应触发 LLM 起名，实际 %d 次", stub.titleCalls.Load())
		}
	})
	t.Run("标题跟随用户语言且英文不被10字截断", func(t *testing.T) {
		// 复现：旧指令写死 English title（中文指令也被要求英文名），
		// 且结果按 10 rune 截断，>10 字符的英文名必被切坏。
		stub := &stubTitle{text: "ok", title: "Organizing Desktop Files"}
		e := New(stub, events.NewEventBus(), tools.NewRegistry())
		th := e.CreateThread(context.Background(), "", []domain.Workspace{{Path: t.TempDir()}})
		if _, err := e.Prompt(context.Background(), th.ID, "Please organize my desktop files by type into folders"); err != nil {
			t.Fatal(err)
		}
		waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
		done := waitTitle(t, e, th.ID, "Organizing Desktop Files")
		if done.Title != "Organizing Desktop Files" {
			t.Fatalf("英文标题不应被截断，实际 %q", done.Title)
		}
		req, _ := stub.lastReq.Load().(string)
		if strings.Contains(req, "English title") {
			t.Fatalf("标题指令不应写死英文输出，实际请求 %q", req)
		}
		if !strings.Contains(req, "same language") {
			t.Fatalf("标题指令应要求与用户消息同语言，实际请求 %q", req)
		}
		// 起名是同 Thread 的旁路调用：两个标识必须随本 Thread，否则网关把它算到另一个会话。
		if got, _ := stub.lastThread.Load().(string); got != th.ID {
			t.Fatalf("起名请求应带本 Thread 的 ThreadID %q，实际 %q", th.ID, got)
		}
		if got, want := stub.lastSession.Load(), e.sessionID(th.ID); got != want {
			t.Fatalf("起名请求应带本 Thread 的会话标识 %q，实际 %v", want, got)
		}
	})
}

// countingStub 按名区分的 provider 存根（ModelName 即 ID）。
type countingStub struct {
	name  string
	model string
}

func (s *countingStub) Kind() string      { return "stub" }
func (s *countingStub) ModelName() string { return s.model }
func (s *countingStub) Stream(_ context.Context, _ providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "ok"}}}, nil
}

// TestResolveBindingPriority 覆盖解析优先级：
// Thread 只认显式绑定（空/解析不了回 nil，不看工种默认/全局/快照）；
// SubThread 只认工种默认 > 父显式，两源都解析不出回 nil（不回落快照），忽略自身快照字段；resolver 未注入不应 panic。
func TestResolveBindingPriority(t *testing.T) {
	global := &countingStub{name: "global", model: "g"}
	e := New(global, events.NewEventBus(), tools.NewRegistry())
	provA := &countingStub{name: "a", model: "a"}
	provB := &countingStub{name: "b", model: "b"}
	builds := map[string]int{}
	e.SetProviderResolver(func(id string, _ string) (providers.Provider, error) {
		builds[id]++
		switch id {
		case "a":
			return provA, nil
		case "b":
			return provB, nil
		default:
			return nil, errTest("未知供应商 " + id)
		}
	})
	e.SetKindProviderDefaults(map[domain.ThreadKind]ProviderRef{domain.KindWorker: {Provider: "b", Model: "km"}})

	// Thread显式全覆盖。
	p, m := e.resolveBinding(domain.Thread{ID: "x", Kind: domain.KindWorker, ProviderID: "a", Model: "bm"})
	if p != provA || m != "bm" {
		t.Fatalf("显式应赢：prov=%v model=%q", p, m)
	}
	// Thread 空绑定无 provider（不看工种默认，也不静默走快照）。
	p, m = e.resolveBinding(domain.Thread{ID: "x", Kind: domain.KindWorker})
	if p != nil || m != "" {
		t.Fatalf("Thread空绑定应无 provider：prov=%v model=%q", p, m)
	}
	// Thread逐字段独立：provider 显式 a，model 透传（不取工种默认 km）。
	p, m = e.resolveBinding(domain.Thread{ID: "x", Kind: domain.KindWorker, ProviderID: "a"})
	if p != provA || m != "" {
		t.Fatalf("Thread model 应透传空：prov=%v model=%q", p, m)
	}
	// Thread显式 provider 非法：无 provider（不回落快照，不看工种）。
	p, _ = e.resolveBinding(domain.Thread{ID: "x", Kind: domain.KindWorker, ProviderID: "nope"})
	if p != nil {
		t.Fatalf("显式非法Thread应无 provider，实际 %v", p)
	}
	// SubThread忽略自身显式：工种空、无父（不回落全局快照）→ nil。
	p, m = e.resolveSubBinding(domain.SubThread{ID: "s", ParentThreadID: "x", Kind: domain.KindExplorer, ProviderID: "nope"})
	if p != nil || m != "" {
		t.Fatalf("SubThread空工种无父应无 provider（不回落快照）：prov=%v model=%q", p, m)
	}
	// SubThread空绑定走工种默认。
	ps, ms := e.resolveSubBinding(domain.SubThread{ID: "s", ParentThreadID: "x", Kind: domain.KindWorker})
	if ps != provB || ms != "km" {
		t.Fatalf("SubThread工种默认应赢：prov=%v model=%q", ps, ms)
	}
	// resolver 未注入时Thread 不应 panic，无 provider、model 透传。
	e2 := New(global, events.NewEventBus(), tools.NewRegistry())
	p, m = e2.resolveBinding(domain.Thread{ID: "y", Kind: domain.KindWorker, ProviderID: "a", Model: "bm"})
	if p != nil || m != "bm" {
		t.Fatalf("未注入 resolver 的Thread不应 panic 且无 provider：prov=%v model=%q", p, m)
	}
	// SubThread忽略显式：走工种默认。
	ps, ms = e.resolveSubBinding(domain.SubThread{ID: "s", ParentThreadID: "x", Kind: domain.KindWorker, ProviderID: "a", Model: "bm"})
	if ps != provB || ms != "km" {
		t.Fatalf("SubThread应走工种忽略显式：prov=%v model=%q", ps, ms)
	}
}

// TestResolverCachesOnce resolver 结果按 ID 缓存，只构建一次；更换 resolver 清缓存。
func TestResolverCachesOnce(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	calls := map[string]int{}
	e.SetProviderResolver(func(id string, _ string) (providers.Provider, error) {
		calls[id]++
		return &countingStub{name: id, model: id}, nil
	})
	th := domain.Thread{ID: "x", Kind: domain.KindWorker, ProviderID: "a"}
	for i := 0; i < 3; i++ {
		if _, err := e.providerFor("a", ""); err != nil {
			t.Fatal(err)
		}
		e.resolveBinding(th)
	}
	if calls["a"] != 1 {
		t.Fatalf("同 ID 应只构建一次，实际 %d", calls["a"])
	}
	e.SetProviderResolver(func(id string, _ string) (providers.Provider, error) {
		calls[id]++
		return &countingStub{name: id, model: id}, nil
	})
	if _, err := e.providerFor("a", ""); err != nil {
		t.Fatal(err)
	}
	if calls["a"] != 2 {
		t.Fatalf("更换 resolver 应清缓存重建，实际 %d", calls["a"])
	}
}

// TestSpawnWithProviderInheritance 子单来源：设置工种值；空则继承父。忽略显式透传。
func TestSpawnWithProviderInheritance(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetProviderResolver(func(id, model string) (providers.Provider, error) {
		return &countingStub{name: id, model: model}, nil
	})
	e.SetKindProviderDefaults(map[domain.ThreadKind]ProviderRef{
		domain.KindWorker: {Provider: "kw", Model: "kwm"},
	})
	ctx := context.Background()
	dir := t.TempDir()
	parent := e.CreateThreadWithProvider(ctx, "父", []domain.Workspace{{Path: dir}}, "pa", "pm")
	// reviewer 无工种默认 → 继承父。
	child, _, err := e.SpawnSubThread(ctx, parent.ID, "c", "task", domain.KindReviewer)
	if err != nil {
		t.Fatal(err)
	}
	if child.ProviderID != "pa" || child.Model != "pm" {
		t.Fatalf("无工种默认应继承父：%+v", child)
	}
	waitSub(t, e, child.ID, domain.StatusSucceeded, 10*time.Second)
	// worker 有工种默认 → 盖过父。
	child2, _, err := e.SpawnSubThread(ctx, parent.ID, "c2", "task2", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	if child2.ProviderID != "kw" || child2.Model != "kwm" {
		t.Fatalf("工种默认应盖父：%+v", child2)
	}
	waitSub(t, e, child2.ID, domain.StatusSucceeded, 10*time.Second)
	// 无显式参数：走工种默认（单来源）。
	child3, _, err := e.SpawnSubThread(ctx, parent.ID, "c3", "task3", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	if child3.ProviderID != "kw" || child3.Model != "kwm" {
		t.Fatalf("应走工种默认：%+v", child3)
	}
	waitSub(t, e, child3.ID, domain.StatusSucceeded, 10*time.Second)
	// 同上，无显式参数。
	child4, _, err := e.SpawnSubThread(ctx, parent.ID, "c4", "task4", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	if child4.ProviderID != "kw" || child4.Model != "kwm" {
		t.Fatalf("应走工种默认：%+v", child4)
	}
	waitSub(t, e, child4.ID, domain.StatusSucceeded, 10*time.Second)
	// 空绑定 reviewer 继承父。
	child5, _, err := e.SpawnSubThread(ctx, parent.ID, "c5", "task5", domain.KindReviewer)
	if err != nil {
		t.Fatal(err)
	}
	if child5.ProviderID != "pa" || child5.Model != "pm" {
		t.Fatalf("空绑定 reviewer 应继承父：%+v", child5)
	}
}

// TestSpawnChildScopeDoesNotMutateParent 锁 spawn 浅拷 bug：子改 Scope 不得影响父。
func TestSpawnChildScopeDoesNotMutateParent(t *testing.T) {
	gate := &gateProvider{ch: make(chan struct{}), text: "ok"}
	defer close(gate.ch)
	e := New(gate, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir(), Scope: []string{"orig"}}})
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "c", "task", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	if len(e.subThreads[child.ID].Workspaces) == 0 || len(e.subThreads[child.ID].Workspaces[0].Scope) == 0 {
		e.mu.Unlock()
		t.Fatal("子 Scope 为空")
	}
	e.subThreads[child.ID].Workspaces[0].Scope[0] = "mutated"
	got := e.threads[parent.ID].Workspaces[0].Scope[0]
	e.mu.Unlock()
	if got != "orig" {
		t.Fatalf("子改 Scope 不应影响父，实际 %q", got)
	}
}

// TestSpawnToolPassesProviderModel spawn 工具不再透传 provider/model：忽略为单来源。
func TestSpawnToolPassesProviderModel(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThreadWithProvider(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}}, "pa", "pm")
	res := e.runSpawnTool(context.Background(), parent.ID, `{"task":"做点事","provider":"pa","model":"pm"}`)
	if res.IsErr {
		t.Fatalf("忽略透传不应失败: %s", res.Output)
	}
	p, _ := e.GetThread(parent.ID)
	if len(p.Children) != 1 {
		t.Fatalf("Children=%v", p.Children)
	}
	child, _ := e.GetSubThread(p.Children[0])
	if child.ProviderID != "pa" || child.Model != "pm" {
		t.Fatalf("无工种默认应继承父：%+v", child)
	}
}
