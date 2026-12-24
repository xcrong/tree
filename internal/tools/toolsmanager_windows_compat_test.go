package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseToolVersionAndComparison(t *testing.T) {
	cases := []struct {
		out  string
		want string
		ok   bool
	}{
		{"fd 10.5.2\n", "10.5.2", true},
		{"fd 10.5.1 (x86_64-pc-windows-msvc)\n", "10.5.1", true},
		{"ripgrep 16.0.0\n", "16.0.0", true},
		{"not a version", "", false},
	}
	for _, c := range cases {
		got, ok := parseToolVersion(c.out)
		if ok != c.ok || got != c.want {
			t.Errorf("parseToolVersion(%q) = %q,%v; want %q,%v", c.out, got, ok, c.want, c.ok)
		}
	}
	if !versionAtLeast("10.5.2", fdMinWindowsVersion) || !versionAtLeast("10.5.1", fdMinWindowsVersion) {
		t.Fatal("10.5.1 及以上应兼容")
	}
	if versionAtLeast("10.5.0", fdMinWindowsVersion) || versionAtLeast("10.4.2", fdMinWindowsVersion) {
		t.Fatal("10.5.1 以下应被拒绝")
	}
}

// 真实 --version 探测的超时与取消路径：挂死进程不得阻塞，取消须返回 Operation aborted。
func TestProbeToolVersionTimeoutAndCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell script not applicable on windows")
	}
	dir := t.TempDir()
	good := filepath.Join(dir, "fd-good")
	hung := filepath.Join(dir, "fd-hung")
	if err := os.WriteFile(good, []byte("#!/bin/sh\necho fd 10.5.2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// `sleep 5 & wait` 让 sh 不 exec 末条命令：超时后孙进程仍持有 stdout 管道，
	// 暴露 Cancel 只杀直接子进程、cmd.Wait 等管道关闭的缺陷。
	if err := os.WriteFile(hung, []byte("#!/bin/sh\nsleep 5 &\nwait\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ver, err := probeToolVersion(context.Background(), good, time.Second)
	if err != nil || ver != "10.5.2" {
		t.Fatalf("正常版本探测应返回 10.5.2: ver=%q err=%v", ver, err)
	}

	start := time.Now()
	_, err = probeToolVersion(context.Background(), hung, 500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("挂死探测应超时并给出明确错误: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("版本探测超时未及时生效: %s", time.Since(start))
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()
	_, err = probeToolVersion(ctx, hung, 5*time.Second)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "Operation aborted") {
		t.Fatalf("探测中取消应返回 Operation aborted + context.Canceled: %v", err)
	}
}

// windowsFDManager 注入 Windows GOOS 与解析 seam，使当前平台能覆盖旧/新/无效/挂死与取消路径，无需联网。
func windowsFDManager(t *testing.T, dir string, probe func(context.Context, string) (string, error), look func(string) (string, error)) *toolManager {
	t.Helper()
	if look == nil {
		look = func(string) (string, error) { return "", exec.ErrNotFound }
	}
	return &toolManager{
		dir:          dir,
		goos:         "windows",
		lookPath:     look,
		probeVersion: probe,
		client:       managedHTTPClient(),
		baseURL:      managedBaseURLDefault,
		offline:      true,
	}
}

func TestWindowsFDVersionGateResolution(t *testing.T) {
	const wantHint = "upgrade fd to >= 10.5.1"

	t.Run("oldOwnVersionedCacheRejectedOffline", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "fd-v10.5.2.exe")
		if err := os.WriteFile(p, []byte("OLD-FD"), 0o644); err != nil {
			t.Fatal(err)
		}
		m := windowsFDManager(t, dir, func(context.Context, string) (string, error) { return "fd 10.3.0", nil }, nil)
		_, err := m.ensure(context.Background(), managedToolSpecs["fd"])
		if err == nil || !strings.Contains(err.Error(), "incompatible") || !strings.Contains(err.Error(), wantHint) {
			t.Fatalf("旧版自有缓存应明确报错提示升级: %v", err)
		}
	})

	t.Run("oldLegacyOwnCacheRejectedOffline", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "fd.exe"), []byte("OLD-FD"), 0o644); err != nil {
			t.Fatal(err)
		}
		m := windowsFDManager(t, dir, func(context.Context, string) (string, error) { return "fd 10.4.2", nil }, nil)
		_, err := m.ensure(context.Background(), managedToolSpecs["fd"])
		if err == nil || !strings.Contains(err.Error(), "#2067") || !strings.Contains(err.Error(), wantHint) {
			t.Fatalf("历史自有 fd.exe 不得默默使用: %v", err)
		}
	})

	t.Run("oldPATHRejectedNewPATHAllowed", func(t *testing.T) {
		dir := t.TempDir()
		old := filepath.Join(dir, "old", "fd.exe")
		newFD := filepath.Join(dir, "new", "fd.exe")
		look := func(string) (string, error) { return old, nil }
		probe := func(context.Context, string) (string, error) { return "fd 10.5.0", nil }
		m := windowsFDManager(t, dir, probe, look)
		_, err := m.ensure(context.Background(), managedToolSpecs["fd"])
		if err == nil || !strings.Contains(err.Error(), wantHint) {
			t.Fatalf("PATH 旧版 fd 应明确报错提示升级: %v", err)
		}
		m.lookPath = func(string) (string, error) { return newFD, nil }
		m.probeVersion = func(context.Context, string) (string, error) { return "fd 10.5.1", nil }
		got, err := m.ensure(context.Background(), managedToolSpecs["fd"])
		if err != nil || got != newFD {
			t.Fatalf("PATH 新版 fd 应允许离线使用: got=%q err=%v", got, err)
		}
	})

	t.Run("invalidVersionOutputRejected", func(t *testing.T) {
		dir := t.TempDir()
		m := windowsFDManager(t, dir, func(context.Context, string) (string, error) { return "weird output", nil },
			func(string) (string, error) { return filepath.Join(dir, "fd.exe"), nil })
		_, err := m.ensure(context.Background(), managedToolSpecs["fd"])
		if err == nil || !strings.Contains(err.Error(), "cannot verify fd version") || !strings.Contains(err.Error(), wantHint) {
			t.Fatalf("无法解析版本应明确报错: %v", err)
		}
	})

	t.Run("probeTimeoutAndCancel", func(t *testing.T) {
		dir := t.TempDir()
		look := func(string) (string, error) { return filepath.Join(dir, "fd.exe"), nil }
		hung := func(ctx context.Context, _ string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}
		m := windowsFDManager(t, dir, hung, look)
		m.versionTimeout = 40 * time.Millisecond
		start := time.Now()
		_, err := m.ensure(context.Background(), managedToolSpecs["fd"])
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("探测超时应明确报错: %v", err)
		}
		if time.Since(start) > time.Second {
			t.Fatalf("探测超时未及时返回: %s", time.Since(start))
		}
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(30 * time.Millisecond)
			cancel()
		}()
		_, err = m.ensure(ctx, managedToolSpecs["fd"])
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "Operation aborted") {
			t.Fatalf("ctx 取消应优先返回 Operation aborted: %v", err)
		}
	})

	t.Run("compatibleOwnCachesReused", func(t *testing.T) {
		dir := t.TempDir()
		versioned := filepath.Join(dir, "fd-v10.5.2.exe")
		if err := os.WriteFile(versioned, []byte("GOOD-FD"), 0o644); err != nil {
			t.Fatal(err)
		}
		m := windowsFDManager(t, dir, func(context.Context, string) (string, error) { return "fd 10.5.2", nil }, nil)
		got, err := m.ensure(context.Background(), managedToolSpecs["fd"])
		if err != nil || got != versioned {
			t.Fatalf("兼容的版本化缓存应复用: got=%q err=%v", got, err)
		}
		if err := os.Remove(versioned); err != nil {
			t.Fatal(err)
		}
		legacy := filepath.Join(dir, "fd.exe")
		if err := os.WriteFile(legacy, []byte("USER-FD"), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err = m.ensure(context.Background(), managedToolSpecs["fd"])
		if err != nil || got != legacy {
			t.Fatalf("用户手放的新版 fd.exe 应可复用且不覆盖: got=%q err=%v", got, err)
		}
	})
}

