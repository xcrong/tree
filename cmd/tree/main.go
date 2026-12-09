// Command tree 是 tree agent harness 的 Viva 启动器：薄。
// 读 ~/.config/tree/config.toml 选 providers.magpie，建 Engine + Branch，
// Depth0 根筐 + Depth1 会话，进 Page。internal/* 的组装只在这里发生。
package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"os"
	"runtime"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/ui"

	"github.com/xcrong/tree/internal/engine"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/transport"
	treeui "github.com/xcrong/tree/ui/viva"
)

func init() {
	// 原生 macOS 窗口要求主线程。
	runtime.LockOSThread()
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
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
		return fmt.Errorf("无可用供应商：请先写 ~/.config/tree/config.toml（见 providers.config.go 注释）")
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
	// 热切换外壳：Engine 只认 switcher，UI 切模型只换 inner，不断事件泵。
	switcher := treeui.NewSwitchable(p, cp.ID, cp.Model)
	bus := transport.NewEventBus()
	eng := engine.New(switcher, bus, nil)

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("取工作目录失败: %w", err)
	}
	ws := []session.Workspace{{Path: cwd}}
	chat := eng.CreateBranch(context.Background(), "main", ws)
	slog.Info("建分支", "chat", chat.ID, "depth", chat.Depth, "cwd", cwd)
	root := session.Branch{
		ID:         "root",
		Depth:      0,
		Goal:       "tree",
		Status:     session.StatusPending,
		Workspaces: ws,
	}

	events := bus.Subscribe()
	m := treeui.NewModel(eng, root, chat, provs, current, events)
	m.AttachSwitcher(switcher)
	m.SetUnsubscribe(func() { bus.Unsubscribe(events) })
	slog.Info("模型就绪", "activeBranch", m.ActiveBranchID(), "log", logging.Path())
	// 事件泵走 ui.Effect（dev/release 双通）：订阅通道建好传进 NewModel，
	// run 在窗口线程外阻塞收，page 里 Take 后 Apply；OnClosed 照旧退订。
	// viva dev 下裸 Invalidator.Post 回调永不执行，泵内不再用 Post。
	inv := new(app.Invalidator)
	m.StartEventPump(inv)
	return ui.Run(
		app.Config{
			Title: "tree", Width: 1080, Height: 700,
			Invalidator: inv,
			OnClosed:    func() { m.StopEventPump() },
		},
		ui.PageConfig{View: m.Page, FollowSystemTheme: true},
	)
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
