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
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/xcrong/tree/internal/version"
)

// 受管 fd/rg/ast-grep 工具的下载与缓存管理（对齐 Pi 的 tools-manager.ts；差异：pin 版本 + 内嵌 SHA256、纯 Go 解压、按需懒下载）。
// 默认按需下载：仅当 find/grep/ast-grep 实际执行且「工具目录」与「系统 PATH」都找不到工具时，
// 先取自建 Worker 镜像（update.tree.xcrong.me，避开国内直连 GitHub 的网络问题），失败再回退 GitHub 直连；
// 归档校验 SHA256 后才安装。显式设置 TREE_OFFLINE=1 或 TREE_TOOLS_AUTO_DOWNLOAD=0 可彻底禁止联网；
// 包加载、服务启动、其它工具均不触发任何下载。
const (
	managedAutoDownloadEnv  = "TREE_TOOLS_AUTO_DOWNLOAD"
	managedBaseURLDefault   = "https://github.com"
	managedProxyBaseDefault = "https://update.tree.xcrong.me" // 自建 Worker 工具资产镜像（/tools/<tool>/<tag>/<asset>）
	managedDownloadBudget   = 120 * time.Second               // 单次下载预算
	managedInstallGrace     = 30 * time.Second                // 校验/解压/安装预留
	managedLockPoll         = 25 * time.Millisecond
	managedHTTPAttempts     = 3
	managedConnectTimeout   = 10 * time.Second
	managedHeaderTimeout    = 15 * time.Second
	managedMaxArchive       = 64 << 20 // 单归档上限 64 MiB
	managedMaxBinary        = 64 << 20 // 解压出的单个二进制上限 64 MiB
	managedMaxEntries       = 4096
	managedMaxRedirects     = 5
)

type managedToolSpec struct {
	display       string // 错误文案中的名称，沿用原有口径
	assetPrefix   string // release 资产名前缀
	assetTemplate string // 非空时覆盖默认资产命名，{target} 替换为不带扩展名的目标三元组
	cmd           string // 归档内与工具目录中的可执行文件名（不含 .exe）
	repo          string
	version       string
	tagPrefix     string
	systemNames   []string // Pi 的 systemBinaryNames
}

var managedToolSpecs = map[string]managedToolSpec{
	"fd": {
		display: "fd", assetPrefix: "fd", cmd: "fd", repo: "sharkdp/fd",
		version: "10.5.2", tagPrefix: "v", systemNames: []string{"fd", "fdfind"},
	},
	"rg": {
		display: "ripgrep (rg)", assetPrefix: "ripgrep", cmd: "rg", repo: "BurntSushi/ripgrep",
		version: "16.0.0", tagPrefix: "", systemNames: []string{"rg"},
	},
	"ast-grep": {
		display: "ast-grep", assetTemplate: "app-{target}.zip", cmd: "ast-grep",
		repo: "ast-grep/ast-grep", version: "0.51.4", tagPrefix: "", systemNames: []string{"ast-grep"},
	},
}

