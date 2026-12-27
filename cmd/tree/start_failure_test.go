package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStartFailureWriteReadClear 锁 start.json 的 0600 原子写、成功清理与信任边界：
// 形状不对一律当作「无失败记录」，不能让损坏的状态文件变成 status 命令的错误。
func TestStartFailureWriteReadClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "start.json")

	writeStartFailureAt(path, "配置解析失败: 第 3 行非法")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("start.json 权限应为 0600，实际 %o", fi.Mode().Perm())
	}
	f, ok := readStartFailureAt(path)
	if !ok || f.V != 1 || !strings.Contains(f.Reason, "配置解析失败") || f.At == "" {
		t.Fatalf("读回失败原因不对: ok=%v %+v", ok, f)
	}
	// 覆写仍保持 0600 且原因更新。
	writeStartFailureAt(path, "第二次失败")
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("覆写后权限不对: %v %v", fi, err)
	}
	if f, ok := readStartFailureAt(path); !ok || f.Reason != "第二次失败" {
		t.Fatalf("覆写未生效: ok=%v %+v", ok, f)
	}
	clearStartFailureAt(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("启动成功后应删除 start.json，err=%v", err)
	}
}

func TestStartFailureTrustBoundary(t *testing.T) {
	dir := t.TempDir()
	bad := []string{
		"not json",
		`{}`,
		`{"v":2,"at":"2026-01-01T00:00:00Z","reason":"x"}`,
		`{"v":1,"at":"yesterday","reason":"x"}`,
		`{"v":1,"at":"2026-01-01T00:00:00Z","reason":""}`,
		`{"v":1,"at":"2026-01-01T00:00:00Z","reason":123}`,
		`{"v":1,"at":"2026-01-01T00:00:00Z"}`,
		`[]`,
		`{"v":1,"at":"2026-01-01T00:00:00Z","reason":"` + strings.Repeat("x", startFailureMaxReason*5) + `"}`,
	}
	for i, text := range bad {
		path := filepath.Join(dir, "bad.json")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := readStartFailureAt(path); ok {
			t.Errorf("坏形状 #%d 应忽略，实际被当成失败记录: %s", i, text)
		}
	}
}