// 最小复现：首次下载安装（含 TREE_TOOLS_BASE_URL / TREE_TOOLS_SHA256 覆盖的本地镜像）
// 必须通过 >=10.5.1 门禁，校验失败不得留下会被误用的文件，修正镜像后可重试成功。
func TestWindowsFDFirstInstallVersionGate(t *testing.T) {
	asset := managedAssetName(managedToolSpecs["fd"], mustWindowsTarget(t))
	type mirrorAsset struct {
		data []byte
		sum  string
	}
	oldZip, oldSum := fakeWindowsFDZip(t, asset, "OLD-FD-10.4.2")
	goodZip, goodSum := fakeWindowsFDZip(t, asset, "GOOD-FD-10.5.2")
	var mirror atomic.Value
	mirror.Store(mirrorAsset{oldZip, oldSum})
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if filepath.Base(r.URL.Path) != asset {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(mirror.Load().(mirrorAsset).data)
	}))
	defer srv.Close()

	dir := t.TempDir()
	legacy := filepath.Join(dir, "fd.exe")
	const legacyBody = "USER-PLACED-FD"
	if err := os.WriteFile(legacy, []byte(legacyBody), 0o644); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var probedPaths []string
	var probeVer atomic.Value
	probeVer.Store("10.4.2")
	m := windowsFDManager(t, dir, func(_ context.Context, p string) (string, error) {
		mu.Lock()
		probedPaths = append(probedPaths, p)
		mu.Unlock()
		if p == legacy {
			return "fd 10.3.0", nil
		}
		return "fd " + probeVer.Load().(string), nil
	}, nil)
	m.offline = false
	m.baseURL = srv.URL
	m.shaOverride = map[string]string{asset: oldSum}

	finalPath := filepath.Join(dir, managedCacheNameForOS(managedToolSpecs["fd"], "windows"))
	_, err := m.ensure(context.Background(), managedToolSpecs["fd"])
	if err == nil || !strings.Contains(err.Error(), "incompatible") || !strings.Contains(err.Error(), "upgrade fd to >= 10.5.1") {
		t.Fatalf("首次下载旧版 fd 应立即拒绝并提示升级: err=%v", err)
	}
	mu.Lock()
	firstPaths := append([]string(nil), probedPaths...)
	mu.Unlock()
	if len(firstPaths) != 2 || firstPaths[0] != legacy || !strings.HasPrefix(filepath.Base(firstPaths[1]), ".fd-") || !strings.HasSuffix(firstPaths[1], ".exe") {
		t.Fatalf("首次安装应在发布前探测带 .exe 后缀的临时二进制: probed=%q", firstPaths)
	}
	if _, statErr := os.Stat(finalPath); !os.IsNotExist(statErr) {
		t.Fatalf("校验失败不得留下可被后续调用误用的 %s: statErr=%v", finalPath, statErr)
	}
	if got, readErr := os.ReadFile(legacy); readErr != nil || string(got) != legacyBody {
		t.Fatalf("已有外部 fd.exe 不得被破坏: got=%q err=%v", got, readErr)
	}
	assertNoTempLeftovers(t, dir)

	// 后续调用与首次一致：同样拒绝旧版。
	if _, err := m.ensure(context.Background(), managedToolSpecs["fd"]); err == nil || !strings.Contains(err.Error(), "upgrade fd to >= 10.5.1") {
		t.Fatalf("后续调用也应拒绝旧版: err=%v", err)
	}
	if _, statErr := os.Stat(finalPath); !os.IsNotExist(statErr) {
		t.Fatalf("后续拒绝也不得留下可执行文件: statErr=%v", statErr)
	}
	assertNoTempLeftovers(t, dir)

	// 镜像提供兼容版本后重试成功；失败的旧版缓存不得污染后续安装。
	mirror.Store(mirrorAsset{goodZip, goodSum})
	m.shaOverride = map[string]string{asset: goodSum}
	probeVer.Store("10.5.2")
	got, err := m.ensure(context.Background(), managedToolSpecs["fd"])
	if err != nil || got != finalPath {
		t.Fatalf("修正镜像后应安装兼容版本: got=%q err=%v", got, err)
	}
	if body, readErr := os.ReadFile(finalPath); readErr != nil || string(body) != "GOOD-FD-10.5.2" {
		t.Fatalf("安装的应为兼容版本内容: body=%q err=%v", body, readErr)
	}
	if got, readErr := os.ReadFile(legacy); readErr != nil || string(got) != legacyBody {
		t.Fatalf("已有外部 fd.exe 不得被安装覆盖: got=%q err=%v", got, readErr)
	}
	before := hits.Load()
	m.offline = true
	if got, err := m.ensure(context.Background(), managedToolSpecs["fd"]); err != nil || got != finalPath {
		t.Fatalf("离线应复用已安装兼容版本: got=%q err=%v", got, err)
	}
	if hits.Load() != before {
		t.Fatalf("离线复用不得下载: %d -> %d", before, hits.Load())
	}
	assertNoTempLeftovers(t, dir)
}

