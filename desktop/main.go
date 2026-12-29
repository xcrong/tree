// Command desktop 是 TreeAgent 的桌面壳（Wails 3）：进程内起与 ta web 同源的服务，
// 原生 webview 窗口直接加载本机地址 http://127.0.0.1:<port>——REST/SSE/WebSocket/
// 终端全部同源，前端不为桌面版改一行。
//
// 服务组装共用 internal/serve（与 cmd/tree 同一份）；本包只做窗口/托盘/单实例的 UI 壳：
// 关窗=隐藏到托盘（后台 Thread 继续跑），托盘「退出」或 Cmd+Q 才同步落盘关服务。
//
// 远程访问与 ta web 同口径：--addr / --port / --allow-remote / --trusted-host（默认只监听
// 127.0.0.1；非本机地址必须显式 --allow-remote，服务无鉴权）。Finder 直接双击不带参数,
// 需要远程时从终端或 `open -na TreeAgent --args --addr 0.0.0.0:3417 --allow-remote` 启动。
package main

import (
	_ "embed"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/xcrong/tree"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/serve"
	"github.com/xcrong/tree/internal/updater"
	"github.com/xcrong/tree/internal/version"
)

const (
	// appName 是应用名（命名真源见 BRAND.md；窗口标题用 version.String()）。
	appName = "TreeAgent"
	// singleInstanceID 与 desktop/wails.yaml 的 bundle identifier 一致，跨平台单实例锁共用。
	singleInstanceID = "me.xcrong.tree"
)

// options 是桌面壳的启动参数，flag 名与语义对齐 ta web/tray。
type options struct {
	addr         string
	port         int
	staticDir    string
	showVersion  bool
	allowRemote  bool
	trustedHosts []string
	// explicitNet 记录用户是否显式给了 --addr/--port：显式指定端口被占时直接报错，
	// 不静默退回随机端口（远程访问/端口转发场景端口必须稳定）。
	explicitNet bool
}

// 托盘图标与 App 图标源自同一品牌资产（scripts/gen-icons.mjs 生成，见 BRAND.md §5）。
//
//go:embed assets/trayicon.png
var trayIconPNG []byte

//go:embed assets/appicon.png
var appIconPNG []byte

func main() {
	opts, err := parseOptions(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if opts.showVersion {
		fmt.Println(version.String())
		return
	}
	listenAddr, err := serve.ResolveAddr(opts.addr, opts.port)
	if err != nil {
		log.Fatal(err)
	}
	if err := serve.CheckLoopbackOnly(listenAddr, opts.allowRemote); err != nil {
		log.Fatal(err)
	}

	var svc *serve.Service
	var window *application.WebviewWindow
	showWindow := func() {
		if window == nil {
			return
		}
		window.Show()
		window.Focus()
	}

	// 先建 app 再起服务：application.New 会抢单实例锁，第二实例在此直接退出，
	// 不会走到 serve.Start 去和首个实例抢 Thread 目录/端口。
	app := application.New(application.Options{
		Name:        appName,
		Description: "自托管、桌面里的编码 Agent 调度台",
		Icon:        appIconPNG,
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: singleInstanceID,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				showWindow()
			},
		},
		Mac: application.MacOptions{
			// 关窗只是隐藏到托盘，后台 Thread 继续跑；真正退出走托盘菜单或 Cmd+Q。
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		OnShutdown: func() {
			if svc != nil {
				svc.Shutdown()
			}
		},
	})

	// 桌面在线更新与窗口标题同源版本；PrepareRestart/AbortRestart 与 Wails 退出回调一并注入。
	upd := updater.NewDesktop(version.Version)
	upd.SetQuit(app.Quit)

	svc, err = serve.Start(serve.Options{
		Addr:         pickAddr(listenAddr, !opts.explicitNet),
		StaticDir:    resolveStaticDir(opts.staticDir),
		TrustedHosts: opts.trustedHosts,
		AllowRemote:  opts.allowRemote,
		EmbeddedFS:   webdist.EmbeddedDist(),
		Updater:      upd,
	})
	if err != nil {
		slog.Error("桌面服务启动失败", "err", logging.ErrText(err, 200))
		log.Fatal(err)
	}
	upd.SetPrepareRestart(svc.Engine().PrepareRestart)
	upd.SetAbortRestart(svc.Engine().AbortRestart)
	if !serve.IsLoopbackListen(listenAddr) {
		slog.Warn("监听非本机地址且无鉴权", "addr", listenAddr, "url", svc.URL)
	}

	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:      "main",
		Title:     version.String(),
		Width:     1440,
		Height:    960,
		MinWidth:  960,
		MinHeight: 640,
		URL:       svc.URL,
		// 与 web/src/styles/tokens.css 的深色底 --tree-bg 一致，避免白闪。
		BackgroundColour: application.NewRGB(0x0e, 0x13, 0x10),
	})
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		window.Hide()
		e.Cancel()
	})

	tray := app.SystemTray.New()
	tray.SetIcon(trayIconPNG)
	tray.SetTooltip(version.String())
	menu := app.NewMenu()
	// 收件箱入口：有未读才显形（文案带条数），点开把窗口拉回来；无未读隐藏不占菜单。
	inboxItem := menu.Add("收件箱").OnClick(func(*application.Context) { showWindow() })
	inboxItem.SetHidden(true)
	menu.Add("打开主窗口").OnClick(func(*application.Context) { showWindow() })
	menu.AddSeparator()
	menu.Add("退出").OnClick(func(*application.Context) { app.Quit() })
	tray.SetMenu(menu)

	// 服务跑 goroutine（Wails 事件循环占主线程，macOS 要求）；服务异常退出则关应用。
	go func() {
		if err := svc.Serve(); err != nil {
			slog.Error("桌面服务异常退出", "err", logging.ErrText(err, 200))
			app.Quit()
		}
	}()

	// 收件箱提醒：窗口标题 / 托盘提示 / 托盘菜单三处原生可见面都反映未读数——关窗隐藏到托盘、
	// 或 app 不在前台时也能看到 Thread 跑完的结果（Wails 3.2 无坞标与系统通知 API，故用这三种原生面）。
	// 未读集取引擎内存真相（ListInbox 只扫内存：1 次互斥锁 + map 扫描，不写盘不发 HTTP）。
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		last := -1
		for range ticker.C {
			n := len(svc.Engine().ListInbox())
			if n == last {
				continue
			}
			last = n
			title, tooltip, label := inboxReminderTexts(n)
			window.SetTitle(title)
			tray.SetTooltip(tooltip)
			// MenuItem.SetLabel 不走主线程派发，必须显式回主线程（macOS AppKit 只许主线程改菜单）。
			application.InvokeSync(func() {
				inboxItem.SetLabel(label)
				inboxItem.SetHidden(n == 0)
			})
		}
	}()

	if err := app.Run(); err != nil {
		slog.Error("桌面应用退出异常", "err", logging.ErrText(err, 200))
	}
	svc.Shutdown()
}

