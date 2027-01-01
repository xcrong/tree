package updater

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// 下载进度：回调字节落进进度快照，成功终态 done/100%；
// 请求 context 已取消（前端断开）也不得取消下载——更新是服务端长任务。
func TestPerformUpdateProgressAndDetachedContext(t *testing.T) {
	assetName := "tree-" + runtime.GOOS + "-" + runtime.GOARCH
	dir := t.TempDir()
	exe := filepath.Join(dir, "tree")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("写假 exe 失败: %v", err)
	}
	srv := fakeReleaseServer(t, []ReleaseAsset{
		{Name: assetName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + assetName, Size: 100},
	})
	u := newTestUpdater(t, exe, srv.URL)
	if got := u.UpdateProgress(); got.Phase != "idle" {
		t.Fatalf("初始进度应 idle，实际 %+v", got)
	}
	var midPhase string
	var midPercent int
	u.downloadFile = func(ctx context.Context, _, dir string, onProgress func(int64, int64)) (string, error) {
		if ctx.Err() != nil {
			return "", fmt.Errorf("下载 context 不应随请求取消: %w", ctx.Err())
		}
		onProgress(40, 100)
		mid := u.UpdateProgress()
		midPhase, midPercent = mid.Phase, mid.Percent
		onProgress(100, 100)
		return writeTemp(t, dir, []byte("new-binary"))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 模拟前端已断开：请求 context 取消
	res, err := u.PerformUpdate(ctx)
	if err != nil {
		t.Fatalf("请求取消不应拖垮更新: %v", err)
	}
	if !res.Updated {
		t.Fatalf("应更新成功，实际 %+v", res)
	}
	if midPhase != "downloading" || midPercent != 40 {
		t.Fatalf("下载中进度应 downloading/40%%，实际 %s/%d%%", midPhase, midPercent)
	}
	if got := u.UpdateProgress(); got.Phase != "done" || got.Percent != 100 {
		t.Fatalf("终态应 done/100%%，实际 %+v", got)
	}
}

// 下载失败落 failed 终态并带原因，前端轮询能看到明确失败而非一直转圈。
func TestPerformUpdateFailureProgress(t *testing.T) {
	assetName := "tree-" + runtime.GOOS + "-" + runtime.GOARCH
	dir := t.TempDir()
	exe := filepath.Join(dir, "tree")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("写假 exe 失败: %v", err)
	}
	srv := fakeReleaseServer(t, []ReleaseAsset{
		{Name: assetName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + assetName, Size: 100},
	})
	u := newTestUpdater(t, exe, srv.URL)
	u.downloadFile = func(_ context.Context, _, _ string, onProgress func(int64, int64)) (string, error) {
		onProgress(10, 100)
		return "", fmt.Errorf("下载写入失败: boom")
	}
	if _, err := u.PerformUpdate(context.Background()); err == nil {
		t.Fatal("下载失败应报错")
	}
	got := u.UpdateProgress()
	if got.Phase != "failed" || got.Downloaded != 10 || got.Error == "" {
		t.Fatalf("失败进度应 failed/已下载10/带原因，实际 %+v", got)
	}
}
