package updater

import (
	"context"
	"encoding/json"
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

// fakeReleaseServer 返回固定 release JSON 的测试服务。
func fakeReleaseServer(t *testing.T, assets []ReleaseAsset) *httptest.Server {
	t.Helper()
	rel := ReleaseInfo{TagName: "v9.9.9", Name: "v9.9.9", Assets: assets}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rel)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newTestUpdater 拼一个更新到假 exe 的 Updater：网络与环境判定换成注入口，
// 判定/替换逻辑本身走生产代码。
func newTestUpdater(t *testing.T, exe, releaseURL string) *Updater {
	t.Helper()
	u := New("1.0.0")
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

// primeCache 注入一条新鲜缓存（绕过网络），模拟 CheckUpdate 已缓存的判定。
func primeCache(u *Updater, info transport.UpdateInfo) {
	u.mu.Lock()
	u.cached = info
	u.cachedAt = time.Now()
	u.mu.Unlock()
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
		_ = json.NewEncoder(w).Encode(ReleaseInfo{TagName: "v9.9.9", Assets: []ReleaseAsset{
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
		_ = json.NewEncoder(w).Encode(ReleaseInfo{
			TagName: "v9.9.9",
			Assets:  []ReleaseAsset{{Name: "tree-" + runtime.GOOS + "-" + runtime.GOARCH, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/x", Size: 10}},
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
	fallback := fakeReleaseServer(t, []ReleaseAsset{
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
