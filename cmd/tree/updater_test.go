package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/transport"
)

// 版本比较：去 v、等长补零、非法回 0。
func TestCompareVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.1.0", "0.2.0", -1},
		{"0.2.0", "0.1.0", 1},
		{"v0.2.0", "0.2.0", 0},   // 去 v
		{"v0.1.0", "v0.2.0", -1}, // tag 形态
		{"0.2", "0.2.0", 0},      // 等长补零
		{"1.0", "0.9.9", 1},
		{"0.10.0", "0.9.9", 1}, // 数字比非字典比
		{"abc", "0.0.0", 0},    // 非法回 0
		{"0.1.x", "0.1.0", 0},  // 非法段回 0
		{"", "", 0},
	}
	for _, c := range cases {
		if got := compareVersion(c.a, c.b); got != c.want {
			t.Errorf("compareVersion(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

// 资产匹配：连字符/下划线/大小写不敏感、size=0 跳过、无命中中文错。
func TestMatchAsset(t *testing.T) {
	assets := []releaseAsset{
		{Name: "tree-DARWIN-arm64", BrowserDownloadURL: "https://github.com/x", Size: 10},
		{Name: "tree_linux_amd64", BrowserDownloadURL: "https://github.com/z", Size: 8},
		{Name: "checksums.txt", BrowserDownloadURL: "https://github.com/w", Size: 7},
		{Name: "tree-darwin-arm64", BrowserDownloadURL: "https://github.com/e", Size: 0}, // size=0 跳过
	}
	got, err := matchAsset(assets, "darwin", "arm64")
	if err != nil {
		t.Fatalf("匹配失败: %v", err)
	}
	if got.Name != "tree-DARWIN-arm64" {
		t.Fatalf("大小写应不敏感，实际 %q", got.Name)
	}

	got, err = matchAsset(assets, "linux", "amd64")
	if err != nil {
		t.Fatalf("下划线应可匹配: %v", err)
	}
	if got.Name != "tree_linux_amd64" {
		t.Fatalf("下划线应不敏感，实际 %q", got.Name)
	}

	// 无命中：中文错且含当前平台。
	_, err = matchAsset(assets, runtime.GOOS, "loong64")
	if err == nil {
		t.Fatal("无命中应报错")
	}
	if !strings.Contains(err.Error(), "loong64") {
		t.Fatalf("错误应含平台信息，实际 %q", err.Error())
	}

	// 防御加固：checksums 文本/压缩包不得被当成更新二进制，精确裸二进制名优先。
	clean := []releaseAsset{
		{Name: "checksums-darwin-arm64.txt", BrowserDownloadURL: "https://github.com/c", Size: 10},
		{Name: "tree-darwin-arm64.tar.gz", BrowserDownloadURL: "https://github.com/a", Size: 20},
		{Name: "tool-darwin-arm64", BrowserDownloadURL: "https://github.com/b", Size: 30},
		{Name: "TREE_DARWIN_ARM64", BrowserDownloadURL: "https://github.com/exact", Size: 40},
	}
	got, err = matchAsset(clean, "darwin", "arm64")
	if err != nil || got.Name != "TREE_DARWIN_ARM64" {
		t.Fatalf("应精确匹配裸二进制名，实际 %q err=%v", got.Name, err)
	}
	if _, err := matchAsset(clean[:2], "darwin", "arm64"); err == nil {
		t.Fatal("仅非二进制资产时应报错")
	}
}

// 下载白名单：按 host:port 剥端口，IPv6 字面量不得误放行。
func TestAllowedDownloadHost(t *testing.T) {
	for _, c := range []struct {
		host string
		want bool
	}{
		{"github.com", true},
		{"github.com:443", true},
		{"objects.githubusercontent.com:443", true},
		{"[2606:4700:90:0:f22e:fbec:5bed:a9b9]:443", false},
		{"[::1]:443", false},
		{"[::1]", false},
		{"github.com.evil.com", false},
		{"evil.com:443", false},
	} {
		if got := allowedDownloadHost(c.host); got != c.want {
			t.Errorf("allowedDownloadHost(%q)=%v want %v", c.host, got, c.want)
		}
	}
}

// 自建清单（Worker）把资产地址改写成同域 /download/...：下载白名单得放行清单同域，
// 其余仍拒；UPDATE_MANIFEST_URL 覆盖后按覆盖的 host 放行（默认 host 不再放行）。
func TestDownloadHostAllowedFollowsManifestHost(t *testing.T) {
	for _, c := range []struct {
		host string
		want bool
	}{
		{"update.tree.xcrong.me", true},
		{"update.tree.xcrong.me:443", true},
		{"github.com", true},
		{"objects.githubusercontent.com:443", true},
		{"update.tree.xcrong.me.evil.com", false},
		{"evil.com", false},
		{"", false},
	} {
		if got := downloadHostAllowed(c.host); got != c.want {
			t.Errorf("downloadHostAllowed(%q)=%v want %v", c.host, got, c.want)
		}
	}
	t.Setenv(updateManifestEnv, "https://mirror.example.com:8443/latest")
	if !downloadHostAllowed("mirror.example.com") {
		t.Fatal("覆盖清单的 host 应放行下载")
	}
	if downloadHostAllowed("update.tree.xcrong.me") {
		t.Fatal("覆盖清单后默认 host 不应再放行")
	}
}

// checksum 行解析：`sha256  文件名` 双空格、BSD 星号、非法行跳过。
func TestParseChecksums(t *testing.T) {
	data := []byte("# 注释行\n" +
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  tree-darwin-arm64\n" +
		"E3B0C44298FC1C149AFBF4C8996FB92427AE41E4649B934CA495991B7852B855 *tree-darwin-amd64\n" +
		"不是一行合法的校验和\n" +
		"xyz  tree-linux-amd64\n")
	sums := parseChecksums(data)
	if len(sums) != 2 {
		t.Fatalf("应解析出 2 行，实际 %d: %v", len(sums), sums)
	}
	if sums["tree-darwin-arm64"] != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("裸二进制行解析错: %v", sums)
	}
	if sums["tree-darwin-amd64"] != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("BSD 星号/大写应归一，实际: %v", sums)
	}
}

// fakeReleaseServer 返回固定 release JSON 的测试服务。
func fakeReleaseServer(t *testing.T, assets []releaseAsset) *httptest.Server {
	t.Helper()
	rel := releaseInfo{TagName: "v9.9.9", Name: "v9.9.9", Assets: assets}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rel)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newTestUpdater 拼一个更新到假 exe 的 updater：网络与环境判定换成注入口，
// 判定/替换逻辑本身走生产代码。
func newTestUpdater(t *testing.T, exe, releaseURL string) *updater {
	t.Helper()
	u := newUpdater("1.0.0")
	u.releaseAPI = releaseURL
	u.releaseFallback = "" // 单测不回落真实 GitHub
	u.locateExe = func() (string, error) { return exe, nil }
	u.isDevExe = func(string) bool { return false }
	return u
}

// writeTemp 把 data 写成 dir 下的 .tree-update-* 临时文件（模拟主资产下载落盘）。
func writeTemp(t *testing.T, dir string, data []byte) (string, error) {
	t.Helper()
	f, err := os.CreateTemp(dir, updateTmpPattern)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return f.Name(), nil
}

// 缺陷 3 复现：release 带 checksums.txt 但下载/解析失败时，旧实现把错误当成“无校验文件”
// 跳过校验，静默装上未校验的二进制。现在必须中止更新，且不替换 exe、不留下 .backup。
func TestPerformUpdateFailsWhenChecksumsUnavailable(t *testing.T) {
	assetName := "tree-" + runtime.GOOS + "-" + runtime.GOARCH
	for _, tc := range []struct {
		name     string
		sumsData []byte
		sumsErr  error
	}{
		{name: "下载失败", sumsErr: fmt.Errorf("下载返回 500")},
		{name: "解析失败", sumsData: []byte("这不是校验和文件\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, "tree")
			if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
				t.Fatalf("写假 exe 失败: %v", err)
			}
			srv := fakeReleaseServer(t, []releaseAsset{
				{Name: assetName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + assetName, Size: 10},
				{Name: updateChecksumName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + updateChecksumName, Size: 10},
			})
			u := newTestUpdater(t, exe, srv.URL)
			u.downloadFile = func(_ context.Context, _, dir string) (string, error) {
				return writeTemp(t, dir, []byte("new-binary"))
			}
			u.downloadBytes = func(context.Context, string) ([]byte, error) { return tc.sumsData, tc.sumsErr }

			if _, err := u.PerformUpdate(context.Background()); err == nil {
				t.Fatal("checksums.txt 不可用应中止更新，实际更新成功")
			}
			if got, rerr := os.ReadFile(exe); rerr != nil || string(got) != "old-binary" {
				t.Fatalf("exe 已被替换（读回 err=%v 内容=%q）", rerr, got)
			}
			if _, serr := os.Stat(exe + updateBackupSuffix); !os.IsNotExist(serr) {
				t.Fatalf("中止更新不应留下 .backup: %v", serr)
			}
		})
	}
}

