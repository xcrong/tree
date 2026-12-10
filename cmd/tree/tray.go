package main

import (
	_ "embed"

	"github.com/getlantern/systray"
)

// 托盘（菜单栏常驻）：图标 + 打开 UI / 退出。
// 只在 cmd/tree 组装（main 包），internal/* 永不 import UI（分层铁律）。
// 无显示环境（ssh/CI）用 --tray=false 走纯 headless。

// 托盘图标即产品 logo 的树冠：web/public/favicon.svg（16x16 像素树）去掉树干
// （y=12..15 两棕），树冠 10x12 按 5x 点采样放大到 50x60 居于 64x64 透明底。
// 托盘缩得小，整树（含细树干）显得更小；只要树冠，显示更大，深浅外观都可读。
//
//go:embed trayicon.png
var trayIconPNG []byte

// runTray 跑 systray 事件循环（阻塞，macOS 要求主线程）：就绪后搭菜单，
// 点退出时先调 shutdown（调用方保证幂等）再退循环。
// onReadyExtra 在托盘就绪后调（Quit 只在这里之后调，避免 Quit 跑在 Run 之前丢失导致卡死）。
func runTray(url string, shutdown func(), onReadyExtra ...func()) {
	systray.Run(
		func() {
			if len(trayIconPNG) > 0 {
				systray.SetIcon(trayIconPNG)
			}
			systray.SetTooltip(url)
			mOpen := systray.AddMenuItem("打开 UI", "在浏览器打开 tree")
			systray.AddSeparator()
			mQuit := systray.AddMenuItem("退出", "同步会话后退出 tree")
			go func() {
				for {
					select {
					case <-mOpen.ClickedCh:
						openBrowser(url)
					case <-mQuit.ClickedCh:
						shutdown()
						systray.Quit()
						return
					}
				}
			}()
			for _, fn := range onReadyExtra {
				fn()
			}
		},
		func() {},
	)
}