// pinnedSHAs 固定官方 release 归档的 SHA256（来自 GitHub release 的 digest 与官方 .sha256）。
// key 为 <version>/<asset>：ast-grep 的资产名跨版本不变，必须按版本分桶。
// 与 Pi 从 releases/latest 动态解析版本不同：固定版本 + 校验和避免上游变更/镜像投毒。
var pinnedSHAs = map[string]string{
	"10.5.2/fd-v10.5.2-x86_64-apple-darwin.tar.gz":            "0f02e6000a8c896cd254cf4dccc7da1e604e77a32c6783609eed5e4cb07785e3",
	"10.5.2/fd-v10.5.2-aarch64-apple-darwin.tar.gz":           "81bf98a16d3d7230e4a9123fcede243d71ea31a577113476ed43f1cdf4773162",
	"10.5.2/fd-v10.5.2-x86_64-unknown-linux-musl.tar.gz":      "7e2d07fa2b8807642aaec67b7e2972a9fbe4db26fcb340a7372392db42b26694",
	"10.5.2/fd-v10.5.2-aarch64-unknown-linux-musl.tar.gz":     "63ea52cb31586e6d98efa2f06d73d542f16c7d0c4af0f07b579aaf9714cf907a",
	"10.5.2/fd-v10.5.2-x86_64-pc-windows-msvc.zip":            "7edac75ef96b7e9a01ebb251a21ee86ea365a09adcfb865f1ec3346a906153b6",
	"10.5.2/fd-v10.5.2-aarch64-pc-windows-msvc.zip":           "0ee570ad513e6e1909642dbd79bf7177cf3457652e912c27726582c0f49df86e",
	"16.0.0/ripgrep-16.0.0-x86_64-apple-darwin.tar.gz":        "aa9183b0e0bfac03c5818895ad18b75001c402d230063898abfe5a58cd413caa",
	"16.0.0/ripgrep-16.0.0-aarch64-apple-darwin.tar.gz":       "5a145656d5067144001bfce6648767fd3254599aa736f1ffdb7fb907760b8ca1",
	"16.0.0/ripgrep-16.0.0-x86_64-unknown-linux-musl.tar.gz":  "54268ab4643c00a290a29b0086066d64b3f56236dd805ec64629a86f9bd29fd0",
	"16.0.0/ripgrep-16.0.0-aarch64-unknown-linux-musl.tar.gz": "374f1886be881e8e8683d7107278f7af1b6017fda75eb97de71f5783f42b0110",
	"16.0.0/ripgrep-16.0.0-x86_64-pc-windows-msvc.zip":        "f418ae83e63046a94a7b5f3a44bf3a169f66e689164856ecee02547131c73931",
	"16.0.0/ripgrep-16.0.0-aarch64-pc-windows-msvc.zip":       "3302ede09745d33ca2b287bf3c6434c54cb35c3b408a7d3a265939961add5a1a",
	"0.51.4/app-x86_64-apple-darwin.zip":                      "ac58607739258f84bcfa3ca1dac5cfff91f264135a9ade70893f4d2bae826ff3",
	"0.51.4/app-aarch64-apple-darwin.zip":                     "84f40ecf1732d4c3adf62a1a5e4b4d02f825f05cf82acdfcd71a85e7100fea2c",
	"0.51.4/app-x86_64-unknown-linux-musl.zip":                "10a99323a6318be293dcbc3e4b796a51594153251e0731befe07d6242044b88a",
	"0.51.4/app-aarch64-unknown-linux-musl.zip":               "dd80e9d76ba86a3e4fe038eeaeec1d97392d29db158a69cd1dc2d5e0768d9c48",
	"0.51.4/app-x86_64-pc-windows-msvc.zip":                   "815abb95d923b4468dc5cae419b8e5af337de2622711cff51545539294114295",
	"0.51.4/app-aarch64-pc-windows-msvc.zip":                  "6b7802e86c7a954222471320ddcceea1937d8f1932667bec2e0a0dbd815d9de5",
}

type toolManager struct {
	dir            string
	baseURL        string // GitHub 口径基址（TREE_TOOLS_BASE_URL 覆盖或官方域名）
	proxyBase      string // 自建 Worker 镜像基址；空=不试镜像（显式 TREE_TOOLS_BASE_URL 覆盖时）
	offline        bool   // 禁止自动下载；默认 false，仅 TREE_OFFLINE 为真或 TREE_TOOLS_AUTO_DOWNLOAD 显式关闭时为 true
	offlineNote    string // 禁用下载的原因说明，用于错误消息
	shaOverride    map[string]string
	shaErr         error
	client         *http.Client
	downloadBudget time.Duration // 可注入短下载预算，默认 managedDownloadBudget
	installGrace   time.Duration // 可注入短安装预留，默认 managedInstallGrace
	goos           string        // 可注入目标平台，默认 runtime.GOOS
	lookPath       func(string) (string, error)
	probeVersion   func(context.Context, string) (string, error)
	versionTimeout time.Duration // 可注入短版本探测超时，默认 managedVersionTimeout
}

// budgets 返回单次下载预算与等锁/整体预算；等锁预算恒为下载+安装，
// 保证慢下载不会让等待者提前失败，同时整体有界并受调用方 ctx 约束。
func (m *toolManager) budgets() (download, lock time.Duration) {
	download, grace := m.downloadBudget, m.installGrace
	if download <= 0 {
		download = managedDownloadBudget
	}
	if grace <= 0 {
		grace = managedInstallGrace
	}
	return download, download + grace
}

