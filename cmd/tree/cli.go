package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/xcrong/tree/internal/version"
)

// tree 的默认监听地址；--port 只换其中端口部分，不动 host。
const (
	defaultAddr     = "127.0.0.1:3417"
	defaultPort     = 3417
	defaultPortFlag = 0 // --port 的哨兵值：0 表示未指定，用 --addr 的端口/host-only 时用 defaultPort
)

// serveOptions 是 web/tray/root 三个命令共用的一组启动参数，
// 每条命令各持一份实例、各自绑 flag，互不串扰。
type serveOptions struct {
	addr      string
	port      int
	staticDir string
	open      bool
	// allowRemote 是监听非本机地址的显式知情开关：本服务没有任何鉴权，
	// 谁连上谁就能读写工作区文件、跑命令，故默认直接拒启。
	allowRemote bool
	// trustedHosts 是归属本服务的额外域名（反代/自定义域名）；来源圃栏默认只认
	// IP 字面量与 localhost，其他 Host 名（含 DNS rebinding 域名）一律拒。
	trustedHosts []string
}

// listenAddr 把 --addr/--port 合成最终监听地址。
// 规则：--port 给了（非 0）覆盖 --addr 的端口、保留 host；
// --addr 只写 host（127.0.0.1、localhost、::1）时用 --port，未给则用 defaultPort。
func (o serveOptions) listenAddr() (string, error) {
	return resolveAddr(o.addr, o.port)
}

func resolveAddr(addr string, port int) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = defaultAddr
	}
	if port < 0 || port > 65535 {
		return "", fmt.Errorf("--port %d 超出范围（0=未指定，1-65535 为有效端口）", port)
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		// host-only 形态：127.0.0.1 / localhost / [::1] / ::1。
		if ip := net.ParseIP(addr); ip != nil {
			host = addr
		} else if strings.Contains(err.Error(), "missing port in address") {
			host = strings.TrimPrefix(strings.TrimSuffix(addr, "]"), "[")
		} else {
			return "", fmt.Errorf("解析 --addr %q 失败: %w", addr, err)
		}
	}
	desired := port
	if desired == 0 {
		if portStr == "" {
			desired = defaultPort
		} else {
			n, perr := strconv.Atoi(portStr)
			if perr != nil || n < 0 || n > 65535 {
				return "", fmt.Errorf("--addr %q 的端口 %q 无效", addr, portStr)
			}
			desired = n
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(desired)), nil
}

// listenPort 取监听地址的端口段，仅用于占用失败时的排查提示。
func listenPort(listenAddr string) string {
	if _, port, err := net.SplitHostPort(listenAddr); err == nil && port != "" {
		return port
	}
	return strconv.Itoa(defaultPort)
}

// browserURL 是给浏览器/托盘打开的地址：监听 host 为空或 0.0.0.0/:: 时
// 浏览器连不上这个占位地址，换成 loopback；其余 host 原样。
func browserURL(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return "http://" + listenAddr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	u := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port)}
	return u.String()
}

// addServeFlags 给一条命令挂上共用启动 flag。withOpen=false 的命令
// （tray）不提供 --open：它的契约就是不主动弹浏览器，靠托盘图标打开。
func addServeFlags(cmd *cobra.Command, o *serveOptions, withOpen bool) {
	f := cmd.Flags()
	f.StringVar(&o.addr, "addr", defaultAddr, "监听地址（host:port，默认仅本机；非本机地址需配 --allow-remote）")
	f.IntVar(&o.port, "port", defaultPortFlag, "监听端口（覆盖 --addr 的端口部分；0=用 --addr 的端口）")
	f.StringVar(&o.staticDir, "static", "", "静态目录（默认自动找 web/dist，找不到走内嵌 dist/提示页）")
	f.BoolVar(&o.allowRemote, "allow-remote", false, "允许监听非本机地址（服务无鉴权，开启等于向网络开放文件读写与命令执行）")
	f.StringSliceVar(&o.trustedHosts, "trusted-host", nil, "额外信任的 Host 域名（反代/自定义域名；默认只认 IP 字面量与 localhost）")
	if withOpen {
		f.BoolVar(&o.open, "open", false, "服务就绪后自动打开浏览器")
	}
}