// 首次安装的版本门禁在无法解析、探测超时与调用方取消时均须拒绝发布，不留临时文件。
func TestWindowsFDFirstInstallGateProbeFailures(t *testing.T) {
	asset := managedAssetName(managedToolSpecs["fd"], mustWindowsTarget(t))
	zipBytes, sum := fakeWindowsFDZip(t, asset, "FD-BINARY")
	for _, tc := range []struct {
		name     string
		probe    func(context.Context, string) (string, error)
		cancel   bool
		wantText string
		wantErr  error
	}{
		{name: "invalidOutput", probe: func(context.Context, string) (string, error) { return "weird output", nil }, wantText: "cannot verify fd version"},
		{name: "probeTimeout", probe: func(ctx context.Context, _ string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}, wantText: "timed out"},
		{name: "callerCancel", cancel: true, probe: func(ctx context.Context, _ string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}, wantText: "Operation aborted", wantErr: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(zipBytes)
			}))
			defer srv.Close()
			dir := t.TempDir()
			m := windowsFDManager(t, dir, tc.probe, nil)
			m.offline = false
			m.baseURL = srv.URL
			m.shaOverride = map[string]string{asset: sum}
			m.versionTimeout = 40 * time.Millisecond
			ctx := context.Background()
			if tc.cancel {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				defer cancel()
				go func() {
					time.Sleep(30 * time.Millisecond)
					cancel()
				}()
			}
			_, err := m.ensure(ctx, managedToolSpecs["fd"])
			if err == nil || !strings.Contains(err.Error(), tc.wantText) || (tc.wantErr == nil && !strings.Contains(err.Error(), "10.5.1")) {
				t.Fatalf("门禁失败应给出明确提示: err=%v", err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("取消应保留 context.Canceled: %v", err)
			}
			finalPath := filepath.Join(dir, managedCacheNameForOS(managedToolSpecs["fd"], "windows"))
			if _, statErr := os.Stat(finalPath); !os.IsNotExist(statErr) {
				t.Fatalf("门禁失败不得发布 %s: statErr=%v", finalPath, statErr)
			}
			assertNoTempLeftovers(t, dir)
		})
	}
}

