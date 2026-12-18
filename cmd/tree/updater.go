// 在线更新：transport.Updater 的 main 侧实现。
//
// 对标 sub2api 已定稿，tree 适配点：单二进制（release tag 内嵌 web/dist），
// 替换正在跑的二进制即完成更新，无需动前端产物。
// 当前 release 资产是裸二进制（无 tar.gz、无 checksums.txt）：
// updater 兼容裸二进制直装，也能解 .tar.gz（取包内单个可执行文件），
// checksums.txt 有则必须验（下载/解析失败即中止，不装未校验的二进制），无则跳过（本轮不动 release.yml）。
package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xcrong/tree/internal/transport"
	"github.com/xcrong/tree/internal/version"
)

const (
	updateRepo         = "xcrong/tree"
	updateCacheTTL     = 20 * time.Minute
	updateAPITimeout   = 30 * time.Second
	updateDlTimeout    = 10 * time.Minute
	updateTokenEnv     = "UPDATE_GITHUB_TOKEN"
	updateBackupSuffix = ".backup"
	updateTmpPattern   = ".tree-update-*"
	updateDevErr       = "开发模式不支持在线更新（检测到 go-build 或临时目录，请手动构建替换）"
	updateUA           = "TreeAgent-Updater"
	updateReleaseAPI   = "https://api.github.com/repos/" + updateRepo + "/releases/latest"
	updateAccept       = "application/vnd.github+json"
	updateAlreadyMsg   = "已是最新版，无需更新"
	updateChecksumName = "checksums.txt"
	updateRestartDelay = 500 * time.Millisecond
)

// updateMaxBytes 是单次下载 / 解包上限（200MB）。变量而非 const：
// 单测临时调小以构造“压缩后很小、解压后超上限”的包，不写 200MB 真实数据。
var updateMaxBytes int64 = 200 << 20

// releaseAsset 是 GitHub releases/latest 下单个资产的最小子集。
type releaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// releaseInfo 是 GitHub releases/latest 回包的最小子集。
type releaseInfo struct {
	TagName     string         `json:"tag_name"`
	Name        string         `json:"name"`
	Body        string         `json:"body"`
	HTMLURL     string         `json:"html_url"`
	PublishedAt string         `json:"published_at"`
	Prerelease  bool           `json:"prerelease"`
	Draft       bool           `json:"draft"`
	Assets      []releaseAsset `json:"assets"`
}

// updater 实现 transport.Updater：内存缓存（mutex+时间戳）+ 原地替换。
type updater struct {
	current  string
	mu       sync.Mutex
	cached   transport.UpdateInfo
	cachedAt time.Time
	// prepareRestart 是重启前进行中工作的收尾回调（main 注入 engine.PrepareRestart）：
	// 取消在跑 loop、标 interrupted、Sync 落盘后才 Exec，交接给新进程 ResumeInterrupted 续跑。
	// nil 时退化为直接重启（单测裸建路径）。
	prepareRestart func() error
	// abortRestart 在 doRestart 返回（unix Exec 失败、进程继续存活）时回滚收尾：
	// 清引擎拒收标志并续跑已中断 Thread（main 注入 engine.AbortRestart）。nil=无回滚。
	abortRestart func()

	// 测试注入点（替换外部依赖与环境判定，判定/替换逻辑本身不替换）：
	// newUpdater 填生产默认实现，单测按需覆盖。
	releaseAPI    string                                                        // releases/latest 地址
	downloadFile  func(ctx context.Context, rawURL, dir string) (string, error) // 主资产下载
	downloadBytes func(ctx context.Context, rawURL string) ([]byte, error)      // 小文件下载（checksums.txt）
	locateExe     func() (string, error)                                        // 定位被替换二进制
	isDevExe      func(exe string) bool                                         // 开发模式守卫
}

