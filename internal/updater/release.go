package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	updateRepo       = "xcrong/tree"
	updateAPITimeout = 30 * time.Second
	updateTokenEnv   = "UPDATE_GITHUB_TOKEN"
	updateUA         = "TreeAgent-Updater"
	updateReleaseAPI = "https://api.github.com/repos/" + updateRepo + "/releases/latest"
	// updateManifestDefault 是自建更新清单（workers/tree-update）：边缘缓存 GitHub API 的
	// release JSON，命中缓存时不跑 Worker、不打 api.github.com，避开共享出口 IP 的 60 次/
	// 小时匿名限流；不可用时回退 updateReleaseAPI 直连。
	updateManifestDefault = "https://update.tree.xcrong.me/latest"
	updateManifestEnv     = "UPDATE_MANIFEST_URL"
	updateAccept          = "application/vnd.github+json"
)

// ReleaseAsset 是 GitHub releases/latest 下单个资产的最小子集。
type ReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// ReleaseInfo 是 GitHub releases/latest 回包的最小子集。
type ReleaseInfo struct {
	TagName     string         `json:"tag_name"`
	Name        string         `json:"name"`
	Body        string         `json:"body"`
	HTMLURL     string         `json:"html_url"`
	PublishedAt string         `json:"published_at"`
	Prerelease  bool           `json:"prerelease"`
	Draft       bool           `json:"draft"`
	Assets      []ReleaseAsset `json:"assets"`
}

// fetchReleaseMeta 拉 latest release 元数据：先打主清单（默认自建 Worker），失败再回退
// GitHub 直连；带 If-None-Match 条件请求，304 直接复用上次回包（不计限流配额）。
func (u *Updater) fetchReleaseMeta(ctx context.Context) (ReleaseInfo, error) {
	u.mu.Lock()
	etag := u.lastETag
	u.mu.Unlock()
	rel, err := u.fetchReleaseFrom(ctx, u.releaseAPI, etag)
	if err == nil {
		return rel, nil
	}
	if u.releaseFallback == "" || u.releaseFallback == u.releaseAPI {
		return ReleaseInfo{}, err
	}
	rel, ferr := u.fetchReleaseFrom(ctx, u.releaseFallback, etag)
	if ferr != nil {
		return ReleaseInfo{}, fmt.Errorf("%w；回退 GitHub 直连也失败：%v", err, ferr)
	}
	return rel, nil
}

// fetchReleaseFrom 打一个清单地址拉 release JSON，成功时刷新 lastRel/lastETag。
func (u *Updater) fetchReleaseFrom(ctx context.Context, api, etag string) (ReleaseInfo, error) {
	var rel ReleaseInfo
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
	if err != nil {
		return rel, err
	}
	req.Header.Set("Accept", updateAccept)
	req.Header.Set("User-Agent", updateUA+"/"+u.current)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if tok := strings.TrimSpace(os.Getenv(updateTokenEnv)); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	client := &http.Client{Timeout: updateAPITimeout}
	resp, err := client.Do(req)
	if err != nil {
		return rel, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		u.mu.Lock()
		last, ok := u.lastRel, u.lastETag != ""
		u.mu.Unlock()
		if !ok {
			return rel, fmt.Errorf("清单返回 304，但无本地 release 缓存可复用")
		}
		return last, nil
	}
	if resp.StatusCode != http.StatusOK {
		return rel, releaseStatusError(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return rel, fmt.Errorf("解析 release 失败：%w", err)
	}
	u.mu.Lock()
	u.lastRel, u.lastETag = rel, strings.TrimSpace(resp.Header.Get("ETag"))
	u.mu.Unlock()
	return rel, nil
}

// releaseStatusError 把非 200 回包翻成可读错误。GitHub 对「匿名调用超额（60 次/小时/IP）」
// 回 403 而不是 429，原因只写在回包 JSON 里；只看状态码会把限流误报成鉴权/权限问题。
func releaseStatusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	msg := truncateOneLine(string(body), 160)
	rateLimited := resp.StatusCode == http.StatusTooManyRequests ||
		strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining")) == "0"
	if !rateLimited {
		if msg != "" {
			return fmt.Errorf("GitHub API 返回 %d：%s", resp.StatusCode, msg)
		}
		return fmt.Errorf("GitHub API 返回 %d", resp.StatusCode)
	}
	limit := strings.TrimSpace(resp.Header.Get("X-RateLimit-Limit"))
	if limit == "" {
		limit = "60"
	}
	wait := ""
	if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		if d := time.Until(time.Unix(reset, 0)); d > 0 {
			wait = fmt.Sprintf("，约 %d 分钟后恢复", int(d.Minutes())+1)
		}
	}
	return fmt.Errorf("GitHub API 限流：出口 IP 匿名配额已用尽（%s 次/小时）%s；可设置 %s 提高配额，或稍后重试（原始回包：%s）",
		limit, wait, updateTokenEnv, msg)
}

// truncateOneLine 压掉回包里的换行并按字符截断（防超长回包把错误文案冲掉）。
func truncateOneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "…"
	}
	return s
}