// 并发等待与重试：旧版镜像下所有并发调用者都要拒绝且不发布文件；
// 修正镜像后并发重试只下载一次，全部拿到兼容版本。
func TestWindowsFDConcurrentFirstInstallVersionGate(t *testing.T) {
	asset := managedAssetName(managedToolSpecs["fd"], mustWindowsTarget(t))
	zipBytes, sum := fakeWindowsFDZip(t, asset, "MIRROR-FD")
	var compatible atomic.Bool
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(15 * time.Millisecond)
		_, _ = w.Write(zipBytes)
	}))
	defer srv.Close()

	dir := t.TempDir()
	newManager := func() *toolManager {
		m := windowsFDManager(t, dir, func(context.Context, string) (string, error) {
			if compatible.Load() {
				return "fd 10.5.2", nil
			}
			return "fd 10.4.2", nil
		}, nil)
		m.offline = false
		m.baseURL = srv.URL
		m.shaOverride = map[string]string{asset: sum}
		return m
	}
	finalPath := filepath.Join(dir, managedCacheNameForOS(managedToolSpecs["fd"], "windows"))

	const n = 4
	runAll := func() []error {
		var wg sync.WaitGroup
		errs := make([]error, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, errs[i] = newManager().ensure(context.Background(), managedToolSpecs["fd"])
			}(i)
		}
		wg.Wait()
		return errs
	}
	for i, err := range runAll() {
		if err == nil || !strings.Contains(err.Error(), "upgrade fd to >= 10.5.1") {
			t.Fatalf("并发旧版安装[%d] 应拒绝: err=%v", i, err)
		}
	}
	if _, statErr := os.Stat(finalPath); !os.IsNotExist(statErr) {
		t.Fatalf("并发拒绝不得发布可执行文件: statErr=%v", statErr)
	}
	assertNoTempLeftovers(t, dir)
	badHits := hits.Load()
	if badHits < 1 || badHits > n {
		t.Fatalf("旧版并发下载次数应受控: %d", badHits)
	}

	compatible.Store(true)
	var wg sync.WaitGroup
	paths := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			paths[i], errs[i] = newManager().ensure(context.Background(), managedToolSpecs["fd"])
		}(i)
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil || paths[i] != finalPath {
			t.Fatalf("修正后并发安装[%d] 应成功: path=%q err=%v", i, paths[i], errs[i])
		}
	}
	if got := hits.Load() - badHits; got != 1 {
		t.Fatalf("修正后并发应只下载一次: %d", got)
	}
	assertNoTempLeftovers(t, dir)
}

