package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// TestRegistryParameters 断言九工具补齐 JSON schema：
// read{path}/ls{path,limit}/write{path,content}/exec{cmd,cwd,timeout}/edit{path,edits:[{oldText,newText}]}/spawn{title,task,kind}/grep{pattern,path,glob,ignoreCase,literal,context,limit}/find{pattern,path,limit}（子单来源，spawn 不传模型）。
// 回归：exec 缺 schema 时 LLM 发 exec+{} 导致 17 败 0 胜全 cmd 为空。
func TestRegistryParameters(t *testing.T) {
	r := NewRegistry()
	wantFields := map[string][]string{
		"read":           {"path"},
		"ls":             {"path", "limit"},
		"write":          {"path", "content"},
		"exec":           {"cmd", "cwd"},
		"edit":           {"path", "edits"},
		"spawn":          {"title", "task", "kind"},
		"grep":           {"pattern", "path", "glob", "ignoreCase", "literal", "context", "limit"},
		"find":           {"pattern", "path", "limit"},
		"ast_grep":       {"pattern", "rule", "lang", "path", "glob", "limit"},
		"ast_grep_test":  {"rule", "code"},
		"ast_grep_debug": {"code", "lang", "format"},
		"ast_outline":    {"path", "items", "view", "type", "match"},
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
	// ast-grep 家族全只读且禁额外参数，绝不透传写旗标。
	for _, name := range []string{"ast_grep", "ast_grep_test", "ast_grep_debug", "ast_outline"} {
		def, ok := r.Get(name)
		if !ok || !def.ReadOnly || def.Parameters["additionalProperties"] != false {
			t.Fatalf("%s 应为只读且 additionalProperties=false", name)
		}
	}
	// exec 必须要求 cmd，否则 LLM 发 {} 必 cmd 为空；cwd 保持可选。
	execDef, _ := r.Get("exec")
	if req, _ := execDef.Parameters["required"].([]string); len(req) != 2 || req[0] != "description" || req[1] != "cmd" {
		t.Fatalf("exec required = %v, want [description cmd]", execDef.Parameters["required"])
	}
	// spawn 只读（不拿 repo 写锁、不写 Diff），task 必填，kind 默认 worker。
	spawnDef, _ := r.Get("spawn")
	if !spawnDef.ReadOnly {
		t.Fatal("spawn 应按读处理（ReadOnly=true）")
	}
	// edit 是写操作（走写互斥、写 Diff），path/edits 必填，edits 为 {oldText,newText} 数组。
	editDef, ok := r.Get("edit")
	if !ok {
		t.Fatal("注册表缺工具 edit")
	}
	if editDef.ReadOnly {
		t.Fatal("edit 是写操作（ReadOnly=false）")
	}
	if req, _ := editDef.Parameters["required"].([]string); len(req) != 3 || req[0] != "description" || req[1] != "path" || req[2] != "edits" {
		t.Fatalf("edit required = %v, want [description path edits]", editDef.Parameters["required"])
	}
	if req, _ := spawnDef.Parameters["required"].([]string); len(req) != 2 || req[0] != "description" || req[1] != "task" {
		t.Fatalf("spawn required = %v, want [description task]", spawnDef.Parameters["required"])
	}
	// grep 纯读（走读锁、不写 Diff），pattern 必填，path/limit 可选。
	grepDef, ok := r.Get("grep")
	if !ok {
		t.Fatal("注册表缺工具 grep")
	}
	if !grepDef.ReadOnly {
		t.Fatal("grep 应按读处理（ReadOnly=true）")
	}
	if req, _ := grepDef.Parameters["required"].([]string); len(req) != 2 || req[0] != "description" || req[1] != "pattern" {
		t.Fatalf("grep required = %v, want [description pattern]", grepDef.Parameters["required"])
	}
}

// TestRegistryReadPagination 断言 read 的 schema 与 pi 对齐：required 为 [description path]，
// offset/limit 用 number 且无自创 default，描述逐字一致，ReadOnly=true。
func TestRegistryReadPagination(t *testing.T) {
	r := NewRegistry()
	readDef, ok := r.Get("read")
	if !ok {
		t.Fatal("注册表缺工具 read")
	}
	if !readDef.ReadOnly {
		t.Fatal("read 应为只读")
	}
	const piDescription = "Read the contents of a file. Supports text files and images (jpg, png, gif, webp, bmp). Images are sent as attachments. For text files, output is truncated to 2000 lines or 50KB (whichever is hit first). Use offset/limit for large files. When you need the full file, continue with offset until complete."
	if readDef.Description != piDescription {
		t.Fatalf("read description 与 pi 不一致:\n got %q\nwant %q", readDef.Description, piDescription)
	}
	if req, _ := readDef.Parameters["required"].([]string); len(req) != 2 || req[0] != "description" || req[1] != "path" {
		t.Fatalf("read required = %v, want [description path]", readDef.Parameters["required"])
	}
	props, _ := readDef.Parameters["properties"].(map[string]any)
	if props == nil {
		t.Fatal("read 缺 properties")
	}
	wantProps := map[string]map[string]any{
		"path":   {"type": "string", "description": "Path to the file to read (relative or absolute)"},
		"offset": {"type": "number", "description": "Line number to start reading from (1-indexed)"},
		"limit":  {"type": "number", "description": "Maximum number of lines to read"},
	}
	for field, want := range wantProps {
		got, ok := props[field].(map[string]any)
		if !ok {
			t.Fatalf("read Parameters 缺字段 %s", field)
		}
		for k, v := range want {
			if got[k] != v {
				t.Fatalf("read.%s.%s = %v, want %v", field, k, got[k], v)
			}
		}
		if _, hasDefault := got["default"]; hasDefault {
			t.Fatalf("read.%s 不应有自创 default", field)
		}
	}
}

// TestExecReadOnlyCWD 全只读 Workspace（如开出的 explorer SubThread）上命令全放行（对齐 pi）：
// 空 cwd 与显式 cwd 都应成功；写/ exec 写同样允许，以 OS 权限为准，不设路径禁区。Thread与SubThread双口径。
func TestExecReadOnlyCWD(t *testing.T) {
	dir := t.TempDir()
	th := &domain.Thread{
		ID: "th_1", Kind: domain.KindExplorer, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir, ReadOnly: true}},
	}
	ctx := context.Background()
	// 空 cwd：退到首个 Workspace，不再报“无 Workspace”。
	if r, err := Execute(ctx, th, "exec", `{"cmd":"echo hi"}`); err != nil || !strings.Contains(r.Output, "hi") {
		t.Fatalf("只读Thread空 cwd exec 应成功: %v %q", err, r.Output)
	}
	// 显式 cwd：仅锚定，不做 Scope 校验。在 dir 下放标记文件再相对读：
	// 跨平台只认“相对路径能解析到该目录”，不比路径串形态（Windows 下
	// sh 的 pwd 与 Go TempDir 盘符写法不同，串比恒误杀）。
	markPath := filepath.Join(dir, "cwd_mark.txt")
	if err := os.WriteFile(markPath, []byte("here"), 0o600); err != nil {
		t.Fatalf("写 cwd 标记失败: %v", err)
	}
	if r, err := Execute(ctx, th, "exec", `{"cmd":"cat cwd_mark.txt","cwd":"."}`); err != nil || !strings.Contains(r.Output, "here") {
		t.Fatalf("只读Thread显式 cwd exec 应成功: %v %q", err, r.Output)
	}
	// 写全放行：只读仅展示，不卡写。
	if _, err := Execute(ctx, th, "write", `{"path":"x.txt","content":"w"}`); err != nil {
		t.Fatalf("只读Thread write 应允许: %v", err)
	}
	st := &domain.SubThread{
		ID: "th_2", ParentThreadID: "th_1", Kind: domain.KindExplorer, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir, ReadOnly: true}},
	}
	if r, err := ExecuteSubThread(ctx, st, "exec", `{"cmd":"echo hi"}`); err != nil || !strings.Contains(r.Output, "hi") {
		t.Fatalf("只读 SubThread空 cwd exec 应成功: %v %q", err, r.Output)
	}
	if _, err := ExecuteSubThread(ctx, st, "write", `{"path":"x.txt","content":"w"}`); err != nil {
		t.Fatalf("只读 SubThread write 应允许: %v", err)
	}
}

