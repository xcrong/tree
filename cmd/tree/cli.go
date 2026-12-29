package main

import (
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/spf13/cobra"
	"github.com/xcrong/tree/internal/serve"
	"github.com/xcrong/tree/internal/version"
)

// defaultPortFlag 是 --port 的哨兵值：0 表示未指定，用 --addr 的端口/host-only 时用默认端口
// （默认监听地址/端口真源在 internal/serve，与 desktop 共用）。
const defaultPortFlag = 0

// serveOptions 是 web/tray 两个命令共用的一组启动参数，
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
	// bindRetry 由交接哨兵触发，传给 serve.Options，供新实例等旧进程释放端口。
	bindRetry time.Duration
}

// listenAddr 把 --addr/--port 合成最终监听地址（规则见 serve.ResolveAddr）。
func (o serveOptions) listenAddr() (string, error) {
	return serve.ResolveAddr(o.addr, o.port)
}

// addServeFlags 给一条命令挂上共用启动 flag。withOpen=false 的命令
// （tray）不提供 --open：它的契约就是不主动弹浏览器，靠托盘图标打开。
func addServeFlags(cmd *cobra.Command, o *serveOptions, withOpen bool) {
	f := cmd.Flags()
	f.StringVar(&o.addr, "addr", serve.DefaultAddr, "监听地址（host:port，默认仅本机；非本机地址需配 --allow-remote）")
	f.IntVar(&o.port, "port", defaultPortFlag, "监听端口（覆盖 --addr 的端口部分；0=用 --addr 的端口）")
	f.StringVar(&o.staticDir, "static", "", "静态目录（默认自动找 web/dist，找不到走内嵌 dist/提示页）")
	f.BoolVar(&o.allowRemote, "allow-remote", false, "允许监听非本机地址并放开远程终端 WS（服务无鉴权，开启等于向网络开放文件读写与命令执行）")
	f.StringSliceVar(&o.trustedHosts, "trusted-host", nil, "额外信任的 Host 域名（反代/自定义域名；默认只认 IP 字面量与 localhost）")
	if withOpen {
		f.BoolVar(&o.open, "open", false, "服务就绪后自动打开浏览器")
	}
}

// checkLoopbackOnly / isLoopbackListen 的真源在 internal/serve（与 desktop 共用）。
func runWithOptions(o serveOptions, useTray bool, ds *daemonSession) error {
	addr, err := o.listenAddr()
	if err != nil {
		return err
	}
	if err := serve.CheckLoopbackOnly(addr, o.allowRemote); err != nil {
		return err
	}
	if !serve.IsLoopbackListen(addr) {
		slog.Warn("监听非本机地址且无鉴权", "addr", addr)
	}
	if os.Getenv(handoverEnv) == "1" {
		// 交接哨兵只用于本次启动的端口重试，用完即清，不泄漏给 agent 起的 shell/子进程。
		_ = os.Unsetenv(handoverEnv)
		o.bindRetry = handoverBindRetry
	}
	return runServe(addr, o.staticDir, o.open, useTray, o.allowRemote, o.trustedHosts, ds, o.bindRetry)
}

// newRootCmd 组装命令树：web（无托盘）/ tray（桌面托盘）/ open（新建 Branch，见 open.go）。
// 根命令本身不执行：`ta` 不带子命令时只打印用法提示，启动模式一律由子命令显式指定。
func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "ta",
		Short: "TreeAgent (ta) — 自托管、浏览器里的编码 Agent 调度台",
		Long: `ta web   启动 Web 服务（无托盘），加 --open 自动开浏览器。
ta tray  启动桌面托盘 + Web 服务，不主动打开浏览器，点托盘图标进入。
ta start [--tray]  后台启动服务（默认 web，--tray 托盘），pidfile 与日志在 ~/.local/share/tree/。
ta stop            优雅停止后台服务。
ta status          查后台服务状态（运行中退出码 0，未运行 3）。
ta log [-n 50] [-f]  查看后台服务日志末尾（-f 持续跟踪输出）。
ta open <path>  新建 Branch 并绑定目录（无头服务器用）。`,
		Version:       version.String(),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("{{.Version}}\n")

	webOpts := serveOptions{addr: serve.DefaultAddr}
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
			return runWithOptions(webOpts, false, nil)
		},
	}
	addServeFlags(webCmd, &webOpts, true)

	trayOpts := serveOptions{addr: serve.DefaultAddr}
	trayCmd := &cobra.Command{
		Use:   "tray",
		Short: "启动桌面托盘 + Web 服务（不自动打开浏览器）",
		Long: `在桌面环境启动菜单栏托盘图标和 Web 服务。
不会主动打开浏览器：点托盘图标「打开 UI」进入（或看启动输出的地址）。
无显示环境（ssh/CI）请改用 ta web。`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runWithOptions(trayOpts, true, nil)
		},
	}
	addServeFlags(trayCmd, &trayOpts, false)

	root.AddCommand(webCmd, trayCmd, newOpenCmd(), newStartCmd(), newStopCmd(), newStatusCmd(), newLogCmd())
	return root
}

// newStartCmd 后台启动：父进程 re-exec 自己（TA_DAEMON=1），子进程直接跑服务本体。
func newStartCmd() *cobra.Command {
	opts := serveOptions{addr: serve.DefaultAddr}
	var useTray bool
	cmd := &cobra.Command{
		Use:   "start",
		Short: "后台启动服务（默认 web，--tray 启用托盘）",
		Long: `在后台启动服务并写入 pidfile（~/.local/share/tree/ta.pid），日志追加到 ta.log。

  ta start               后台 web 模式，--open 可自动开浏览器
  ta start --tray        后台托盘模式（不主动打开浏览器）
  ta stop                优雅停止
  ta status              查运行状态
  ta log [-n 50] [-f]    看后台日志末尾（-f 持续跟踪）`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if useTray && cmd.Flags().Changed("open") {
				return fmt.Errorf("--tray 与 --open 不能同时使用：托盘模式不主动打开浏览器")
			}
			if useTray {
				opts.open = false
			}
			if os.Getenv(daemonEnv) == "1" {
				// 哨兵只用于本次 re-exec，用完即清：agent 起的 shell / 子进程继承它会把
				// 里面的 `ta start` 误当后台子进程跑成前台。
				_ = os.Unsetenv(daemonEnv)
				mode := "web"
				if useTray {
					mode = "tray"
				}
				ds, err := newDaemonSession(mode)
				if err != nil {
					return err
				}
				// 后台子进程自己把 stdio 接到轮转 ta.log（父进程 ta start 就绪后即退出）。
				if err := redirectDaemonStdio(daemonLogPath()); err != nil {
					fmt.Fprintf(os.Stderr, "ta.log 轮转接管失败，沿用继承日志句柄: %v\n", err)
				}
				return runWithOptions(opts, useTray, ds)
			}
			return runDaemonStart(opts, useTray)
		},
	}
	addServeFlags(cmd, &opts, true)
	cmd.Flags().BoolVar(&useTray, "tray", false, "后台托盘模式（不自动打开浏览器，与 --open 互斥）")
	return cmd
}

func newStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "优雅停止后台服务",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStop()
		},
	}
}

func newStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "查询后台服务状态（运行中 0，未运行 3）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStatus()
		},
	}
}
