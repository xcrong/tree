package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// 默认即允许按需下载：未设 TREE_TOOLS_AUTO_DOWNLOAD 时，缺工具应自动下载官方 release 并缓存。
func TestManagedToolsAutoDownloadByDefault(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	a := makeFakeAssets(t)
	srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes, a.rgName: a.rgBytes}, 0)
	toolsDir := t.TempDir()
	setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
	t.Setenv(managedAutoDownloadEnv, "") // 默认（未设置开关）
	th := makeToolWorkspace(t)

	for _, tool := range []string{"find", "grep"} {
		if _, err := Execute(context.Background(), th, tool, `{"pattern":"foo"}`); err != nil {
			t.Fatalf("%s 默认应按需下载并成功: %v", tool, err)
		}
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("fd/rg 各下载一次，实际 %d", got)
	}
	for _, spec := range []managedToolSpec{managedToolSpecs["fd"], managedToolSpecs["rg"]} {
		if _, err := os.Stat(filepath.Join(toolsDir, managedBinaryNameForOS(spec, runtime.GOOS))); err != nil {
			t.Fatalf("%s 应缓存到工具目录: %v", spec.cmd, err)
		}
	}
}

// 显式关闭：TREE_TOOLS_AUTO_DOWNLOAD=0 与 TREE_OFFLINE=1 都不得发起下载，错误消息给出手动安装途径；
// TREE_OFFLINE 优先于显式开关。
func TestManagedToolsAutoDownloadCanBeDisabled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	a := makeFakeAssets(t)
	srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes, a.rgName: a.rgBytes}, 0)
	toolsDir := t.TempDir()
	setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
	th := makeToolWorkspace(t)

	t.Setenv(managedAutoDownloadEnv, "0")
	for _, tool := range []string{"find", "grep"} {
		_, err := Execute(context.Background(), th, tool, `{"pattern":"foo"}`)
		if err == nil {
			t.Fatalf("%s 显式关闭时不应自动下载并成功", tool)
		}
		if !strings.Contains(err.Error(), managedAutoDownloadEnv) || !strings.Contains(err.Error(), "install") {
			t.Fatalf("%s 错误消息应说明手动安装与开关: %v", tool, err)
		}
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("关闭时不得发起下载请求，实际 %d", got)
	}
	if _, err := os.Stat(filepath.Join(toolsDir, managedBinaryNameForOS(managedToolSpecs["fd"], runtime.GOOS))); !os.IsNotExist(err) {
		t.Fatalf("关闭时不得在工具目录落盘二进制: %v", err)
	}

	t.Setenv(managedAutoDownloadEnv, "1")
	t.Setenv("TREE_OFFLINE", "1")
	_, err := Execute(context.Background(), th, "find", `{"pattern":"foo"}`)
	if err == nil || !strings.Contains(err.Error(), "TREE_OFFLINE") {
		t.Fatalf("TREE_OFFLINE 应优先阻断下载: %v", err)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("TREE_OFFLINE 开启时不得下载，实际 %d", got)
	}
}

// 非可执行缓存应记录为可恢复原因，继续回退系统 PATH / 默认下载，
// 而不是立即 toolUnavailable。
func TestManagedToolsNonExecutableCacheFallsBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	a := makeFakeAssets(t)
	srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes, a.rgName: a.rgBytes}, 0)
	toolsDir := t.TempDir()
	pathDir := t.TempDir()
	setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
	t.Setenv(managedAutoDownloadEnv, "0") // 先禁下载，验证缓存坏了也照样回退 PATH
	t.Setenv("PATH", pathDir)
	if err := os.WriteFile(filepath.Join(pathDir, "fdfind"), []byte(fakeFDScript), 0o755); err != nil {
		t.Fatal(err)
	}

	th := makeToolWorkspace(t)
	// 非普通文件缓存同样只记录原因，继续回退 PATH。
	if err := os.Mkdir(filepath.Join(toolsDir, "fd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r, err := Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`); err != nil || r.IsErr || !strings.Contains(r.Output, "hello.txt") {
		t.Fatalf("非普通文件缓存应回退 PATH: err=%v IsErr=%v Output=%q", err, r.IsErr, r.Output)
	}
	if err := os.Remove(filepath.Join(toolsDir, "fd")); err != nil {
		t.Fatal(err)
	}

	cached := filepath.Join(toolsDir, "fd")
	if err := os.WriteFile(cached, []byte("NOT-EXECUTABLE"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newToolManager()
	_, reason, err := m.checkOwnCandidate(context.Background(), managedToolSpecs["fd"], cached)
	if err != nil || !strings.HasPrefix(reason, cacheReasonNotExecutable) {
		t.Fatalf("非可执行缓存应返回可恢复 reason 而非致命错误: reason=%q err=%v", reason, err)
	}

	r, err := Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`)
	if err != nil || r.IsErr || !strings.Contains(r.Output, "hello.txt") {
		t.Fatalf("非可执行缓存应回退 PATH: err=%v IsErr=%v Output=%q", err, r.IsErr, r.Output)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("命中 PATH 不应下载: %d", got)
	}

	// 默认（未设开关）允许多下载后，非可执行缓存也不得阻断后续下载回退。
	if err := os.Remove(filepath.Join(pathDir, "fdfind")); err != nil {
		t.Fatal(err)
	}
	t.Setenv(managedAutoDownloadEnv, "")
	r, err = Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`)
	if err != nil || r.IsErr || !strings.Contains(r.Output, "hello.txt") {
		t.Fatalf("默认下载应覆盖不可用的非可执行缓存: err=%v IsErr=%v Output=%q", err, r.IsErr, r.Output)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("应下载一次，实际 %d", got)
	}
	fi, err := os.Stat(cached)
	if err != nil || fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("下载安装后的 fd 应可执行: fi=%v err=%v", fi, err)
	}
}
