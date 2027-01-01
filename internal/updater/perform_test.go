package updater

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
	"strings"
	"sync/atomic"
	"testing"

	"github.com/xcrong/tree/internal/apicontract"
)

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
			srv := fakeReleaseServer(t, []ReleaseAsset{
				{Name: assetName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + assetName, Size: 10},
				{Name: updateChecksumName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + updateChecksumName, Size: 10},
			})
			u := newTestUpdater(t, exe, srv.URL)
			u.downloadFile = func(_ context.Context, _, dir string, _ func(int64, int64)) (string, error) {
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

func TestPerformUpdateFailsWhenChecksumsMissingAssetLine(t *testing.T) {
	assetName := "tree-" + runtime.GOOS + "-" + runtime.GOARCH
	dir := t.TempDir()
	exe := filepath.Join(dir, "tree")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("写假 exe 失败: %v", err)
	}
	srv := fakeReleaseServer(t, []ReleaseAsset{
		{Name: assetName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + assetName, Size: 10},
		{Name: updateChecksumName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + updateChecksumName, Size: 10},
	})
	u := newTestUpdater(t, exe, srv.URL)
	u.downloadFile = func(_ context.Context, _, dir string, _ func(int64, int64)) (string, error) {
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

// 缺陷 6 复现：缓存 HasUpdate=false 但远端已有新版时，用户主动点更新仍应按本次
// fetchRelease 的 release 安装，不得被过期缓存拒掉。
func TestPerformUpdateUsesFetchedReleaseDespiteStaleCache(t *testing.T) {
	assetName := "tree-" + runtime.GOOS + "-" + runtime.GOARCH
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ReleaseInfo{TagName: "v9.9.9", Name: "v9.9.9", Assets: []ReleaseAsset{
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
	primeCache(u, apicontract.UpdateInfo{CurrentVersion: "1.0.0", LatestVersion: "1.0.0", HasUpdate: false})
	u.downloadFile = func(_ context.Context, _, dir string, _ func(int64, int64)) (string, error) {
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
				_ = json.NewEncoder(w).Encode(ReleaseInfo{TagName: tag, Assets: []ReleaseAsset{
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
			primeCache(u, apicontract.UpdateInfo{CurrentVersion: "1.0.0", LatestVersion: "v9.9.9", HasUpdate: true})
			var downloads atomic.Int64
			u.downloadFile = func(context.Context, string, string, func(int64, int64)) (string, error) {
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
		_ = json.NewEncoder(w).Encode(ReleaseInfo{TagName: "v9.9.9", Prerelease: true, Assets: []ReleaseAsset{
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
	u.downloadFile = func(context.Context, string, string, func(int64, int64)) (string, error) {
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
		_ = json.NewEncoder(w).Encode(ReleaseInfo{TagName: "v9.9.8", Assets: []ReleaseAsset{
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
	primeCache(u, apicontract.UpdateInfo{CurrentVersion: "1.0.0", LatestVersion: "v9.9.9", HasUpdate: true})
	u.downloadFile = func(_ context.Context, _, dir string, _ func(int64, int64)) (string, error) {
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
