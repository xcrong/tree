package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// TestGetLineEndingAtAfterLastLF 锁定 getLineEndingAt 在 offset 后无 LF、但 offset 前有 LF 时的
// 绝对/相对下标混用：原实现把 LastIndexByte 的绝对下标再与 offset 相加，触发越界或行尾误判。
func TestGetLineEndingAtAfterLastLF(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		offset  int
		want    string
	}{
		{"最后一行无换行且前一行 CRLF", "aaaaaa\r\nb", 8, "\r\n"},
		{"offset 等于长度且前一行 CRLF", "aaaaaa\r\nb", 9, "\r\n"},
		{"最后一行无换行且前一行 LF", "aaaaaa\nb", 7, "\n"},
		{"offset 后 CRLF 仍按相对下标", "aaaaaa\r\nb\nc", 0, "\r\n"},
		{"全文无 LF 仅 CR", "aaaaaa\rb", 7, "\r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := getLineEndingAt(tc.content, tc.offset); got != tc.want {
				t.Fatalf("getLineEndingAt(%q, %d) = %q, want %q", tc.content, tc.offset, got, tc.want)
			}
		})
	}
}

// TestEditCRLFTrailingLineNoPanic 锁定 runEdit→applyReplacementsToOriginal 触发链：
// content="aaaaaa\r\nb"、oldText="b" 原实现越界 panic。
func TestEditCRLFTrailingLineNoPanic(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("aaaaaa\r\nb"), 0o644); err != nil {
		t.Fatal(err)
	}
	th := &domain.Thread{
		ID: "th_1", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}},
	}
	if _, err := Execute(ctx, th, "edit", `{"path":"f.txt","edits":[{"oldText":"b","newText":"c"}]}`); err != nil {
		t.Fatalf("CRLF 文件末行替换不应报错: %v", err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "aaaaaa\r\nc"; got != want {
		t.Fatalf("落盘内容 = %q, want %q", got, want)
	}
}

// TestEditExactMatchNotRejectedByFuzzyCount 锁定精确唯一匹配被归一化伪命中误杀：
// oldText="a " 在原文只出现一次，但归一化去掉行尾空格后 "a" 出现两次，countOccurrences 误报重复。
func TestEditExactMatchNotRejectedByFuzzyCount(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("a\nfoo\na \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	th := &domain.Thread{
		ID: "th_1", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}},
	}
	if _, err := Execute(ctx, th, "edit", `{"path":"f.txt","edits":[{"oldText":"a ","newText":"X"}]}`); err != nil {
		t.Fatalf("精确唯一匹配不应被模糊计数误杀: %v", err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "a\nfoo\nX\n"; got != want {
		t.Fatalf("落盘内容 = %q, want %q", got, want)
	}
}