// defaultManagedToolsDir 与 ~/.local/share/tree/threads 同根，不碰 ~/.pi，不写系统目录。
func defaultManagedToolsDir() string {
	if dir := strings.TrimSpace(os.Getenv("TREE_TOOLS_DIR")); dir != "" {
		return filepath.Clean(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, ".local", "share", "tree", "bin")
}

func newToolManager() *toolManager {
	treeOffline := isTruthyEnvFlag(os.Getenv("TREE_OFFLINE"))
	// 默认开启：仅显式关闭（TREE_OFFLINE 为真，或 TREE_TOOLS_AUTO_DOWNLOAD 设成非真值）才不联网。
	autoDownload := true
	offlineNote := "automatic download is disabled"
	if raw := strings.TrimSpace(os.Getenv(managedAutoDownloadEnv)); raw != "" {
		autoDownload = isTruthyEnvFlag(raw)
		if !autoDownload {
			offlineNote = managedAutoDownloadEnv + " is disabled, skipping download"
		}
	}
	if treeOffline {
		offlineNote = "TREE_OFFLINE is enabled, skipping download"
	}
	m := &toolManager{
		dir:         defaultManagedToolsDir(),
		baseURL:     strings.TrimRight(strings.TrimSpace(os.Getenv("TREE_TOOLS_BASE_URL")), "/"),
		proxyBase:   managedProxyBaseDefault,
		offline:     treeOffline || !autoDownload,
		offlineNote: offlineNote,
		client:      managedHTTPClient(),
	}
	if m.baseURL == "" {
		m.baseURL = managedBaseURLDefault
	} else {
		// 显式基址（测试或自建镜像）只用它本身，不叠加默认镜像，免得测试仍打真实 Worker。
		m.proxyBase = ""
	}
	if raw := strings.TrimSpace(os.Getenv("TREE_TOOLS_SHA256")); raw != "" {
		m.shaOverride, m.shaErr = parseManagedSHAOverrides(raw)
	}
	return m
}

func isTruthyEnvFlag(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	}
	return false
}

func parseManagedSHAOverrides(raw string) (map[string]string, error) {
	out := make(map[string]string)
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	}) {
		if part == "" {
			continue
		}
		name, sum, ok := strings.Cut(part, "=")
		name, sum = strings.TrimSpace(name), strings.TrimSpace(sum)
		if !ok || name == "" || len(sum) != 64 {
			return nil, fmt.Errorf("invalid TREE_TOOLS_SHA256 entry %q: want <asset>=<64 hex chars>", part)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return nil, fmt.Errorf("invalid TREE_TOOLS_SHA256 entry %q: %w", part, err)
		}
		out[name] = strings.ToLower(sum)
	}
	return out, nil
}

func managedHTTPClient() *http.Client {
	return &http.Client{
		CheckRedirect: managedCheckRedirect,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: managedConnectTimeout}).DialContext,
			TLSHandshakeTimeout:   managedHeaderTimeout,
			ResponseHeaderTimeout: managedHeaderTimeout,
			MaxIdleConnsPerHost:   4,
		},
	}
}

// 禁止 https 降级到 http、带凭据的重定向与超长跳转链；GitHub 官方资源会重定向到对象 CDN，故允许同/跨域 https。
func managedCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= managedMaxRedirects {
		return errors.New("too many redirects")
	}
	if req.URL.Scheme != "https" && req.URL.Scheme != "http" {
		return fmt.Errorf("unsupported redirect scheme %q", req.URL.Scheme)
	}
	if len(via) > 0 && via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return errors.New("refusing https to http redirect")
	}
	if req.URL.User != nil {
		return errors.New("refusing redirect with credentials")
	}
	return nil
}

// releaseTargetTriple 按 Pi 的 getReleaseTarget 映射 Go 的 GOOS/GOARCH 到不带扩展名的官方目标三元组。
// 只映射 amd64/arm64；Android/Termux 的 Bionic 与 Linux musl 不兼容，明确拒绝。
func releaseTargetTriple(goos, goarch string) (string, error) {
	if goos == "android" {
		return "", errors.New("Android/Termux is unsupported (Bionic libc); install with pkg install")
	}
	var arch string
	switch goarch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	default:
		return "", nil
	}
	switch goos {
	case "darwin":
		return arch + "-apple-darwin", nil
	case "linux":
		return arch + "-unknown-linux-musl", nil
	case "windows":
		return arch + "-pc-windows-msvc", nil
	}
	return "", nil
}

