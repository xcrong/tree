package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func TestLogTailLines(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ta.log")
	write := func(s string) *os.File {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	cases := []struct {
		name string
		body string
		n    int
		want []string
	}{
		{"last2", "l1\nl2\nl3\n", 2, []string{"l2", "l3"}},
		{"all", "a\nb\n", 10, []string{"a", "b"}},
		{"noTrailingNL", "a\nb", 1, []string{"b"}},
		{"empty", "", 5, nil},
		{"zero", "a\nb\n", 0, nil},
		{"blankOnly", "\n\n", 3, nil},
	}
	for _, c := range cases {
		got, err := tailLines(write(c.body), c.n)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
	// 大文件跨块反向扫描（>64KB 一块）
	var big strings.Builder
	for i := 0; i < 10000; i++ {
		big.WriteString("line-payload-0000\n")
	}
	got, err := tailLines(write(big.String()), 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[2] != "line-payload-0000" || got[0] != got[1] {
		t.Errorf("big 文件末尾取行不对: %q", got)
	}
	// 超长单行（大于一块、无换行）
	long := strings.Repeat("x", 200000)
	got, err = tailLines(write(long), 2)
	if err != nil || len(got) != 1 || len(got[0]) != 200000 {
		t.Errorf("超长单行取行不对: len=%d err=%v", len(got), err)
	}
}

func waitContains(t *testing.T, b *syncBuf, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(b.String(), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待输出 %q 超时，当前输出：%q", want, b.String())
}

func TestLogFollowAppendRotateTruncate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ta.log")
	if err := os.WriteFile(path, []byte("old-1\nold-2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut := &syncBuf{}, &syncBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- followLog(ctx, path, 1, out, errOut, 5*time.Millisecond)
	}()

	waitContains(t, out, "old-2\n")
	if strings.Contains(out.String(), "old-1") {
		t.Errorf("-n 1 不该输出更早的行: %q", out.String())
	}
	appendFile := func(name, s string) {
		f, err := os.OpenFile(filepath.Join(filepath.Dir(path), name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	appendFile("ta.log", "new-1\n")
	waitContains(t, out, "new-1\n")

	// 轮转：旧文件最后再写一行后立刻改名，新建新文件
	appendFile("ta.log", "late-old\n")
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("fresh-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitContains(t, out, "late-old\n")
	waitContains(t, out, "fresh-1\n")
	appendFile("ta.log", "fresh-2\n")
	waitContains(t, out, "fresh-2\n")

	// 外部截断：回到头重读
	if err := os.WriteFile(path, []byte("trunc-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitContains(t, out, "trunc-1\n")
	appendFile("ta.log", "trunc-2\n")
	waitContains(t, out, "trunc-2\n")

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("cancel 后 followLog 应返回 nil: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel 后 followLog 没退出")
	}
}

func TestLogFollowWaitsForCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ta.log")
	out, errOut := &syncBuf{}, &syncBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- followLog(ctx, path, 2, out, errOut, 5*time.Millisecond)
	}()

	waitContains(t, errOut, "等待后台日志出现")
	if err := os.WriteFile(path, []byte("a\nb\nc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitContains(t, out, "b\nc\n")
	if strings.Contains(out.String(), "a\n") {
		t.Errorf("-n 2 不该打印 a: %q", out.String())
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("d\n")
	_ = f.Close()
	waitContains(t, out, "d\n")
	cancel()
	<-done
}

func TestLogNonFollow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ta.log")
	out, errOut := &syncBuf{}, &syncBuf{}
	if err := runLog(path, 50, false, out, errOut); err == nil || !strings.Contains(err.Error(), "还没有后台日志") {
		t.Fatalf("缺文件应报「还没有后台日志」: %v", err)
	}
	if err := os.WriteFile(path, []byte("l1\nl2\nl3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runLog(path, 2, false, out, errOut); err != nil {
		t.Fatal(err)
	}
	if out.String() != "l2\nl3\n" {
		t.Fatalf("输出不对: %q", out.String())
	}
}