// fakeWindowsFDZip 构造 Windows zip 资产（归档入口 fd.exe），供注入 Windows GOOS 的离线本地下载测试。
func fakeWindowsFDZip(t *testing.T, asset, body string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(asset + "/" + managedBinaryNameForOS(managedToolSpecs["fd"], "windows"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

// Windows 托管安装写版本化新路径，保留用户放置/占用的旧 fd.exe，同版本复用；
// 并发安装只下载一次，缓存不可写时明确失败而非挂死。
func TestWindowsFDManagedInstallAndConcurrency(t *testing.T) {
	asset := managedAssetName(managedToolSpecs["fd"], mustWindowsTarget(t))
	zipBytes, sum := fakeWindowsFDZip(t, asset, "MANAGED-FD-10.5.2")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(50 * time.Millisecond)
		if filepath.Base(r.URL.Path) != asset {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(zipBytes)
	}))
	defer srv.Close()

	dir := t.TempDir()
	legacy := filepath.Join(dir, "fd.exe")
	const legacyBody = "USER-PLACED-OLD-FD"
	if err := os.WriteFile(legacy, []byte(legacyBody), 0o644); err != nil {
		t.Fatal(err)
	}
	var freshGates, cachedGates atomic.Int32
	want := filepath.Join(dir, managedCacheNameForOS(managedToolSpecs["fd"], "windows"))
	newManager := func() *toolManager {
		m := windowsFDManager(t, dir,
			func(_ context.Context, p string) (string, error) {
				switch {
				case p == legacy:
					return "fd 10.3.0", nil
				case strings.HasPrefix(filepath.Base(p), ".fd-") && strings.HasSuffix(p, ".exe"):
					freshGates.Add(1)
					return "fd 10.5.2", nil
				case p == want:
					cachedGates.Add(1)
					return "fd 10.5.2", nil
				default:
					return "", fmt.Errorf("unexpected probe path %q", p)
				}
			},
			func(string) (string, error) { return legacy, nil })
		m.offline = false
		m.baseURL = srv.URL
		m.shaOverride = map[string]string{asset: sum}
		return m
	}

	const n = 6
	var wg sync.WaitGroup
	paths := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			paths[i], errs[i] = newManager().ensure(context.Background(), managedToolSpecs["fd"])
		}(i)
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil || paths[i] != want {
			t.Fatalf("并发安装[%d] 失败: path=%q err=%v", i, paths[i], errs[i])
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("并发安装应只下载一次: %d", hits.Load())
	}
	if freshGates.Load() != 1 || cachedGates.Load() == 0 {
		t.Fatalf("首次安装与缓存复用均应执行版本门禁: fresh=%d cached=%d", freshGates.Load(), cachedGates.Load())
	}
	if got, err := os.ReadFile(legacy); err != nil || string(got) != legacyBody {
		t.Fatalf("旧/手放 fd.exe 不得被覆盖: got=%q err=%v", got, err)
	}
	// 同版本离线复用，不再触发下载。
	m := newManager()
	m.offline = true
	if got, err := m.ensure(context.Background(), managedToolSpecs["fd"]); err != nil || got != want {
		t.Fatalf("同版本应复用版本化缓存: got=%q err=%v", got, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("缓存命中不得下载: %d", hits.Load())
	}
	assertNoTempLeftovers(t, dir)
}

func mustWindowsTarget(t *testing.T) string {
	t.Helper()
	target, err := releaseTarget("windows", runtime.GOARCH)
	if err != nil || target == "" {
		t.Skipf("unsupported windows arch %s", runtime.GOARCH)
	}
	return target
}

func TestWindowsFDCacheNotWritable(t *testing.T) {
	// 用一个普通文件占据 tools 目录路径，模拟无法写入/创建的缓存目录（root 下同样有效）。
	base := t.TempDir()
	blocked := filepath.Join(base, "tools")
	if err := os.WriteFile(blocked, []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, dir string) {
		t.Helper()
		isolatedLook := func(string) (string, error) { return "", exec.ErrNotFound }
		m := windowsFDManager(t, dir, func(context.Context, string) (string, error) {
			return "fd 10.5.2", nil
		}, isolatedLook)
		m.offline = false
		_, err := m.ensure(context.Background(), managedToolSpecs["fd"])
		if err == nil || !strings.Contains(err.Error(), "cannot create tools dir") {
			t.Fatalf("缓存不可写应明确失败: %v", err)
		}
	}
	t.Run("toolsPathIsFile", func(t *testing.T) { check(t, blocked) })
	t.Run("fakePATHWithFDMustNotBypass", func(t *testing.T) {
		// 隔离假 PATH 中放入可用 fd：nil lookPath 会落到真实 exec.LookPath，
		// 导致缓存不可写却从 PATH 误成功。
		pathDir := t.TempDir()
		name := "fd"
		body := "#!/bin/sh\necho fd 10.5.2\n"
		if runtime.GOOS == "windows" {
			name = "fd.exe"
			body = "fake fd"
		}
		if err := os.WriteFile(filepath.Join(pathDir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", pathDir)
		check(t, blocked)
	})
	t.Run("readOnlyToolsDir", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows ACLs differ from POSIX read-only bits")
		}
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		m := windowsFDManager(t, dir, func(context.Context, string) (string, error) {
			return "fd 10.5.2", nil
		}, func(string) (string, error) { return "", exec.ErrNotFound })
		m.offline = false
		_, err := m.ensure(context.Background(), managedToolSpecs["fd"])
		if err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("只读缓存不可写时应明确失败: %v", err)
		}
	})
}

