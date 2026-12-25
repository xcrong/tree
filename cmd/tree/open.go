package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/serve"
	"github.com/xcrong/tree/internal/textutil"
)

// ta open 是无头服务器上新建 Branch 的命令：网页「新建 Branch」走系统文件夹选择框，
// 无头环境点不出来；open 直接拿命令行路径建 Branch，与网页新建走同一服务接口。
// 服务不在默认地址时用与 ta web 相同的 --addr/--port 指定。
type openOptions struct {
	addr string
	port int
	name string
}

type openBranchDTO struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Workspaces []struct {
		Path string `json:"path"`
	} `json:"workspaces"`
}

func newOpenCmd() *cobra.Command {
	opts := openOptions{addr: serve.DefaultAddr}
	cmd := &cobra.Command{
		Use:   "open <path>",
		Short: "新建 Branch 并绑定目录",
		Long: `为已存在的目录新建一个 Branch，之后在 Web UI 里即可在该 Branch 下建 Thread。

headless 服务器上没有按钮可点，就用本命令，例：

  ta open /path/to/workspace
  ta open ~/code/my-workspace --name MyBranch

默认连本机运行中的 ta web/tray 服务（127.0.0.1:3417，用 --addr/--port 改），
与网页新建 Branch 走同一接口；服务未启动时回退写本地状态库（tree.db），
下次启动 ta web/tray 将直接出现。同一路径已打开则只报已有 Branch，不重复建。`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runOpen(cmd, args[0], opts)
		},
	}
	cmd.Flags().StringVar(&opts.addr, "addr", serve.DefaultAddr, "运行中的 ta 服务地址（host:port，如 127.0.0.1:3417）")
	cmd.Flags().IntVar(&opts.port, "port", defaultPortFlag, "运行中的 ta 服务端口（覆盖 --addr 的端口部分；0=用 --addr 的端口）")
	cmd.Flags().StringVar(&opts.name, "name", "", "Branch 标题（默认取目录名）")
	return cmd
}

func runOpen(cmd *cobra.Command, rawPath string, opts openOptions) error {
	abs, err := resolveBranchPath(rawPath)
	if err != nil {
		return err
	}
	listenAddr, err := serve.ResolveAddr(opts.addr, opts.port)
	if err != nil {
		return err
	}
	base := serve.BrowserURL(listenAddr)
	client := &http.Client{Timeout: 10 * time.Second}
	ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
	defer cancel()

	branches, ferr := fetchBranches(ctx, client, base)
	if ferr != nil {
		// 传输层连不上才回退本地直写；服务已应答并拒绝时以它为准，
		// 绕开它写盘会与运行中服务的内存状态分叉（UI 重启前看不见、序号还可能撞）。
		if isTransportErr(ferr) {
			return openOffline(cmd, abs, strings.TrimSpace(opts.name), base)
		}
		return fmt.Errorf("查询 ta 服务 %s 失败：%w（服务不在默认地址时用 --addr/--port 指定，与启动命令一致）", base, ferr)
	}
	if hit, ok := findBranchByPathDTO(branches, abs); ok {
		fmt.Fprintf(cmd.OutOrStdout(), "已打开：%s (%s) %s\n", hit.Title, hit.ID, abs)
		return nil
	}
	b, err := postBranch(ctx, client, base, abs, strings.TrimSpace(opts.name))
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "已新建 Branch：%s (%s) %s\n", b.Title, b.ID, abs)
	return nil
}

// resolveBranchPath 把命令行路径收成服务要的绝对目录路径：展开 ~/、
// 转绝对路径、校验存在且为目录、解析符号链接（macOS /tmp→/private/tmp 之类），
// 与网页选择器给出的路径口径一致，避免同一路径建出两个 Branch。
func resolveBranchPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("Branch 路径为空")
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", fmt.Errorf("展开 %q 失败（取不到家目录）", p)
		}
		rest := strings.TrimPrefix(strings.TrimPrefix(p, "~"), "/")
		if rest == "" {
			p = home
		} else {
			p = filepath.Join(home, rest)
		}
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("解析 Branch 路径 %q 失败: %w", p, err)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("Branch 路径 %q 不存在或不可达: %w", abs, err)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("Branch 路径 %q 不是目录", abs)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return filepath.Clean(abs), nil
}

// canonicalPath 归一 Branch 路径用于同 Branch 判定：Clean 后尽量解符号链接，失败留原路径。
func canonicalPath(p string) string {
	p = filepath.Clean(strings.TrimSpace(p))
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	return p
}

