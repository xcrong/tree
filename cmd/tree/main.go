// Command tree 是 tree agent harness 的 Web 后端启动器（serve-only）。
//
// `go run ./cmd/tree` 直接起 REST+SSE 服务供浏览器用。
// 用法：
//
//	go run ./cmd/tree [--addr 127.0.0.1:3417] [--static web/dist] [--open] [--tray=false]
//
// --serve 保留为无操作兼容 flag（不传也 serve）。
// internal/* 的组装只在这里发生。
package main

import (
	"context"
	"flag"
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

	"github.com/getlantern/systray"
	"github.com/xcrong/tree"
	"github.com/xcrong/tree/internal/engine"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/mcp"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
	"github.com/xcrong/tree/internal/version"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	addr := flag.String("addr", "127.0.0.1:3417", "监听地址")
	staticDir := flag.String("static", "", "静态目录（默认自动找 web/dist，找不到走内嵌 dist/提示页）")
	serve := flag.Bool("serve", true, "兼容 flag：当前唯一模式就是 serve")
	open := flag.Bool("open", false, "serve 就绪后自动开浏览器（开发期默认关：bun dev 另起端口，再弹会干扰测试）")
	tray := flag.Bool("tray", true, "菜单栏托盘图标（打开 UI/退出；无显示环境用 --tray=false 走纯 headless）")
	showVersion := flag.Bool("version", false, "打印版本并退出")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.String())
		return nil
	}
	if !*serve {
		return fmt.Errorf("--serve=false 已无对应模式（旧桌面 GUI 已删除），请直接 serve")
	}
	return runServe(*addr, *staticDir, *open, *tray)
}

func runServe(addr, staticDir string, open, useTray bool) error {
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
	if len(provs) == 0 {
		return fmt.Errorf("无可用供应商：请先写 ~/.config/tree/config.toml（见 internal/providers/config.go 注释）")
	}
	current := pickProvider(provs, def)
	slog.Info("供应商列表", "default", def, "count", len(provs))
	for _, p := range provs {
		slog.Info("供应商", "info", p.Redacted())
	}
	slog.Info("选择供应商", "id", current, "config", cfgPath, "log", logPath)
	cp, err := providers.Find(provs, current)
	if err != nil {
		return err
	}
	p, err := cp.Build(nil)
	if err != nil {
		return fmt.Errorf("构建供应商 %s 失败: %w", current, err)
	}
	bus := transport.NewEventBus()
	reg := tools.NewRegistry()
	eng := engine.New(p, bus, reg)
	// 会话持久化：先 Load 全量（含归档，前端按 status 自行隐藏/取消归档）。
	sessDir := session.ThreadsDir()
	eng.SetStoreDir(sessDir)
	if err := eng.LoadThreads(true); err != nil {
		slog.Warn("会话恢复失败，从空启动", "dir", sessDir, "err", logging.ErrText(err, 200))
	}
	// 冷启动默认临时筐：空库建 tmp 项目绑 /tmp/tree，开箱就有地方说话（幂等：只在零筐时建一次）。
	if len(eng.ListBranches()) == 0 {
		tmpWS, tmpErr := session.EnsureTempWorkspace()
		if tmpErr != nil {
			slog.Warn("临时目录准备失败，跳过默认 tmp 筐", "err", logging.ErrText(tmpErr, 200))
		} else if _, tmpErr := eng.CreateBranch(context.Background(), "tmp", []session.Workspace{tmpWS}); tmpErr != nil {
			slog.Warn("默认 tmp 筐创建失败，跳过", "err", logging.ErrText(tmpErr, 200))
		}
	}

	ctl := &ProviderCtl{
		all: provs, current: cp.ID, model: cp.Model, cfgPath: cfgPath,
		swap: eng.SetProvider, eng: eng,
		defaultProvider: cfg.DefaultProvider, defaultModel: cfg.DefaultModel,
		kindDefaults: cfg.KindDefaults,
	}
	if ctl.kindDefaults == nil {
		ctl.kindDefaults = map[string]providers.ProviderRef{}
	}
	// 分模型注入：resolver 按 ID 从已加载供应商 Build（结果由 engine 按 ID 缓存，
	// 更换 resolver 清缓存）；kind 默认 + [defaults] 全局当前选择（底栏同源，重启还原）。
	eng.SetProviderResolver(ctl.BuildProvider)
	kindMap := make(map[session.ThreadKind]engine.ProviderRef, len(cfg.KindDefaults))
	for k, v := range cfg.KindDefaults {
		kindMap[session.ThreadKind(k)] = engine.ProviderRef{ProviderID: v.Provider, Model: v.Model}
	}
	eng.SetKindProviderDefaults(kindMap)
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
		mcpCtx, mcpCancel := context.WithTimeout(context.Background(), 30*time.Second)
		mcpMgr.Start(mcpCtx, mcpCfgs, reg)
		mcpCancel()
	}
	srv := transport.NewServer(eng, bus, staticDir)
	srv.SetProviders(ctl)
	srv.SetMCP(mcpMgr)
	srv.SetUpdater(newUpdater(version.Version))
	// release 单二进制：内嵌 dist 兜底（磁盘 web/dist 仍优先，见 transport/static.go）。
	if efs := webdist.EmbeddedDist(); efs != nil {
		srv.SetEmbeddedFS(efs)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("监听 %s 失败（端口已被占用？先关掉旧进程：lsof -iTCP:3417 -sTCP:LISTEN）：%w", addr, err)
	}
	hs := &http.Server{Handler: srv.Handler()}
	url := "http://" + addr
	if len(addr) > 0 && addr[0] == ':' {
		url = "http://127.0.0.1" + addr
	}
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
			slog.Info("关闭服务，同步会话")
			if err := eng.Sync(); err != nil {
				slog.Warn("退出同步会话失败", "dir", sessDir, "err", logging.ErrText(err, 200))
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
			slog.Info("收到退出信号，同步会话后关闭")
			shutdown()
		}()
		if err := hs.Serve(ln); err != nil && err != http.ErrServerClosed {
			return err
		}
		return nil
	}
	// 托盘模式：systray 接管主线程（macOS 要求），server 跑 goroutine；
	// 预占端口成功后才进托盘：端口被占直接返回 error，不进 Run（否则 Quit 跑在 Run 之前丢失，主线程卡死，Ctrl-C 也退不出）。
	// Quit 只在 Run 就绪后调（经 trayReady 门控），SIGTERM 也接（kill 默认信号）。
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
		systray.Quit()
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

// loadFullConfig 读全量配置：缺文件视为空（上层报无可用供应商），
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

// openBrowser 尽力而为：失败只记 warn，不崩服务。
func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileOpenProtocol", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		slog.Warn("自动开浏览器失败，请手动打开", "url", url, "err", logging.ErrText(err, 200))
	}
}
