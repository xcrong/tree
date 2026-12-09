package engine

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// stubText 是 spawn 新行为配套的最小 provider：New(nil) 会在子自动启动时撞 nil panic，
// 故单测一律用 stub（参考 loop_test httptest 思路的轻量版），直接回固定文本成功。
type stubText struct{ text string }

func (s *stubText) Kind() string      { return "stub" }
func (s *stubText) ModelName() string { return "stub" }
func (s *stubText) Stream(_ context.Context, _ providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.text}}}, nil
}

// gateProvider 首轮阻塞，供断言子 running/dispatch；放行后回固定文本。
type gateProvider struct {
	ch   chan struct{}
	text string
}

func (g *gateProvider) Kind() string      { return "stub" }
func (g *gateProvider) ModelName() string { return "stub" }
func (g *gateProvider) Stream(ctx context.Context, _ providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	select {
	case <-ctx.Done():
		return providers.Message{}, ctx.Err()
	case <-g.ch:
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: g.text}}}, nil
}

// stubFailOnce 前 3 次失败（耗尽 runLoop 内 maxRetries=2 的重试）、后续成功：
// 子失败→父被唤醒后成功。直接失败 1 次会被 runLoop 重试吞掉，子最终成功，测不到失败唤醒。
type stubFailOnce struct {
	n      atomic.Int64
	errMsg string
	okText string
}

func (s *stubFailOnce) Kind() string      { return "stub" }
func (s *stubFailOnce) ModelName() string { return "stub" }
func (s *stubFailOnce) Stream(_ context.Context, _ providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if s.n.Add(1) <= 3 {
		return providers.Message{}, errTest(s.errMsg)
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.okText}}}, nil
}

type testErr string

func errTest(s string) error    { return testErr(s) }
func (e testErr) Error() string { return string(e) }

