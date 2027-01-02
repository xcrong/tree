// Package serve 组装一份完整的 TreeAgent 服务（配置 → 引擎 → 传输 → 监听）。
//
// 两个入口共用同一份组装，避免 web/tray 与桌面壳各自演化漂移：
// cmd/tree 提供 CLI/托盘，desktop 提供 Wails 窗口；
// 本包只做服务本体与生命周期，不含 UI（窗口/托盘/浏览器打开）。
package serve

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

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

// Options 是启动服务的输入。
type Options struct {
	// Addr 监听地址（host:port）。端口为 0 时由系统挑空闲端口，真实地址见 Service.URL。
	Addr string
	// StaticDir 磁盘前端目录（""=自动按 cwd/二进制旁找 web/dist）。
	StaticDir string
	// TrustedHosts 额外信任的 Host 域名（反代/自定义域名，见 transport 的 Host 栅栏）。
	TrustedHosts []string
	// AllowRemote 显式同意网络暴露（--allow-remote）：终端 WS 与 REST/SSE 同权，放开非 loopback 来源。
	AllowRemote bool
	// EmbeddedFS release 内嵌 dist 兜底（nil=无内嵌；磁盘 web/dist 仍优先）。
	EmbeddedFS fs.FS
	// Updater 在线更新实现（nil=未启用，HTTP 层回 501）。
	Updater transport.Updater
	// ShutdownToken 非空时开启 POST /api/shutdown；OnShutdown 是鉴权通过后的关闭回调。
	ShutdownToken string
	OnShutdown    func()
	// BindRetry >0 时仅对「地址被占用」短重试这么久（交接重启专用，0=不重试）。
	BindRetry time.Duration
}

// Service 是端口已占下、就绪待服务的实例。
type Service struct {
	// URL 是浏览器/窗口/托盘应打开的真实地址（按实际监听端口算，不用传入的 :0）。
	URL string

	eng       *engine.Engine
	threadDir string
	mcpMgr    *mcp.Manager
	srv       *transport.Server
	hs        *http.Server
	ln        net.Listener

	once sync.Once
}