// 缺陷 1 复现：checksums.txt 存在但缺本资产行时，旧实现 return nil 静默跳过校验，
// 与「有则必验」契约矛盾；必须报错中止。
func TestVerifyChecksumMissingAssetLineFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tree-darwin-arm64")
	if err := os.WriteFile(path, []byte("unverified-binary"), 0o644); err != nil {
		t.Fatalf("写下载物失败: %v", err)
	}
	sums := map[string]string{
		"tree-linux-amd64": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
	}
	if err := verifyChecksum(path, sums, "tree-darwin-arm64"); err == nil {
		t.Fatal("checksums.txt 缺本资产行应报错，不能跳过校验")
	}
}

func TestPerformUpdateFailsWhenChecksumsMissingAssetLine(t *testing.T) {
	assetName := "tree-" + runtime.GOOS + "-" + runtime.GOARCH
	dir := t.TempDir()
	exe := filepath.Join(dir, "tree")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("写假 exe 失败: %v", err)
	}
	srv := fakeReleaseServer(t, []releaseAsset{
		{Name: assetName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + assetName, Size: 10},
		{Name: updateChecksumName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + updateChecksumName, Size: 10},
	})
	u := newTestUpdater(t, exe, srv.URL)
	u.downloadFile = func(_ context.Context, _, dir string) (string, error) {
		return writeTemp(t, dir, []byte("new-binary"))
	}
	sum := sha256.Sum256([]byte("new-binary"))
	// checksums.txt 合法但不包含当前平台资产行
	u.downloadBytes = func(context.Context, string) ([]byte, error) {
		return []byte(hex.EncodeToString(sum[:]) + "  tree-other-platform\n"), nil
	}

	if _, err := u.PerformUpdate(context.Background()); err == nil {
		t.Fatal("checksums.txt 缺本资产行应中止更新，实际更新成功")
	}
	if got, rerr := os.ReadFile(exe); rerr != nil || string(got) != "old-binary" {
		t.Fatalf("exe 已被替换（读回 err=%v 内容=%q）", rerr, got)
	}
}