// isTransportErr 只把「连不上服务」判为离线（dial 拒绝、DNS 找不到主机、连接超时等）。
// TLS 证书、重定向、协议错误虽也是 *url.Error，但服务实际可达，须走在线错误路径：
// 绕开它写盘会与运行中服务的内存状态和 Branch 序号分叉。
func isTransportErr(err error) bool {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return false
	}
	inner := ue.Err
	if ue.Timeout() || errors.Is(inner, context.DeadlineExceeded) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(inner, &dnsErr) {
		return true
	}
	var opErr *net.OpError
	if !errors.As(inner, &opErr) {
		return false
	}
	var errno syscall.Errno
	if !errors.As(opErr, &errno) {
		return false
	}
	switch errno {
	case syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ECONNABORTED,
		syscall.EHOSTUNREACH, syscall.ENETUNREACH, syscall.ENETDOWN,
		syscall.ETIMEDOUT, syscall.EPIPE:
		return true
	}
	return false
}

func findBranchByPathDTO(branches []openBranchDTO, abs string) (openBranchDTO, bool) {
	want := canonicalPath(abs)
	for _, b := range branches {
		for _, ws := range b.Workspaces {
			if canonicalPath(ws.Path) == want {
				return b, true
			}
		}
	}
	return openBranchDTO{}, false
}

func fetchBranches(ctx context.Context, client *http.Client, base string) ([]openBranchDTO, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/branches", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("服务返回 HTTP %d：%s", resp.StatusCode, bodySnippet(raw))
	}
	var branches []openBranchDTO
	if err := json.Unmarshal(raw, &branches); err != nil {
		return nil, fmt.Errorf("解析服务响应失败: %w", err)
	}
	return branches, nil
}

func postBranch(ctx context.Context, client *http.Client, base, absPath, title string) (openBranchDTO, error) {
	payload := map[string]string{"path": absPath}
	if title != "" {
		payload["title"] = title
	}
	rawReq, err := json.Marshal(payload)
	if err != nil {
		return openBranchDTO{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/branches", bytes.NewReader(rawReq))
	if err != nil {
		return openBranchDTO{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return openBranchDTO{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusCreated {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			return openBranchDTO{}, fmt.Errorf("服务拒绝新建 Branch（HTTP %d）：%s", resp.StatusCode, e.Error)
		}
		return openBranchDTO{}, fmt.Errorf("服务拒绝新建 Branch（HTTP %d）：%s", resp.StatusCode, bodySnippet(raw))
	}
	var b openBranchDTO
	if err := json.Unmarshal(raw, &b); err != nil {
		return openBranchDTO{}, fmt.Errorf("解析服务响应失败: %w", err)
	}
	return b, nil
}

// bodySnippet 取响应体首段做错误展示：按 rune 截断（textutil.TruncRunes 与
// 其他层同一实现，不按字节切碎 UTF-8 中文）。
func bodySnippet(raw []byte) string {
	return textutil.TruncRunes(strings.TrimSpace(string(raw)), 200)
}

// openOffline 服务连不上时直写本地状态库（tree.db）新增 Branch。
// 仅适用于服务未运行的情形：运行中服务有内存副本且序号自持，绕开它写盘会分叉；
// bbolt 独占锁在这里同时充当守卫——库被别的进程占着（服务在别的地址跑）时打开会失败并报错。
func openOffline(cmd *cobra.Command, absPath, title, base string) error {
	dir := domain.ThreadsDir()
	st, err := domain.OpenStateStore(dir)
	if err != nil {
		return fmt.Errorf("打开本地状态库失败：%w（若有服务正占用该库，请用 --addr/--port 指定其地址）", err)
	}
	defer func() { _ = st.Close() }()
	branches, err := st.LoadBranches(nil, nil)
	if err != nil {
		return fmt.Errorf("读本地 Branch 存储失败：%w", err)
	}
	want := canonicalPath(absPath)
	for _, b := range branches {
		for _, ws := range b.Workspaces {
			if canonicalPath(ws.Path) == want {
				fmt.Fprintf(cmd.OutOrStdout(), "已打开（本地存储）：%s (%s) %s\n", b.Title, b.ID, absPath)
				return nil
			}
		}
	}
	// 标题兜底与 br_<n> 编号交 domain 原语（与在线 CreateBranch 同口径）。
	b := domain.NewBranch(domain.NextBranchID(branches), title, []domain.Workspace{{Path: absPath}})
	if err := st.Apply(domain.StateDelta{Branches: []domain.Branch{b}}); err != nil {
		return fmt.Errorf("写本地 Branch 存储失败：%w", err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "已新建 Branch（本地存储，%s 连不上）：%s (%s) %s\n下次启动 ta web/tray 时将出现；若服务已在其它地址运行，请用 --addr/--port 指定其地址后重试，即时生效。\n", base, b.Title, b.ID, absPath)
	return nil
}
