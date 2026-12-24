package main

import (
	_ "embed"
	"log/slog"
	"sync"

	"github.com/gogpu/systray"
)

// 托盘（菜单栏常驻）：图标 + 打开 UI / 退出。
// 只在 cmd/tree 组装（main 包），internal/* 永不 import UI（分层铁律）。
// 无显示环境（ssh/CI）用 tree web 走纯 headless。
//
// 后端是 gogpu/systray：纯 Go、零 CGO，三端各自调原生 API
// （Windows Shell_NotifyIconW / macOS NSStatusItem / Linux D-Bus SNI），
// CGO_ENABLED=0 可从任意平台交叉编译（见 .github/workflows/release.yml）。

// 托盘图标由 scripts/gen-icons.mjs 从 scripts/brand-grid.mjs 的 oak-brand 生成：
// 取树冠 rows 0..11 / cols 2..13（去掉 y=12..15 树干），12x12 按 5x 最近邻
// 放大到 60x60，居中于 64x64 透明底；托盘缩得小，只要树冠，深浅外观都可读。
//
//go:embed trayicon.png
var trayIconPNG []byte

// activeTray 给 SIGTERM / serverErr 路径用：在托盘就绪后才能 Remove
// （main.go 经 trayReady 门控，见 runServe），菜单退出路径直接调实例方法。
var (
	trayMu     sync.Mutex
	activeTray *systray.SystemTray
)

// runTray 跑托盘事件循环（阻塞，macOS 要求主线程）：Show 后搭好菜单才调
// onReadyExtra（外部 Quit 只在这之后调，避免 Remove 跑在 Show 之前丢失）。
// 退出时先调 shutdown（调用方保证幂等）再 Remove 解开 Run。
func runTray(url string, shutdown func(), onReadyExtra ...func()) {
	tray := systray.New()
	menu := systray.NewMenu()
	menu.Add("打开 UI", func() { openBrowser(url) })
	menu.AddSeparator()
	menu.Add("退出", func() {
		shutdown()
		tray.Remove()
	})
	if len(trayIconPNG) > 0 {
		tray.SetIcon(trayIconPNG)
	}
	tray.SetTooltip(url).SetMenu(menu)
	tray.Show()

	trayMu.Lock()
	activeTray = tray
	trayMu.Unlock()
	for _, fn := range onReadyExtra {
		fn()
	}
	if err := tray.Run(); err != nil {
		slog.Warn("托盘事件循环退出", "err", err)
	}
	trayMu.Lock()
	activeTray = nil
	trayMu.Unlock()
}

// quitTray 给 runServe 的 signal/serverErr 看门狗用：托盘就绪后才调
// （经 trayReady 门控），Remove 在三端都是线程安全且能解开 Run。
func quitTray() {
	trayMu.Lock()
	t := activeTray
	trayMu.Unlock()
	if t != nil {
		t.Remove()
	}
}