// 固定版本与六个官方 SHA256 核对（gh api repos/sharkdp/fd/releases/assets/<id>）。
func TestManagedToolsPinnedFDRelease(t *testing.T) {
	if managedToolSpecs["fd"].version != "10.5.2" {
		t.Fatalf("fd 固定版本应为 10.5.2，实际 %s", managedToolSpecs["fd"].version)
	}
	want := map[string]string{
		"fd-v10.5.2-x86_64-apple-darwin.tar.gz":        "0f02e6000a8c896cd254cf4dccc7da1e604e77a32c6783609eed5e4cb07785e3",
		"fd-v10.5.2-aarch64-apple-darwin.tar.gz":       "81bf98a16d3d7230e4a9123fcede243d71ea31a577113476ed43f1cdf4773162",
		"fd-v10.5.2-x86_64-unknown-linux-musl.tar.gz":  "7e2d07fa2b8807642aaec67b7e2972a9fbe4db26fcb340a7372392db42b26694",
		"fd-v10.5.2-aarch64-unknown-linux-musl.tar.gz": "63ea52cb31586e6d98efa2f06d73d542f16c7d0c4af0f07b579aaf9714cf907a",
		"fd-v10.5.2-x86_64-pc-windows-msvc.zip":        "7edac75ef96b7e9a01ebb251a21ee86ea365a09adcfb865f1ec3346a906153b6",
		"fd-v10.5.2-aarch64-pc-windows-msvc.zip":       "0ee570ad513e6e1909642dbd79bf7177cf3457652e912c27726582c0f49df86e",
	}
	for name, sum := range want {
		if got := pinnedSHAs[pinnedSHAKey(managedToolSpecs["fd"], name)]; got != sum {
			t.Errorf("pinnedSHAs[%q] = %q; want %q", name, got, sum)
		}
	}
}
