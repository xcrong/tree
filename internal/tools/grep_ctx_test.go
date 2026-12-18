package tools

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// ctx 取消后 grep 必须立刻停走，已扫部分原样返回并带中断尾注，
// 不能继续 WalkDir 到底（大目录 grep 无法被打断）。
func TestGrepStopsOnCanceledContext(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 50; i++ {
		p := filepath.Join(dir, fmt.Sprintf("f%02d.txt", i))
		if err := os.WriteFile(p, []byte("needle here\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	th := &domain.Thread{ID: "th_cancel", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := Execute(ctx, th, "grep", `{"pattern":"needle"}`)
	if err != nil {
		t.Fatalf("取消应返回已有结果而非报错: %v", err)
	}
	if strings.Contains(r.Output, ":needle") {
		t.Fatalf("已取消不应继续扫描出命中: %q", r.Output[:min(len(r.Output), 120)])
	}
	if !strings.Contains(r.Output, "Interrupted") {
		t.Fatalf("应带中断尾注，实际 %q", r.Output)
	}
}

// readLineCapped：单行读入有字节上限，超限只留前缀并置 over（余下分片读掉不驻留），
// 防无换行的巨大文本文件整行进内存。
func TestReadLineCapped(t *testing.T) {
	br := bufio.NewReaderSize(strings.NewReader("abcdefghij\nnext\n"), 4)
	line, over, err := readLineCapped(br, 8)
	if err != nil {
		t.Fatalf("读行失败: %v", err)
	}
	if !over || line != "abcdefgh" {
		t.Fatalf("超限行应截到上限并标 over: over=%v line=%q", over, line)
	}
	line, over, err = readLineCapped(br, 8)
	if err != nil || over || line != "next\n" {
		t.Fatalf("后续正常行不应受影响: over=%v line=%q err=%v", over, line, err)
	}
}