// 缺陷 3 复现：按语义化版本，四段数值可比、预发布低于正式版。
func TestCompareVersionSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.11.0-rc1", "v0.11.0", -1},
		{"v0.11.0", "v0.11.0-rc1", 1},
		{"v0.11.0.1", "v0.11.0", 1},
		{"v0.11.0", "v0.11.0.1", -1},
		{"v0.11.0-rc1", "v0.11.0-rc2", -1},
		{"v0.11.0-beta.2", "v0.11.0-beta.11", -1},
		{"v0.11.0", "v0.11.0", 0},
	}
	for _, c := range cases {
		if got := compareVersion(c.a, c.b); got != c.want {
			t.Errorf("compareVersion(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

// 缺陷 5a 复现：CheckUpdate 解锁后读 u.cachedAt，与并发缓存写入构成数据竞争。
func TestCheckUpdateConcurrentNoRace(t *testing.T) {
	var seq atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// 交替成功/失败，令读 cachedAt 的失败分支与写 cachedAt 的成功分支并发。
		if seq.Add(1)%2 == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(releaseInfo{TagName: "v9.9.9", Assets: []releaseAsset{
			{Name: "tree-" + runtime.GOOS + "-" + runtime.GOARCH, Size: 10},
		}})
	}))
	t.Cleanup(srv.Close)
	u := newTestUpdater(t, filepath.Join(t.TempDir(), "tree"), srv.URL)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = u.CheckUpdate(context.Background(), true)
			}
		}()
	}
	wg.Wait()
}

