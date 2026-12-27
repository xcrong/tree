package logging

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRotateWriterReopenFailureNoPanic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tree-test.log")
	if err := os.WriteFile(path, []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := newRotateWriter(path, 64, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("轮转失败后 Write panic: %v", r)
		}
		if w.file != nil {
			_ = w.file.Close()
		}
	}()

	// 移走当前文件并把目录设为只读：Close 可成功，但两次 OpenFile(O_CREATE) 都必然失败。
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)

	w.rotateLocked()
	if w.file == nil {
		t.Fatal("轮转失败后 w.file 为 nil，后续 Write 返回 invalid argument，日志通道死亡")
	}
	if _, err := w.Write([]byte("after")); err == nil {
		t.Fatal("轮转失败后 Write 应返回错误，不能静默成功")
	}
}

// TestRotateWriterRenameFailureKeepsHandle 锁定归档失败后句柄不能是已关闭的旧句柄、也不能截断原文件。
func TestRotateWriterRenameFailureKeepsHandle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tree-test.log")
	if err := os.WriteFile(path, []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := newRotateWriter(path, 64, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if w.file != nil {
			_ = w.file.Close()
		}
		_ = os.Chmod(dir, 0o700)
	}()

	// 目录只读使 Rename 失败，但当前文件可写：应追加重开并保住已有内容。
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	w.rotateLocked()
	if w.file == nil {
		t.Fatal("归档失败后 w.file 为 nil")
	}
	if _, err := w.Write([]byte("-next")); err != nil {
		t.Fatalf("归档失败后继续写失败: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "seed-next" {
		t.Fatalf("原文件内容应保留并追加，got %q", got)
	}
}

func TestIsLogNameAndPruneOldLogs(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"tree-20260101-120000.log", true},
		{"tree-20260101-120000.log.1", true},
		{"tree-20260101-120000.log.12", true},
		{"tree-notes.txt", false},
		{"tree-20260101-120000.log.bak", false},
		{"tree-20260101-120000.log.1.tmp", false},
		{".log", false},
		{".log.1", false},
	} {
		if got := isLogName(tc.name); got != tc.want {
			t.Errorf("isLogName(%q)=%v, want %v", tc.name, got, tc.want)
		}
	}

	dir := t.TempDir()
	old := time.Now().Add(-8 * 24 * time.Hour)
	keep := []string{"tree-note.txt", "tree-notes.log.bak", "tree-link", "current.log"}
	drop := []string{"tree-old.log", "tree-old.log.1"}
	for _, name := range append(append([]string{}, keep...), drop...) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "tree-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("tree-note.txt", filepath.Join(dir, "tree-link")); err != nil {
		t.Fatal(err)
	}
	pruneOldLogs(dir, 7*24*time.Hour)
	for _, name := range keep {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Errorf("不应删除 %s: %v", name, err)
		}
	}
	for _, name := range drop {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("应删除过期日志 %s, err=%v", name, err)
		}
	}
}

func TestSetupReportsErrorToStderr(t *testing.T) {
	oldPath, oldRot := logPath, rotFile
	defer func() {
		setupOnce = sync.Once{}
		logPath, rotFile = oldPath, oldRot
	}()
	setupOnce = sync.Once{}
	logPath, rotFile = "", nil

	// HOME 指向普通文件 → 日志目录 MkdirAll 必失败（ENOTDIR）。
	homeFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(homeFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", homeFile)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldStderr := os.Stderr
	os.Stderr = w
	defer func() {
		os.Stderr = oldStderr
	}()

	if got := Setup(); got != "" {
		t.Fatalf("Setup 失败应返回空路径, got %q", got)
	}
	_ = w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	if !strings.Contains(string(out), "创建日志目录") {
		t.Fatalf("Setup 失败应向 stderr 输出原因, got %q", out)
	}
}

func TestEventForRejectionOp(t *testing.T) {
	for _, tc := range []struct {
		msg  string
		want string
	}{
		{"steer 拒绝：Thread已归档", "steer_rejected_archived"},
		{"steer 拒绝：SubThread已归档", "steer_rejected_sub_archived"},
		{"steer 拒绝：未知斜杠命令", "steer_rejected_unknown_slash"},
		{"steer 拒绝：未绑定工作区", "steer_rejected_no_workspace"},
		{"steer 拒绝：块非法", "steer_rejected_bad_block"},
		{"steer 拒绝：SubThread串行中", "steer_rejected_sub_busy"},
		{"steer 拒绝：Thread串行中", "steer_rejected_busy"},
		{"prompt 拒绝：已归档", "prompt_rejected_archived"},
		{"prompt 拒绝：SubThread已归档", "prompt_rejected_sub_archived"},
	} {
		if got := EventFor(tc.msg); got != tc.want {
			t.Errorf("EventFor(%q)=%q, want %q", tc.msg, got, tc.want)
		}
	}
}

// TestNewRotatingWriter 锁 ta.log 复用入口：0600 权限、按大小轮转保留代数。
func TestNewRotatingWriter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ta.log")
	w, err := NewRotatingWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("日志权限应为 0600: %v %v", fi, err)
	}
	if _, err := w.Write([]byte("line1\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// 小上限重开验证轮转（复用既有内容并触发 .1 归档）。
	rw, err := newRotateWriter(path, 8, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	if _, err := rw.Write([]byte("line2\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("超限应生成 .1 归档: %v", err)
	}
}
