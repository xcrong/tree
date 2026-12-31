package tools

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
)

const (
	fakeFDScript = "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo fd 10.5.2; exit 0; fi\nfor a in \"$@\"; do last=\"$a\"; done\nprintf '%s\\n' \"$last/hello.txt\"\n"
	fakeRGScript = "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo ripgrep 16.0.0; exit 0; fi\nprintf '{\"type\":\"match\",\"data\":{\"path\":{\"text\":\"hello.txt\"},\"lines\":{\"text\":\"hello foo\\\\n\"},\"line_number\":1}}\\n'\n"
)

type fakeAssets struct {
	fdName, rgName   string
	fdBytes, rgBytes []byte
	fdSum, rgSum     string
}

func managedTargetForTest(t *testing.T) string {
	t.Helper()
	target, err := releaseTarget(runtime.GOOS, runtime.GOARCH)
	if err != nil || target == "" {
		t.Skipf("unsupported platform %s/%s for fake release", runtime.GOOS, runtime.GOARCH)
	}
	return target
}

// fakeToolArchive 把脚本打成与官方 release 布局一致的 tar.gz（<asset>/<name>），
// 返回归档内容与 SHA256，供本地模拟下载源使用。
func fakeToolArchive(t *testing.T, asset, name, script string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte(script)
	hdr := &tar.Header{Name: strings.TrimSuffix(asset, ".tar.gz") + "/" + name, Mode: 0o755, Size: int64(len(body))}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func makeFakeAssets(t *testing.T) fakeAssets {
	t.Helper()
	target := managedTargetForTest(t)
	fdName := "fd-v10.5.2-" + target
	rgName := "ripgrep-16.0.0-" + target
	fdBytes, fdSum := fakeToolArchive(t, fdName, managedBinaryNameForOS(managedToolSpecs["fd"], runtime.GOOS), fakeFDScript)
	rgBytes, rgSum := fakeToolArchive(t, rgName, managedBinaryNameForOS(managedToolSpecs["rg"], runtime.GOOS), fakeRGScript)
	return fakeAssets{fdName, rgName, fdBytes, rgBytes, fdSum, rgSum}
}

// startFakeReleaseServer 模拟官方 release 下载路径，仅返回给定资产，并记录请求次数；
// delay 用于制造下载与锁竞争窗口。
func startFakeReleaseServer(t *testing.T, assets map[string][]byte, delay time.Duration) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	hits := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		asset := filepath.Base(r.URL.Path)
		body, ok := assets[asset]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, hits
}

func setupIsolatedToolEnv(t *testing.T, srvURL, toolsDir string, assets fakeAssets) {
	t.Helper()
	emptyPath := t.TempDir()
	t.Setenv("PATH", emptyPath)
	t.Setenv("TREE_TOOLS_DIR", toolsDir)
	t.Setenv("TREE_TOOLS_BASE_URL", srvURL)
	t.Setenv("TREE_TOOLS_SHA256", assets.fdName+"="+assets.fdSum+","+assets.rgName+"="+assets.rgSum)
	t.Setenv("TREE_OFFLINE", "")
	t.Setenv(managedAutoDownloadEnv, "1")
}

func makeToolWorkspace(t *testing.T) *domain.Thread {
	t.Helper()
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "hello.txt"), []byte("hello foo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &domain.Thread{ID: "th_managed", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: ws}}}
}

func assertNoTempLeftovers(t *testing.T, toolsDir string) {
	t.Helper()
	entries, err := os.ReadDir(toolsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") && !strings.HasSuffix(name, ".lock") {
			t.Fatalf("临时文件未清理: %s", name)
		}
	}
}