// Start 组装并监听：占端口成功、续跑被打断的 turn 之后返回；
// 尚不服务请求，由调用方决定 Serve（HTTP 进程 / 桌面壳 goroutine）。
func Start(o Options) (*Service, error) {
	logPath := logging.Setup()
	cfgPath, cfgErr := providers.DefaultConfigPath()
	if cfgErr != nil {
		cfgPath = "未知(" + cfgErr.Error() + ")"
	}
	slog.Info("tree 启动", "version", version.String(), "config", cfgPath, "log", logPath)
	// 交接重启窗口先占端口再开状态库：bbolt 开库锁等待上限 5s，
	// 若等旧进程退出后才开库、开库又超时，就会两边都退导致服务停摆。
	// 绑定成功后任一步失败都必须释放监听（defer 兜底所有错误返回）。
	ln, err := listenWithRetry(o.Addr, o.BindRetry)
	if err != nil {
		return nil, err
	}
	bound := false
	defer func() {
		if !bound {
			_ = ln.Close()
		}
	}()
	cfg, err := loadFullConfig(cfgPath, cfgErr)
	if err != nil {
		return nil, err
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
	// 可恢复错误重试策略（[defaults].retry_*，默认开 20 次指数退避）：设置页开关经 hooks 热更新。
	eng.SetRetryPolicy(engine.RetryPolicy{
		Enabled: cfg.Retry.Enabled, MaxRetries: cfg.Retry.MaxRetries,
		BaseDelay: time.Duration(cfg.Retry.BaseDelayMs) * time.Millisecond,
		MaxDelay:  time.Duration(cfg.Retry.MaxDelayMs) * time.Millisecond,
	})
	// Thread 持久化：先 Load 全量（含归档，前端按 status 自行隐藏/取消归档）。
	threadDir := domain.ThreadsDir()
	eng.SetStoreDir(threadDir)
	if err := eng.LoadThreads(true); err != nil {
		// 恢复失败不得降到空库开局：空集会让新线程从 th_1 重号并追加进盘上别人的消息流，
		// 宁可启动失败把原因暴露出来（错误往上冒到 CLI/托盘/桌面壳）。
		return nil, fmt.Errorf("Thread 恢复失败 (dir=%s): %w", threadDir, err)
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
		Retry:              cfg.Retry,
		KindDefaults:       cfg.KindDefaults,
		Codemode:           cfg.Codemode,
		Tools:              cfg.Tools,
		ToolCatalog:        eng.ToolCatalog,
		ApplyDisabledTools: eng.SetDisabledTools,
	})
	// 分模型注入：resolver 按 ID 从已加载供应商 Build（结果由 engine 按 ID 缓存，
	// 更换 resolver 清缓存）；kind 默认 + [defaults] 全局当前选择（底栏同源，重启还原）。
	eng.SetProviderResolver(ctl.BuildProvider)
	eng.SetKindProviderDefaults(providers.KindDefaultsByThreadKind(cfg.KindDefaults))
	if err := eng.SetCodemodeOptions(cfg.Codemode.Mode, cfg.Codemode.InlineBudget); err != nil {
		slog.Warn("[codemode] 配置非法已忽略", "err", err)
	}
	// [tools] disabled：关掉即拒（请求构建/执行点/codemode 发现面同源）。
	// 与 [codemode] 同口径：在装配层显式注入，engine 不自己读用户配置文件。
	eng.SetDisabledTools(cfg.Tools.Disabled)
	// Super Tree 单例：缺省绑定种子经 providerctl.GetDefaults 实时取（master 优先、
	// 回落全局当前选择，与 transport 建 Thread 同口径；设置页改 master 后新派 Thread 跟随）。
	// LoadThreads 已完成、resolver 已接好，此处 ensure 并启动日历 ticker/补投 overdue；
	// 失败只 warn（GET /api/super 会再 ensure 自愈），不阻断启动。
	eng.SetSuperProviderSeed(func() engine.ProviderRef {
		d := ctl.GetDefaults()
		if d.Master != nil && d.Master.Provider != "" {
			return engine.ProviderRef{Provider: d.Master.Provider, Model: d.Master.Model, ThinkingEffort: d.Master.ThinkingEffort}
		}
		return engine.ProviderRef{Provider: d.Provider, Model: d.Model}
	})
	if _, err := eng.EnsureSuperThread(); err != nil {
		slog.Warn("Super Tree 单例确保失败，GET /api/super 时重试", "err", logging.ErrText(err, 200))
	}
	// MCP 远程工具：独立配置 ~/.config/tree/mcp.toml（不存在时幂等写入内置 Exa 预设，种子在本包）。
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
			// 总预算随 enabled 台数放开（旧值写死 30s：顺序连接时 ≥3 台慢服务器靠后的必被掐死）。
			mcpCtx, mcpCancel := context.WithTimeout(context.Background(), mcp.StartBudget(mcpCfgs))
			defer mcpCancel()
			mcpMgr.Start(mcpCtx, mcpCfgs, reg)
		}()
	}
	srv := transport.NewServer(eng, bus, o.StaticDir)
	if o.ShutdownToken != "" {
		srv.SetShutdown(o.ShutdownToken, o.OnShutdown)
	}
	srv.SetProviders(ctl)
	srv.SetToolsStore(ctl)
	srv.SetAllowRemote(o.AllowRemote)
	srv.SetTrustedHosts(o.TrustedHosts)
	srv.SetMCP(mcpMgr.ListServerStatuses)
	if o.Updater != nil {
		srv.SetUpdater(o.Updater)
	}
	if o.EmbeddedFS != nil {
		srv.SetEmbeddedFS(o.EmbeddedFS)
	}
	// 端口已占下再续跑被打断的 turn：Listen 失败（端口被占）直接退出时不白跑一轮；
	// resolver/MCP 已在上方接好，续跑 loop 与正常 turn 同路径。
	eng.ResumeInterrupted()
	hs := &http.Server{Handler: srv.Handler()}
	realAddr := ln.Addr().String()
	s := &Service{
		URL:       BrowserURL(realAddr),
		eng:       eng,
		threadDir: threadDir,
		mcpMgr:    mcpMgr,
		srv:       srv,
		hs:        hs,
		ln:        ln,
	}
	bound = true
	slog.Info("tree serve 就绪", "url", s.URL, "active", "见 /api/branches")
	return s, nil
}

// Engine 暴露引擎实例：供宿主挂更新重启交接等生命周期钩子。
func (s *Service) Engine() *engine.Engine { return s.eng }

// Serve 阻塞服务 HTTP 直到 Shutdown；正常关闭返回 nil。
func (s *Service) Serve() error {
	if err := s.hs.Serve(s.ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// Shutdown 关闭服务并同步 Thread（幂等）：系统暂停在跑 turn、杀在途后台命令、落盘、关 MCP 与监听。
func (s *Service) Shutdown() {
	s.once.Do(func() {
		// 先关监听放端口：交接重启时新实例正在等这个端口（BindRetry 有上限），
		// 若等 Sync 落盘完再关，落盘慢会让新实例重试超时退出、两边都没了。
		_ = s.hs.Close()
		slog.Info("关闭服务，同步 Thread")
		s.eng.ShutdownBgJobs(false) // 后台命令不孤立存活：退出前强制杀全部在途 bg 并落 killed 唤醒块
		s.eng.SuspendAll()          // 在跑 turn 在边界落 suspended，下次启动 ResumeInterrupted 自动续跑
		if err := s.eng.Sync(); err != nil {
			slog.Warn("退出同步 Thread 失败", "dir", s.threadDir, "err", logging.ErrText(err, 200))
		}
		if err := s.eng.CloseStateStore(); err != nil {
			slog.Warn("关闭状态库失败", "dir", s.threadDir, "err", logging.ErrText(err, 200))
		}
		s.mcpMgr.Close()
		s.srv.CloseServer()
	})
}

// BrowserURL 把监听地址换成给浏览器/窗口的地址：host 为空或 0.0.0.0/:: 时
// 换回 loopback；其余 host 原样。
func BrowserURL(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return "http://" + listenAddr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	u := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port)}
	return u.String()
}

// listenPort 取监听地址的端口段，仅用于占用失败时的排查提示。
func listenPort(listenAddr string) string {
	if _, port, err := net.SplitHostPort(listenAddr); err == nil && port != "" {
		return port
	}
	return "3417"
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
