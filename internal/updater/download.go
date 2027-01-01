package updater

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	updateDlTimeout  = 10 * time.Minute
	updateTmpPattern = ".tree-update-*"
	// updateMaxBytes 是单次下载上限（200MB）。
	updateMaxBytes int64 = 200 << 20
)

// hostOnly 小写并剥掉端口/中括号，统一比较口径。
func hostOnly(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if noPort, _, err := net.SplitHostPort(h); err == nil {
		h = noPort
	} else if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1] // 带中括号但未带端口的 IPv6 字面量
	}
	return h
}

// allowedDownloadHost 静态白名单：仅 github.com 与 objects.githubusercontent.com
// 及其子域（防 SSRF，其余 host 拒绝）。
func allowedDownloadHost(host string) bool {
	h := hostOnly(host)
	if h == "" {
		return false
	}
	if h == "github.com" || strings.HasSuffix(h, ".github.com") {
		return true
	}
	if h == "objects.githubusercontent.com" || strings.HasSuffix(h, ".objects.githubusercontent.com") {
		return true
	}
	return false
}

// manifestHost 主清单 host（默认自建 Worker；UPDATE_MANIFEST_URL 覆盖时取它自己的 host）：
// 清单里的资产 URL 被 Worker 改写成同域 /download/...，下载白名单得放行这一域。
func manifestHost() string {
	base := strings.TrimSpace(os.Getenv(updateManifestEnv))
	if base == "" {
		base = updateManifestDefault
	}
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// downloadHostAllowed 下载白名单：GitHub 静态域 + 主清单同域（仅这两类，其余仍拒）。
func downloadHostAllowed(host string) bool {
	if allowedDownloadHost(host) {
		return true
	}
	mh := manifestHost()
	return mh != "" && hostOnly(host) == mh
}

// downloadClient 带跳转白名单校验的下载 client（每次跳转都验 host）。
func downloadClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, _ []*http.Request) error {
			if !downloadHostAllowed(req.URL.Host) {
				return fmt.Errorf("下载跳转 host 不在白名单: %s", req.URL.Host)
			}
			return nil
		},
	}
}

// doDownload 校验并发出下载请求（Parse/https/白名单/host/UA/Do/状态），成功回 resp（调用方关 Body）。
// 重定向白名单校验保留在 downloadClient 处，每跳复验不短路。
func doDownload(ctx context.Context, rawURL string, timeout time.Duration) (*http.Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("下载地址非法: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return nil, fmt.Errorf("下载地址须为 https: %s", u.Host)
	}
	if !downloadHostAllowed(u.Host) {
		return nil, fmt.Errorf("下载 host 不在白名单: %s", u.Host)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", updateUA)
	resp, err := downloadClient(timeout).Do(req)
	if err != nil {
		return nil, fmt.Errorf("下载失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("下载返回 %d", resp.StatusCode)
	}
	return resp, nil
}

// progressWriter 边写边报已下载字节：每跨 256KB 报一次（末尾由调用方补报全量），
// 免得每 32KB 一次回调把进度锁打热；onProgress 为 nil 时纯透传。
type progressWriter struct {
	w          io.Writer
	total      int64
	written    int64
	reported   int64
	onProgress func(downloaded, total int64)
}

func (pw *progressWriter) Write(p []byte) (int, error) {
	n, err := pw.w.Write(p)
	pw.written += int64(n)
	if pw.onProgress != nil && pw.written-pw.reported >= 256<<10 {
		pw.reported = pw.written
		pw.onProgress(pw.written, pw.total)
	}
	return n, err
}

// downloadFile 下载 url 到 dir 下临时文件（.tree-update-*，保证同文件系统可 rename），
// 限 200MB，https 且白名单 host，返回落盘路径。onProgress 报 (已下载, 总大小)，
// 总大小取 Content-Length（未知为 0），下载完成补报一次全量。
func downloadFile(ctx context.Context, rawURL, dir string, onProgress func(downloaded, total int64)) (string, error) {
	resp, err := doDownload(ctx, rawURL, updateDlTimeout)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	f, err := os.CreateTemp(dir, updateTmpPattern)
	if err != nil {
		return "", fmt.Errorf("建临时文件失败: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()
	pw := &progressWriter{w: f, total: resp.ContentLength, onProgress: onProgress}
	if onProgress != nil {
		onProgress(0, resp.ContentLength)
	}
	n, err := io.Copy(pw, io.LimitReader(resp.Body, updateMaxBytes+1))
	if err == nil && onProgress != nil {
		onProgress(n, resp.ContentLength)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("下载写入失败: %w", err)
	}
	if n > updateMaxBytes {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("更新包超过 200MB 上限")
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("下载落盘失败: %w", err)
	}
	return f.Name(), nil
}

// downloadBytes 小文件下载（checksums.txt 用，同样走白名单+上限）。
// 读入至多 1MB，超限报错：旧实现默默截断，截断后漏掉本资产行会被 verifyChecksum
// 当成“无此行”跳过，与 checksums 下载失败同类的 fail-open。
func downloadBytes(ctx context.Context, rawURL string) ([]byte, error) {
	resp, err := doDownload(ctx, rawURL, updateAPITimeout)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const maxBytes = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取响应失败: %w", err)
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("响应超过 %d 字节上限", maxBytes)
	}
	return data, nil
}
