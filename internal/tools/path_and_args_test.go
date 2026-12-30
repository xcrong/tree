package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// TestReadWriteExecPathNormalization 锁定读写/exec cwd 同口径：
// ~ 与 file:// 在 read/write/exec.cwd 都应归一到同一绝对位置，不在 CWD 下造字面 ~ 目录。
func TestReadWriteExecPathNormalization(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ws := t.TempDir()

	probe := filepath.Join(home, "tree-path-probe.txt")
	if err := os.WriteFile(probe, []byte("from-home"), 0o644); err != nil {
		t.Fatal(err)
	}
	th := &domain.Thread{
		ID: "th_1", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: ws}},
	}
	ctx := context.Background()

	if r, err := Execute(ctx, th, "read", `{"path":"~/tree-path-probe.txt"}`); err != nil || r.IsErr || r.Output != "from-home" {
		t.Fatalf("read ~ 应读家目录: err=%v IsErr=%v out=%q", err, r.IsErr, r.Output)
	}
	if r, err := Execute(ctx, th, "write", `{"path":"~/tree-path-written.txt","content":"wrote-home"}`); err != nil || r.IsErr {
		t.Fatalf("write ~ 应写家目录: err=%v IsErr=%v out=%q", err, r.IsErr, r.Output)
	}
	data, err := os.ReadFile(filepath.Join(home, "tree-path-written.txt"))
	if err != nil || string(data) != "wrote-home" {
		t.Fatalf("write ~ 应落在 %s: err=%v data=%q", home, err, data)
	}
	if _, err := os.Lstat(filepath.Join(ws, "~")); !os.IsNotExist(err) {
		t.Fatalf("write ~ 不应在 CWD 下创建字面 ~ 目录: stat err=%v", err)
	}
	if r, err := Execute(ctx, th, "exec", `{"cmd":"cat tree-path-probe.txt","cwd":"~"}`); err != nil || r.IsErr || !strings.Contains(r.Output, "from-home") {
		t.Fatalf("exec cwd=~ 应家目录执行: err=%v IsErr=%v out=%q", err, r.IsErr, r.Output)
	}

	urlPath := "file://" + filepath.ToSlash(filepath.Join(home, "tree-path-url.txt"))
	if r, err := Execute(ctx, th, "write", `{"path":`+quoteJSON(urlPath)+`,"content":"wrote-url"}`); err != nil || r.IsErr {
		t.Fatalf("write file:// 应写家目录: err=%v IsErr=%v out=%q", err, r.IsErr, r.Output)
	}
	data, err = os.ReadFile(filepath.Join(home, "tree-path-url.txt"))
	if err != nil || string(data) != "wrote-url" {
		t.Fatalf("write file:// 应落在 %s: err=%v data=%q", home, err, data)
	}
	if r, err := Execute(ctx, th, "exec", `{"cmd":"cat tree-path-url.txt","cwd":`+quoteJSON(urlPath[:len(urlPath)-len("tree-path-url.txt")])+`}`); err != nil || r.IsErr || !strings.Contains(r.Output, "wrote-url") {
		t.Fatalf("exec cwd=file:// 应在目标目录执行: err=%v IsErr=%v out=%q", err, r.IsErr, r.Output)
	}
}

// TestReadRequiredPath 锁定 read.path 必填：缺键/空串报参数错，而非 os.Open CWD 的 EISDIR。
func TestReadRequiredPath(t *testing.T) {
	th := testThread(t, domain.KindWorker)
	ctx := context.Background()
	for _, args := range []string{`{}`, `{"path":""}`, `{"path":"   "}`} {
		r, err := Execute(ctx, th, "read", args)
		if err == nil || !r.IsErr || !strings.Contains(err.Error(), "path") {
			t.Fatalf("read %s 应报 path 参数错: err=%v IsErr=%v out=%q", args, err, r.IsErr, r.Output)
		}
	}
}

// TestEmptyPatternRejected 锁定 grep/find 的 pattern 必填非空：空正则会命中所有行/文件。
func TestEmptyPatternRejected(t *testing.T) {
	th := testThread(t, domain.KindWorker)
	ctx := context.Background()
	for _, tool := range []string{"grep", "find"} {
		for _, args := range []string{`{"pattern":""}`, `{"pattern":"   "}`} {
			r, err := Execute(ctx, th, tool, args)
			if err == nil || !r.IsErr || !strings.Contains(err.Error(), "pattern is empty") {
				t.Fatalf("%s %s 应报 pattern 参数错: err=%v IsErr=%v out=%q", tool, args, err, r.IsErr, r.Output)
			}
		}
	}
}

// TestStringArgMissingKeyListsGotKeys 钉住「键名猜错要能自纠」：exec 传 command 而非 cmd 时
// 报错必须回显实际带的键（实测这类空转占 exec 调用 0.9%），否则模型只能继续猜。
func TestStringArgMissingKeyListsGotKeys(t *testing.T) {
	_, err := stringArg(map[string]any{"command": "ls", "timeout": float64(5)}, "cmd", true)
	if err == nil || !strings.Contains(err.Error(), "cmd needs a string, missing (got keys: command, timeout)") {
		t.Fatalf("缺参报错应回显实际键名: %v", err)
	}
	if _, err := stringArg(nil, "cmd", true); err == nil || !strings.Contains(err.Error(), "(got keys: (none))") {
		t.Fatalf("空 args 报错口径不符: %v", err)
	}
	// 可选参数缺席不该报错（回显逻辑不影响缺省路径）。
	if v, err := stringArg(map[string]any{"command": "ls"}, "cwd", false); err != nil || v != "" {
		t.Fatalf("可选参数缺席应回空串: %q %v", v, err)
	}
}
