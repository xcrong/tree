package updater

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestProbeTargetBinary 锁交接前无副作用自检：版本命令正常输出才放行，
// 二进制损坏/不可执行时报错（由 doRestart 保活旧进程并留痕）。
func TestProbeTargetBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("用 sh 脚本模拟目标二进制，仅测 Unix")
	}
	dir := t.TempDir()
	okExe := filepath.Join(dir, "ok")
	if err := os.WriteFile(okExe, []byte("#!/bin/sh\necho v1.2.3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := probeTargetBinary(okExe); err != nil {
		t.Fatalf("正常 --version 应通过自检: %v", err)
	}
	badExe := filepath.Join(dir, "bad")
	if err := os.WriteFile(badExe, []byte("#!/bin/sh\necho broken >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := probeTargetBinary(badExe)
	if err == nil || !strings.Contains(err.Error(), "自检失败") {
		t.Fatalf("退出非 0 应报自检失败，实际 %v", err)
	}
}