// 最小复现：系统 PATH 无 fd/rg 时，find/grep 应通过本地模拟下载源获取并缓存，
// 而不是直接报缺依赖。
func TestManagedToolsAutoFetchWhenMissingFromPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	a := makeFakeAssets(t)
	srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes, a.rgName: a.rgBytes}, 0)
	toolsDir := t.TempDir()
	setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
	th := makeToolWorkspace(t)
	ctx := context.Background()

	r, err := Execute(ctx, th, "find", `{"pattern":"*.txt"}`)
	if err != nil || r.IsErr {
		t.Fatalf("无系统 fd 时应自动获取并 find 成功: err=%v IsErr=%v Output=%q", err, r.IsErr, r.Output)
	}
	if !strings.Contains(r.Output, "hello.txt") {
		t.Fatalf("find 输出应含 hello.txt: %q", r.Output)
	}
	if _, err := os.Stat(filepath.Join(toolsDir, managedBinaryNameForOS(managedToolSpecs["fd"], runtime.GOOS))); err != nil {
		t.Fatalf("fd 应缓存到工具目录: %v", err)
	}

	r, err = Execute(ctx, th, "grep", `{"pattern":"foo"}`)
	if err != nil || r.IsErr {
		t.Fatalf("无系统 rg 时应自动获取并 grep 成功: err=%v IsErr=%v Output=%q", err, r.IsErr, r.Output)
	}
	if !strings.Contains(r.Output, "hello.txt:1: hello foo") {
		t.Fatalf("grep 输出应含命中行: %q", r.Output)
	}
	if _, err := os.Stat(filepath.Join(toolsDir, managedBinaryNameForOS(managedToolSpecs["rg"], runtime.GOOS))); err != nil {
		t.Fatalf("rg 应缓存到工具目录: %v", err)
	}

	before := hits.Load()
	if before != 2 {
		t.Fatalf("两种工具各下载一次，实际请求数 %d", before)
	}
	if _, err := Execute(ctx, th, "find", `{"pattern":"*.txt"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := Execute(ctx, th, "grep", `{"pattern":"foo"}`); err != nil {
		t.Fatal(err)
	}
	if got := hits.Load(); got != before {
		t.Fatalf("缓存命中不应再发起下载，请求数 %d -> %d", before, got)
	}
	assertNoTempLeftovers(t, toolsDir)
}

// 回归：自定义 Transport 必须走 net/http 标准 ProxyFromEnvironment，
// 否则 HTTP_PROXY/HTTPS_PROXY 环境下的首次自动下载会直连失败。
// ProxyFromEnvironment 在单进程内只解析一次环境变量，故用子进程验证真实环境行为。
func TestManagedToolsProxyFromEnvironment(t *testing.T) {
	if os.Getenv("TREE_TOOLS_PROXY_WORKER") == "1" {
		p, err := ensureToolBinary(context.Background(), "fd")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	a := makeFakeAssets(t)
	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if !r.URL.IsAbs() {
			http.Error(w, "expected proxy-style absolute URL", http.StatusBadRequest)
			return
		}
		if filepath.Base(r.URL.Path) != a.fdName {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(a.fdBytes)
	}))
	defer proxy.Close()

	toolsDir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestManagedToolsProxyFromEnvironment$")
	cmd.Env = append(os.Environ(),
		"TREE_TOOLS_PROXY_WORKER=1",
		"HTTP_PROXY="+proxy.URL,
		"http_proxy="+proxy.URL,
		"HTTPS_PROXY="+proxy.URL,
		"https_proxy="+proxy.URL,
		"NO_PROXY=", "no_proxy=", "REQUEST_METHOD=",
		"TREE_TOOLS_BASE_URL=http://managed-tools.invalid",
		"TREE_TOOLS_DIR="+toolsDir,
		"TREE_TOOLS_SHA256="+a.fdName+"="+a.fdSum,
		"TREE_OFFLINE=",
		managedAutoDownloadEnv+"=1",
		"PATH="+t.TempDir(),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("经 HTTP_PROXY 首次自动下载失败: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("应通过代理仅请求一次，实际 %d", got)
	}
	if _, err := os.Stat(filepath.Join(toolsDir, managedBinaryNameForOS(managedToolSpecs["fd"], runtime.GOOS))); err != nil {
		t.Fatalf("fd 应缓存到工具目录: %v", err)
	}
	assertNoTempLeftovers(t, toolsDir)
}

// 工具目录优先于 PATH；系统 PATH 支持 fd/fdfind 别名，且离线时不触发网络。
func TestManagedToolsPrecedence(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	a := makeFakeAssets(t)
	srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes, a.rgName: a.rgBytes}, 0)
	toolsDir := t.TempDir()
	pathDir := t.TempDir()
	setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
	t.Setenv("PATH", pathDir)
	t.Setenv("TREE_OFFLINE", "1") // 有本地工具或 PATH 工具时离线也不影响

	managedScript := "#!/bin/sh\nfor a in \"$@\"; do last=\"$a\"; done\nprintf '%s\\n' \"$last/MANAGED.txt\"\n"
	if err := os.WriteFile(filepath.Join(toolsDir, "fd"), []byte(managedScript), 0o755); err != nil {
		t.Fatal(err)
	}
	pathScript := "#!/bin/sh\necho PATH-WAS-USED >&2\nexit 9\n"
	for _, name := range []string{"fd", "fdfind", "rg"} {
		if err := os.WriteFile(filepath.Join(pathDir, name), []byte(pathScript), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	th := makeToolWorkspace(t)
	r, err := Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`)
	if err != nil || r.IsErr || !strings.Contains(r.Output, "MANAGED.txt") {
		t.Fatalf("自有工具目录应优先于 PATH: err=%v IsErr=%v Output=%q", err, r.IsErr, r.Output)
	}
	if hits.Load() != 0 {
		t.Fatalf("已有工具不应发起下载: hits=%d", hits.Load())
	}

	// 移除自有 fd 后走 PATH 的 fdfind。
	if err := os.Remove(filepath.Join(toolsDir, "fd")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(pathDir, "fd")); err != nil {
		t.Fatal(err)
	}
	r, err = Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`)
	if err == nil || !r.IsErr || !strings.Contains(err.Error(), "PATH-WAS-USED") {
		t.Fatalf("应回退到 PATH 的 fdfind: err=%v Output=%q", err, r.Output)
	}
	if hits.Load() != 0 {
		t.Fatalf("离线+PATH 有工具时不得发起下载: hits=%d", hits.Load())
	}
}

// 离线模式：无任何工具时禁止下载并给出可诊断提示；缓存存在时离线可正常使用。
func TestManagedToolsOffline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	a := makeFakeAssets(t)
	srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes, a.rgName: a.rgBytes}, 0)
	toolsDir := t.TempDir()
	setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
	t.Setenv("TREE_OFFLINE", "yes")
	th := makeToolWorkspace(t)

	for _, tool := range []string{"find", "grep"} {
		_, err := Execute(context.Background(), th, tool, `{"pattern":"foo"}`)
		if err == nil || !strings.Contains(err.Error(), "TREE_OFFLINE") {
			t.Fatalf("%s 离线应报 TREE_OFFLINE: %v", tool, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("离线模式不得有任何 HTTP 请求: hits=%d", hits.Load())
	}
	if err := os.WriteFile(filepath.Join(toolsDir, "fd"), []byte(fakeFDScript), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`)
	if err != nil || r.IsErr || !strings.Contains(r.Output, "hello.txt") {
		t.Fatalf("离线缓存工具应可用: err=%v Output=%q", err, r.Output)
	}
	if hits.Load() != 0 {
		t.Fatalf("离线缓存命中不得下载: hits=%d", hits.Load())
	}
}