func releaseTarget(goos, goarch string) (string, error) {
	triple, err := releaseTargetTriple(goos, goarch)
	if err != nil || triple == "" {
		return triple, err
	}
	if goos == "windows" {
		return triple + ".zip", nil
	}
	return triple + ".tar.gz", nil
}

// managedTarget 返回与 spec 资产模板匹配的目标后缀：fd/rg 沿用带扩展名口径，
// 模板化资产（ast-grep 全平台 zip）只需要目标三元组。
func managedTarget(spec managedToolSpec, goos, goarch string) (string, error) {
	if spec.assetTemplate != "" {
		return releaseTargetTriple(goos, goarch)
	}
	return releaseTarget(goos, goarch)
}

func managedAssetName(spec managedToolSpec, target string) string {
	if spec.assetTemplate != "" {
		return strings.ReplaceAll(spec.assetTemplate, "{target}", target)
	}
	return fmt.Sprintf("%s-%s%s-%s", spec.assetPrefix, spec.tagPrefix, spec.version, target)
}

func pinnedSHAKey(spec managedToolSpec, asset string) string {
	return spec.version + "/" + asset
}

func managedBinaryNameForOS(spec managedToolSpec, goos string) string {
	if goos == "windows" {
		return spec.cmd + ".exe"
	}
	return spec.cmd
}

// managedCacheNameForOS 为 Windows 托管安装使用带版本的文件名：
// 不覆盖用户放进工具目录的 fd.exe，也让旧版 exe 被占用时仍能装新版本。
func managedCacheNameForOS(spec managedToolSpec, goos string) string {
	if goos == "windows" {
		return spec.cmd + "-" + spec.tagPrefix + spec.version + ".exe"
	}
	return managedBinaryNameForOS(spec, goos)
}

func (m *toolManager) targetOS() string {
	if m.goos != "" {
		return m.goos
	}
	return runtime.GOOS
}

func (m *toolManager) findPath(name string) (string, error) {
	if m.lookPath != nil {
		return m.lookPath(name)
	}
	return exec.LookPath(name)
}

func (m *toolManager) probe(ctx context.Context, path string) (string, error) {
	timeout := m.versionTimeout
	if timeout <= 0 {
		timeout = managedVersionTimeout
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if m.probeVersion != nil {
		return m.probeVersion(pctx, path)
	}
	return probeToolVersion(ctx, path, timeout)
}

func (m *toolManager) needsVersionGate(spec managedToolSpec) bool {
	return spec.cmd == "ast-grep" || (m.targetOS() == "windows" && spec.cmd == "fd")
}

const (
	cacheReasonNotRegular    = "cached path is not a regular file"
	cacheReasonNotExecutable = "cached binary is not executable"
)

// checkOwnCandidate 检查自有目录中的单个候选；返回 (可用路径, 不兼容原因, 致命错误)。
// 不兼容原因不直接终止解析，以便继续尝试 PATH 或新路径安装，但绝不默默使用旧版。
func (m *toolManager) checkOwnCandidate(ctx context.Context, spec managedToolSpec, p string) (string, string, error) {
	fi, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
			return "", "", nil
		}
		return "", "", fmt.Errorf("cannot stat cached binary %s: %w", p, err)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Sprintf("%s: %s", cacheReasonNotRegular, p), nil
	}
	if fi.Size() == 0 {
		if rmErr := os.Remove(p); rmErr != nil {
			return "", "", fmt.Errorf("cannot remove empty cached binary: %w", rmErr)
		}
		return "", "", nil
	}
	if m.targetOS() != "windows" && fi.Mode().Perm()&0o111 == 0 {
		return "", fmt.Sprintf("%s: %s", cacheReasonNotExecutable, p), nil
	}
	if err := checkManagedToolVersion(ctx, m, spec, p); err != nil {
		return "", err.Error(), nil
	}
	return p, "", nil
}