// newUpdater 组装更新器（currentVersion 传 version.Version）。
func newUpdater(current string) *updater {
	if strings.TrimSpace(current) == "" {
		current = version.Version
	}
	return &updater{
		current:       strings.TrimSpace(current),
		releaseAPI:    updateReleaseAPI,
		downloadFile:  downloadFile,
		downloadBytes: downloadBytes,
		locateExe:     locateExecutable,
		isDevExe:      isDevBinary,
	}
}

// CheckUpdate 查更新：非 force 读内存缓存（20 分钟）；失败先回缓存带 Warning，
// 再失败回 hasUpdate=false 带 Warning。prerelease/draft 视为无可用更新。
func (u *updater) CheckUpdate(ctx context.Context, force bool) (transport.UpdateInfo, error) {
	u.mu.Lock()
	cached, fresh := u.cached, time.Since(u.cachedAt) < updateCacheTTL && !u.cachedAt.IsZero()
	u.mu.Unlock()
	if !force && fresh {
		out := cached
		out.Cached = true
		return out, nil
	}
	info, err := u.fetchLatest(ctx)
	if err != nil {
		if !u.cachedAt.IsZero() {
			out := cached
			out.Cached = true
			out.Warning = "更新检查失败，已回退缓存：" + err.Error()
			return out, nil
		}
		return transport.UpdateInfo{
			CurrentVersion: u.current, HasUpdate: false,
			CanRollback: exeBackupExists(), Warning: "更新检查失败：" + err.Error(),
		}, nil
	}
	u.mu.Lock()
	u.cached, u.cachedAt = info, time.Now()
	u.mu.Unlock()
	return info, nil
}

// fetchReleaseMeta 拉 releases/latest 全量（网络错误原文返回，判定层自行包装）。
func (u *updater) fetchReleaseMeta(ctx context.Context) (releaseInfo, error) {
	var rel releaseInfo
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.releaseAPI, nil)
	if err != nil {
		return rel, err
	}
	req.Header.Set("Accept", updateAccept)
	req.Header.Set("User-Agent", updateUA+"/"+u.current)
	if tok := strings.TrimSpace(os.Getenv(updateTokenEnv)); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	client := &http.Client{Timeout: updateAPITimeout}
	resp, err := client.Do(req)
	if err != nil {
		return rel, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return rel, fmt.Errorf("GitHub API 返回 %d", resp.StatusCode)
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 2<<20))
	if err := dec.Decode(&rel); err != nil {
		return rel, fmt.Errorf("解析 release 失败：%w", err)
	}
	return rel, nil
}

// fetchLatest 拉 releases/latest 并组装 UpdateInfo（纯网络+判定，无缓存读写）。
func (u *updater) fetchLatest(ctx context.Context) (transport.UpdateInfo, error) {
	base := transport.UpdateInfo{CurrentVersion: u.current, CanRollback: exeBackupExists()}
	rel, err := u.fetchReleaseMeta(ctx)
	if err != nil {
		base.Warning = "更新检查失败：" + err.Error()
		return base, err
	}
	base.LatestVersion = strings.TrimSpace(rel.TagName)
	base.ReleaseName = rel.Name
	base.ReleaseBody = rel.Body
	base.ReleaseURL = rel.HTMLURL
	base.PublishedAt = rel.PublishedAt
	if rel.Prerelease || rel.Draft {
		base.HasUpdate = false
		base.Warning = "远端为预发布/草稿版本，暂无可用更新"
		return base, nil
	}
	if _, err := matchAsset(rel.Assets, runtime.GOOS, runtime.GOARCH); err != nil {
		base.HasUpdate = false
		base.Warning = err.Error()
		return base, nil
	}
	base.HasUpdate = compareVersion(base.LatestVersion, u.current) > 0
	return base, nil
}

