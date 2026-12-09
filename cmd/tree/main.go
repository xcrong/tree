// Command tree 是 tree agent harness 的 Web 后端启动器。
//
// 2026-12-09 起 serve-only：ui/viva/ 已删除（Viva GUI 不足为参考），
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
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/xcrong/tree/internal/engine"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/transport"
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
	flag.Parse()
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
	slog.Info("tree 启动", "config", cfgPath, "log", logPath)
	provs, def, err := providers.LoadDefaultProviders()
	if err != nil {
		return err
	}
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
	sessDir := session.SessionsDir()
	eng.SetStoreDir(sessDir)
	if err := eng.LoadBranches(true); err != nil {
		slog.Warn("会话恢复失败，从空启动", "dir", sessDir, "err", logging.ErrText(err, 200))
	}
	// runLoop 上限：TOML [defaults] max_iters Best-effort 读取，缺省回落 DefaultMaxIters。
	if cfgErr == nil {
		eng.SetMaxIters(readMaxIters(cfgPath))
		slog.Info("runLoop 上限", "maxIters", eng.MaxIters(), "config", cfgPath)
	}

	cwd, _ := os.Getwd() // 取不到则 Workspace 为空，由 Engine 按分支隔离兜底
	if len(eng.ListBranches(true)) == 0 {
		chat := eng.CreateBranch(context.Background(), "main", []session.Workspace{{Path: cwd}})
		slog.Info("建分支", "chat", chat.ID, "depth", chat.Depth, "cwd", cwd)
	}

	srv := transport.NewServer(eng, bus, staticDir)
	srv.SetProviders(&ProviderCtl{all: provs, current: cp.ID, model: cp.Model, swap: eng.SetProvider})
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

// readMaxIters 从 TOML [defaults] 读 max_iters，失败/缺省回落 DefaultMaxIters。
func readMaxIters(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return engine.DefaultMaxIters
	}
	var fc struct {
		Defaults struct {
			MaxIters int `toml:"max_iters"`
		} `toml:"defaults"`
	}
	if err := toml.Unmarshal(raw, &fc); err != nil {
		return engine.DefaultMaxIters
	}
	return engine.NormalizeMaxIters(fc.Defaults.MaxIters)
}

// ProviderCtl 管 provider 列表与当前值：GET /api/providers 的数据源，
// POST /api/providers/current 在此 Build+热切换（不断事件泵，在跑 turn
// 保持旧实现）。model 为空守当前配置值；日志/展示永不吐明文。
type ProviderCtl struct {
	mu      sync.Mutex
	all     []providers.CustomProvider
	current string
	model   string
	swap    func(providers.Provider)
}

func (c *ProviderCtl) ListProviders() []transport.ProviderInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]transport.ProviderInfo, 0, len(c.all))
	for _, cp := range c.all {
		model := cp.Model
		if cp.ID == c.current && c.model != "" {
			model = c.model
		}
		out = append(out, transport.ProviderInfo{ID: cp.ID, Model: model, Current: cp.ID == c.current})
	}
	return out
}

func (c *ProviderCtl) SwitchProvider(id, model string) (transport.ProviderInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp, err := providers.Find(c.all, id)
	if err != nil {
		return transport.ProviderInfo{}, fmt.Errorf("未知供应商 %s", id)
	}
	if model != "" {
		cp.Model = model
	}
	built, berr := cp.Build(nil)
	if berr != nil {
		return transport.ProviderInfo{}, fmt.Errorf("构建供应商 %s 失败: %w", id, berr)
	}
	c.swap(built)
	slog.Info("供应商已切换", "info", cp.Redacted())
	c.current, c.model = cp.ID, cp.Model
	return transport.ProviderInfo{ID: cp.ID, Model: cp.Model, Current: true}, nil
}

// pickProvider 优先 magpie，其次配置默认，最后第一个。
func pickProvider(provs []providers.CustomProvider, def string) string {
	for _, p := range provs {
		if p.ID == "magpie" {
			return "magpie"
		}
	}
	if _, err := providers.Find(provs, def); err == nil && def != "" {
		return def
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