// isReplaceableCacheReason 标记缓存文件本身不可用（非普通文件/不可执行）；
// 显式下载时可用已校验的官方二进制替换，无需用户手工清理。
func isReplaceableCacheReason(reason string) bool {
	return strings.HasPrefix(reason, cacheReasonNotRegular) || strings.HasPrefix(reason, cacheReasonNotExecutable)
}

func toolUnavailable(spec managedToolSpec, reason string) error {
	return fmt.Errorf("%s is not available: %s; install %s (%s) in PATH or place it in %s; automatic download can be disabled with TREE_OFFLINE=1 or %s=0",
		spec.display, reason, spec.cmd, spec.repo, defaultManagedToolsDir(), managedAutoDownloadEnv)
}

// ensureToolBinary 是 find/grep/ast-grep 共用的工具解析入口：自有目录优先 → PATH → 下载缓存（默认开启，镜像优先、GitHub 回退）。
func ensureToolBinary(ctx context.Context, tool string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("Operation aborted: %w", err)
	}
	spec, ok := managedToolSpecs[tool]
	if !ok {
		return "", fmt.Errorf("unknown managed tool %q", tool)
	}
	return newToolManager().ensure(ctx, spec)
}

func (m *toolManager) ensure(ctx context.Context, spec managedToolSpec) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("Operation aborted: %w", err)
	}
	goos := m.targetOS()
	cacheName := managedCacheNameForOS(spec, goos)
	finalPath := filepath.Join(m.dir, cacheName)

	// 自有目录候选：Windows 优先用版本化托管文件，再检查同目录历史/手放可执行文件。
	// 顺序仍是「自有 → PATH → 下载」，旧版只记录原因、绝不默默放行或覆盖。
	var incompatible []string
	ownCandidates := []string{finalPath}
	if legacyName := managedBinaryNameForOS(spec, goos); legacyName != cacheName {
		ownCandidates = append(ownCandidates, filepath.Join(m.dir, legacyName))
	}
	for _, p := range ownCandidates {
		usable, reason, err := m.checkOwnCandidate(ctx, spec, p)
		if err != nil {
			return "", toolUnavailable(spec, err.Error())
		}
		if usable != "" {
			return usable, nil
		}
		if reason != "" {
			incompatible = append(incompatible, reason)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("Operation aborted: %w", err)
	}

	// 自有目录没有可用副本时，先查系统 PATH（Pi 的 systemBinaryNames 口径）。
	for _, name := range spec.systemNames {
		p, err := m.findPath(name)
		if err != nil {
			continue
		}
		if err := checkManagedToolVersion(ctx, m, spec, p); err != nil {
			incompatible = append(incompatible, err.Error())
			continue
		}
		return p, nil
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("Operation aborted: %w", err)
	}
	if m.offline {
		reason := m.offlineNote
		if reason == "" {
			reason = "automatic download is disabled"
		}
		if len(incompatible) > 0 {
			reason += "; " + strings.Join(incompatible, "; ")
		}
		return "", toolUnavailable(spec, reason)
	}
	target, terr := managedTarget(spec, goos, runtime.GOARCH)
	if terr != nil {
		return "", toolUnavailable(spec, terr.Error())
	}
	if target == "" {
		return "", toolUnavailable(spec, fmt.Sprintf("automatic download unsupported on %s/%s", goos, runtime.GOARCH))
	}
	asset := managedAssetName(spec, target)
	if m.shaErr != nil {
		return "", toolUnavailable(spec, m.shaErr.Error())
	}
	expectedSHA := m.expectedSHA(spec, asset)
	if expectedSHA == "" {
		return "", toolUnavailable(spec, fmt.Sprintf("no checksum pinned for %s", asset))
	}

	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return "", toolUnavailable(spec, fmt.Sprintf("cannot create tools dir %s: %v", m.dir, err))
	}
	// 跨 goroutine/多进程互斥：拿到锁后再查一次，避免重复下载与竞态覆盖。
	// 单一预算覆盖等锁 + 下载 + 安装：等锁者能覆盖持锁者的完整临界区，
	// 又不会无限等待；调用方 ctx（含 codemode 60s 看门狗）始终优先。
	downloadBudget, lockTimeout := m.budgets()
	ensureCtx, cancel := context.WithTimeout(ctx, lockTimeout)
	defer cancel()
	unlock, err := lockToolFile(ensureCtx, filepath.Join(m.dir, "."+asset+".lock"), managedLockPoll, lockTimeout)
	if err != nil {
		// 等锁超时/取消后再看一眼：可能刚好被另一进程装好。
		if p, _, cerr := m.checkOwnCandidate(ctx, spec, finalPath); cerr == nil && p != "" {
			return p, nil
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("Operation aborted: %w", err)
		}
		return "", toolUnavailable(spec, err.Error())
	}
	defer unlock()

	p, reason, cerr := m.checkOwnCandidate(ctx, spec, finalPath)
	if cerr != nil {
		return "", toolUnavailable(spec, cerr.Error())
	}
	if p != "" {
		return p, nil
	}
	if reason != "" && !isReplaceableCacheReason(reason) {
		// 托管路径已有不兼容/非本版本文件：明确报错提示升级，不覆盖用户文件。
		return "", toolUnavailable(spec, reason)
	}

	urls, err := m.downloadURLs(spec, asset)
	if err != nil {
		return "", toolUnavailable(spec, err.Error())
	}
	var lastErr error
	for _, dlURL := range urls {
		err := m.downloadAndInstall(ensureCtx, downloadBudget, spec, dlURL, asset, expectedSHA, managedBinaryNameForOS(spec, goos), finalPath)
		if err == nil {
			return finalPath, nil
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			if strings.Contains(err.Error(), "Operation aborted") {
				return "", err
			}
			return "", fmt.Errorf("Operation aborted: %w", err)
		}
		lastErr = err
		if ctxErr := ensureCtx.Err(); ctxErr != nil {
			return "", fmt.Errorf("Operation aborted: %w", ctxErr)
		}
	}
	return "", toolUnavailable(spec, lastErr.Error())
}