// primeCache 注入一条新鲜缓存（绕过网络），模拟 CheckUpdate 已缓存的判定。
func primeCache(u *updater, info transport.UpdateInfo) {
	u.mu.Lock()
	u.cached = info
	u.cachedAt = time.Now()
	u.mu.Unlock()
}

// 缺陷 6 复现：缓存 HasUpdate=false 但远端已有新版时，用户主动点更新仍应按本次
// fetchRelease 的 release 安装，不得被过期缓存拒掉。
func TestPerformUpdateUsesFetchedReleaseDespiteStaleCache(t *testing.T) {
	assetName := "tree-" + runtime.GOOS + "-" + runtime.GOARCH
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(releaseInfo{TagName: "v9.9.9", Name: "v9.9.9", Assets: []releaseAsset{
			{Name: assetName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + assetName, Size: 10},
		}})
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	exe := filepath.Join(dir, "tree")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("写假 exe 失败: %v", err)
	}
	u := newTestUpdater(t, exe, srv.URL)
	primeCache(u, transport.UpdateInfo{CurrentVersion: "1.0.0", LatestVersion: "1.0.0", HasUpdate: false})
	u.downloadFile = func(_ context.Context, _, dir string) (string, error) {
		return writeTemp(t, dir, []byte("new-binary"))
	}
	res, err := u.PerformUpdate(context.Background())
	if err != nil {
		t.Fatalf("PerformUpdate 失败: %v", err)
	}
	if !res.Updated || res.Version != "v9.9.9" {
		t.Fatalf("应安装远端新版 v9.9.9，实际 %+v", res)
	}
	if hits.Load() != 1 {
		t.Fatalf("应重拉一次 release，实际请求 %d 次", hits.Load())
	}
	if got, rerr := os.ReadFile(exe); rerr != nil || string(got) != "new-binary" {
		t.Fatalf("exe 未替换为新版（读回 err=%v 内容=%q）", rerr, got)
	}
	u.mu.Lock()
	cached := u.cached
	u.mu.Unlock()
	if cached.LatestVersion != "v9.9.9" || cached.HasUpdate {
		t.Fatalf("缓存应与实际安装版本一致，实际 %+v", cached)
	}
}

// 缺陷 6 复现：缓存说有新版，但本次 fetchRelease 拿到的是等于或低于当前版本的 release，
// 必须拒绝安装并明确回报，不得装上旧版。
func TestPerformUpdateRejectsRemoteNotNewerThanCurrent(t *testing.T) {
	assetName := "tree-" + runtime.GOOS + "-" + runtime.GOARCH
	for _, tag := range []string{"v1.0.0", "v0.9.0"} {
		t.Run(tag, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(releaseInfo{TagName: tag, Assets: []releaseAsset{
					{Name: assetName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/" + tag + "/" + assetName, Size: 10},
				}})
			}))
			t.Cleanup(srv.Close)
			dir := t.TempDir()
			exe := filepath.Join(dir, "tree")
			if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
				t.Fatalf("写假 exe 失败: %v", err)
			}
			u := newTestUpdater(t, exe, srv.URL)
			primeCache(u, transport.UpdateInfo{CurrentVersion: "1.0.0", LatestVersion: "v9.9.9", HasUpdate: true})
			var downloads atomic.Int64
			u.downloadFile = func(context.Context, string, string) (string, error) {
				downloads.Add(1)
				return "", fmt.Errorf("不应下载资产")
			}
			res, err := u.PerformUpdate(context.Background())
			if err != nil {
				t.Fatalf("PerformUpdate 失败: %v", err)
			}
			if res.Updated || !res.AlreadyUpToDate || res.Version != "1.0.0" {
				t.Fatalf("远端 %s 不新于当前，应拒绝安装，实际 %+v", tag, res)
			}
			if !strings.Contains(res.Message, "已是最新") && !strings.Contains(res.Message, "不新于当前") {
				t.Fatalf("应明确回报已是最新/远端不新于当前，实际 %q", res.Message)
			}
			if downloads.Load() != 0 {
				t.Fatalf("拒绝安装不应下载资产，实际下载 %d 次", downloads.Load())
			}
			if got, rerr := os.ReadFile(exe); rerr != nil || string(got) != "old-binary" {
				t.Fatalf("exe 不应被替换（读回 err=%v 内容=%q）", rerr, got)
			}
			if _, serr := os.Stat(exe + updateBackupSuffix); !os.IsNotExist(serr) {
				t.Fatalf("拒绝安装不应留下 .backup: %v", serr)
			}
			u.mu.Lock()
			cached := u.cached
			u.mu.Unlock()
			if cached.LatestVersion != tag || cached.HasUpdate {
				t.Fatalf("缓存应按本次 release 刷新，实际 %+v", cached)
			}
		})
	}
}

