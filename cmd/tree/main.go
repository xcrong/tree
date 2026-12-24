// Command tree 是 tree agent harness 的 Web 后端启动器。
//
// 子命令在 cli.go 组装（Cobra）：
//
//	ta web  [--addr 127.0.0.1:3417] [--port 3417] [--open] [--static web/dist]
//	ta tray [--addr 127.0.0.1:3417] [--port 3417] [--static web/dist]
//	ta open <path> [--addr ...] [--port ...] [--name 标题]
//
// 裸 `ta`（无子命令）只打印用法提示；启动模式由 web/tray 子命令显式指定。
// internal/* 的组装只在这里发生。
package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/xcrong/tree"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/engine"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/mcp"
	"github.com/xcrong/tree/internal/providerctl"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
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
	logPath := logging.Setup()
	cfgPath, cfgErr := providers.DefaultConfigPath()
	if cfgErr != nil {
		cfgPath = "未知(" + cfgErr.Error() + ")"
	}
	slog.Info("tree 启动", "version", version.String(), "config", cfgPath, "log", logPath)
	cfg, err := loadFullConfig(cfgPath, cfgErr)
	if err != nil {
		return err
	}
	provs, def := cfg.Providers, cfg.DefaultProvider
	slog.Info("供应商列表", "default", def, "count", len(provs))
	for _, p := range provs {
		slog.Info("供应商", "info", p.Redacted())
	}
	p, current, curModel := initialProvider(provs, def)
	slog.Info("选择供应商", "id", current, "config", cfgPath, "log", logPath)
	bus := transport.NewEventBus()
	reg := tools.NewRegistry()
	eng := engine.New(p, bus, reg)
	// 实验性 LLM 二判续跑开关（默认关）：启动按配置注入，设置页改动经 providerctl hooks 热更新。
	eng.SetLLMJudgeContinue(cfg.LLMJudgeContinue)
	// 每 turn 自动判定思考强度开关（默认关）：同上经 hooks 热更新。
	eng.SetAutoThinkingEffort(cfg.AutoThinkingEffort)
	// Thread 持久化：先 Load 全量（含归档，前端按 status 自行隐藏/取消归档）。
	threadDir := domain.ThreadsDir()
	eng.SetStoreDir(threadDir)
	if err := eng.LoadThreads(true); err != nil {
		slog.Warn("Thread 恢复失败，从空启动", "dir", threadDir, "err", logging.ErrText(err, 200))
	}
	// 冷启动默认临时 Branch：空库建 tmp Branch 绑临时工作区，开箱就有地方说话（幂等：只在零 Branch 时建一次）。
	if len(eng.ListBranches()) == 0 {
		tmpWS, tmpErr := domain.EnsureTempWorkspace()
		if tmpErr != nil {
			slog.Warn("临时目录准备失败，跳过默认 tmp Branch", "err", logging.ErrText(tmpErr, 200))
		} else if _, tmpErr := eng.CreateBranch(context.Background(), "tmp", []domain.Workspace{tmpWS}); tmpErr != nil {
			slog.Warn("默认 tmp Branch 创建失败，跳过", "err", logging.ErrText(tmpErr, 200))
		}
	}

	ctl := providerctl.New(providerctl.Options{
		Providers: provs, Current: current, Model: curModel, CfgPath: cfgPath,
		Swap: eng.SetProvider, Hooks: eng,
		DefaultProvider: cfg.DefaultProvider, DefaultModel: cfg.DefaultModel,
		MasterDefault:      cfg.MasterDefault,
		LLMJudgeContinue:   cfg.LLMJudgeContinue,
		AutoThinkingEffort: cfg.AutoThinkingEffort,
		KindDefaults:       cfg.KindDefaults,
	})
	// 分模型注入：resolver 按 ID 从已加载供应商 Build（结果由 engine 按 ID 缓存，
	// 更换 resolver 清缓存）；kind 默认 + [defaults] 全局当前选择（底栏同源，重启还原）。
	eng.SetProviderResolver(ctl.BuildProvider)
	eng.SetKindProviderDefaults(providers.KindDefaultsByThreadKind(cfg.KindDefaults))
	if err := eng.SetCodemodeOptions(cfg.Codemode.Mode, cfg.Codemode.InlineBudget); err != nil {
		slog.Warn("[codemode] 配置非法已忽略", "err", err)
	}
	// MCP 远程工具：独立配置 ~/.config/tree/mcp.toml（不存在时幂等写入内置 Exa 预设，种子在 cmd 层）。
	// 任何失败只 warn 后无 MCP 启动，绝不阻断服务。
	mcpMgr := mcp.NewManager()
	mcpMgr.SetServerReadOnlyTools(exaMCPServerID, exaMCPReadOnlyTools...)
	var mcpCfgs []mcp.ServerConfig
	if mcpPath, perr := mcp.DefaultMCPConfigPath(); perr != nil {
		slog.Warn("MCP 配置路径获取失败，跳过 MCP", "err", logging.ErrText(perr, 200))
	} else if cfgs, lerr := ensureBuiltinExaMCP(mcpPath); lerr != nil {
		slog.Warn("MCP 配置加载失败，跳过 MCP", "path", mcpPath, "err", logging.ErrText(lerr, 200))
	} else {
		mcpCfgs = cfgs
	}
	if len(mcpCfgs) > 0 {
		// pending namespace 先登记再异步连接：服务就绪后即可响应脚本，
		// 脚本按名调用连接中的 MCP 工具会最多等 60s（不阻塞其它脚本逻辑）。
		mcpMgr.RegisterPendingNamespaces(mcpCfgs, reg)
		go func() {
			mcpCtx, mcpCancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer mcpCancel()
			mcpMgr.Start(mcpCtx, mcpCfgs, reg)
		}()
	}
	srv := transport.NewServer(eng, bus, staticDir)
	srv.SetProviders(ctl)
	srv.SetTrustedHosts(trustedHosts)
	srv.SetMCP(mcpMgr.ListServerStatuses)
	upd := newUpdater(version.Version)
	// 线上 bin 更新重启交接：Exec 前引擎收尾标 interrupted 落盘（见 engine.PrepareRestart），
	// 新进程 serve 前由 ResumeInterrupted 续跑被打断的 turn（见下方 Listen 成功后）。
	upd.SetPrepareRestart(eng.PrepareRestart)
	upd.SetAbortRestart(eng.AbortRestart)
	srv.SetUpdater(upd)
	// release 单二进制：内嵌 dist 兜底（磁盘 web/dist 仍优先，见 transport/static.go）。
	if efs := webdist.EmbeddedDist(); efs != nil {
		srv.SetEmbeddedFS(efs)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败（端口已被占用？先关掉旧进程：lsof -iTCP:%s -sTCP:LISTEN）：%w", addr, listenPort(addr), err)
	}
	hs := &http.Server{Handler: srv.Handler()}
	// 端口已占下再续跑被打断的 turn：Listen 失败（端口被占）直接退出时不白跑一轮；
	// resolver/MCP 已在上方接好，续跑 loop 与正常 turn 同路径。
	eng.ResumeInterrupted()
	url := browserURL(addr)
	slog.Info("tree serve 就绪", "url", url, "active", "见 /api/branches")
	fmt.Printf("tree serve: %s  (自查 /api/health)\n", url)
	if open {
		go func() {
			time.Sleep(300 * time.Millisecond)
			openBrowser(url)
		}()
	}

	var once sync.Once
	shutdown := func() {
		once.Do(func() {
			slog.Info("关闭服务，同步 Thread")
			eng.ShutdownBgJobs() // 后台命令不孤立存活：退出前强制杀全部在途 bg 并落 killed 唤醒块
			if err := eng.Sync(); err != nil {
				slog.Warn("退出同步 Thread 失败", "dir", threadDir, "err", logging.ErrText(err, 200))
			}
			mcpMgr.Close()
			srv.CloseServer()
			_ = hs.Close()
		})
	}
	if !useTray {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		go func() {
			<-ctx.Done()
			slog.Info("收到退出信号，同步 Thread 后关闭")
			shutdown()
		}()
		if err := hs.Serve(ln); err != nil && err != http.ErrServerClosed {
			shutdown()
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
		if err := hs.Serve(ln); err != nil && err != http.ErrServerClosed {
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
	runTray(url, shutdown, func() { close(trayReady) })
	shutdown()
	select {
	case err := <-serverErr:
		return err
	default:
		return nil
	}
}

// initialProvider 选并构建启动供应商：无供应商、找不到或构建失败时降级
// 返回 nil provider 与空 current/model（只 warn 不 error）——服务照常启动，
// 用户进设置页补配/修复，绝不堵首启（issue #6）；引擎对 nil provider 已有守卫。
func initialProvider(provs []providers.CustomProvider, def string) (providers.Provider, string, string) {
	if len(provs) == 0 {
		slog.Warn("无可用供应商：服务降级启动，请在设置页新建供应商（配置路径见上方启动日志）")
		return nil, "", ""
	}
	current := pickProvider(provs, def)
	cp, err := providers.Find(provs, current)
	if err != nil {
		slog.Warn("默认供应商不存在，降级启动", "id", current, "err", logging.ErrText(err, 200))
		return nil, "", ""
	}
	p, err := cp.Build(nil)
	if err != nil {
		slog.Warn("启动供应商构建失败，降级启动（可进设置页修复）", "id", current, "err", logging.ErrText(err, 200))
		return nil, "", ""
	}
	return p, cp.ID, cp.Model
}

// loadFullConfig 读全量配置：缺文件视为空（上层降级启动），
// 家目录失败或解析失败返回 error。
func loadFullConfig(cfgPath string, cfgErr error) (providers.Config, error) {
	if cfgErr != nil {
		return providers.Config{}, cfgErr
	}
	if _, serr := os.Stat(cfgPath); serr != nil {
		if os.IsNotExist(serr) {
			return providers.Config{}, nil
		}
		return providers.Config{}, fmt.Errorf("读配置失败: %w", serr)
	}
	return providers.LoadConfigFileFull(cfgPath)
}

// pickProvider 选启动 current：配置默认（[defaults] provider）优先，其次 magpie，最后第一个。
// 配置默认须压过 magpie 特判，否则落盘改默认、重启仍被 magpie 遮蔽。
func pickProvider(provs []providers.CustomProvider, def string) string {
	if def != "" {
		if _, err := providers.Find(provs, def); err == nil {
			return def
		}
	}
	for _, p := range provs {
		if p.ID == "magpie" {
			return "magpie"
		}
	}
	return provs[0].ID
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
