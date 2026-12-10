package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/session"
)

// TestRegistryParameters 断言六工具补齐 JSON schema：
// read{path}/list{path}/write{path,content}/exec{cmd,cwd}/edit{path,oldString,newString,replaceAll}/spawn{title,task,kind}（子单来源，spawn 不传模型）。
// 回归：exec 缺 schema 时 LLM 发 exec+{} 导致 17 败 0 胜全 cmd 为空。
func TestRegistryParameters(t *testing.T) {
	r := NewRegistry()
	wantFields := map[string][]string{
		"read":  {"path"},
		"list":  {"path"},
		"write": {"path", "content"},
		"exec":  {"cmd", "cwd"},
		"edit":  {"path", "oldString", "newString", "replaceAll"},
		"spawn": {"title", "task", "kind"},
	}
	for name, fields := range wantFields {
		def, ok := r.Get(name)
		if !ok {
			t.Fatalf("注册表缺工具 %s", name)
		}
		if def.Parameters == nil {
			t.Fatalf("%s 缺 Parameters，LLM 会发空 args", name)
		}
		props, _ := def.Parameters["properties"].(map[string]any)
		if props == nil {
			t.Fatalf("%s Parameters 缺 properties", name)
		}
		for _, f := range fields {
			if _, ok := props[f]; !ok {
				t.Fatalf("%s Parameters 缺字段 %s（exec.go 取法要求），现有 %v", name, f, props)
			}
		}
	}
	// exec 必须要求 cmd，否则 LLM 发 {} 必 cmd 为空；cwd 保持可选。
	execDef, _ := r.Get("exec")
	if req, _ := execDef.Parameters["required"].([]string); len(req) != 1 || req[0] != "cmd" {
		t.Fatalf("exec required = %v, want [cmd]", execDef.Parameters["required"])
	}
	// spawn 只读（不拿 repo 写锁、不写 Diff），task 必填，kind 默认 worker。
	spawnDef, _ := r.Get("spawn")
	if !spawnDef.ReadOnly {
		t.Fatal("spawn 应按读处理（ReadOnly=true）")
	}
	// edit 是写操作（走写互斥、写 Diff），path/oldString 必填，newString 缺席视为空删除。
	editDef, ok := r.Get("edit")
	if !ok {
		t.Fatal("注册表缺工具 edit")
	}
	if editDef.ReadOnly {
		t.Fatal("edit 是写操作（ReadOnly=false）")
	}
	if req, _ := editDef.Parameters["required"].([]string); len(req) != 2 || req[0] != "path" || req[1] != "oldString" {
		t.Fatalf("edit required = %v, want [path oldString]", editDef.Parameters["required"])
	}
	if req, _ := spawnDef.Parameters["required"].([]string); len(req) != 1 || req[0] != "task" {
		t.Fatalf("spawn required = %v, want [task]", spawnDef.Parameters["required"])
	}
}

// TestExecReadOnlyCWD 全只读 Workspace（如开出的 scout 子会话）上纯读命令别拦：
// 空 cwd 与显式 cwd 都应成功；写操作仍被 Scope 硬拦。主会话与子会话双口径。
func TestExecReadOnlyCWD(t *testing.T) {
	dir := t.TempDir()
	th := &session.Thread{
		ID: "th_1", Kind: session.KindScout, Status: session.StatusRunning,
		Workspaces: []session.Workspace{{Path: dir, ReadOnly: true}},
	}
	ctx := context.Background()
	// 空 cwd：退到首个 Workspace，不再报“无可写 Workspace”。
	if r, err := Execute(ctx, th, "exec", `{"cmd":"echo hi"}`); err != nil || !strings.Contains(r.Output, "hi") {
		t.Fatalf("只读主会话空 cwd exec 应成功: %v %q", err, r.Output)
	}
	// 显式 cwd：读锁校验，只须在 Scope 内。
	if r, err := Execute(ctx, th, "exec", `{"cmd":"pwd","cwd":"."}`); err != nil || !strings.Contains(r.Output, dir) {
		t.Fatalf("只读主会话显式 cwd exec 应成功: %v %q", err, r.Output)
	}
	// 写仍硬拦：Scope 越界是唯一硬拦。
	if _, err := Execute(ctx, th, "write", `{"path":"x.txt","content":"w"}`); err == nil {
		t.Fatal("只读主会话 write 应拒绝")
	}
	st := &session.SubThread{
		ID: "th_2", ParentThreadID: "th_1", Kind: session.KindScout, Status: session.StatusRunning,
		Workspaces: []session.Workspace{{Path: dir, ReadOnly: true}},
	}
	if r, err := ExecuteSubThread(ctx, st, "exec", `{"cmd":"echo hi"}`); err != nil || !strings.Contains(r.Output, "hi") {
		t.Fatalf("只读子会话空 cwd exec 应成功: %v %q", err, r.Output)
	}
	if _, err := ExecuteSubThread(ctx, st, "write", `{"path":"x.txt","content":"w"}`); err == nil {
		t.Fatal("只读子会话 write 应拒绝")
	}
}
