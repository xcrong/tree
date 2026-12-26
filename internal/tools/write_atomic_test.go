package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

func atomicTestThread(t *testing.T) (*domain.Thread, string) {
	t.Helper()
	dir := t.TempDir()
	return &domain.Thread{
		ID: "th_atomic", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}},
	}, dir
}

// write/edit 改原子写（tmp+rename）后必须保住 os.WriteFile 的可见语义：
// 已有文件权限位不变（0755 脚本不能变 0644/0600）、新文件 0644。
func TestWriteEditKeepsPermBits(t *testing.T) {
	ctx := context.Background()
	th, dir := atomicTestThread(t)

	script := filepath.Join(dir, "run.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Execute(ctx, th, "edit", `{"path":"run.sh","edits":[{"oldText":"echo old","newText":"echo new"}]}`); err != nil {
		t.Fatalf("edit 应成功: %v", err)
	}
	if data, _ := os.ReadFile(script); !strings.Contains(string(data), "echo new") {
		t.Fatalf("edit 未落盘: %q", data)
	}
	if fi, err := os.Stat(script); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("edit 后应保留 0755，实际 %v (%v)", fi.Mode().Perm(), err)
	}

	// write 覆写既有可执行文件同样保留原权限位。
	if _, err := Execute(ctx, th, "write", `{"path":"run.sh","content":"#!/bin/sh\necho w\n"}`); err != nil {
		t.Fatalf("write 应成功: %v", err)
	}
	if fi, err := os.Stat(script); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("write 后应保留 0755，实际 %v (%v)", fi.Mode().Perm(), err)
	}

	// 新建文件用默认 0644（rename 前 tmp 是 0600，漏 Chmod 必挂）。
	if _, err := Execute(ctx, th, "write", `{"path":"fresh.txt","content":"x"}`); err != nil {
		t.Fatalf("write 新文件应成功: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "fresh.txt")); err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("新文件权限应为 0644，实际 %v (%v)", fi.Mode().Perm(), err)
	}
}

// symlink 路径作为 p：写穿到目标真文件，链接本身还是链接（裸 rename 会换成普通文件）。
func TestWriteEditWritesThroughSymlink(t *testing.T) {
	ctx := context.Background()
	th, dir := atomicTestThread(t)

	real := filepath.Join(dir, "real.txt")
	link := filepath.Join(dir, "link.txt")
	if err := os.WriteFile(real, []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("当前环境不支持 symlink: %v", err)
	}

	if _, err := Execute(ctx, th, "edit", `{"path":"link.txt","edits":[{"oldText":"two","newText":"TWO"}]}`); err != nil {
		t.Fatalf("edit symlink 应成功: %v", err)
	}
	if li, err := os.Lstat(link); err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("edit 后链接必须保留为 symlink，实际 %v (%v)", li.Mode(), err)
	}
	if data, _ := os.ReadFile(real); string(data) != "one\nTWO\n" {
		t.Fatalf("edit 应更新链接目标: %q", data)
	}

	if _, err := Execute(ctx, th, "write", `{"path":"link.txt","content":"direct\n"}`); err != nil {
		t.Fatalf("write symlink 应成功: %v", err)
	}
	if li, err := os.Lstat(link); err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("write 后链接必须保留为 symlink，实际 %v (%v)", li.Mode(), err)
	}
	if data, _ := os.ReadFile(real); string(data) != "direct\n" {
		t.Fatalf("write 应更新链接目标: %q", data)
	}
}

// 原子写的可验证特征：内容经新文件 rename 换上，而不是原地截断重写。
// 旧实现 os.WriteFile 原地覆写，inode 不变 → 本用例修复前必挂。
func TestWriteEditSwapsFileAtomically(t *testing.T) {
	ctx := context.Background()
	th, dir := atomicTestThread(t)
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	before, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Execute(ctx, th, "edit", `{"path":"f.txt","edits":[{"oldText":"b","newText":"B"}]}`); err != nil {
		t.Fatalf("edit 应成功: %v", err)
	}
	afterEdit, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, afterEdit) {
		t.Fatalf("edit 应通过 rename 替换文件（inode 应变），仍是原地覆写")
	}

	if _, err := Execute(ctx, th, "write", `{"path":"f.txt","content":"c\n"}`); err != nil {
		t.Fatalf("write 应成功: %v", err)
	}
	afterWrite, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(afterEdit, afterWrite) {
		t.Fatalf("write 应通过 rename 替换文件（inode 应变），仍是原地覆写")
	}
	if data, _ := os.ReadFile(p); string(data) != "c\n" {
		t.Fatalf("write 落盘错误: %q", data)
	}
}

// 成功与失败都不许在工作区留下 .tmp-* 临时文件。
func TestWriteEditNoTmpLeftover(t *testing.T) {
	ctx := context.Background()
	th, dir := atomicTestThread(t)

	if _, err := Execute(ctx, th, "write", `{"path":"a.txt","content":"a\n"}`); err != nil {
		t.Fatalf("write 应成功: %v", err)
	}
	if _, err := Execute(ctx, th, "edit", `{"path":"a.txt","edits":[{"oldText":"a","newText":"A"}]}`); err != nil {
		t.Fatalf("edit 应成功: %v", err)
	}
	// 失败路径：edit 目标不存在（候选全部缺失）走错误分支，目录里也不许留 tmp。
	if _, err := Execute(ctx, th, "edit", `{"path":"nope.txt","edits":[{"oldText":"a","newText":"b"}]}`); err == nil {
		t.Fatalf("edit 不存在文件应报错")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("临时文件泄漏: %s", e.Name())
		}
	}
}
