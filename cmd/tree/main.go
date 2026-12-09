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
	// 热切换外壳：Engine 只认 switcher，UI 切模型只换 inner，不断事件泵。
	switcher := treeui.NewSwitchable(p, cp.ID, cp.Model)
	bus := transport.NewEventBus()
	eng := engine.New(switcher, bus, nil)
	// 会话持久化：先 Load 全量（含归档，侧栏默认隐藏但须可取消归档）。
	sessDir := session.SessionsDir()
	eng.SetStoreDir(sessDir)
	if err := eng.LoadBranches(true); err != nil {
		slog.Warn("会话恢复失败，从空启动", "dir", sessDir, "err", logging.ErrText(err, 200))
	}
	// runLoop 上限：TOML defaults.max_iters Best-effort 读取，缺省/非法回落 DefaultMaxIters。
	// MaxRunningSubs/MaxDepth 逻辑不动。
	if cfgErr == nil {
		if _, _, _, maxIters, lerr := treeui.LoadSettingsFile(cfgPath); lerr == nil {
			eng.SetMaxIters(maxIters)
		}
		slog.Info("runLoop 上限", "maxIters", eng.MaxIters(), "config", cfgPath)
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("取工作目录失败: %w", err)
	}
	ws := []session.Workspace{{Path: cwd}}
	// 有历史则 active=最新非归档分支，不再硬 CreateBranch("main")；无历史才建。
	// 全归档时也新建（active 不可指向归档，归档禁发）。
	var chat session.Branch
	restored := eng.ListBranches(true)
	var visible []session.Branch
	for _, b := range restored {
		if b.Status != session.StatusArchived {
			visible = append(visible, b)
		}
	}
	if len(visible) > 0 {
		chat = visible[len(visible)-1]
		slog.Info("恢复历史分支", "count", len(visible), "archived", len(restored)-len(visible), "active", chat.ID, "dir", sessDir)
	} else {
		chat = eng.CreateBranch(context.Background(), "main", ws)
		slog.Info("建分支", "chat", chat.ID, "depth", chat.Depth, "cwd", cwd)
	}
	// Depth0 root 沿用现逻辑：纯展示筐（ID 固定 "root"，无消息），不进 Engine、不落盘。
	root := session.Branch{
		ID:         "root",
		Depth:      0,
		Goal:       "tree",
		Status:     session.StatusPending,
		Workspaces: ws,
	}

	events := bus.Subscribe()
	m := treeui.NewModel(eng, root, chat, provs, current, events)
	m.SyncMaxItersDisplay(eng.MaxIters())
	// 恢复不止一个分支时侧栏补齐（NewModel 只摆 root+chat，签名不动）。
	// 传全量（含归档），侧栏默认隐藏、勾选后可取消归档。
	m.SetBranches(root, eng.ListBranches(true))
	// 聊天回填：Engine.Messages 是真相，feed 只是展示。重启前 feed 只在内存，
	// 这里重放一次，否则侧栏有分支、聊天是空的（tool 输出本就不进 feed）。
	m.HydrateFeedFromBranch(chat)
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
			OnClosed: func() {
				if err := eng.Sync(); err != nil {
					slog.Warn("退出同步会话失败", "dir", sessDir, "err", logging.ErrText(err, 200))
				}
				m.StopEventPump()
			},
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
