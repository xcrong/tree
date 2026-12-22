package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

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