func (m *toolManager) expectedSHA(spec managedToolSpec, asset string) string {
	if sum, ok := m.shaOverride[asset]; ok {
		return sum
	}
	return pinnedSHAs[pinnedSHAKey(spec, asset)]
}

// downloadURLs 按来源优先级返回候选地址：自建 Worker 镜像优先（国内直连快），失败再回退 GitHub 直连；
// 显式 TREE_TOOLS_BASE_URL 覆盖时 proxyBase 为空，只用该基址（GitHub 路径口径）。
func (m *toolManager) downloadURLs(spec managedToolSpec, asset string) ([]string, error) {
	u, err := url.Parse(m.baseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("invalid TREE_TOOLS_BASE_URL %q: want http(s) URL without credentials", m.baseURL)
	}
	tag := spec.tagPrefix + spec.version
	github := strings.TrimRight(m.baseURL, "/") + "/" + spec.repo + "/releases/download/" + tag + "/" + asset
	if m.proxyBase == "" {
		return []string{github}, nil
	}
	pu, err := url.Parse(m.proxyBase)
	if err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" || pu.User != nil {
		return nil, fmt.Errorf("invalid tool mirror base %q: want http(s) URL without credentials", m.proxyBase)
	}
	proxy := strings.TrimRight(m.proxyBase, "/") + "/tools/" + spec.cmd + "/" + tag + "/" + asset
	return []string{proxy, github}, nil
}

