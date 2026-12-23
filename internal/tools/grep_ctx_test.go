package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// 空行（匹配到空行时 lines 解码后为 ""）不应 panic：cutByte 不能保持 -1 后被切片。
func TestTruncateLineGrepEmptyLine(t *testing.T) {
	got, truncated := truncateLineGrep("")
	if got != "" || truncated {
		t.Fatalf("空行应原样返回: %q %v", got, truncated)
	}
}

// 走完整 grep 链路匹配空行，锁定线上 panic 的复现路径。
func TestGrepMatchEmptyLineDoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("foo\n\nbar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	th := &domain.Thread{ID: "th_empty", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}}}
	r, err := Execute(context.Background(), th, "grep", `{"pattern":"^$"}`)
	if err != nil || r.IsErr {
		t.Fatalf("匹配空行不应报错: %v %q", err, r.Output)
	}
	if !strings.Contains(r.Output, "a.txt:2: ") {
		t.Fatalf("应输出空行匹配: %q", r.Output)
	}
}

// ctx 已取消时 grep 立即以 abort 错误返回（对齐 pi：取消即 reject Operation aborted），
// 不等 rg 起停，也不返回半截结果。
func TestGrepAbortsOnCanceledContext(t *testing.T) {
	th := &domain.Thread{ID: "th_cancel", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: t.TempDir()}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := Execute(ctx, th, "grep", `{"pattern":"needle"}`)
	if err == nil || !r.IsErr {
		t.Fatalf("已取消应报错: %v %q", err, r.Output)
	}
	if !strings.Contains(err.Error(), "Operation aborted") {
		t.Fatalf("取消错误应为 Operation aborted: %v", err)
	}
}
