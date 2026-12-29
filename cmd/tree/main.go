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
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sync"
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
		if errors.Is(err, errStatusNotRunning) {
			os.Exit(3)
		}
		log.Fatal(err)
	}
}

func runServe(addr, staticDir string, open, useTray, allowRemote bool, trustedHosts []string, ds *daemonSession, bindRetry time.Duration) error {
	var shutdownToken string
	var onShutdown func()
	if ds != nil {
		shutdownToken, onShutdown = ds.token, ds.requestStop
	}
	upd := updater.New(version.Version)
	var finish func()
	// 交接重启成功后由 updater 调 finish：svc.Shutdown 先释放端口，再按 pid+token 归属删 pidfile。
	// 这里先包一层闭包，等 serve.Start 成功后给 finish 赋真实实现。
	upd.SetQuit(func() { finish() })
	upd.SetStartFailure(writeStartFailure)
	var handoverStdio io.Writer
	if ds != nil {
		logFile, err := os.OpenFile(daemonLogPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return fmt.Errorf("打开交接日志 %s 失败: %w", daemonLogPath(), err)
		}
		defer logFile.Close()
		handoverStdio = logFile
	}
	upd.SetRestartHandover(func() updater.RestartHandover {
		h := updater.RestartHandover{Env: []string{handoverEnv + "=1"}}
		if ds != nil {
			// daemon 子进程启动时自行 Unsetenv(TA_DAEMON)，交接 spawn 必须显式加回，
			// 新进程才会直接跑服务本体而不是再 daemonize 一遍。
			h.Env = append(h.Env, daemonEnv+"=1")
			h.Stdio, h.Detach = handoverStdio, true
		}
		h.Preflight = preflightConfig
		return h
	})
	svc, err := serve.Start(serve.Options{
		Addr:          addr,
		StaticDir:     staticDir,
		TrustedHosts:  trustedHosts,
		AllowRemote:   allowRemote,
		EmbeddedFS:    webdist.EmbeddedDist(),
		Updater:       upd,
		ShutdownToken: shutdownToken,
		OnShutdown:    onShutdown,
		BindRetry:     bindRetry,
	})
	if err != nil {
		writeStartFailure(err.Error())
		return err
	}
	// 端口已绑定、状态加载完成：清掉上次启动失败留痕。
	clearStartFailure()
	// 线上 bin 更新重启交接：交接前引擎收尾标 interrupted 落盘（见 engine.PrepareRestart），
	// 新进程 serve 前由 ResumeInterrupted 续跑被打断的 turn（serve.Start 内已调）。
	upd.SetPrepareRestart(svc.Engine().PrepareRestart)
	upd.SetAbortRestart(svc.Engine().AbortRestart)

	// 信号、/api/shutdown、托盘退出、更新交接四条路径都收敛到同一收尾：Shutdown 同步 Thread 后退出，
	// 再按 pid/token 归属条件删 pidfile（前台模式 ds==nil 时只 Shutdown）。
	finish = sync.OnceFunc(func() {
		svc.Shutdown()
		if ds != nil {
			ds.removePidfileIfOwned()
		}
		if daemonLogFlush != nil {
			daemonLogFlush()
		}
	})
	// 后台模式下直接复用 daemonSession.stopCh，让 /api/shutdown、信号、托盘退出
	// 三条路径关的是同一个 channel。
	stopCh := make(chan struct{})
	requestStop := sync.OnceFunc(func() { close(stopCh) })
	if ds != nil {
		stopCh = ds.stopCh
		requestStop = ds.requestStop
	}

	if ds != nil {
		if u, perr := url.Parse(svc.URL); perr == nil {
			if err := ds.writePidfile(u.Host, svc.URL); err != nil {
				finish()
				return err
			}
		}
	}

	url := svc.URL
	fmt.Printf("tree serve: %s  (自查 /api/health)\n", url)
	if open {
		go func() {
			time.Sleep(300 * time.Millisecond)
			openBrowser(url)
		}()
	}
	// 退出信号（Ctrl+C / SIGTERM）：第一下走优雅收尾——在跑的 turn 等当前这一步（模型这轮输出/工具批次）
	// 跑完，在协作边界落 suspended，新进程自动续跑；收尾期间再按一下强制退出（等同崩溃，下次启动按 interrupted 恢复）。
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		<-sigCh
		slog.Info("收到退出信号，等在跑 Thread 到边界暂停后同步关闭（再按一次强制退出）")
		requestStop()
		<-sigCh
		slog.Warn("再次收到退出信号，强制退出（下次启动按崩溃语义恢复）")
		os.Exit(130)
	}()
	if !useTray {
		go func() {
			<-stopCh
			finish()
		}()
		if err := svc.Serve(); err != nil {
			finish()
			return err
		}
		finish()
		return nil
	}
	// 托盘模式：托盘事件循环接管主线程（macOS 要求），server 跑 goroutine；
	// 预占端口成功后才进托盘：端口被占直接返回 error，不进 Run（否则 Remove 跑在 Run/Show 之前丢失，主线程卡死，Ctrl-C 也退不出）。
	// Remove 只在 Run 就绪后调（经 trayReady 门控），SIGTERM 也接（kill 默认信号）。
	serverErr := make(chan error, 1)
	go func() {
		if err := svc.Serve(); err != nil {
			slog.Error("服务异常退出", "err", logging.ErrText(err, 200))
			serverErr <- err
		}
		requestStop()
	}()
	trayReady := make(chan struct{})
	go func() {
		select {
		case <-stopCh:
		case err := <-serverErr:
			// 回填，给 runTray 返回后透出（cap=1，刚取走不会阻塞）。
			serverErr <- err
		}
		<-trayReady
		quitTray()
		finish()
	}()
	runTray(url, requestStop, func() { close(trayReady) })
	finish()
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