// TestExecReadOnlyAllowsWrite 只读 Workspace 下 exec 全放行（对齐 pi，以 OS 权限为准）：
// touch/echo>/rm 均成功且文件落地/被删；链式与管道同样放行。isSafeReadCmd 已删，此处只保行为。
func TestExecReadOnlyAllowsWrite(t *testing.T) {
	ctx := context.Background()

	// 只读：写命令全放行。
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	ro := &domain.Thread{
		ID: "th_1", Kind: domain.KindExplorer, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir, ReadOnly: true}},
	}
	for _, cmd := range []string{`{"cmd":"touch pwned.txt"}`, `{"cmd":"echo x > f"}`, `{"cmd":"rm victim.txt"}`} {
		if r, err := Execute(ctx, ro, "exec", cmd); err != nil || r.IsErr {
			t.Fatalf("只读 %q 应放行: %v %q", cmd, err, r.Output)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned.txt")); err != nil {
		t.Fatalf("只读 touch 应落地: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "f")); err != nil || !strings.Contains(string(data), "x") {
		t.Fatalf("只读 echo> 应落地: %v %q", err, data)
	}
	if _, err := os.Stat(victim); !os.IsNotExist(err) {
		t.Fatal("只读 rm 应删除")
	}
	// 只读：链式写同样放行。
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r, err := Execute(ctx, ro, "exec", `{"cmd":"echo hi; rm victim.txt"}`); err != nil || r.IsErr {
		t.Fatalf("链式应放行: %v %q", err, r.Output)
	}
	if _, err := os.Stat(victim); !os.IsNotExist(err) {
		t.Fatal("链式 rm 应删除")
	}
	// 只读：纯读管道仍放行。
	if r, err := Execute(ctx, ro, "exec", `{"cmd":"echo hi | grep hi"}`); err != nil || !strings.Contains(r.Output, "hi") {
		t.Fatalf("只读管道应放行：%v %q", err, r.Output)
	}
	if r, err := Execute(ctx, ro, "exec", `{"cmd":"ls"}`); err != nil || !strings.Contains(r.Output, "pwned.txt") {
		t.Fatalf("只读 ls 应放行：%v %q", err, r.Output)
	}
	// 只读 SubThread同样放行。
	roSub := &domain.SubThread{
		ID: "th_2", ParentThreadID: "th_1", Kind: domain.KindExplorer, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir, ReadOnly: true}},
	}
	if r, err := ExecuteSubThread(ctx, roSub, "exec", `{"cmd":"touch sub.txt"}`); err != nil || r.IsErr {
		t.Fatalf("只读 SubThread touch 应放行: %v %q", err, r.Output)
	}
	if _, err := os.Stat(filepath.Join(dir, "sub.txt")); err != nil {
		t.Fatalf("只读 SubThread touch 应落地: %v", err)
	}

	// 可写：同写命令仍成功。
	wdir := t.TempDir()
	wvictim := filepath.Join(wdir, "victim.txt")
	if err := os.WriteFile(wvictim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	rw := &domain.Thread{
		ID: "th_1", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: wdir}},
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
