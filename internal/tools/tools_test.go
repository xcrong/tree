package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/session"
)

func testBranch(t *testing.T, kind session.SessionKind) *session.Branch {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &session.Branch{
		ID: "b1", Depth: 1, Kind: kind, Status: session.StatusRunning,
		Workspaces: []session.Workspace{{Path: dir}},
	}
}

// 全 Kind 四工具直跑（无审批门控）。
func TestAllKindsAllTools(t *testing.T) {
	for _, k := range []session.SessionKind{session.KindWorker, session.KindScout, session.KindReviewer} {
		b := testBranch(t, k)
		r, err := Execute(context.Background(), b, "read", `{"path":"a.txt"}`)
		if err != nil || r.Output != "hello" {
			t.Fatalf("%s read 失败: %v %q", k, err, r.Output)
		}
		r, err = Execute(context.Background(), b, "list", `{"path":"."}`)
		if err != nil || !strings.Contains(r.Output, "a.txt") {
			t.Fatalf("%s list 失败: %v %q", k, err, r.Output)
		}
		r, err = Execute(context.Background(), b, "exec", `{"cmd":"echo hi"}`)
		if err != nil || !strings.Contains(r.Output, "hi") {
			t.Fatalf("%s exec 应直跑: %v %q", k, err, r.Output)
		}
		r, err = Execute(context.Background(), b, "write", `{"path":"sub/b.txt","content":"wrote"}`)
		if err != nil {
			t.Fatalf("%s write 应直跑: %v", k, err)
		}
		data, rerr := os.ReadFile(r.Output)
		if rerr != nil || string(data) != "wrote" {
			t.Fatalf("%s write 落盘错误: %v %q", k, rerr, data)
		}
	}
}

// 越界路径拒绝（Scope 是范围不是审批）。
func TestPathEscapeDenied(t *testing.T) {
	b := testBranch(t, session.KindWorker)
	if _, err := Execute(context.Background(), b, "read", `{"path":"/etc/hostname"}`); err == nil {
		t.Fatal("越界路径应拒绝")
	}
	if _, err := Execute(context.Background(), b, "write", `{"path":"/tmp/tree-escape.txt","content":"x"}`); err == nil {
		t.Fatal("越界写应拒绝")
	}
}
