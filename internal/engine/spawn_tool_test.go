package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// TestBuildReqPassesParameters buildReq 必须把 registry Parameters 透传给 provider，
// 否则 LLM 看不到字段（exec+{} 惨案重演）。
func TestBuildReqPassesParameters(t *testing.T) {
	e := New(nil, transport.NewEventBus(), tools.NewRegistry())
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
}

// TestSpawnToolCreatesBranch spawn 工具只建分支回 {branchID,depth,goal}，不自动 Prompt。
func TestSpawnToolCreatesBranch(t *testing.T) {
	e := New(nil, transport.NewEventBus(), tools.NewRegistry())
	parent := e.CreateBranch(context.Background(), "父目标", []session.Workspace{{Path: t.TempDir()}})
	calls := []providers.Block{{Kind: "toolcall", ToolID: "call_spawn1", Name: "spawn", Args: `{"goal":"子任务","kind":"worker"}`}}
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
	if child.Status != session.StatusPending {
		t.Fatalf("spawn 只建分支不自动 Prompt，子 Status = %s, want pending", child.Status)
	}
	if child.Depth != parent.Depth+1 || child.Goal != "子任务" {
		t.Fatalf("子分支 depth/goal 错误: %+v", child)
	}
	// toolresult 回 {branchID,depth,goal}。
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
	if last.Blocks[0].IsErr {
		t.Fatalf("成功 spawn 的 toolresult 不应标错: %+v", got)
	}
}

// TestSpawnToolDeniedAsToolResult Depth2/scout/缺参/非法 kind 的拒绝都回成
// toolresult（IsErr），不炸 loop（runTools 仍返回 true）。
func TestSpawnToolDeniedAsToolResult(t *testing.T) {
	e := New(nil, transport.NewEventBus(), tools.NewRegistry())
	dir := t.TempDir()
	parent := e.CreateBranch(context.Background(), "父", []session.Workspace{{Path: dir}})
	deep, err := e.Spawn(context.Background(), parent.ID, "深子", session.KindWorker)
	if err != nil {
		t.Fatalf("建 Depth2 失败: %v", err)
	}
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
		{"depth2禁spawn", deep.ID, `{"goal":"再深"}`, "最大深度"},
		{"scout禁spawn", scoutParent.ID, `{"goal":"再分"}`, "禁止再开子"},
		{"缺goal", parent.ID, `{"kind":"worker"}`, "goal"},
		{"非法kind", parent.ID, `{"goal":"x","kind":"boss"}`, "kind"},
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
	e := New(nil, transport.NewEventBus(), tools.NewRegistry())
	if !e.isReadOnly("spawn") {
		t.Fatal("isReadOnly(spawn) 应为 true")
	}
	b := e.CreateBranch(context.Background(), "父", []session.Workspace{{Path: t.TempDir()}})
	calls := []providers.Block{{Kind: "toolcall", ToolID: "c1", Name: "spawn", Args: `{"goal":"子"}`}}
	e.runTools(context.Background(), b.ID, "task_1", calls)
	got, _ := e.GetBranch(b.ID)
	if len(got.Diff) != 0 {
		t.Fatalf("spawn 不应写先存 Diff，实际 %q", got.Diff)
	}
}