// TestBuildReqPassesParameters buildReq 必须把 registry Parameters 透传给 provider，
// 否则 LLM 看不到字段（exec+{} 惨案重演）。
func TestBuildReqPassesParameters(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	b := e.CreateBranch(context.Background(), "g", []session.Workspace{{Path: t.TempDir()}})
	req := e.buildReq(b.ID)
	if req == nil {
		t.Fatal("buildReq 返回 nil")
	}
	byName := map[string]providers.ToolDef{}
	for _, td := range req.Tools {
		byName[td.Name] = td
	}
	for _, name := range []string{"read", "list", "write", "exec", "spawn"} {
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
	for _, f := range []string{"name", "task", "kind"} {
		if _, ok := spawnProps[f]; !ok {
			t.Fatalf("spawn schema 缺 %s，现有 %v", f, spawnProps)
		}
	}
}

// TestSpawnToolCreatesBranch spawn 工具建分支并自动启动，回 {branchID,depth,goal,taskId}。
func TestSpawnToolCreatesBranch(t *testing.T) {
	gate := &gateProvider{ch: make(chan struct{}), text: "子完成"}
	e := New(gate, transport.NewEventBus(), tools.NewRegistry())
	parent := e.CreateBranch(context.Background(), "父目标", []session.Workspace{{Path: t.TempDir()}})
	calls := []providers.Block{{Kind: "toolcall", ToolID: "call_spawn1", Name: "spawn", Args: `{"name":"子任务","task":"做点事","kind":"worker"}`}}
	if ok := e.runTools(context.Background(), parent.ID, "task_1", calls); !ok {
		t.Fatal("spawn 工具应继续 loop（返回 true）")
	}
	p, _ := e.GetBranch(parent.ID)
	if len(p.Children) != 1 {
		t.Fatalf("spawn 后父 Children = %v, want 1 个", p.Children)
	}
	child, ok := e.GetBranch(p.Children[0])
	if !ok {
		t.Fatal("spawn 建的子分支取不到")
	}
	if child.Status != session.StatusRunning {
		t.Fatalf("spawn 应自动启动，子 Status = %s, want running", child.Status)
	}
	if child.Depth != parent.Depth+1 || child.Goal != "子任务" {
		t.Fatalf("子分支 depth/goal 错误: %+v", child)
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
	// toolresult 回 {branchID,depth,goal,taskId} 且非 Err。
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
	if got["branchID"] != child.ID || got["goal"] != "子任务" {
		t.Fatalf("toolresult = %v, want branchID=%s goal=子任务", got, child.ID)
	}
	if _, ok := got["depth"]; !ok {
		t.Fatalf("toolresult 缺 depth: %v", got)
	}
	taskID, _ := got["taskId"].(string)
	if taskID == "" {
		t.Fatalf("toolresult 缺 taskId: %v", got)
	}
	if last.Blocks[0].IsErr {
		t.Fatalf("成功 spawn 的 toolresult 不应标错: %+v", got)
	}
	close(gate.ch)
	done := waitStatus(t, e, child.ID, session.StatusSucceeded, 10*time.Second)
	if done.Summary == "" {
		t.Fatal("子 Summary 为空")
	}
}

// TestSpawnNameFallback name 为空按 task 截断 30 字，再空回 DefaultGoal。
func TestSpawnNameFallback(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	parent := e.CreateBranch(context.Background(), "父", []session.Workspace{{Path: t.TempDir()}})
	calls := []providers.Block{{Kind: "toolcall", ToolID: "c1", Name: "spawn", Args: `{"task":"帮我整理目录结构"}`}}
	e.runTools(context.Background(), parent.ID, "task_1", calls)
	p, _ := e.GetBranch(parent.ID)
	if len(p.Children) != 1 {
		t.Fatalf("Children = %v", p.Children)
	}
	child, _ := e.GetBranch(p.Children[0])
	if child.Goal != "帮我整理目录结构" {
		t.Fatalf("空 name 应按 task 截断，实际 goal=%q", child.Goal)
	}
}

// TestSpawnToolDeniedAsToolResult Depth2/scout/缺 task/非法 kind 的拒绝都回成
// toolresult（IsErr），不炸 loop（runTools 仍返回 true）。
func TestSpawnToolDeniedAsToolResult(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	dir := t.TempDir()
	parent := e.CreateBranch(context.Background(), "父", []session.Workspace{{Path: dir}})
	deep, _, err := e.Spawn(context.Background(), parent.ID, "深子", "深任务", session.KindWorker)
	if err != nil {
		t.Fatalf("建 Depth2 失败: %v", err)
	}
	waitStatus(t, e, deep.ID, session.StatusSucceeded, 10*time.Second)
	scoutParent := e.CreateBranch(context.Background(), "侦察父", []session.Workspace{{Path: dir}})
	// Depth1 scout：同包直接置 Kind，测 kind 禁令（Spawn 出的 scout 已 Depth2，会先撞深度错）。
	e.mu.Lock()
	e.branches[scoutParent.ID].Kind = session.KindScout
	e.mu.Unlock()
	cases := []struct {
		name     string
		branchID string
		args     string
		wantSub  string
	}{
		{"depth2禁spawn", deep.ID, `{"name":"再深","task":"再做"}`, "最大深度"},
		{"scout禁spawn", scoutParent.ID, `{"name":"再分","task":"再做"}`, "禁止再开子"},
		{"缺task", parent.ID, `{"name":"x","kind":"worker"}`, "task"},
		{"空task", parent.ID, `{"name":"x","task":"  "}`, "task"},
		{"非法kind", parent.ID, `{"name":"x","task":"y","kind":"boss"}`, "kind"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := []providers.Block{{Kind: "toolcall", ToolID: "call_" + tc.name, Name: "spawn", Args: tc.args}}
			if ok := e.runTools(context.Background(), tc.branchID, "task_x", calls); !ok {
				t.Fatal("拒绝也应继续 loop（返回 true），不炸")
			}
			b, _ := e.GetBranch(tc.branchID)
			last := b.Messages[len(b.Messages)-1]
			if last.Role != "tool" || !last.Blocks[0].IsErr {
				t.Fatalf("拒绝应回 IsErr toolresult，实际 %+v", last)
			}
			if !strings.Contains(last.Blocks[0].Text, tc.wantSub) {
				t.Fatalf("toolresult %q 应含 %q", last.Blocks[0].Text, tc.wantSub)
			}
		})
	}
}

// TestSpawnIsReadOnly spawn 按读处理：不写 Diff，不拿 repo 写锁。
func TestSpawnIsReadOnly(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	if !e.isReadOnly("spawn") {
		t.Fatal("isReadOnly(spawn) 应为 true")
	}
	b := e.CreateBranch(context.Background(), "父", []session.Workspace{{Path: t.TempDir()}})
	calls := []providers.Block{{Kind: "toolcall", ToolID: "c1", Name: "spawn", Args: `{"name":"子","task":"做点事"}`}}
	e.runTools(context.Background(), b.ID, "task_1", calls)
	got, _ := e.GetBranch(b.ID)
	if len(got.Diff) != 0 {
		t.Fatalf("spawn 不应写先存 Diff，实际 %q", got.Diff)
	}
}

// TestBuildReqHidesSpawnFromSubagent：Depth2/scout/reviewer 收到的工具定义里没有 spawn
// （调了也注定被拒，不如不下发）；Depth1 worker 保留。
func TestBuildReqHidesSpawnFromSubagent(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	dir := t.TempDir()
	parent := e.CreateBranch(context.Background(), "父目标", []session.Workspace{{Path: dir}})
	child, _, err := e.Spawn(context.Background(), parent.ID, "子任务", "做点事", session.KindWorker)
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
		t.Fatal("Depth1 worker 应看到 spawn 工具")
	}
	if hasSpawn(child.ID) {
		t.Fatal("Depth2 子分支不应看到 spawn 工具")
	}
	// Depth1 scout 同样隐藏（CanSpawn 禁止 scout 再开子）。
	scout := e.CreateBranch(context.Background(), "侦察", []session.Workspace{{Path: dir}})
	e.mu.Lock()
	e.branches[scout.ID].Kind = session.KindScout
	e.mu.Unlock()
	if hasSpawn(scout.ID) {
		t.Fatal("scout 不应看到 spawn 工具")
	}
}