// PerformUpdate 下载对版资产并原子替换（保留 .backup）。无更新时回
// {AlreadyUpToDate:true} 由 transport 回 200（不 500）。
func (u *updater) PerformUpdate(ctx context.Context) (transport.UpdateResult, error) {
	info, err := u.CheckUpdate(ctx, false)
	if err != nil {
		return transport.UpdateResult{}, err
	}
	if info.Warning != "" && info.LatestVersion == "" {
		return transport.UpdateResult{}, fmt.Errorf("%s", info.Warning)
	}
	if !info.HasUpdate {
		msg := updateAlreadyMsg
		if info.Warning != "" {
			msg = info.Warning
		}
		return transport.UpdateResult{Updated: false, AlreadyUpToDate: true, Version: u.current, Message: msg}, nil
	}
	rel, err := u.fetchRelease(ctx)
	if err != nil {
		return transport.UpdateResult{}, err
	}
	asset, err := matchAsset(rel.Assets, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return transport.UpdateResult{}, err
	}
	exe, err := u.locateExe()
	if err != nil {
		return transport.UpdateResult{}, err
	}
	if u.isDevExe(exe) {
		return transport.UpdateResult{}, fmt.Errorf("%s", updateDevErr)
	}
	dir := filepath.Dir(exe)
	dl, err := u.downloadFile(ctx, asset.BrowserDownloadURL, dir)
	if err != nil {
		return transport.UpdateResult{}, err
	}
	defer os.Remove(dl) // 成功路径 rename 后文件已不在，失败路径清残留
	// 三态：present=false 才允许跳过校验；下载/解析失败直接中止，不得 fail-open。
	sums, present, err := u.fetchChecksums(ctx, rel)
	if err != nil {
		return transport.UpdateResult{}, err
	}
	if present {
		if err := verifyChecksum(dl, sums, asset.Name); err != nil {
			return transport.UpdateResult{}, err
		}
	}
	newBin := dl
	isTarball := strings.HasSuffix(strings.ToLower(asset.Name), ".tar.gz")
	if isTarball {
		extracted, err := extractSingleBinary(dl, dir)
		if err != nil {
			return transport.UpdateResult{}, err
		}
		defer os.Remove(extracted) // 成功 rename 后路径已不在，no-op
		newBin = extracted
	}
	if err := os.Chmod(newBin, 0o755); err != nil {
		return transport.UpdateResult{}, fmt.Errorf("chmod 新二进制失败: %w", err)
	}
	backup := exe + updateBackupSuffix
	_ = os.Remove(backup) // 先删旧 backup
	if err := os.Rename(exe, backup); err != nil {
		return transport.UpdateResult{}, fmt.Errorf("备份当前二进制失败: %w", err)
	}
	if err := os.Rename(newBin, exe); err != nil {
		_ = os.Rename(backup, exe) // 第二步失败恢复 backup
		return transport.UpdateResult{}, fmt.Errorf("替换新二进制失败，已恢复备份: %w", err)
	}
	// 成功保留 .backup 供回滚；刷新缓存版本号口径
	u.mu.Lock()
	u.cached.LatestVersion = info.LatestVersion
	u.cached.HasUpdate = false
	u.cached.CanRollback = true
	u.cachedAt = time.Now()
	u.mu.Unlock()
	return transport.UpdateResult{
		Updated: true, Version: strings.TrimSpace(rel.TagName),
		Message: "更新成功，正在重启",
	}, nil
}

// Rollback 把 .backup 原子换回（当前 exe 可丢弃不保留，避免链式混乱）。
// 无 .backup 包 transport.ErrNoBackup，transport 按哨兵判 409。
func (u *updater) Rollback(_ context.Context) (transport.UpdateResult, error) {
	exe, err := u.locateExe()
	if err != nil {
		return transport.UpdateResult{}, err
	}
	backup := exe + updateBackupSuffix
	if _, err := os.Stat(backup); err != nil {
		return transport.UpdateResult{}, fmt.Errorf("%w", transport.ErrNoBackup)
	}
	if runtime.GOOS == "windows" {
		// Windows rename 不覆盖已存在目标，先删当前 exe。
		if err := os.Remove(exe); err != nil && !os.IsNotExist(err) {
			return transport.UpdateResult{}, fmt.Errorf("回滚清理当前二进制失败: %w", err)
		}
	}
	if err := os.Rename(backup, exe); err != nil {
		return transport.UpdateResult{}, fmt.Errorf("回滚替换失败: %w", err)
	}
	_ = os.Chmod(exe, 0o755)
	return transport.UpdateResult{
		Updated: true, Version: readBinaryVersion(exe), Message: "已回滚到上版，正在重启",
	}, nil
}