// 下载失败、瞬时重试、校验和不匹配、环境变量非法等路径均须可诊断且不留半成品。
func TestManagedToolsDownloadFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	a := makeFakeAssets(t)
	th := makeToolWorkspace(t)

	t.Run("HTTP404", func(t *testing.T) {
		srv, hits := startFakeReleaseServer(t, map[string][]byte{}, 0)
		toolsDir := t.TempDir()
		setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
		_, err := Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`)
		if err == nil || !strings.Contains(err.Error(), "HTTP 404") || !strings.Contains(err.Error(), "sharkdp/fd") {
			t.Fatalf("应报 HTTP 404 与仓库地址: %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("404 不应重试，请求数 %d", hits.Load())
		}
		assertNoTempLeftovers(t, toolsDir)
		if _, err := os.Stat(filepath.Join(toolsDir, "fd")); !os.IsNotExist(err) {
			t.Fatalf("下载失败不得留下可执行文件: %v", err)
		}
	})

	t.Run("transient503Retry", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				http.Error(w, "busy", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write(a.fdBytes)
		}))
		defer srv.Close()
		toolsDir := t.TempDir()
		setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
		r, err := Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`)
		if err != nil || r.IsErr || !strings.Contains(r.Output, "hello.txt") {
			t.Fatalf("瞬时 503 应重试成功: err=%v Output=%q", err, r.Output)
		}
		if hits.Load() != 2 {
			t.Fatalf("应重试一次共 2 次请求: %d", hits.Load())
		}
	})

	t.Run("checksumMismatch", func(t *testing.T) {
		srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes}, 0)
		toolsDir := t.TempDir()
		setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
		wrong := "0000000000000000000000000000000000000000000000000000000000000000"
		t.Setenv("TREE_TOOLS_SHA256", a.fdName+"="+wrong)
		_, err := Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`)
		if err == nil || !strings.Contains(err.Error(), "checksum mismatch") || !strings.Contains(err.Error(), wrong) {
			t.Fatalf("校验和不匹配应拒绝安装并给出期望值: %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("校验失败不应重试下载: %d", hits.Load())
		}
		if _, err := os.Stat(filepath.Join(toolsDir, "fd")); !os.IsNotExist(err) {
			t.Fatalf("校验失败不得安装二进制: %v", err)
		}
		assertNoTempLeftovers(t, toolsDir)
	})

	t.Run("badEnv", func(t *testing.T) {
		srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes}, 0)
		toolsDir := t.TempDir()
		setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
		t.Setenv("TREE_TOOLS_SHA256", "not-a-pair")
		_, err := Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`)
		if err == nil || !strings.Contains(err.Error(), "TREE_TOOLS_SHA256") {
			t.Fatalf("应指出 TREE_TOOLS_SHA256 格式错误: %v", err)
		}
		if hits.Load() != 0 {
			t.Fatalf("环境非法时不应下载: %d", hits.Load())
		}
		t.Setenv("TREE_TOOLS_SHA256", a.fdName+"="+a.fdSum)
		t.Setenv("TREE_TOOLS_BASE_URL", "ftp://example.invalid")
		_, err = Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`)
		if err == nil || !strings.Contains(err.Error(), "TREE_TOOLS_BASE_URL") {
			t.Fatalf("应指出 TREE_TOOLS_BASE_URL 非法: %v", err)
		}
	})
}

// 取消上下文：事前取消、下载过程中取消、等锁过程中取消都应立即返回 abort 且清理临时文件。
func TestManagedToolsCancellation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	a := makeFakeAssets(t)
	th := makeToolWorkspace(t)

	t.Run("canceledBeforeCall", func(t *testing.T) {
		srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes}, 0)
		toolsDir := t.TempDir()
		setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := Execute(ctx, th, "find", `{"pattern":"*.txt"}`)
		if err == nil || !strings.Contains(err.Error(), "Operation aborted") {
			t.Fatalf("已取消应立即 abort: %v", err)
		}
		if hits.Load() != 0 {
			t.Fatalf("已取消不得发起下载: %d", hits.Load())
		}
	})

	t.Run("cancelDuringDownload", func(t *testing.T) {
		srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes}, 600*time.Millisecond)
		toolsDir := t.TempDir()
		setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()
		_, err := Execute(ctx, th, "find", `{"pattern":"*.txt"}`)
		if err == nil || !strings.Contains(err.Error(), "Operation aborted") {
			t.Fatalf("下载中取消应 abort: %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("应只发起一次下载: %d", hits.Load())
		}
		assertNoTempLeftovers(t, toolsDir)
	})

	t.Run("cancelWhileWaitingForLock", func(t *testing.T) {
		srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes}, 0)
		toolsDir := t.TempDir()
		setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
		if err := os.MkdirAll(toolsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		unlock, err := lockToolFile(context.Background(), filepath.Join(toolsDir, "."+a.fdName+".lock"), 10*time.Millisecond, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()
		_, err = Execute(ctx, th, "find", `{"pattern":"*.txt"}`)
		if err == nil || !strings.Contains(err.Error(), "Operation aborted") {
			t.Fatalf("等锁中取消应 abort: %v", err)
		}
		if hits.Load() != 0 {
			t.Fatalf("未拿到锁不得下载: %d", hits.Load())
		}
	})
}

// 并发调用与多进程竞争同一工具目录：只下载一次，所有调用者都拿到可用二进制。
func TestManagedToolsConcurrency(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	a := makeFakeAssets(t)
	srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes, a.rgName: a.rgBytes}, 180*time.Millisecond)
	toolsDir := t.TempDir()
	setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
	th := makeToolWorkspace(t)

	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, err := Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`)
			if err == nil && r.IsErr {
				err = fmt.Errorf("IsErr: %s", r.Output)
			}
			errs[i] = err
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("并发 find[%d] 失败: %v", i, err)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("并发调用应只下载一次: %d", got)
	}
	fi, err := os.Stat(filepath.Join(toolsDir, "fd"))
	if err != nil || fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("安装后的 fd 应可执行: %v %v", fi, err)
	}
	assertNoTempLeftovers(t, toolsDir)

	// 多进程竞争：子进程争抢全新的空目录；父进程先持锁，待所有子进程就绪后释放，
	// 强制它们同时抢锁、只发起一次真实下载并复用缓存。
	procToolsDir := t.TempDir()
	if err := os.MkdirAll(procToolsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockToolFile(context.Background(), filepath.Join(procToolsDir, "."+a.fdName+".lock"), 10*time.Millisecond, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	readyDir := t.TempDir()
	beforeProcs := hits.Load()
	const procs = 3
	var pw sync.WaitGroup
	procErrs := make([]error, procs)
	for i := 0; i < procs; i++ {
		pw.Add(1)
		go func(i int) {
			defer pw.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestManagedToolsSubprocessWorker$")
			cmd.Env = append(os.Environ(),
				"TREE_TOOLS_PROCESS_WORKER=1",
				"TREE_TOOLS_DIR="+procToolsDir,
				"TREE_TOOLS_PROCESS_READY="+filepath.Join(readyDir, fmt.Sprintf("ready-%d", i)),
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				procErrs[i] = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
			}
		}(i)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		entries, rerr := os.ReadDir(readyDir)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if len(entries) == procs {
			break
		}
		if time.Now().After(deadline) {
			unlock()
			t.Fatalf("等待子进程就绪超时: %d/%d", len(entries), procs)
		}
		time.Sleep(10 * time.Millisecond)
	}
	unlock()
	pw.Wait()
	for i, err := range procErrs {
		if err != nil {
			t.Fatalf("子进程 %d 失败: %v", i, err)
		}
	}
	if got := hits.Load(); got != beforeProcs+1 {
		t.Fatalf("冷缓存多进程竞争应只新增一次真实下载: %d -> %d", beforeProcs, got)
	}
	fi, err = os.Stat(filepath.Join(procToolsDir, "fd"))
	if err != nil || fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("子进程安装后的 fd 应可执行: %v %v", fi, err)
	}
	// 新目录已有缓存，再次获取只命中缓存、不触发下载。
	t.Setenv("TREE_TOOLS_DIR", procToolsDir)
	p, err := ensureToolBinary(context.Background(), "fd")
	if err != nil || p != filepath.Join(procToolsDir, "fd") {
		t.Fatalf("应复用新目录缓存: p=%q err=%v", p, err)
	}
	if got := hits.Load(); got != beforeProcs+1 {
		t.Fatalf("缓存命中不应再发起下载: %d", got)
	}
	assertNoTempLeftovers(t, procToolsDir)
}