// TestWakeParentOnChildDone 子成功/失败后父被唤醒：父多出 wake 消息且跑过新 turn。
func TestWakeParentOnChildDone(t *testing.T) {
	t.Run("成功唤醒", func(t *testing.T) {
		e := New(&stubText{text: "子收尾"}, transport.NewEventBus(), tools.NewRegistry())
		parent := e.CreateBranch(context.Background(), "父目标", []session.Workspace{{Path: t.TempDir()}})
		child, _, err := e.Spawn(context.Background(), parent.ID, "子任务", "做点事", session.KindWorker)
		if err != nil {
			t.Fatalf("spawn 失败: %v", err)
		}
		waitStatus(t, e, child.ID, session.StatusSucceeded, 10*time.Second)
		// 父被唤醒跑新 turn 至成功。
		done := waitStatus(t, e, parent.ID, session.StatusSucceeded, 10*time.Second)
		found := false
		for _, m := range done.Messages {
			for _, blk := range m.Blocks {
				if strings.Contains(blk.Text, "子任务 "+child.ID) && strings.Contains(blk.Text, "已完成") {
					if blk.Kind != "done" {
						t.Fatalf("wake 块 Kind 应为 done，实际 %q", blk.Kind)
					}
					if blk.Name != child.ID {
						t.Fatalf("wake 块 Name 应为子分支ID %q，实际 %q", child.ID, blk.Name)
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
		e := New(&stubFailOnce{errMsg: "boom", okText: "父收尾"}, transport.NewEventBus(), tools.NewRegistry())
		parent := e.CreateBranch(context.Background(), "父目标", []session.Workspace{{Path: t.TempDir()}})
		child, _, err := e.Spawn(context.Background(), parent.ID, "子任务", "做点事", session.KindWorker)
		if err != nil {
			t.Fatalf("spawn 失败: %v", err)
		}
		waitStatus(t, e, child.ID, session.StatusFailed, 10*time.Second)
		dead := time.Now().Add(10 * time.Second)
		for {
			p, _ := e.GetBranch(parent.ID)
			hasWake := false
			for _, m := range p.Messages {
				for _, blk := range m.Blocks {
					if strings.Contains(blk.Text, "子任务 "+child.ID) && strings.Contains(blk.Text, "已失败") {
						if blk.Kind != "done" {
							t.Fatalf("wake 块 Kind 应为 done，实际 %q", blk.Kind)
						}
						if blk.Name != child.ID {
							t.Fatalf("wake 块 Name 应为子分支ID %q，实际 %q", child.ID, blk.Name)
						}
						hasWake = true
					}
				}
			}
			if hasWake && p.Status == session.StatusSucceeded {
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
// 并计数标题调用（断言 subagent 不触发 LLM 起名）。errTitle 时标题请求失败测回退。
type stubTitle struct {
	text       string
	title      string
	errTitle   bool
	titleCalls atomic.Int64
}

func (s *stubTitle) Kind() string      { return "stub" }
func (s *stubTitle) ModelName() string { return "stub" }
func (s *stubTitle) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, llmTitlePrefix) {
				s.titleCalls.Add(1)
				if s.errTitle {
					return providers.Message{}, context.DeadlineExceeded
				}
				return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.title}}}, nil
			}
		}
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: s.text}}}, nil
}