// SetPrepareRestart 注入重启前收尾回调（main 组装时调一次，engine.PrepareRestart）。
func (u *updater) SetPrepareRestart(fn func() error) { u.prepareRestart = fn }

// SetAbortRestart 注入 Exec 失败回滚回调（main 组装时调一次，engine.AbortRestart）。
func (u *updater) SetAbortRestart(fn func()) { u.abortRestart = fn }

// abortPrepare 回滚重启收尾（仅 prepare 已执行且进程未被换掉时调）：nil 安全。
func (u *updater) abortPrepare() {
	if u.abortRestart != nil {
		u.abortRestart()
	}
}

// ScheduleRestart 起 goroutine 睡 500ms 后原地重启（unix 原地 exec /
// windows 直接退出靠手动拉起），调用方先写完 200 响应再调。
// 重启前先 prepareRestart 收尾进行中 Thread（标 interrupted＋落盘），
// 新进程启动恢复时 ResumeInterrupted 续跑；收尾失败只记日志仍重启
// （停在已取消状态更糟；收尾失败仅 Sync 首错，逐 Thread 标记已单独落盘）。
func (u *updater) ScheduleRestart() {
	go func() {
		time.Sleep(updateRestartDelay)
		if u.prepareRestart != nil {
			if err := u.prepareRestart(); err != nil {
				slog.Error("重启收尾落盘失败，仍继续重启", "err", err)
			}
		}
		exe, err := locateExecutable()
		if err != nil {
			slog.Error("重启定位二进制失败", "err", err)
			u.abortPrepare()
			return
		}
		doRestart(exe)
		// unix 下能返回到这里只有 syscall.Exec 失败（已记日志）：进程继续存活，回滚重启收尾。
		// windows doRestart 直接 os.Exit，永远到不了这里。
		u.abortPrepare()
	}()
}

// fetchRelease 重拉 releases/latest 全量（PerformUpdate 换包用），与 fetchLatest 共用 fetchReleaseMeta。
func (u *updater) fetchRelease(ctx context.Context) (releaseInfo, error) {
	return u.fetchReleaseMeta(ctx)
}

// fetchChecksums 拉 release 内 checksums.txt，返回三态（不再用 nil,nil 混表两种意思）：
//   - present=false, err=nil：release 确实没有 checksums.txt 资产，调用方可跳过校验；
//   - present=true,  err=nil：已解析出至少一条合法校验和，调用方必须校验；
//   - err!=nil：资产存在但下载/解析失败，必须中止更新（不得退化成“无校验文件”跳过）。
func (u *updater) fetchChecksums(ctx context.Context, rel releaseInfo) (map[string]string, bool, error) {
	for _, a := range rel.Assets {
		if strings.ToLower(strings.TrimSpace(a.Name)) != updateChecksumName {
			continue
		}
		data, err := u.downloadBytes(ctx, a.BrowserDownloadURL)
		if err != nil {
			return nil, false, fmt.Errorf("下载 %s 失败，拒绝安装未校验的更新: %w", updateChecksumName, err)
		}
		sums := parseChecksums(data)
		if len(sums) == 0 {
			return nil, false, fmt.Errorf("%s 解析失败：无合法校验和行，拒绝安装未校验的更新", updateChecksumName)
		}
		return sums, true, nil
	}
	return nil, false, nil
}

// ---------- 纯函数（单测覆盖） ----------