// inboxReminderTexts 未读数 → 桌面壳三处原生可见面的文案（窗口标题前缀 / 托盘提示 / 托盘菜单项）。
// 0 条时标题与提示回版本原文，菜单项标签保持「收件箱」（显隐由调用方按 n 决定）。
func inboxReminderTexts(unread int) (title, tooltip, label string) {
	title, tooltip, label = version.String(), version.String(), "收件箱"
	if unread > 0 {
		title = fmt.Sprintf("(%d) %s", unread, version.String())
		tooltip = fmt.Sprintf("%s · %d 条未读", version.String(), unread)
		label = fmt.Sprintf("收件箱（%d 条未读）", unread)
	}
	return title, tooltip, label
}

// parseOptions 解析桌面壳的启动参数（与 ta web 同名同义，默认值指向本机默认地址）。
func parseOptions(args []string) (options, error) {
	opts := options{addr: serve.DefaultAddr}
	fs := flag.NewFlagSet(appName, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&opts.addr, "addr", serve.DefaultAddr, "监听地址（host:port，默认仅本机；非本机地址需配 --allow-remote）")
	fs.IntVar(&opts.port, "port", 0, "监听端口（覆盖 --addr 的端口部分；0=用 --addr 的端口）")
	fs.StringVar(&opts.staticDir, "static", "", "静态目录（默认自动找 web/dist，找不到走内嵌 dist/提示页）")
	fs.BoolVar(&opts.showVersion, "version", false, "打印版本号并退出")
	fs.BoolVar(&opts.allowRemote, "allow-remote", false, "允许监听非本机地址并放开远程终端 WS（服务无鉴权，开启等于向网络开放文件读写与命令执行）")
	fs.Func("trusted-host", "额外信任的 Host 域名（反代/自定义域名；可多次给或逗号分隔）", func(v string) error {
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				opts.trustedHosts = append(opts.trustedHosts, name)
			}
		}
		return nil
	})
	// macOS Finder 启动可能带上 -psn_* 伪参数，不是本应用的开关，先剔掉再解析。
	filtered := args[:0:0]
	for _, a := range args {
		if strings.HasPrefix(a, "-psn_") {
			continue
		}
		filtered = append(filtered, a)
	}
	if err := fs.Parse(filtered); err != nil {
		return options{}, err
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "addr" || f.Name == "port" {
			opts.explicitNet = true
		}
	})
	return opts, nil
}

// pickAddr 默认用与 ta web 相同的 127.0.0.1:3417；该端口被占（本机已跑 ta web/tray）
// 时退回系统分配的空闲端口：窗口按 Service.URL 打开，不跟已有服务抢端口。
// 用户显式给了 --addr/--port（allowFallback=false）时原样返回，端口被占由 serve.Start 报错。
func pickAddr(listenAddr string, allowFallback bool) string {
	if !allowFallback {
		return listenAddr
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return "127.0.0.1:0"
	}
	_ = ln.Close()
	return listenAddr
}

// resolveStaticDir：显式 --static 优先；否则非 release（未内嵌 dist）时把仓库的
// web/dist 指给服务——`wails3 dev`/`wails3 run` 的 cwd 是 desktop/，transport
// 默认按 cwd 找 web/dist 找不到。
func resolveStaticDir(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if webdist.EmbeddedDist() != nil {
		return ""
	}
	for _, c := range []string{"../web/dist", "web/dist"} {
		if _, err := os.Stat(filepath.Join(c, "index.html")); err == nil {
			return c
		}
	}
	return ""
}
