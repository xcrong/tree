// Command tree 是 tree agent harness 的 Web 后端启动器（serve-only）。
//
// `go run ./cmd/tree` 直接起 REST+SSE 服务供浏览器用。
// 用法：
//
//	go run ./cmd/tree [--addr 127.0.0.1:3417] [--static web/dist] [--open]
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
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"time"

	"github.com/xcrong/tree/internal/engine"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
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
	staticDir := flag.String("static", "", "静态目录（默认自动找 web/dist，缺失则提示页）")
	serve := flag.Bool("serve", true, "兼容 flag：当前唯一模式就是 serve")
	open := flag.Bool("open", false, "serve 就绪后自动开浏览器（开发期默认关：bun dev 另起端口，再弹会干扰测试）")
	showVersion := flag.Bool("version", false, "打印版本并退出")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.String())
		return nil
	}
	if !*serve {
		return fmt.Errorf("--serve=false 已无对应模式（旧桌面 GUI 已删除），请直接 serve")
	}
	return runServe(*addr, *staticDir, *open)
}

func runServe(addr, staticDir string, open bool) error {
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
	eng := engine.New(p, bus, nil)
	// 会话持久化：先 Load 全量（含归档，前端按 status 自行隐藏/取消归档）。
	sessDir := session.ThreadsDir()
	eng.SetStoreDir(sessDir)
	if err := eng.LoadThreads(true); err != nil {
		slog.Warn("会话恢复失败，从空启动", "dir", sessDir, "err", logging.ErrText(err, 200))
	}
	// runLoop 上限：全量配置 [defaults] max_iters，缺省回落 DefaultMaxIters。
	eng.SetMaxIters(cfg.MaxIters)
	slog.Info("runLoop 上限", "maxIters", eng.MaxIters(), "config", cfgPath)

	cwd, _ := os.Getwd() // 取不到则 Workspace 为空，由 Engine 按会话隔离兜底
	// 项目筐 + 首个 Thread：空库冷启动才建；老盘孤儿 Thread（筐 ID 为空）收进 main 筐。
	if len(eng.ListBranches()) == 0 {
		br := eng.CreateBranch(context.Background(), "main")
		for _, t := range eng.ListThreads(true) {
			if t.BranchID == "" {
				if err := eng.AttachThread(br.ID, t.ID); err != nil {
					slog.Warn("孤儿会话挂筐失败", "thread", t.ID, "err", logging.ErrText(err, 200))
				}
			}
		}
		if len(eng.ListThreads(true)) == 0 {
			th := eng.CreateThread(context.Background(), "main", []session.Workspace{{Path: cwd}})
			if err := eng.AttachThread(br.ID, th.ID); err != nil {
				slog.Warn("首个会话挂筐失败", "thread", th.ID, "err", logging.ErrText(err, 200))
			}
			slog.Info("建Thread", "thread", th.ID, "branch", br.ID, "cwd", cwd)
		}
	}

	ctl := &ProviderCtl{
		all: provs, current: cp.ID, model: cp.Model, cfgPath: cfgPath,
		swap: eng.SetProvider, eng: eng,
		defaultProvider: cfg.DefaultProvider, defaultModel: cfg.DefaultModel,
		kindDefaults: cfg.KindDefaults, maxIters: cfg.MaxIters,
	}
	if ctl.kindDefaults == nil {
		ctl.kindDefaults = map[string]providers.ProviderRef{}
	}
	// 分模型注入：resolver 按 ID 从已加载供应商 Build（结果由 engine 按 ID 缓存，
	// 更换 resolver 清缓存）；kind 默认 + 全局默认供应商与模型。
	eng.SetProviderResolver(ctl.BuildProvider)
	kindMap := make(map[session.ThreadKind]engine.ProviderRef, len(cfg.KindDefaults))
	for k, v := range cfg.KindDefaults {
		kindMap[session.ThreadKind(k)] = engine.ProviderRef{ProviderID: v.Provider, Model: v.Model}
	}
	eng.SetKindProviderDefaults(kindMap)
	eng.SetDefaultProviderID(cfg.DefaultProvider)
	eng.SetDefaultModel(cfg.DefaultModel)
	srv := transport.NewServer(eng, bus, staticDir)
	srv.SetProviders(ctl)
	hs := &http.Server{Addr: addr, Handler: srv.Handler()}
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		slog.Info("收到退出信号，同步会话后关闭")
		if err := eng.Sync(); err != nil {
			slog.Warn("退出同步会话失败", "dir", sessDir, "err", logging.ErrText(err, 200))
		}
		_ = hs.Close()
	}()
	if err := hs.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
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