// checkLoopbackOnly：本服务无鉴权，监听非本机地址（":3417"、"0.0.0.0:3417"、LAN IP）
// 等于把读写文件/执行命令的能力向网络开放，必须是显式知情选择（--allow-remote）。
func checkLoopbackOnly(listenAddr string, allowRemote bool) error {
	if allowRemote || isLoopbackListen(listenAddr) {
		return nil
	}
	return fmt.Errorf("--addr %s 会监听非本机地址，而本服务没有任何鉴权（谁连上谁就能读写工作区文件、跑命令）。\n"+
		"确认要暴露请加 --allow-remote（并自行用防火墙/反代隔扇）；反代域名用 --trusted-host 声明", listenAddr)
}

// isLoopbackListen 判监听地址是否只在本机：host 为空、0.0.0.0、:: 都是通配地址（不可）。
func isLoopbackListen(listenAddr string) bool {
	host, _, err := net.SplitHostPort(listenAddr)
	if err != nil {
		host = listenAddr
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func runWithOptions(o serveOptions, useTray bool) error {
	addr, err := o.listenAddr()
	if err != nil {
		return err
	}
	if err := checkLoopbackOnly(addr, o.allowRemote); err != nil {
		return err
	}
	if !isLoopbackListen(addr) {
		slog.Warn("监听非本机地址且无鉴权", "addr", addr)
	}
	return runServe(addr, o.staticDir, o.open, useTray, o.trustedHosts)
}

// newRootCmd 组装命令树：web（无托盘）/ tray（桌面托盘）/ open（新建 Branch，见 open.go），
// 裸 `tree` 保留旧行为走 tray 模式（--tray=false 则纯 web），不破坏存量脚本。
func newRootCmd() *cobra.Command {
	rootOpts := serveOptions{addr: defaultAddr}
	var rootTray, rootServe bool

	root := &cobra.Command{
		Use:   "tree",
		Short: "TreeAgent — 浏览器里的 agent harness",
		Long: `tree web   启动 Web 服务（无托盘），加 --open 自动开浏览器。
tree tray  启动桌面托盘 + Web 服务，不主动打开浏览器，点托盘图标进入。
tree open <path>  新建 Branch 并绑定目录（无头服务器用）。

裸运行 tree 等同 tree tray（--tray=false 时等同 tree web），保留旧行为。`,
		Version:       version.String(),
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !rootServe {
				return errors.New("--serve=false 已无对应模式（旧桌面 GUI 已删除），请用 tree web / tree tray")
			}
			return runWithOptions(rootOpts, rootTray)
		},
	}
	root.SetVersionTemplate("{{.Version}}\n")
	addServeFlags(root, &rootOpts, true)
	root.Flags().BoolVar(&rootTray, "tray", true, "菜单栏托盘图标（打开 UI/退出；无显示环境用 --tray=false 走纯 headless，等同 tree web）")
	root.Flags().BoolVar(&rootServe, "serve", true, "兼容 flag：无操作，模式由子命令决定（web/tray）")

	webOpts := serveOptions{addr: defaultAddr}
	webCmd := &cobra.Command{
		Use:     "web",
		Aliases: []string{"serve"},
		Short:   "启动 Web 服务（无托盘）",
		Long: `启动 Web 服务（无托盘图标）。

  --addr 127.0.0.1:3417   指定完整监听地址（默认就是本机）
  --port 8080             只换端口，保留 --addr 的 host
  --open                  就绪后自动打开浏览器

非本机地址（--addr :3417 / 0.0.0.0）需配 --allow-remote：服务没有鉴权，
开启等于把读写文件与执行命令的能力向网络开放；反代域名用 --trusted-host 声明。`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWithOptions(webOpts, false)
		},
	}
	addServeFlags(webCmd, &webOpts, true)

	trayOpts := serveOptions{addr: defaultAddr}
	trayCmd := &cobra.Command{
		Use:   "tray",
		Short: "启动桌面托盘 + Web 服务（不自动打开浏览器）",
		Long: `在桌面环境启动菜单栏托盘图标和 Web 服务。
不会主动打开浏览器：点托盘图标「打开 UI」进入（或看启动输出的地址）。
无显示环境（ssh/CI）请改用 tree web。`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWithOptions(trayOpts, true)
		},
	}
	addServeFlags(trayCmd, &trayOpts, false)

	root.AddCommand(webCmd, trayCmd, newOpenCmd())
	return root
}
