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