// 远端为预发布版时，即使 tag 更新也不得安装（与 CheckUpdate 口径一致）。
func TestPerformUpdateRejectsPrerelease(t *testing.T) {
	assetName := "tree-" + runtime.GOOS + "-" + runtime.GOARCH
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(releaseInfo{TagName: "v9.9.9", Prerelease: true, Assets: []releaseAsset{
			{Name: assetName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + assetName, Size: 10},
		}})
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	exe := filepath.Join(dir, "tree")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("写假 exe 失败: %v", err)
	}
	u := newTestUpdater(t, exe, srv.URL)
	var downloads atomic.Int64
	u.downloadFile = func(context.Context, string, string) (string, error) {
		downloads.Add(1)
		return "", fmt.Errorf("不应下载资产")
	}
	res, err := u.PerformUpdate(context.Background())
	if err != nil {
		t.Fatalf("PerformUpdate 失败: %v", err)
	}
	if res.Updated || !res.AlreadyUpToDate || downloads.Load() != 0 {
		t.Fatalf("预发布版应拒绝安装，实际 res=%+v downloads=%d", res, downloads.Load())
	}
}

// 缺陷 5b 复现：缓存残留 v9.9.9，PerformUpdate 实际装的是本次拉到的 v9.9.8，
// 缓存 LatestVersion 应与实际安装版本一致（rel.TagName 口径），不得分叉。
func TestPerformUpdateCachesInstalledTag(t *testing.T) {
	assetName := "tree-" + runtime.GOOS + "-" + runtime.GOARCH
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(releaseInfo{TagName: "v9.9.8", Assets: []releaseAsset{
			{Name: assetName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.8/" + assetName, Size: 10},
		}})
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	exe := filepath.Join(dir, "tree")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("写假 exe 失败: %v", err)
	}
	u := newTestUpdater(t, exe, srv.URL)
	primeCache(u, transport.UpdateInfo{CurrentVersion: "1.0.0", LatestVersion: "v9.9.9", HasUpdate: true})
	u.downloadFile = func(_ context.Context, _, dir string) (string, error) {
		return writeTemp(t, dir, []byte("new-binary"))
	}
	res, err := u.PerformUpdate(context.Background())
	if err != nil {
		t.Fatalf("PerformUpdate 失败: %v", err)
	}
	if res.Version != "v9.9.8" {
		t.Fatalf("实际安装版本应为 v9.9.8，实际 %q", res.Version)
	}
	u.mu.Lock()
	cached := u.cached
	u.mu.Unlock()
	if cached.LatestVersion != "v9.9.8" {
		t.Fatalf("缓存版本应与实际安装版本一致，实际 %q", cached.LatestVersion)
	}
}