func (m *toolManager) downloadAndInstall(ctx context.Context, downloadBudget time.Duration, spec managedToolSpec, downloadURL, asset, expectedSHA, binaryName, finalPath string) error {
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o755); err != nil {
		return fmt.Errorf("create tools dir: %w", err)
	}
	archive, err := os.CreateTemp(m.dir, "."+asset+".*.part")
	if err != nil {
		return fmt.Errorf("create temp archive: %w", err)
	}
	archivePath := archive.Name()
	defer os.Remove(archivePath)

	dlCtx, cancel := context.WithTimeout(ctx, downloadBudget)
	defer cancel()
	written, err := m.downloadTo(dlCtx, downloadURL, archive)
	if closeErr := archive.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if written > managedMaxArchive {
		return fmt.Errorf("archive %s exceeds %d bytes", asset, managedMaxArchive)
	}

	archive, err = os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("reopen temp archive: %w", err)
	}
	defer archive.Close()
	h := sha256.New()
	if _, err := io.Copy(h, archive); err != nil {
		return fmt.Errorf("hash temp archive: %w", err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != expectedSHA {
		return fmt.Errorf("checksum mismatch for %s: got %s, want %s (refusing to install)", asset, got, expectedSHA)
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind temp archive: %w", err)
	}

	tmpPattern := "." + binaryName + ".*.tmp"
	if m.targetOS() == "windows" {
		// 发布前要用 --version 探测，临时文件需带 .exe 后缀才能在 Windows 上直接执行。
		tmpPattern = "." + spec.cmd + "-*.exe"
	}
	tmpBin, err := os.CreateTemp(m.dir, tmpPattern)
	if err != nil {
		return fmt.Errorf("create temp binary: %w", err)
	}
	tmpBinPath := tmpBin.Name()
	defer os.Remove(tmpBinPath)
	if err := extractManagedBinary(archive, asset, binaryName, tmpBin); err != nil {
		_ = tmpBin.Close()
		return err
	}
	if err := tmpBin.Chmod(0o755); err != nil {
		_ = tmpBin.Close()
		return fmt.Errorf("chmod binary: %w", err)
	}
	if err := tmpBin.Close(); err != nil {
		return fmt.Errorf("close temp binary: %w", err)
	}
	// 首次安装必须在发布到 finalPath 之前完成版本门禁：缓存/PATH/新下载一视同仁，
	// 且并发调用者看不到未校验文件；失败时临时文件由 defer 清理。
	if err := checkManagedToolVersion(ctx, m, spec, tmpBinPath); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("Operation aborted: %w", err)
	}
	if err := os.Rename(tmpBinPath, finalPath); err != nil {
		return fmt.Errorf("install binary to %s: %w", finalPath, err)
	}
	return nil
}

// downloadTo 带有限次数的即时重试（408/425/429/5xx 与传输错误），整体受 ctx 与下载预算约束。
func (m *toolManager) downloadTo(ctx context.Context, downloadURL string, dst io.Writer) (int64, error) {
	var lastErr error
	for attempt := 0; attempt < managedHTTPAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("Operation aborted: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
		if err != nil {
			return 0, fmt.Errorf("build request for %s: %w", downloadURL, err)
		}
		req.Header.Set("User-Agent", version.UserAgent())
		resp, err := m.client.Do(req)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return 0, fmt.Errorf("Operation aborted: %w", ctxErr)
			}
			lastErr = fmt.Errorf("GET %s: %w", downloadURL, err)
			if attempt+1 < managedHTTPAttempts {
				if sleepErr := sleepCtx(ctx, time.Duration(attempt+1)*100*time.Millisecond); sleepErr != nil {
					return 0, fmt.Errorf("Operation aborted: %w", sleepErr)
				}
				continue
			}
			return 0, lastErr
		}
		if retryableStatus(resp.StatusCode) && attempt+1 < managedHTTPAttempts {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("GET %s: HTTP %d", downloadURL, resp.StatusCode)
			if sleepErr := sleepCtx(ctx, time.Duration(attempt+1)*100*time.Millisecond); sleepErr != nil {
				return 0, fmt.Errorf("Operation aborted: %w", sleepErr)
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return 0, fmt.Errorf("GET %s: HTTP %d", downloadURL, resp.StatusCode)
		}
		if resp.ContentLength > managedMaxArchive {
			_ = resp.Body.Close()
			return 0, fmt.Errorf("GET %s: Content-Length %d exceeds %d bytes", downloadURL, resp.ContentLength, managedMaxArchive)
		}
		n, copyErr := io.Copy(dst, io.LimitReader(resp.Body, managedMaxArchive+1))
		closeErr := resp.Body.Close()
		if copyErr != nil {
			if ctx.Err() != nil {
				return n, fmt.Errorf("Operation aborted: %w", ctx.Err())
			}
			// 正文已开始写入临时文件，不再重试以免半截数据追加污染校验。
			return n, fmt.Errorf("GET %s: read body: %w", downloadURL, copyErr)
		}
		if closeErr != nil {
			return n, fmt.Errorf("GET %s: close body: %w", downloadURL, closeErr)
		}
		return n, nil
	}
	if lastErr == nil {
		lastErr = errors.New("download exhausted retries")
	}
	return 0, lastErr
}

func retryableStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// extractManagedBinary 纯 Go 流式解压，只取与二进制名精确匹配的常规文件：
// 不依赖外部 tar/unzip、不按归档内路径写盘、拒绝符号链接与路径穿越、限制条目数与体积。
func extractManagedBinary(r io.Reader, asset, binaryName string, dst io.Writer) error {
	switch {
	case strings.HasSuffix(asset, ".tar.gz"):
		return extractTarGzBinary(r, asset, binaryName, dst)
	case strings.HasSuffix(asset, ".zip"):
		data, err := io.ReadAll(io.LimitReader(r, managedMaxArchive+1))
		if err != nil {
			return fmt.Errorf("read zip %s: %w", asset, err)
		}
		if len(data) > managedMaxArchive {
			return fmt.Errorf("zip %s exceeds %d bytes", asset, managedMaxArchive)
		}
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return fmt.Errorf("open zip %s: %w", asset, err)
		}
		return extractZipBinary(zr, asset, binaryName, dst)
	default:
		return fmt.Errorf("unsupported archive format: %s", asset)
	}
}

func extractTarGzBinary(r io.Reader, asset, binaryName string, dst io.Writer) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("open gzip %s: %w", asset, err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	entries := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar %s: %w", asset, err)
		}
		entries++
		if entries > managedMaxEntries {
			return fmt.Errorf("too many entries in %s (max %d)", asset, managedMaxEntries)
		}
		if err := validateArchiveEntryName(hdr.Name); err != nil {
			return fmt.Errorf("bad entry in %s: %w", asset, err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		if path.Base(hdr.Name) != binaryName {
			continue
		}
		if hdr.Size > managedMaxBinary {
			return fmt.Errorf("binary %s in %s exceeds %d bytes", binaryName, asset, managedMaxBinary)
		}
		n, err := io.Copy(dst, io.LimitReader(tr, managedMaxBinary+1))
		if err != nil {
			return fmt.Errorf("extract %s from %s: %w", binaryName, asset, err)
		}
		if n == 0 || n > managedMaxBinary {
			return fmt.Errorf("binary %s in %s is empty or exceeds %d bytes", binaryName, asset, managedMaxBinary)
		}
		return nil
	}
	return fmt.Errorf("binary %s not found in %s", binaryName, asset)
}

func extractZipBinary(zr *zip.Reader, asset, binaryName string, dst io.Writer) error {
	if len(zr.File) > managedMaxEntries {
		return fmt.Errorf("too many entries in %s (max %d)", asset, managedMaxEntries)
	}
	for _, f := range zr.File {
		if err := validateArchiveEntryName(f.Name); err != nil {
			return fmt.Errorf("bad entry in %s: %w", asset, err)
		}
		if !f.Mode().IsRegular() || path.Base(f.Name) != binaryName {
			continue
		}
		if f.UncompressedSize64 > managedMaxBinary {
			return fmt.Errorf("binary %s in %s exceeds %d bytes", binaryName, asset, managedMaxBinary)
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("open %s in %s: %w", f.Name, asset, err)
		}
		n, err := io.Copy(dst, io.LimitReader(rc, managedMaxBinary+1))
		closeErr := rc.Close()
		if err != nil {
			return fmt.Errorf("extract %s from %s: %w", binaryName, asset, err)
		}
		if closeErr != nil {
			return fmt.Errorf("close %s in %s: %w", f.Name, asset, closeErr)
		}
		if n == 0 || n > managedMaxBinary {
			return fmt.Errorf("binary %s in %s is empty or exceeds %d bytes", binaryName, asset, managedMaxBinary)
		}
		return nil
	}
	return fmt.Errorf("binary %s not found in %s", binaryName, asset)
}

func validateArchiveEntryName(name string) error {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || strings.ContainsRune(name, 0) {
		return fmt.Errorf("unsafe entry name %q", name)
	}
	if len(name) >= 2 && name[1] == ':' {
		return fmt.Errorf("unsafe entry name %q", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == ".." {
			return fmt.Errorf("unsafe entry name %q", name)
		}
	}
	return nil
}