// compareVersion 三段数字比大小：去 `v` 前缀，等长补零，非法段回 0。
// 返回 1(a>b)/0(相等)/-1(a<b)。
func compareVersion(a, b string) int {
	pa := splitVersion(a)
	pb := splitVersion(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] > pb[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

func splitVersion(v string) [3]int {
	var out [3]int
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	parts := strings.Split(v, ".")
	for i := 0; i < 3 && i < len(parts); i++ {
		n, err := strconv.Atoi(strings.TrimSpace(parts[i]))
		if err != nil || n < 0 {
			n = 0
		}
		out[i] = n
	}
	return out
}

// normalizeAssetName 归一化资产名：小写、`_` 统一为 `-`。
func normalizeAssetName(s string) string {
	return strings.ReplaceAll(strings.ToLower(s), "_", "-")
}

// matchAsset 在 release 资产中找同时含 goos 与 goarch 的项：
// 大小写/`-`/`_` 不敏感；.tar.gz 优先于裸二进制；同类取 size>0 第一个；
// 无命中回中文错（含当前平台）。
func matchAsset(assets []releaseAsset, goos, goarch string) (releaseAsset, error) {
	wantOS := normalizeAssetName(goos)
	wantArch := normalizeAssetName(goarch)
	var bare []releaseAsset
	var packed []releaseAsset
	for _, a := range assets {
		if a.Size <= 0 {
			continue
		}
		norm := normalizeAssetName(a.Name)
		if !strings.Contains(norm, wantOS) || !strings.Contains(norm, wantArch) {
			continue
		}
		if strings.HasSuffix(norm, ".tar.gz") {
			packed = append(packed, a)
		} else {
			bare = append(bare, a)
		}
	}
	if len(packed) > 0 {
		return packed[0], nil
	}
	if len(bare) > 0 {
		return bare[0], nil
	}
	return releaseAsset{}, fmt.Errorf("当前平台 %s/%s 暂无可用更新资产", goos, goarch)
}

// parseChecksums 解析 `sha256  文件名` 行式（BSD `-`/`*` 前缀兼容），
// 回 文件名->小写 hex；非法行跳过。
func parseChecksums(data []byte) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum, name := strings.ToLower(fields[0]), fields[len(fields)-1]
		name = strings.TrimPrefix(name, "*")
		if len(sum) != 64 {
			continue
		}
		if _, err := hex.DecodeString(sum); err != nil {
			continue
		}
		out[name] = sum
	}
	return out
}

// ---------- 替换链路 ----------

// locateExecutable 定位正在跑的二进制（os.Executable + EvalSymlinks）。
func locateExecutable() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("定位当前二进制失败: %w", err)
	}
	if rp, err := filepath.EvalSymlinks(p); err == nil {
		p = rp
	}
	return p, nil
}

// exeBackupExists 供 CheckUpdate 填 CanRollback：.backup 文件存在即 true。
func exeBackupExists() bool {
	exe, err := locateExecutable()
	if err != nil {
		return false
	}
	_, err = os.Stat(exe + updateBackupSuffix)
	return err == nil
}

// isDevBinary 开发模式守卫：路径含 go-build 或在系统临时目录下拒绝在线更新。
func isDevBinary(exe string) bool {
	if strings.Contains(exe, "go-build") {
		return true
	}
	tmp := os.TempDir()
	if tmp == "" {
		return false
	}
	rel, err := filepath.Rel(tmp, exe)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// allowedDownloadHost 下载白名单：仅 github.com 与 objects.githubusercontent.com
// 及其子域（防 SSRF，其余 host 拒绝）。
func allowedDownloadHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if i := strings.LastIndex(h, ":"); i >= 0 {
		h = h[:i]
	}
	if h == "github.com" || strings.HasSuffix(h, ".github.com") {
		return true
	}
	if h == "objects.githubusercontent.com" || strings.HasSuffix(h, ".objects.githubusercontent.com") {
		return true
	}
	return false
}