func TestManagedToolsSubprocessWorker(t *testing.T) {
	if os.Getenv("TREE_TOOLS_PROCESS_WORKER") != "1" {
		return
	}
	if ready := os.Getenv("TREE_TOOLS_PROCESS_READY"); ready != "" {
		if err := os.WriteFile(ready, []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := ensureToolBinary(context.Background(), "fd")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(os.Getenv("TREE_TOOLS_DIR"), managedBinaryNameForOS(managedToolSpecs["fd"], runtime.GOOS))
	if p != want {
		t.Fatalf("子进程应使用独立工具目录 %q，实际 %q", want, p)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal(err)
	}
}

// 平台映射与固定校验和矩阵：任何受支持目标都缺一不可。
func TestManagedToolsReleaseTargetMapping(t *testing.T) {
	cases := []struct {
		goos, goarch, target string
		err                  bool
	}{
		{"darwin", "amd64", "x86_64-apple-darwin.tar.gz", false},
		{"darwin", "arm64", "aarch64-apple-darwin.tar.gz", false},
		{"linux", "amd64", "x86_64-unknown-linux-musl.tar.gz", false},
		{"linux", "arm64", "aarch64-unknown-linux-musl.tar.gz", false},
		{"windows", "amd64", "x86_64-pc-windows-msvc.zip", false},
		{"windows", "arm64", "aarch64-pc-windows-msvc.zip", false},
		{"linux", "386", "", false},
		{"freebsd", "amd64", "", false},
		{"android", "arm64", "", true},
	}
	for i := range cases {
		c := cases[i]
		got, err := releaseTarget(c.goos, c.goarch)
		if (err != nil) != c.err || got != c.target {
			t.Errorf("releaseTarget(%s,%s) = %q,%v; want %q,err=%v", c.goos, c.goarch, got, err, c.target, c.err)
		}
		if got == "" {
			continue
		}
		specTarget, terr := managedTarget(c.goos, c.goarch)
		if terr != nil || specTarget != got {
			t.Errorf("managedTarget(%s, %s) = %q,%v; want %q,err=nil", c.goos, c.goarch, specTarget, terr, got)
			continue
		}
		for name, spec := range managedToolSpecs {
			asset := managedAssetName(spec, specTarget)
			sum, ok := pinnedSHAs[pinnedSHAKey(spec, asset)]
			if !ok || len(sum) != 64 {
				t.Errorf("缺少 %s 的固定 SHA256: %s", name, asset)
			}
		}
	}
}

type fakeTarEntry struct {
	name     string
	typeflag byte
	body     string
	linkname string
}

func makeTarGz(t *testing.T, entries []fakeTarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		body := []byte(e.body)
		hdr := &tar.Header{Name: e.name, Typeflag: e.typeflag, Mode: 0o755, Size: int64(len(body)), Linkname: e.linkname}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if len(body) > 0 {
			if _, err := tw.Write(body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, name, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// makeTarGzHeaderOnly 构造只带头部的 tar.gz，用于验证超大 Size 在解压前被拒绝。
func makeTarGzHeaderOnly(t *testing.T, hdr *tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// 解压边界：支持 zip 与嵌套布局，拒绝路径穿越、符号链接与空/超大二进制。
func TestManagedToolsArchiveBoundaries(t *testing.T) {
	var out bytes.Buffer
	if err := extractManagedBinary(bytes.NewReader(makeZip(t, "fd-v10.5.2-x86_64-pc-windows-msvc.zip/fd.exe", "ZIP-BIN")),
		"fd-v10.5.2-x86_64-pc-windows-msvc.zip", "fd.exe", &out); err != nil || out.String() != "ZIP-BIN" {
		t.Fatalf("zip 内二进制应可提取: err=%v got=%q", err, out.String())
	}

	cases := []struct {
		name    string
		asset   string
		binary  string
		archive []byte
		wantErr string
	}{
		{"symlinkSkipped", "fd.tar.gz", "fd", makeTarGz(t, []fakeTarEntry{
			{name: "fd-v10.5.2/fd", typeflag: tar.TypeSymlink, linkname: "/bin/sh"},
		}), "not found"},
		{"pathTraversal", "fd.tar.gz", "fd", makeTarGz(t, []fakeTarEntry{
			{name: "../fd", typeflag: tar.TypeReg, body: "evil"},
		}), "unsafe entry name"},
		{"absoluteEntry", "fd.tar.gz", "fd", makeTarGz(t, []fakeTarEntry{
			{name: "/etc/fd", typeflag: tar.TypeReg, body: "evil"},
		}), "unsafe entry name"},
		{"emptyBinary", "fd.tar.gz", "fd", makeTarGz(t, []fakeTarEntry{
			{name: "fd-v10.5.2/fd", typeflag: tar.TypeReg, body: ""},
		}), "empty"},
		{"oversizedHeader", "fd.tar.gz", "fd", makeTarGzHeaderOnly(t, &tar.Header{
			Name: "fd-v10.5.2/fd", Typeflag: tar.TypeReg, Mode: 0o755, Size: managedMaxBinary + 1,
		}), "exceeds"},
		{"unsupportedExt", "fd.rar", "fd", []byte("x"), "unsupported archive format"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var b bytes.Buffer
			err := extractManagedBinary(bytes.NewReader(c.archive), c.asset, c.binary, &b)
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("want %q, got %v (output %q)", c.wantErr, err, b.String())
			}
			if b.Len() != 0 {
				t.Fatalf("拒绝归档不应写入数据: %q", b.String())
			}
		})
	}
}

// 重定向策略：禁止 https 降级和带凭据跳转，避免下载被劫持到明文或伪造端点。
func TestManagedToolsRedirectPolicy(t *testing.T) {
	httpsReq, _ := http.NewRequest(http.MethodGet, "https://example.com/a", nil)
	if err := managedCheckRedirect(httpsReq, []*http.Request{{URL: mustParseURL(t, "https://github.com/a")}}); err != nil {
		t.Fatalf("https -> https 应允许: %v", err)
	}
	if err := managedCheckRedirect(httpsReq, []*http.Request{{URL: mustParseURL(t, "https://github.com/a")},
		{URL: mustParseURL(t, "https://cdn.example.com/a")}, {URL: mustParseURL(t, "https://cdn.example.com/b")},
		{URL: mustParseURL(t, "https://cdn.example.com/c")}, {URL: mustParseURL(t, "https://cdn.example.com/d")}}); err == nil {
		t.Fatal("超过跳转上限应拒绝")
	}
	downgrade, _ := http.NewRequest(http.MethodGet, "http://example.com/a", nil)
	if err := managedCheckRedirect(downgrade, []*http.Request{{URL: mustParseURL(t, "https://github.com/a")}}); err == nil {
		t.Fatal("https -> http 应拒绝")
	}
}

func mustParseURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// 最小复现 + 设计约束：等锁预算必须覆盖持锁者完整下载与安装，
// 注入任意短预算时该关系仍由 budgets() 保证，不会再次漂移。
func TestManagedToolsLockBudgetCoversDownload(t *testing.T) {
	defaultDownload, defaultLock := newToolManager().budgets()
	if defaultDownload != managedDownloadBudget || defaultLock != managedDownloadBudget+managedInstallGrace {
		t.Fatalf("默认等锁预算应覆盖下载预算 %s + 安装预留 %s，实际 download=%s lock=%s", managedDownloadBudget, managedInstallGrace, defaultDownload, defaultLock)
	}
	m := &toolManager{downloadBudget: 200 * time.Millisecond, installGrace: 50 * time.Millisecond}
	download, lock := m.budgets()
	if download != 200*time.Millisecond || lock != 250*time.Millisecond {
		t.Fatalf("注入预算应派生 lock=download+grace: download=%s lock=%s", download, lock)
	}
}

// 行为回归：合法慢下载超过旧 0.75×下载预算的等锁上限时，等待者仍能等到持锁者
// 完成下载与安装并复用缓存。全部使用注入的短预算与本地服务器，不等分钟。
func TestManagedToolsSlowDownloadWaiterSucceeds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	a := makeFakeAssets(t)
	started := make(chan struct{})
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(started)
			select {
			case <-time.After(340 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
		_, _ = w.Write(a.fdBytes)
	}))
	defer srv.Close()
	toolsDir := t.TempDir()
	setupIsolatedToolEnv(t, srv.URL, toolsDir, a)

	newFastManager := func() *toolManager {
		m := newToolManager()
		m.downloadBudget = 400 * time.Millisecond
		m.installGrace = 100 * time.Millisecond // 等锁 500ms > 慢下载 340ms + 安装
		return m
	}
	holderErr := make(chan error, 1)
	go func() {
		_, err := newFastManager().ensure(context.Background(), managedToolSpecs["fd"])
		holderErr <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("持锁者未发起下载")
	}
	p, err := newFastManager().ensure(context.Background(), managedToolSpecs["fd"])
	if err != nil {
		t.Fatalf("等待者应等到慢下载完成并复用缓存: %v", err)
	}
	if want := filepath.Join(toolsDir, managedBinaryNameForOS(managedToolSpecs["fd"], runtime.GOOS)); p != want {
		t.Fatalf("返回路径 %q，期望 %q", p, want)
	}
	if err := <-holderErr; err != nil {
		t.Fatalf("持锁者下载失败: %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("等待者应复用缓存，总请求数应为 1，实际 %d", got)
	}
	assertNoTempLeftovers(t, toolsDir)
}

// 等锁有界且尊重调用方 ctx（含 codemode 60s 看门狗）：锁长期不释放时不会无限等待。
func TestManagedToolsLockWaitBoundedAndRespectsCtx(t *testing.T) {
	a := makeFakeAssets(t)
	srv, hits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes}, 0)
	toolsDir := t.TempDir()
	setupIsolatedToolEnv(t, srv.URL, toolsDir, a)
	unlock, err := lockToolFile(context.Background(), filepath.Join(toolsDir, "."+a.fdName+".lock"), 5*time.Millisecond, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	m := newToolManager()
	m.downloadBudget = 150 * time.Millisecond
	m.installGrace = 50 * time.Millisecond
	start := time.Now()
	if _, err := m.ensure(context.Background(), managedToolSpecs["fd"]); err == nil {
		t.Fatal("锁一直被占用时应失败")
	} else if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("等锁应受注入短预算（200ms）约束，实际耗时 %s: %v", elapsed, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start = time.Now()
	_, err = newToolManager().ensure(ctx, managedToolSpecs["fd"])
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("调用方 ctx 超时应优先返回 context error: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("ctx 超时后应立即退出，实际耗时 %s", elapsed)
	}
	if hits.Load() != 0 {
		t.Fatalf("未拿到锁不得下载，实际请求 %d", hits.Load())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// 回归：传输错误后的退避等待中 ctx 被取消，必须返回 context error 和 Operation aborted，
// 不得把退避前的最后一次传输错误当成最终失败返回。本地服务器 + 受控取消，不依赖外网。
func TestManagedToolsDownloadToCancellationDuringBackoff(t *testing.T) {
	srv, hits := startFakeReleaseServer(t, map[string][]byte{"asset": []byte("x")}, 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transportErr := errors.New("simulated transport reset")
	m := &toolManager{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hits.Add(1)
		go func() {
			time.Sleep(10 * time.Millisecond)
			cancel()
		}()
		return nil, transportErr
	})}}
	_, err := m.downloadTo(ctx, srv.URL+"/asset", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "Operation aborted") || !errors.Is(err, context.Canceled) {
		t.Fatalf("退避中取消应返回 Operation aborted + context.Canceled，实际 %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("取消后不应再发起请求，实际 %d", got)
	}
}

// 来源顺序：自建 Worker 镜像（/tools/<tool>/<tag>/<asset>）优先，失败回退 GitHub 直连。
func TestManagedToolsMirrorFirstThenGitHubFallback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	a := makeFakeAssets(t)
	isolateEnv := func(t *testing.T, toolsDir string) {
		t.Helper()
		t.Setenv("PATH", t.TempDir())
		t.Setenv("TREE_TOOLS_DIR", toolsDir)
		t.Setenv("TREE_TOOLS_BASE_URL", "")
		t.Setenv("TREE_TOOLS_SHA256", a.fdName+"="+a.fdSum)
		t.Setenv("TREE_OFFLINE", "")
		t.Setenv(managedAutoDownloadEnv, "")
	}
	wanter := managedBinaryNameForOS(managedToolSpecs["fd"], runtime.GOOS)

	t.Run("mirrorWins", func(t *testing.T) {
		var gotPath string
		mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			_, _ = w.Write(a.fdBytes)
		}))
		defer mirror.Close()
		gh, ghHits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes}, 0)
		toolsDir := t.TempDir()
		isolateEnv(t, toolsDir)
		m := newToolManager()
		m.proxyBase = mirror.URL
		m.baseURL = gh.URL
		if _, err := m.ensure(context.Background(), managedToolSpecs["fd"]); err != nil {
			t.Fatalf("镜像可用时应下载成功: %v", err)
		}
		if want := "/tools/fd/v10.5.2/" + a.fdName; gotPath != want {
			t.Fatalf("镜像路径应为 %q，实际 %q", want, gotPath)
		}
		if ghHits.Load() != 0 {
			t.Fatalf("镜像成功不得再打 GitHub: %d", ghHits.Load())
		}
		if _, err := os.Stat(filepath.Join(toolsDir, wanter)); err != nil {
			t.Fatalf("fd 应缓存到工具目录: %v", err)
		}
	})

	t.Run("mirrorFailureFallsBackToGitHub", func(t *testing.T) {
		mirror, mirrorHits := startFakeReleaseServer(t, map[string][]byte{}, 0) // 404 模拟镜像未部署/不可用
		gh, ghHits := startFakeReleaseServer(t, map[string][]byte{a.fdName: a.fdBytes}, 0)
		toolsDir := t.TempDir()
		isolateEnv(t, toolsDir)
		m := newToolManager()
		m.proxyBase = mirror.URL
		m.baseURL = gh.URL
		if _, err := m.ensure(context.Background(), managedToolSpecs["fd"]); err != nil {
			t.Fatalf("镜像失败应回退 GitHub 并成功: %v", err)
		}
		if mirrorHits.Load() != 1 || ghHits.Load() != 1 {
			t.Fatalf("应先试镜像一次再回退 GitHub 一次，实际 mirror=%d github=%d", mirrorHits.Load(), ghHits.Load())
		}
	})
}
