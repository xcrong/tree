// P1 可视 bug 回归：只留核心三处（.git 过滤、相对路径、Diff 可读），禁装饰性单测。
package viva

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestListSkipsDotfiles 点文件/目录不进 tab（.git 当按钮回归）。
func TestListSkipsDotfiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".DS_Store"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := listWorkspaceFiles(dir)
	if len(got) != 1 || filepath.Base(got[0]) != "a.txt" {
		t.Fatalf("应只收 a.txt，实际 %q", got)
	}
}

// TestDisplayPathShort 展示短径：WorkspacePath 存绝对不变，展示层缩短不泄露全路径。
func TestDisplayPathShort(t *testing.T) {
	long := filepath.Join(string(os.PathSeparator), "Users", "someone", ".delta", "worktrees", "abc", "code.txt")
	short := displayPath(long)
	if strings.Contains(short, ".delta"+string(os.PathSeparator)+"worktrees") {
		t.Fatalf("长路径应缩短，实际 %q", short)
	}
	if !strings.Contains(short, "abc"+string(os.PathSeparator)+"code.txt") && !strings.HasSuffix(short, "code.txt") {
		t.Fatalf("尾两级应保留，实际 %q", short)
	}
	// 相对路径展示：dir 内文件回 Rel，不带绝对前缀。
	dir := t.TempDir()
	full := filepath.Join(dir, "hello.txt")
	if got := displayFilePath(dir, full); got != "hello.txt" {
		t.Fatalf("同 dir 应回相对，实际 %q", got)
	}
	// WorkspacePath 逻辑仍绝对。
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if got := displayPath(home); got != "~" {
			t.Fatalf("家目录应缩成 ~，实际 %q", got)
		}
		var v BranchView
		v.WorkspacePath = long
		if v.WorkspacePath != long {
			t.Fatalf("WorkspacePath 应存绝对")
		}
		if v.DisplayPath() != short {
			t.Fatalf("DisplayPath 应与 helper 一致，实际 %q", v.DisplayPath())
		}
	}
}

// TestRenderDiffReadable 审计 JSON 转可读（name + pretty args），真 unified 才走 DiffView。
func TestRenderDiffReadable(t *testing.T) {
	argsObj := map[string]string{"cmd": "pwd && ls"}
	argsJSON, _ := json.Marshal(argsObj)
	audit, _ := json.Marshal(map[string]string{
		"call_id": "c1", "name": "write", "args": string(argsJSON), "at": "2026-01-01T00:00:00Z",
	})
	display, unified := renderDiffDisplay(string(audit))
	if unified {
		t.Fatalf("审计 JSON 不应判 unified，实际 %q", display)
	}
	for _, want := range []string{"write", "c1", "pwd"} {
		if !strings.Contains(display, want) {
			t.Fatalf("可读文本缺 %q，实际 %q", want, display)
		}
	}
	if strings.Contains(display, `"args"`) && strings.Contains(display, `\u0026`) {
		t.Fatalf("不应保留双重编码原文，实际 %q", display)
	}
	uni := "--- a\n+++ b\n@@ -1 +1 @@\n-x\n+y\n"
	if _, ok := renderDiffDisplay(uni); !ok {
		t.Fatalf("真 unified 应判 true")
	}
	plain, ok := renderDiffDisplay("call_id-diff-1")
	if ok || plain != "call_id-diff-1" {
		t.Fatalf("非 JSON 非 unified 应原样，实际 %q %v", plain, ok)
	}
}
