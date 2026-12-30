package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

func mustWriteFile(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

// 绝对路径只允许用户家目录与临时目录：file/dir/missing 照判，系统路径与指向它们的软链回 denied；
// 读文件与列目录同一边界，绝对路径列表回绝对路径。
func TestWorkspaceAbsPathBoundary(t *testing.T) {
	ws := t.TempDir()
	home := t.TempDir()
	tmp := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", tmp)

	note := filepath.Join(home, "notes", "a.md")
	mustWriteFile(t, note, "hello")
	notesDir := filepath.Join(home, "notes")
	tmpFile := filepath.Join(tmp, "x.txt")
	mustWriteFile(t, tmpFile, "tmp")
	relFile := filepath.Join(ws, "rel.go")
	mustWriteFile(t, relFile, "package main")
	escape := filepath.Join(home, "escape")
	if err := os.Symlink("/etc/hosts", escape); err != nil {
		t.Skipf("软链不可用：%v", err)
	}

	e, th := newBgTestEngine(t, ws)

	// 家目录、临时目录内的绝对路径：存在照判。
	if got, err := e.StatWorkspacePath(th.ID, note); err != nil || got.Kind != "file" || got.Path != note {
		t.Fatalf("家目录文件判定 = %+v, %v", got, err)
	}
	if got, err := e.StatWorkspacePath(th.ID, notesDir); err != nil || got.Kind != "dir" {
		t.Fatalf("家目录目录判定 = %+v, %v", got, err)
	}
	if got, err := e.StatWorkspacePath(th.ID, filepath.Join(home, "nope.md")); err != nil || got.Kind != "missing" {
		t.Fatalf("家目录缺失判定 = %+v, %v", got, err)
	}
	if got, err := e.StatWorkspacePath(th.ID, tmpFile); err != nil || got.Kind != "file" {
		t.Fatalf("临时目录文件判定 = %+v, %v", got, err)
	}

	// 系统路径与逃出家目录的软链：denied 不算错，不探测也不可读。
	if got, err := e.StatWorkspacePath(th.ID, "/etc/hosts"); err != nil || got.Kind != "denied" {
		t.Fatalf("系统路径判定 = %+v, %v", got, err)
	}
	if got, err := e.StatWorkspacePath(th.ID, escape); err != nil || got.Kind != "denied" {
		t.Fatalf("软链逃逸判定 = %+v, %v", got, err)
	}
	if _, err := e.ReadWorkspaceFile(th.ID, "/etc/hosts"); err == nil {
		t.Fatal("系统路径不应可读")
	}
	if _, err := e.ReadWorkspaceFile(th.ID, escape); err == nil {
		t.Fatal("软链逃逸不应可读")
	}

	// 相对路径口径不变。
	if got, err := e.StatWorkspacePath(th.ID, "rel.go"); err != nil || got.Kind != "file" || got.Path != "rel.go" {
		t.Fatalf("相对路径判定 = %+v, %v", got, err)
	}

	// 读家目录文件与列目录都通，列目录条目回绝对路径。
	f, err := e.ReadWorkspaceFile(th.ID, note)
	if err != nil || f.Kind != "text" || f.Text != "hello" || f.Path != note {
		t.Fatalf("读取家目录文件 = %+v, %v", f, err)
	}
	dir, err := e.ListWorkspaceDir(th.ID, notesDir, false, 0)
	if err != nil || dir.Path != notesDir || dir.Parent != home || len(dir.Entries) != 1 || dir.Entries[0].Path != note {
		t.Fatalf("列家目录目录 = %+v, %v", dir, err)
	}

	// 批量判定把 denied 一并回给前端（chip 据此退化），缺失回 missing。
	batch, err := e.StatWorkspacePaths(th.ID, []string{note, "/etc/hosts", filepath.Join(home, "nope.md")})
	if err != nil || len(batch.Items) != 3 {
		t.Fatalf("批量判定 = %+v, %v", batch, err)
	}
	wantKinds := []string{"file", "denied", "missing"}
	for i, want := range wantKinds {
		if batch.Items[i].Kind != want {
			t.Fatalf("批量判定第 %d 项 kind = %s，期望 %s", i, batch.Items[i].Kind, want)
		}
	}

	// 文件原字节端点同一边界：家目录文件可解析，系统路径被拒。
	full, err := e.ResolveWorkspaceFile(th.ID, note)
	if err != nil || full == "" {
		t.Fatalf("解析家目录文件失败：%q, %v", full, err)
	}
	if _, err := e.ResolveWorkspaceFile(th.ID, "/etc/hosts"); err == nil {
		t.Fatal("系统路径不应可解析")
	}

	// 未绑定工作区的 Thread 也能打开家目录绝对路径（绝对路径不依赖 Thread 工作区）。
	loose := e.CreateThread(context.Background(), "未绑定", []domain.Workspace{})
	if got, err := e.StatWorkspacePath(loose.ID, note); err != nil || got.Kind != "file" {
		t.Fatalf("未绑定工作区 Thread 的绝对路径判定 = %+v, %v", got, err)
	}
}