// 缺陷复现：GitHub 匿名配额（60 次/小时/IP）用尽时回 403（不是 429），旧实现只报
// 「GitHub API 返回 403」，看不出是限流、何时恢复、能怎么绕，用户只能反复重试。
func TestCheckUpdateReportsRateLimitActionably(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-RateLimit-Limit", "60")
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(20*time.Minute).Unix(), 10))
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"API rate limit exceeded for 1.2.3.4."}`))
	}))
	t.Cleanup(srv.Close)
	u := newTestUpdater(t, filepath.Join(t.TempDir(), "tree"), srv.URL)

	info, err := u.CheckUpdate(context.Background(), true)
	if err != nil {
		t.Fatalf("检查失败只走 Warning，不该回 error: %v", err)
	}
	for _, want := range []string{"限流", "60 次/小时", "分钟后恢复", updateTokenEnv, "rate limit exceeded"} {
		if !strings.Contains(info.Warning, want) {
			t.Fatalf("限流警告应含 %q，实际 %q", want, info.Warning)
		}
	}
}

// 403 但不是限流（如鉴权/权限）时仍要带上回包原因，不能退化成裸状态码。
func TestCheckUpdateReportsForbiddenBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "55")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"Forbidden"}`))
	}))
	t.Cleanup(srv.Close)
	u := newTestUpdater(t, filepath.Join(t.TempDir(), "tree"), srv.URL)
	info, _ := u.CheckUpdate(context.Background(), true)
	if !strings.Contains(info.Warning, "GitHub API 返回 403") || !strings.Contains(info.Warning, "Forbidden") {
		t.Fatalf("非限流失败应带状态码与回包原因，实际 %q", info.Warning)
	}
	if strings.Contains(info.Warning, "限流") {
		t.Fatalf("配额未用尽不能误报限流，实际 %q", info.Warning)
	}
}

// 条件请求：第二次拉取带 If-None-Match，304 不计配额且直接复用上次回包。
func TestFetchReleaseMetaReusesETagOnNotModified(t *testing.T) {
	const etag = `W/"rel-etag"`
	var requests, notModified int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("If-None-Match") == etag {
			notModified++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", etag)
		_ = json.NewEncoder(w).Encode(releaseInfo{
			TagName: "v9.9.9",
			Assets:  []releaseAsset{{Name: "tree-" + runtime.GOOS + "-" + runtime.GOARCH, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/x", Size: 10}},
		})
	}))
	t.Cleanup(srv.Close)
	u := newTestUpdater(t, filepath.Join(t.TempDir(), "tree"), srv.URL)

	for i := 0; i < 2; i++ {
		info, err := u.CheckUpdate(context.Background(), true)
		if err != nil {
			t.Fatalf("第 %d 次 CheckUpdate 出错: %v", i+1, err)
		}
		if info.Warning != "" || !info.HasUpdate || info.LatestVersion != "v9.9.9" {
			t.Fatalf("第 %d 次结果不对: %+v", i+1, info)
		}
	}
	if requests != 2 || notModified != 1 {
		t.Fatalf("第二次应带 If-None-Match 命中 304，实际 requests=%d notModified=%d", requests, notModified)
	}
}

// 自建清单（update.tree.xcrong.me）挂了/5xx 时不能连带更新检查一起挂，要回退 GitHub 直连。
func TestCheckUpdateFallsBackToGitHubWhenManifestFails(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"message":"上游不可达"}`))
	}))
	t.Cleanup(primary.Close)
	fallback := fakeReleaseServer(t, []releaseAsset{
		{Name: "tree-" + runtime.GOOS + "-" + runtime.GOARCH, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/x", Size: 10},
	})
	u := newTestUpdater(t, filepath.Join(t.TempDir(), "tree"), primary.URL)
	u.releaseFallback = fallback.URL

	info, err := u.CheckUpdate(context.Background(), true)
	if err != nil {
		t.Fatalf("CheckUpdate 出错: %v", err)
	}
	if info.Warning != "" || !info.HasUpdate || info.LatestVersion != "v9.9.9" {
		t.Fatalf("主清单失败应回退直连并拿到结果，实际 %+v", info)
	}
}

// 两边都失败时警告要同时给出两边原因，不能只报主清单那个难懂的回包。
func TestCheckUpdateReportsBothManifestAndFallbackFailures(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"message":"上游不可达"}`))
	}))
	t.Cleanup(primary.Close)
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
	}))
	t.Cleanup(fallback.Close)
	u := newTestUpdater(t, filepath.Join(t.TempDir(), "tree"), primary.URL)
	u.releaseFallback = fallback.URL

	info, _ := u.CheckUpdate(context.Background(), true)
	for _, want := range []string{"502", "回退 GitHub 直连也失败", "限流"} {
		if !strings.Contains(info.Warning, want) {
			t.Fatalf("两边都失败时警告应含 %q，实际 %q", want, info.Warning)
		}
	}
}
