package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// write 的 content 是必填：键缺席（参数被截断或键名写错时常见）不得静默当空串
// 把已有文件清空；显式 content:"" 仍合法（写空文件是调用方本意）。
func TestWriteRequiresContent(t *testing.T) {
	th := testThread(t, domain.KindWorker)
	target := filepath.Join(th.Workspaces[0].Path, "a.txt")
	r, err := Execute(context.Background(), th, "write", `{"path":"a.txt"}`)
	if err == nil {
		t.Fatalf("缺 content 应报错，实际成功: %+v", r)
	}
	if data, _ := os.ReadFile(target); string(data) != "hello" {
		t.Fatalf("缺 content 报错后原文件应保持不变，实际 %q", data)
	}
	if _, err := Execute(context.Background(), th, "write", `{"path":"a.txt","content":""}`); err != nil {
		t.Fatalf("显式空 content 应允许: %v", err)
	}
	if data, _ := os.ReadFile(target); len(data) != 0 {
		t.Fatalf("显式空 content 应清空文件，实际 %q", data)
	}
}