// TestLLMTitleForMainAgent 主分支首轮成功后按首条消息调 LLM 起短标题；
// 失败回退截断；subagent 沿用父给的名字且不调 LLM。
func TestLLMTitleForMainAgent(t *testing.T) {
	t.Run("LLM起名", func(t *testing.T) {
		stub := &stubTitle{text: "收到这就去整理", title: "桌面整理"}
		e := New(stub, transport.NewEventBus(), tools.NewRegistry())
		b := e.CreateBranch(context.Background(), "", []session.Workspace{{Path: t.TempDir()}})
		if b.Goal != session.DefaultGoal {
			t.Fatalf("空标题应回退 %q，实际 %q", session.DefaultGoal, b.Goal)
		}
		if _, err := e.Prompt(context.Background(), b.ID, "帮我把桌面文件按类型整理到文件夹"); err != nil {
			t.Fatal(err)
		}
		done := waitStatus(t, e, b.ID, session.StatusSucceeded, 10*time.Second)
		if done.Goal != "桌面整理" {
			t.Fatalf("主分支标题应为 LLM 生成，实际 %q", done.Goal)
		}
		if stub.titleCalls.Load() != 1 {
			t.Fatalf("标题请求应恰调 1 次，实际 %d", stub.titleCalls.Load())
		}
	})
	t.Run("失败回退截断", func(t *testing.T) {
		stub := &stubTitle{text: "收到", title: "用不上", errTitle: true}
		e := New(stub, transport.NewEventBus(), tools.NewRegistry())
		b := e.CreateBranch(context.Background(), "", []session.Workspace{{Path: t.TempDir()}})
		if _, err := e.Prompt(context.Background(), b.ID, "帮我把桌面文件按类型整理到文件夹"); err != nil {
			t.Fatal(err)
		}
		done := waitStatus(t, e, b.ID, session.StatusSucceeded, 10*time.Second)
		if done.Goal != "帮我把桌面文件按类型整理到文件夹" {
			t.Fatalf("失败应回退截断标题，实际 %q", done.Goal)
		}
	})
	t.Run("subagent不用LLM", func(t *testing.T) {
		stub := &stubTitle{text: "子收尾", title: "不该用"}
		e := New(stub, transport.NewEventBus(), tools.NewRegistry())
		parent := e.CreateBranch(context.Background(), "父目标", []session.Workspace{{Path: t.TempDir()}})
		child, _, err := e.Spawn(context.Background(), parent.ID, "", "清掉 node_modules", session.KindWorker)
		if err != nil {
			t.Fatalf("spawn 失败: %v", err)
		}
		done := waitStatus(t, e, child.ID, session.StatusSucceeded, 10*time.Second)
		if done.Goal != "清掉 node_modules" {
			t.Fatalf("子分支标题应沿用派生命名，实际 %q", done.Goal)
		}
		if stub.titleCalls.Load() != 0 {
			t.Fatalf("subagent 不应触发 LLM 起名，实际 %d 次", stub.titleCalls.Load())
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

// TestResolveBindingPriority 覆盖分支显式 > kind 默认 > 全局，逐字段独立；
// resolver 未注入回落全局不 panic；失败 warn 回落下一层。
func TestResolveBindingPriority(t *testing.T) {
	global := &countingStub{name: "global", model: "g"}
	e := New(global, transport.NewEventBus(), tools.NewRegistry())
	provA := &countingStub{name: "a", model: "a"}
	provB := &countingStub{name: "b", model: "b"}
	builds := map[string]int{}
	e.SetProviderResolver(func(id string) (providers.Provider, error) {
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
	e.SetKindProviderDefaults(map[session.SessionKind]ProviderRef{session.KindWorker: {ProviderID: "b", Model: "km"}})
	e.SetDefaultModel("gm")

	// 显式全覆盖。
	p, m := e.resolveBinding(session.Branch{ID: "x", Kind: session.KindWorker, ProviderID: "a", Model: "bm"})
	if p != provA || m != "bm" {
		t.Fatalf("显式应赢：prov=%v model=%q", p, m)
	}
	// 空绑定走 kind 默认。
	p, m = e.resolveBinding(session.Branch{ID: "x", Kind: session.KindWorker})
	if p != provB || m != "km" {
		t.Fatalf("kind 默认应赢：prov=%v model=%q", p, m)
	}
	// 逐字段独立：provider 显式 a，model 取 kind 默认 km。
	p, m = e.resolveBinding(session.Branch{ID: "x", Kind: session.KindWorker, ProviderID: "a"})
	if p != provA || m != "km" {
		t.Fatalf("逐字段独立失败：prov=%v model=%q", p, m)
	}
	// 显式 provider 非法 warn 回落 kind 默认。
	p, _ = e.resolveBinding(session.Branch{ID: "x", Kind: session.KindWorker, ProviderID: "nope"})
	if p != provB {
		t.Fatalf("显式非法应回落 kind 默认，实际 %v", p)
	}
	// 全非法回落全局，model 取全局默认。
	p, m = e.resolveBinding(session.Branch{ID: "x", Kind: session.KindScout, ProviderID: "nope"})
	if p != global || m != "gm" {
		t.Fatalf("全非法应回落全局：prov=%v model=%q", p, m)
	}
	// resolver 未注入回落全局不 panic。
	e2 := New(global, transport.NewEventBus(), tools.NewRegistry())
	p, m = e2.resolveBinding(session.Branch{ID: "y", Kind: session.KindWorker, ProviderID: "a", Model: "bm"})
	if p != global || m != "bm" {
		t.Fatalf("未注入 resolver 应回落全局且透传 model：prov=%v model=%q", p, m)
	}
}

// TestResolverCachesOnce resolver 结果按 ID 缓存，只构建一次；更换 resolver 清缓存。
func TestResolverCachesOnce(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	calls := map[string]int{}
	e.SetProviderResolver(func(id string) (providers.Provider, error) {
		calls[id]++
		return &countingStub{name: id, model: id}, nil
	})
	b := session.Branch{ID: "x", Kind: session.KindWorker, ProviderID: "a"}
	for i := 0; i < 3; i++ {
		if _, err := e.providerByID("a"); err != nil {
			t.Fatal(err)
		}
		e.resolveBinding(b)
	}
	if calls["a"] != 1 {
		t.Fatalf("同 ID 应只构建一次，实际 %d", calls["a"])
	}
	e.SetProviderResolver(func(id string) (providers.Provider, error) {
		calls[id]++
		return &countingStub{name: id, model: id}, nil
	})
	if _, err := e.providerByID("a"); err != nil {
		t.Fatal(err)
	}
	if calls["a"] != 2 {
		t.Fatalf("更换 resolver 应清缓存重建，实际 %d", calls["a"])
	}
}

// TestSpawnWithProviderInheritance 子绑定顺序：显式逐字段 > 该 kind 默认 > 父继承 > 空。
func TestSpawnWithProviderInheritance(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	e.SetKindProviderDefaults(map[session.SessionKind]ProviderRef{
		session.KindWorker: {ProviderID: "kw", Model: "kwm"},
	})
	ctx := context.Background()
	dir := t.TempDir()
	parent := e.CreateBranchWithProvider(ctx, "父", []session.Workspace{{Path: dir}}, "pa", "pm")
	// reviewer 无 kind 默认 → 继承父。
	child, _, err := e.SpawnWithProvider(ctx, parent.ID, "c", "task", session.KindReviewer, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if child.ProviderID != "pa" || child.Model != "pm" {
		t.Fatalf("无 kind 默认应继承父：%+v", child)
	}
	waitStatus(t, e, child.ID, session.StatusSucceeded, 10*time.Second)
	// worker 有 kind 默认 → 盖过父。
	child2, _, err := e.SpawnWithProvider(ctx, parent.ID, "c2", "task2", session.KindWorker, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if child2.ProviderID != "kw" || child2.Model != "kwm" {
		t.Fatalf("kind 默认应盖父：%+v", child2)
	}
	waitStatus(t, e, child2.ID, session.StatusSucceeded, 10*time.Second)
	// 显式覆盖 kind 默认与父。
	child3, _, err := e.SpawnWithProvider(ctx, parent.ID, "c3", "task3", session.KindWorker, "exp", "exm")
	if err != nil {
		t.Fatal(err)
	}
	if child3.ProviderID != "exp" || child3.Model != "exm" {
		t.Fatalf("显式应赢：%+v", child3)
	}
	waitStatus(t, e, child3.ID, session.StatusSucceeded, 10*time.Second)
	// 逐字段：显式 provider + kind 默认 model。
	child4, _, err := e.SpawnWithProvider(ctx, parent.ID, "c4", "task4", session.KindWorker, "exp", "")
	if err != nil {
		t.Fatal(err)
	}
	if child4.ProviderID != "exp" || child4.Model != "kwm" {
		t.Fatalf("逐字段独立失败：%+v", child4)
	}
	waitStatus(t, e, child4.ID, session.StatusSucceeded, 10*time.Second)
	// 老签名兼容：空绑定 reviewer 继承父。
	child5, _, err := e.Spawn(ctx, parent.ID, "c5", "task5", session.KindReviewer)
	if err != nil {
		t.Fatal(err)
	}
	if child5.ProviderID != "pa" || child5.Model != "pm" {
		t.Fatalf("老 Spawn 应继承父：%+v", child5)
	}
}

// TestSpawnToolPassesProviderModel spawn 工具透传可选 provider/model。
func TestSpawnToolPassesProviderModel(t *testing.T) {
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	parent := e.CreateBranch(context.Background(), "父", []session.Workspace{{Path: t.TempDir()}})
	res := e.runSpawnTool(context.Background(), parent.ID, `{"task":"做点事","provider":"pa","model":"pm"}`)
	if res.IsErr {
		t.Fatalf("透传不应失败: %s", res.Output)
	}
	p, _ := e.GetBranch(parent.ID)
	if len(p.Children) != 1 {
		t.Fatalf("Children=%v", p.Children)
	}
	child, _ := e.GetBranch(p.Children[0])
	if child.ProviderID != "pa" || child.Model != "pm" {
		t.Fatalf("工具透传失败：%+v", child)
	}
}
