package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/session"
)

func testThread(t *testing.T, kind session.ThreadKind) *session.Thread {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &session.Thread{
		ID: "th_1", Kind: kind, Status: session.StatusRunning,
		Workspaces: []session.Workspace{{Path: dir}},
	}
}

func testSubThread(t *testing.T, kind session.ThreadKind) *session.SubThread {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &session.SubThread{
		ID: "th_2", ParentThreadID: "th_1", Kind: kind, Status: session.StatusRunning,
		Workspaces: []session.Workspace{{Path: dir}},
	}
}

// 全工种四工具直跑（无审批门控），主会话与子会话双口径。
func TestAllKindsAllTools(t *testing.T) {
	for _, k := range []session.ThreadKind{session.KindWorker, session.KindScout, session.KindReviewer} {
		th := testThread(t, k)
		r, err := Execute(context.Background(), th, "read", `{"path":"a.txt"}`)
		if err != nil || r.Output != "hello" {
			t.Fatalf("%s read 失败: %v %q", k, err, r.Output)
		}
		r, err = Execute(context.Background(), th, "list", `{"path":"."}`)
		if err != nil || !strings.Contains(r.Output, "a.txt") {
			t.Fatalf("%s list 失败: %v %q", k, err, r.Output)
		}
		r, err = Execute(context.Background(), th, "exec", `{"cmd":"echo hi"}`)
		if err != nil || !strings.Contains(r.Output, "hi") {
			t.Fatalf("%s exec 应直跑: %v %q", k, err, r.Output)
		}
		r, err = Execute(context.Background(), th, "write", `{"path":"sub/b.txt","content":"wrote"}`)
		if err != nil {
			t.Fatalf("%s write 应直跑: %v", k, err)
		}
		data, rerr := os.ReadFile(r.Output)
		if rerr != nil || string(data) != "wrote" {
			t.Fatalf("%s write 落盘错误: %v %q", k, rerr, data)
		}
		st := testSubThread(t, k)
		r, err = ExecuteSubThread(context.Background(), st, "read", `{"path":"a.txt"}`)
		if err != nil || r.Output != "hello" {
			t.Fatalf("子会话 %s read 失败: %v %q", k, err, r.Output)
		}
	}
}

// 越界路径拒绝（Scope 是范围不是审批）。
func TestPathEscapeDenied(t *testing.T) {
	th := testThread(t, session.KindWorker)
	// 可移植：越界路径取全新 TempDir（必在 Workspace 之外），不写死 /etc/hostname 与 /tmp。
	outsideRead := filepath.Join(t.TempDir(), "hostname")
	outsideWrite := filepath.Join(t.TempDir(), "tree-escape.txt")
	if _, err := Execute(context.Background(), th, "read", `{"path":`+quoteJSON(outsideRead)+`}`); err == nil {
		t.Fatal("越界路径应拒绝")
	}
	if _, err := Execute(context.Background(), th, "write", `{"path":`+quoteJSON(outsideWrite)+`,"content":"x"}`); err == nil {
		t.Fatal("越界写应拒绝")
	}
	st := testSubThread(t, session.KindWorker)
	if _, err := ExecuteSubThread(context.Background(), st, "read", `{"path":`+quoteJSON(outsideRead)+`}`); err == nil {
		t.Fatal("子会话越界路径应拒绝")
	}
}

func quoteJSON(s string) string {
	bs, _ := json.Marshal(s)
	return string(bs)
}

// TestEditTool 覆盖 edit 最小行为：单匹配成功改盘且回小 diff、0匹配报错、
// 多匹配默认拒绝（须补上下文或开 replaceAll）、replaceAll 全换成功、
// 空 oldString 报错、文件不存在报错（提示用 write 新建）。
func TestEditTool(t *testing.T) {
	ctx := context.Background()
	newThreadWith := func(content string) (*session.Thread, string) {
		t.Helper()
		dir := t.TempDir()
		p := filepath.Join(dir, "f.txt")
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return &session.Thread{
			ID: "th_1", Kind: session.KindWorker, Status: session.StatusRunning,
			Workspaces: []session.Workspace{{Path: dir}},
		}, p
	}
	call := func(th *session.Thread, oldString, newString, extra string) (Result, error) {
		t.Helper()
		args := `{"path":"f.txt","oldString":` + quoteJSON(oldString) + `,"newString":` + quoteJSON(newString) + extra + `}`
		return Execute(ctx, th, "edit", args)
	}
	readBack := func(p string) string {
		t.Helper()
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	// 单匹配成功：落盘 + 首行计数 + 小 diff 前缀。
	th, p := newThreadWith("a\nb\nc\nd\ne\nf\ng\n")
	r, err := call(th, "b", "B", "")
	if err != nil {
		t.Fatalf("单匹配 edit 应成功: %v", err)
	}
	if readBack(p) != "a\nB\nc\nd\ne\nf\ng\n" {
		t.Fatalf("落盘错误: %q", readBack(p))
	}
	if !strings.HasPrefix(r.Output, "edit "+p+" (1处)\n") {
		t.Fatalf("首行应为 edit abs (1处)：%q", r.Output)
	}
	for _, want := range []string{"- b\n", "+ B\n", "  a\n", "  c\n"} {
		if !strings.Contains(r.Output, want) {
			t.Fatalf("diff 缺 %q：%q", want, r.Output)
		}
	}

	// 0匹配报错。
	th, _ = newThreadWith("hello\n")
	if r, err := call(th, "zzz", "y", ""); err == nil || !strings.Contains(err.Error(), "未找到 oldString") {
		t.Fatalf("0匹配应报未找到 oldString: %v %q", err, r.Output)
	}

	// 多匹配无 replaceAll 报错。
	th, _ = newThreadWith("x\nx\n")
	if r, err := call(th, "x", "y", ""); err == nil || !strings.Contains(err.Error(), "匹配 2 处") || !strings.Contains(err.Error(), "replaceAll") {
		t.Fatalf("多匹配应报匹配数+replaceAll: %v %q", err, r.Output)
	}

	// 有 replaceAll 全换成功。
	th, p = newThreadWith("x\nx\n")
	r, err = call(th, "x", "y", `,"replaceAll":true`)
	if err != nil {
		t.Fatalf("replaceAll 应成功: %v", err)
	}
	if readBack(p) != "y\ny\n" {
		t.Fatalf("全换落盘错误: %q", readBack(p))
	}
	if !strings.Contains(r.Output, "(2处)") {
		t.Fatalf("全换首行应记 2处：%q", r.Output)
	}

	// 空 oldString 报错。
	th, _ = newThreadWith("hello\n")
	if r, err := call(th, "", "y", ""); err == nil || !strings.Contains(err.Error(), "oldString") {
		t.Fatalf("空 oldString 应报错: %v %q", err, r.Output)
	}

	// 文件不存在报错，提示用 write 新建。
	th, _ = newThreadWith("hello\n")
	if r, err := Execute(ctx, th, "edit", `{"path":"nope.txt","oldString":"a","newString":"b"}`); err == nil || !strings.Contains(err.Error(), "write") {
		t.Fatalf("不存在文件应提示用 write 新建: %v %q", err, r.Output)
	}
}
