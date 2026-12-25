// Command tree 是 tree agent harness 的 Web 后端启动器（CLI/托盘入口）。
//
// 子命令在 cli.go 组装（Cobra）：
//
//	ta web  [--addr 127.0.0.1:3417] [--port 3417] [--open] [--static web/dist]
//	ta tray [--addr 127.0.0.1:3417] [--port 3417] [--static web/dist]
//	ta open <path> [--addr ...] [--port ...] [--name 标题]
//
// 裸 `ta`（无子命令）只打印用法提示；启动模式由 web/tray 子命令显式指定。
// 服务本体（配置 → 引擎 → 传输 → 监听）在 internal/serve 组装，与 desktop 共用。
package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/xcrong/tree"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/serve"
	"github.com/xcrong/tree/internal/updater"
	"github.com/xcrong/tree/internal/version"
)

func main() {
	// 命令树在 cli.go；错误由这里统一 Fatal，故根命令开了
	// SilenceErrors/SilenceUsage，避免服务期错误再刷一屏 usage。
	if err := newRootCmd().Execute(); err != nil {
		log.Fatal(err)
	}
}

func runServe(addr, staticDir string, open, useTray bool, trustedHosts []string) error {
	upd := updater.New(version.Version)
	svc, err := serve.Start(serve.Options{
		Addr:         addr,
		StaticDir:    staticDir,
		TrustedHosts: trustedHosts,
		EmbeddedFS:   webdist.EmbeddedDist(),
		Updater:      upd,
	})
	if err != nil {
		return err
	}
	// 线上 bin 更新重启交接：Exec 前引擎收尾标 interrupted 落盘（见 engine.PrepareRestart），
	// 新进程 serve 前由 ResumeInterrupted 续跑被打断的 turn（serve.Start 内已调）。
	upd.SetPrepareRestart(svc.Engine().PrepareRestart)
	upd.SetAbortRestart(svc.Engine().AbortRestart)

	url := svc.URL
	fmt.Printf("tree serve: %s  (自查 /api/health)\n", url)
	if open {
		go func() {
			time.Sleep(300 * time.Millisecond)
			openBrowser(url)
		}()
	}
	if !useTray {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		go func() {
			<-ctx.Done()
			slog.Info("收到退出信号，同步 Thread 后关闭")
			svc.Shutdown()
		}()
		if err := svc.Serve(); err != nil {
			svc.Shutdown()
			return err
		}
		return nil
	}
	// 托盘模式：托盘事件循环接管主线程（macOS 要求），server 跑 goroutine；
	// 预占端口成功后才进托盘：端口被占直接返回 error，不进 Run（否则 Remove 跑在 Run/Show 之前丢失，主线程卡死，Ctrl-C 也退不出）。
	// Remove 只在 Run 就绪后调（经 trayReady 门控），SIGTERM 也接（kill 默认信号）。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serverErr := make(chan error, 1)
	go func() {
		if err := svc.Serve(); err != nil {
			slog.Error("服务异常退出", "err", logging.ErrText(err, 200))
			serverErr <- err
		}
	}()
	trayReady := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case err := <-serverErr:
			// 回填，给 runTray 返回后透出（cap=1，刚取走不会阻塞）。
			serverErr <- err
		}
		<-trayReady
		quitTray()
	}()
	runTray(url, svc.Shutdown, func() { close(trayReady) })
	svc.Shutdown()
	select {
	case err := <-serverErr:
		return err
	default:
		return nil
	}
}

// browserOpenCommand 按平台返回打开浏览器的命令与参数。
// Windows 走 cmd /c start：rundll32 url.dll,FileOpenProtocol 的入口在新版
// Windows 已不存在，会弹 RunDLL 错误框且浏览器打不开（issue #8）。
func browserOpenCommand(goos, url string) (string, []string) {
	switch goos {
	case "darwin":
		return "open", []string{url}
	case "windows":
		return "cmd", []string{"/c", "start", "", url}
	default:
		return "xdg-open", []string{url}
	}
}

// openBrowser 尽力而为：失败只记 warn，不崩服务。
func openBrowser(url string) {
	name, args := browserOpenCommand(runtime.GOOS, url)
	if err := openBrowserCmd(exec.Command(name, args...), func(err error) {
		if err != nil {
			slog.Warn("打开浏览器子进程退出异常", "url", url, "err", logging.ErrText(err, 200))
		}
	}); err != nil {
		slog.Warn("自动开浏览器失败，请手动打开", "url", url, "err", logging.ErrText(err, 200))
	}
}

// openBrowserCmd 启动打开浏览器的子进程并异步 Wait 回收：托盘长驻，
// 菜单「打开 UI」每点一次都会拉起短命子进程，不 Wait 会持续堆积 zombie。
func openBrowserCmd(cmd *exec.Cmd, onDone func(error)) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { onDone(cmd.Wait()) }()
	return nil
}
