package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/session"
)

// TestRegistryParameters 断言七工具补齐 JSON schema：
// read{path}/list{path}/write{path,content}/exec{cmd,cwd}/edit{path,oldString,newString,replaceAll}/spawn{title,task,kind}/grep{pattern,path,limit}（子单来源，spawn 不传模型）。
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
		"grep":  {"pattern", "path", "limit"},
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
	// grep 纯读（走读锁、不写 Diff），pattern 必填，path/limit 可选。
	grepDef, ok := r.Get("grep")
	if !ok {
		t.Fatal("注册表缺工具 grep")
	}
	if !grepDef.ReadOnly {
		t.Fatal("grep 应按读处理（ReadOnly=true）")
	}
	if req, _ := grepDef.Parameters["required"].([]string); len(req) != 1 || req[0] != "pattern" {
		t.Fatalf("grep required = %v, want [pattern]", grepDef.Parameters["required"])
	}
}

// TestRegistryReadPagination 断言 read 分页向后兼容：required 保持 [path] 不变，
// offset/limit 可选缺席；list 描述补目录带/后缀。
func TestRegistryReadPagination(t *testing.T) {
	r := NewRegistry()
	readDef, ok := r.Get("read")
	if !ok {
		t.Fatal("注册表缺工具 read")
	}
	if req, _ := readDef.Parameters["required"].([]string); len(req) != 1 || req[0] != "path" {
		t.Fatalf("read required = %v, want [path]（已有必填禁改）", readDef.Parameters["required"])
	}
	props, _ := readDef.Parameters["properties"].(map[string]any)
	if props == nil {
		t.Fatal("read 缺 properties")
	}
	for _, f := range []string{"offset", "limit"} {
		if _, ok := props[f]; !ok {
			t.Fatalf("read Parameters 缺可选字段 %s", f)
		}
	}
	if !strings.Contains(readDef.Description, "offset") && !strings.Contains(readDef.Description, "分页") {
		t.Fatalf("read 描述应补何时用分页: %q", readDef.Description)
	}
	listDef, ok := r.Get("list")
	if !ok {
		t.Fatal("注册表缺工具 list")
	}
	if !strings.Contains(listDef.Description, "/") {
		t.Fatalf("list 描述应补目录带/后缀: %q", listDef.Description)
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

// TestExecReadOnlyBlocksWrite 只读 Workspace 下 exec 写穿透拦截：
// touch/echo>/rm 均 IsErr 拒绝且文件不落地/不被删；文案含“只读”；
// 可写 Workspace 下同命令仍成功。纯读 echo/pwd 由 TestExecReadOnlyCWD 保住，此处另验 ls/cat 管道。
func TestExecReadOnlyBlocksWrite(t *testing.T) {
	ctx := context.Background()
	mustContain := func(t *testing.T, err error, r Result, sub string) {
		t.Helper()
		if err == nil {
			t.Fatalf("应拒绝 %q：err 为空 output=%q", sub, r.Output)
		}
		if !r.IsErr {
			t.Fatalf("应 IsErr %q：%v", sub, err)
		}
		if !strings.Contains(err.Error(), "只读") {
			t.Fatalf("文案须含只读 %q：%v", sub, err)
		}
	}

	// 只读：写命令全拦。
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	ro := &session.Thread{
		ID: "th_1", Kind: session.KindScout, Status: session.StatusRunning,
		Workspaces: []session.Workspace{{Path: dir, ReadOnly: true}},
	}
	for _, cmd := range []string{`{"cmd":"touch pwned.txt"}`, `{"cmd":"echo x > f"}`, `{"cmd":"rm victim.txt"}`} {
		r, err := Execute(ctx, ro, "exec", cmd)
		mustContain(t, err, r, cmd)
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned.txt")); !os.IsNotExist(err) {
		t.Fatal("只读 touch 不应落地")
	}
	if _, err := os.Stat(filepath.Join(dir, "f")); !os.IsNotExist(err) {
		t.Fatal("只读 echo> 不应落地")
	}
	if data, err := os.ReadFile(victim); err != nil || string(data) != "keep" {
		t.Fatalf("只读 rm 不应删除：%v %q", err, data)
	}
	// 只读：链式写同样拦（逐段校验）。
	if r, err := Execute(ctx, ro, "exec", `{"cmd":"echo hi; rm victim.txt"}`); true {
		mustContain(t, err, r, "echo hi; rm")
	}
	if data, err := os.ReadFile(victim); err != nil || string(data) != "keep" {
		t.Fatalf("链式 rm 不应删除：%v %q", err, data)
	}
	// 只读：纯读管道仍放行。
	if r, err := Execute(ctx, ro, "exec", `{"cmd":"echo hi | grep hi"}`); err != nil || !strings.Contains(r.Output, "hi") {
		t.Fatalf("只读管道应放行：%v %q", err, r.Output)
	}
	if r, err := Execute(ctx, ro, "exec", `{"cmd":"ls"}`); err != nil || !strings.Contains(r.Output, "victim.txt") {
		t.Fatalf("只读 ls 应放行：%v %q", err, r.Output)
	}
	// 只读子会话同样拦。
	roSub := &session.SubThread{
		ID: "th_2", ParentThreadID: "th_1", Kind: session.KindScout, Status: session.StatusRunning,
		Workspaces: []session.Workspace{{Path: dir, ReadOnly: true}},
	}
	if r, err := ExecuteSubThread(ctx, roSub, "exec", `{"cmd":"touch sub.txt"}`); true {
		mustContain(t, err, r, "sub touch")
	}
	if _, err := os.Stat(filepath.Join(dir, "sub.txt")); !os.IsNotExist(err) {
		t.Fatal("只读子会话 touch 不应落地")
	}

	// 可写：同写命令仍成功。
	wdir := t.TempDir()
	wvictim := filepath.Join(wdir, "victim.txt")
	if err := os.WriteFile(wvictim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	rw := &session.Thread{
		ID: "th_1", Kind: session.KindWorker, Status: session.StatusRunning,
		Workspaces: []session.Workspace{{Path: wdir}},
	}
	if r, err := Execute(ctx, rw, "exec", `{"cmd":"touch pwned.txt"}`); err != nil || r.IsErr {
		t.Fatalf("可写 touch 应成功：%v %q", err, r.Output)
	}
	if _, err := os.Stat(filepath.Join(wdir, "pwned.txt")); err != nil {
		t.Fatalf("可写 touch 应落地：%v", err)
	}
	if r, err := Execute(ctx, rw, "exec", `{"cmd":"echo x > f"}`); err != nil || r.IsErr {
		t.Fatalf("可写 echo> 应成功：%v %q", err, r.Output)
	}
	if data, err := os.ReadFile(filepath.Join(wdir, "f")); err != nil || !strings.Contains(string(data), "x") {
		t.Fatalf("可写 echo> 应落地：%v %q", err, data)
	}
	if r, err := Execute(ctx, rw, "exec", `{"cmd":"rm victim.txt"}`); err != nil || r.IsErr {
		t.Fatalf("可写 rm 应成功：%v %q", err, r.Output)
	}
	if _, err := os.Stat(wvictim); !os.IsNotExist(err) {
		t.Fatal("可写 rm 应删除")
	}
}

// TestRegistryDescriptions 断言七工具描述非空且含关键动词（只改描述不改行为）：
// read/list/grep 含只读、write 含新建、edit 含增量+唯一匹配、exec 含 cwd、spawn 含任务+必填。
func TestRegistryDescriptions(t *testing.T) {
	r := NewRegistry()
	if got := len(r.List()); got != 7 {
		t.Fatalf("工具数 = %d, want 7（禁加新工具）", got)
	}
	wantSub := map[string][]string{
		"read":  {"只读"},
		"list":  {"只读"},
		"write": {"新建"},
		"edit":  {"增量", "唯一匹配"},
		"exec":  {"cwd"},
		"spawn": {"任务", "必填"},
		"grep":  {"只读"},
	}
	for name, subs := range wantSub {
		def, ok := r.Get(name)
		if !ok {
			t.Fatalf("注册表缺工具 %s", name)
		}
		if def.Description == "" {
			t.Fatalf("%s 描述为空，LLM 易误用", name)
		}
		for _, sub := range subs {
			if !strings.Contains(def.Description, sub) {
				t.Fatalf("%s 描述缺 %q：%q", name, sub, def.Description)
			}
		}
	}
}