// downloadClient 带跳转白名单校验的下载 client（每次跳转都验 host）。
func downloadClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, _ []*http.Request) error {
			if !allowedDownloadHost(req.URL.Host) {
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
	if !allowedDownloadHost(u.Host) {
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

// downloadFile 下载 url 到 dir 下临时文件（.tree-update-*，保证同文件系统可 rename），
// 限 200MB，https 且白名单 host，返回落盘路径。
func downloadFile(ctx context.Context, rawURL, dir string) (string, error) {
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
	n, err := io.Copy(f, io.LimitReader(resp.Body, updateMaxBytes+1))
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

// verifyChecksum 校验下载物：sums 中按资产名找期望 hash，无行则跳过（nil 错）。
func verifyChecksum(path string, sums map[string]string, assetName string) error {
	want, ok := sums[assetName]
	if !ok {
		// 文件名大小写/路径差异兜底：归一化后再找一遍
		for k, v := range sums {
			if normalizeAssetName(k) == normalizeAssetName(assetName) {
				want, ok = v, true
				break
			}
		}
	}
	if !ok {
		return nil // checksums.txt 有但无本资产行：跳过
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("打开下载物失败: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("计算校验和失败: %w", err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("校验和不匹配（资产 %s），拒绝安装", assetName)
	}
	return nil
}

// extractSingleBinary 解 .tar.gz：只取包内第一个普通文件（拒绝 `..`/绝对路径/
// 目录穿越，LimitReader 防炸弹），落到 dir 临时文件返回路径。
func extractSingleBinary(tarball, dir string) (string, error) {
	f, err := os.Open(tarball)
	if err != nil {
		return "", fmt.Errorf("打开更新包失败: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(io.LimitReader(f, updateMaxBytes+1))
	if err != nil {
		return "", fmt.Errorf("解 gzip 失败: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("读 tar 失败: %w", err)
		}
		if !hdr.FileInfo().Mode().IsRegular() {
			continue
		}
		name := filepath.Clean(hdr.Name)
		if filepath.IsAbs(hdr.Name) || strings.HasPrefix(name, "..") || strings.Contains(name, ".."+string(filepath.Separator)) {
			continue // 目录穿越拒绝，看下一个
		}
		out, err := os.CreateTemp(dir, updateTmpPattern)
		if err != nil {
			return "", fmt.Errorf("建临时文件失败: %w", err)
		}
		// 与 downloadFile 同口径：LimitReader 只限流，超限必须看长度报错，
		// 否则超限解压文件会被静默截断后当新二进制安装。
		n, copyErr := io.Copy(out, io.LimitReader(tr, updateMaxBytes+1))
		closeErr := out.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(out.Name())
			if copyErr != nil {
				return "", fmt.Errorf("解包写入失败: %w", copyErr)
			}
			return "", fmt.Errorf("解包落盘失败: %w", closeErr)
		}
		if n > updateMaxBytes {
			_ = os.Remove(out.Name())
			return "", fmt.Errorf("解包后的可执行文件超过 %d 字节上限", updateMaxBytes)
		}
		return out.Name(), nil
	}
	return "", fmt.Errorf("更新包内没有可用的可执行文件")
}

// runVersionProbe 外部进程探版本（`exe --version` 首行），供回滚填 Version。
func runVersionProbe(exe string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--version")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	return line, nil
}

// readBinaryVersion 读目标二进制版本（`exe --version`，读不出则空串）。
func readBinaryVersion(exe string) string {
	type res struct{ out string }
	ch := make(chan res, 1)
	go func() {
		// 用外部进程探版本：超时/失败都回空，不阻塞回滚。
		out, err := runVersionProbe(exe)
		if err != nil {
			ch <- res{}
			return
		}
		ch <- res{out: out}
	}()
	select {
	case r := <-ch:
		return r.out
	case <-time.After(10 * time.Second):
		return ""
	}
}
