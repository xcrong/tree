// Package transport 追加的 Web 后端：REST + SSE + 静态托管。
//
// 依赖：标准库 + internal/apicontract、internal/domain、internal/events、internal/logging、
// internal/mcp、internal/prompt；providers 与 engine 经接口反转（ProviderStore/ThreadStore），本包不 import
// 它们（import 铁律：internal/* 永不 import 任何 UI）。
// Engine 接口整体换新：Thread/SubThread 新类型，Branch 只剩Branch。
// 旧三级以前的形态（/api/branches/{id}/prompt|spawn|interrupt/workspaces、
// depth/parentId/goal JSON 键、provider 别名）全部作废，不做兼容
// （/api/branches/{id}/archive 已按新语义重建：归档/取消归档 Branch，见 archiveBranch）。
// 静态三级回退：磁盘 web/dist（开发即改即得）→ 内嵌 dist（release 单二进制，
// 经 SetEmbeddedFS 注入，见 webdist_release.go）→ 可读提示页（不 500）。
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/version"
)

// ThreadStore 见 engine.go：HTTP 层实际需要的 Engine 子集（engine.Engine 直接满足）。
// Server.eng 用它挂载 REST+SSE。

// Server 是 Web 后端：REST + SSE + 静态。零值不可用，请用 NewServer。
type Server struct {
	eng            ThreadStore
	bus            *EventBus
	staticDir      string // ""=磁盘无 dist，非 API 走内嵌/提示页
	staticExplicit bool   // --static 显式指定：不受磁盘/内嵌新旧裁决，恒用磁盘
	embedFS        fs.FS  // nil=无内嵌（dev 默认）；release 经 SetEmbeddedFS 注入
	handler        http.Handler
	provs          ProviderStore       // nil=providers 接口未启用（main 必须 SetProviders）
	tools          ToolsStore          // nil=工具开关未启用（main 组装时 SetToolsStore）
	upd            Updater             // nil=在线更新未启用（main 组装时 SetUpdater）
	mcpStore       MCPStore            // nil=MCP 未启用（main 组装时 SetMCP；未启用时列表返回空不 404）
	term           *terminalInstances  // 常驻终端管理器（unix 实现；非 unix 为 nil）
	idem           *idemCache          // 命令幂等缓存（Idempotency-Key；见 http_idempotency.go）
	clientLogs     *clientLogLimiter   // 前端日志全局+每来源限速（见 client_log_limit.go）
	trustedHosts   map[string]struct{} // 显式信任的 Host 名（小写，--trusted-host；见 http_origin_guard.go）
	allowRemote    bool                // --allow-remote 显式同意网络暴露：终端 WS 随之放开非 loopback 来源
	shutdownToken  string              // 后台模式随机 token；空=不注册 /api/shutdown（404）
	onShutdown     func()              // 鉴权通过后异步触发优雅关闭（由 cmd/tree 注入）
}

// ProviderStore 是 provider 列表/切换/CRUD/模型/默认绑定能力：main 侧实现
// （持有配置 + 热切换），engine 只换 Provider 实现。
// transport 不 import providers，避免上层依赖。
type ProviderStore interface {
	ListProviders() []ProviderInfo
	SwitchProvider(id, model string) (ProviderInfo, error)
	CreateProvider(w ProviderWrite) (ProviderInfo, error)
	UpdateProvider(id string, w ProviderWrite) (ProviderInfo, error)
	DeleteProvider(id string) error
	FetchProviderModels(id string) (ProviderModelsResult, error)
	PreviewProviderModels(w ProviderWrite) (ProviderModelsResult, error)
	GetDefaults() DefaultsInfo
	SetDefaults(d DefaultsInfo) (DefaultsInfo, error)
}

// ToolsStore 是 [tools] 禁用名单读写与热生效能力：providerctl.Ctl 实现
// （读目录/应用走引擎回调注入，transport 不 import engine/providerctl）。
type ToolsStore interface {
	ToolsState() apicontract.ToolsState
	SetToolsDisabled(names []string) (apicontract.ToolsState, error)
}

// 哨兵错误真源下沉 internal/apicontract；保留同名别名，transport 与 providerctl
// 同向依赖低层包，不再让内层反向 import transport。
var (
	ErrNotFound           = apicontract.ErrNotFound
	ErrConflict           = apicontract.ErrConflict
	ErrStorage            = apicontract.ErrStorage
	ErrUnknownProvider    = apicontract.ErrUnknownProvider
	ErrModelNotInProfiles = apicontract.ErrModelNotInProfiles
	ErrProviderBuild      = apicontract.ErrProviderBuild
	ErrProviderInUse      = apicontract.ErrProviderInUse
	ErrNoBackup           = apicontract.ErrNoBackup
)

// SetProviders 接上 provider 列表/切换（main 组装时调一次）。
func (s *Server) SetProviders(ps ProviderStore) { s.provs = ps }

// SetToolsStore 接上 [tools].disabled 读写与热生效（main 组装时调一次）。
func (s *Server) SetToolsStore(ts ToolsStore) { s.tools = ts }

// Updater 是在线更新能力：main 侧实现（网络/GitHub/替换/重启），
// transport 只定接口不实现（仿照 ProviderStore + SetProviders 模式）。
type Updater interface {
	CheckUpdate(ctx context.Context, force bool) (UpdateInfo, error)
	PerformUpdate(ctx context.Context) (UpdateResult, error)
	UpdateProgress() UpdateProgress
	SetProgressListener(fn func(UpdateProgress))
	Rollback(ctx context.Context) (UpdateResult, error)
	ScheduleRestart()
}

// SetUpdater 接上在线更新（main 组装时调一次，nil=未启用，路由回 501）。
// 同时把更新进度接到事件总线：进度/结果经 SSE update.progress 推前端，
// 前端断开不影响后端独立完成更新，重连后查 /api/update/progress 对齐状态。
func (s *Server) SetUpdater(u Updater) {
	s.upd = u
	if u != nil {
		u.SetProgressListener(func(p UpdateProgress) {
			s.bus.Publish(Event{Type: EventUpdateProgress, Payload: p})
		})
	}
}

// SetShutdown 开启 POST /api/shutdown：仅 loopback + token 匹配时可触发优雅关闭。
// token 为空时路由等价不存在（404）；trigger 由宿主提供，必须与 SIGTERM 走同一收尾。
func (s *Server) SetShutdown(token string, trigger func()) {
	s.shutdownToken = token
	s.onShutdown = trigger
}

// NewServer 组装。bus 传 engine 共用的同一条 EventBus（SSE 才能收到 turn/tool 事件）；
// bus 为 nil 时新建一条（只防 panic，事件会是空的，main 必须传同一条）。
// staticDir 为空则自动找 web/dist（cwd 优先，其次二进制所在目录），找不到走内嵌/提示页。
// 内嵌 dist 另经 SetEmbeddedFS 注入（release 单二进制），静态回退见 static.go。
func NewServer(eng ThreadStore, bus *EventBus, staticDir string) *Server {
	if bus == nil {
		bus = NewEventBus()
	}
	explicit := staticDir != ""
	if !explicit {
		staticDir = resolveStaticDir("")
	}
	s := &Server{eng: eng, bus: bus, staticDir: staticDir, staticExplicit: explicit, idem: newIdemCache(), clientLogs: newClientLogLimiter()}
	s.initTerminal()
	// 来源圃栏包在最外层：本地服务无鉴权，跨站网页/rebinding 域名不得碰到任何路由。
	s.handler = s.guardOrigin(s.routes())
	return s
}

// Handler 返回已注册好的路由（api 优先，"/" 兜底静态/提示页）。
func (s *Server) Handler() http.Handler { return s.handler }

// CloseServer 关闭终端Thread与后台 watcher（进程退出时调用，幂等）。
func (s *Server) CloseServer() { s.closeTerminal() }

func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("POST /api/shutdown", s.postShutdown)
	// Branch：建/列/单。
	mux.HandleFunc("GET /api/branches", s.listBranches)
	mux.HandleFunc("POST /api/branches", s.createBranch)
	mux.HandleFunc("GET /api/branches/{branchId}", s.getBranch)
	mux.HandleFunc("DELETE /api/branches/{branchId}", s.removeBranch)
	// Branch 归档：POST {archived:bool}（归档级联归档整棵子树且允许运行中；取消归档只恢复 Branch 自身）。
	// 不做幂等回放缓存（目标态切换，与 thread archive 同口径）。
	mux.HandleFunc("POST /api/branches/{branchId}/archive", s.archiveBranch)
	// Branch 下 Thread：建/列。
	mux.HandleFunc("GET /api/branches/{branchId}/threads", s.listBranchThreads)
	mux.HandleFunc("POST /api/branches/{branchId}/threads", s.createThread)
	// Super Tree 单例：ensure 并回 summary（kind:"super"）。
	mux.HandleFunc("GET /api/super", s.getSuper)
	// Thread/SubThread（共用 th_ 序列，单取/动作按 ID 分流）：
	// 取单、prompt、interrupt、删、归档、模型绑定（派发 SubThread 只走 spawn 工具，无手建口；工作区只随 Branch，不再单改）。
	mux.HandleFunc("GET /api/threads/{id}", s.getThread)
	mux.HandleFunc("GET /api/threads/{id}/context", s.threadContext)
	mux.HandleFunc("GET /api/threads/{id}/git", s.gitStatus)
	mux.HandleFunc("GET /api/threads/{id}/terminal", s.terminal)
	mux.HandleFunc("POST /api/threads/{id}/git/pull", s.gitPull)
	mux.HandleFunc("POST /api/threads/{id}/git/push", s.gitPush)
	// Git Viewer（六页）：改动/差异/Hunk/冲突/提交、历史/分支、暂存/远端/工作树。
	mux.HandleFunc("GET /api/threads/{id}/git/changes", s.gitChanges)
	mux.HandleFunc("GET /api/threads/{id}/git/file-diff", s.gitFileDiff)
	mux.HandleFunc("GET /api/threads/{id}/git/file-image", s.gitFileImage)
	mux.HandleFunc("POST /api/threads/{id}/git/stage", s.gitStage)
	mux.HandleFunc("POST /api/threads/{id}/git/unstage", s.gitUnstage)
	mux.HandleFunc("POST /api/threads/{id}/git/discard", s.gitDiscard)
	mux.HandleFunc("POST /api/threads/{id}/git/hunk", s.gitHunk)
	mux.HandleFunc("POST /api/threads/{id}/git/conflict", s.gitConflict)
	mux.HandleFunc("POST /api/threads/{id}/git/commit", s.gitCommit)
	mux.HandleFunc("GET /api/threads/{id}/git/history", s.gitHistory)
	mux.HandleFunc("GET /api/threads/{id}/git/commit/{rev}", s.gitCommitDetail)
	mux.HandleFunc("GET /api/threads/{id}/git/commit/{rev}/diff", s.gitCommitDiff)
	mux.HandleFunc("GET /api/threads/{id}/git/commit/{rev}/image", s.gitCommitImage)
	mux.HandleFunc("GET /api/threads/{id}/git/branches", s.gitBranches)
	mux.HandleFunc("POST /api/threads/{id}/git/switch", s.gitSwitch)
	mux.HandleFunc("GET /api/threads/{id}/git/stashes", s.gitStashes)
	mux.HandleFunc("POST /api/threads/{id}/git/stash", s.gitStash)
	mux.HandleFunc("GET /api/threads/{id}/git/remotes", s.gitRemotes)
	mux.HandleFunc("POST /api/threads/{id}/git/remote", s.gitRemote)
	mux.HandleFunc("GET /api/threads/{id}/git/worktrees", s.gitWorktrees)
	mux.HandleFunc("POST /api/threads/{id}/git/worktree", s.gitWorktree)
	// 客户端重试不能把同一条消息发两次：这些命令挂上 Idempotency-Key 缓存（见 http_idempotency.go）。
	// archive 是目标态切换（archived true/false），同 key 重试可能紧接反向切换，
	// 若回放上次「无操作成功」会吞掉取消归档，故不进幂等回放缓存。
	mux.HandleFunc("POST /api/threads/{id}/prompt", s.idempotent(s.prompt))
	mux.HandleFunc("POST /api/threads/{id}/steer", s.idempotent(s.steer))
	mux.HandleFunc("POST /api/threads/{id}/queue", s.idempotent(s.queue))
	mux.HandleFunc("POST /api/threads/{id}/fork", s.idempotent(s.forkThread))
	mux.HandleFunc("GET /api/threads/{id}/commands", s.listCommands)
	mux.HandleFunc("GET /api/threads/{id}/files", s.listWorkspaceFiles)
	// 页面内只读工作区文件浏览（目录列表 / 文件内容 / 原字节）：与 /files @ 补全各自独立。
	mux.HandleFunc("GET /api/threads/{id}/fs", s.getWorkspaceDir)
	mux.HandleFunc("GET /api/threads/{id}/path", s.getWorkspacePath)
	mux.HandleFunc("POST /api/threads/{id}/paths", s.postWorkspacePaths)
	mux.HandleFunc("GET /api/threads/{id}/file", s.getWorkspaceFile)
	mux.HandleFunc("GET /api/threads/{id}/file-raw", s.getWorkspaceFileRaw)
	mux.HandleFunc("POST /api/threads/{id}/compact", s.idempotent(s.compactThread))
	mux.HandleFunc("POST /api/threads/{id}/attachments", s.uploadAttachment)
	mux.HandleFunc("GET /api/threads/{id}/attachments/{attId}", s.downloadAttachment)
	mux.HandleFunc("POST /api/threads/{id}/interrupt", s.interrupt)
	mux.HandleFunc("POST /api/threads/{id}/pause", s.pause)
	mux.HandleFunc("POST /api/threads/{id}/resume", s.resume)
	mux.HandleFunc("POST /api/threads/{id}/ask/answer", s.answerAsk)
	mux.HandleFunc("DELETE /api/threads/{id}", s.removeThread)
	mux.HandleFunc("POST /api/threads/{id}/archive", s.archive)
	mux.HandleFunc("POST /api/threads/{id}/seen", s.markSeen)
	// 边注评论：列表 / 建 / 改（正文或状态）/ 删。
	mux.HandleFunc("GET /api/threads/{id}/comments", s.listComments)
	mux.HandleFunc("POST /api/threads/{id}/comments", s.createComment)
	mux.HandleFunc("PATCH /api/threads/{id}/comments/{commentId}", s.updateComment)
	mux.HandleFunc("DELETE /api/threads/{id}/comments/{commentId}", s.deleteComment)
	// /btw 侧问：历史列表 / 起问或追问 / 取消（不进主消息流，不 bump Rev）。
	mux.HandleFunc("GET /api/threads/{id}/btw", s.listBtw)
	mux.HandleFunc("POST /api/threads/{id}/btw", s.askBtw)
	mux.HandleFunc("POST /api/threads/{id}/btw/cancel", s.cancelBtw)
	// 收件箱：未读终态结果列表与一键已读。
	mux.HandleFunc("GET /api/inbox", s.listInbox)
	// 侧栏 Super Tree dash 聚合：运行中/等你决策/Branch 状态计数/今日汇总。
	mux.HandleFunc("GET /api/dash", s.getDash)
	mux.HandleFunc("POST /api/inbox/seen", s.markAllSeen)
	mux.HandleFunc("PUT /api/threads/{id}/provider", s.setThreadProvider)
	mux.HandleFunc("PUT /api/threads/{id}/draft", s.setDraft)
	mux.HandleFunc("POST /api/fs/pick", s.fsPick)
	// 远端目录浏览（folder picker 主路径，与原生框并列）
	mux.HandleFunc("GET /api/fs/list", s.fsList)
	mux.HandleFunc("GET /api/fs/complete", s.fsComplete)
	mux.HandleFunc("POST /api/fs/mkdir", s.fsMkdir)
	mux.HandleFunc("GET /api/fs/search", s.fsSearch)
	mux.HandleFunc("GET /api/fs/recent", s.fsRecent)
	mux.HandleFunc("GET /api/providers", s.listProviders)
	mux.HandleFunc("POST /api/providers", s.createProvider)
	mux.HandleFunc("PUT /api/providers/{id}", s.updateProvider)
	mux.HandleFunc("DELETE /api/providers/{id}", s.deleteProvider)
	mux.HandleFunc("GET /api/providers/{id}/models", s.providerModels)
	mux.HandleFunc("POST /api/providers/models/preview", s.previewProviderModels)
	mux.HandleFunc("POST /api/providers/current", s.switchProvider)
	mux.HandleFunc("GET /api/config/defaults", s.getDefaults)
	mux.HandleFunc("PUT /api/config/defaults", s.setDefaults)
	mux.HandleFunc("GET /api/config/tools", s.getTools)
	mux.HandleFunc("PUT /api/config/tools", s.setTools)
	mux.HandleFunc("GET /api/mcp/servers", s.listMCPServers)
	mux.HandleFunc("GET /api/version", s.getVersion)
	mux.HandleFunc("POST /api/update", s.postUpdate)
	mux.HandleFunc("GET /api/update/progress", s.getUpdateProgress)
	mux.HandleFunc("POST /api/rollback", s.postRollback)
	mux.HandleFunc("GET /api/stats/tools", s.getToolStats)
	mux.HandleFunc("GET /api/stats/tooluse", s.getToolUseRows)
	mux.HandleFunc("GET /api/stats/turns", s.getTurnUseRows)
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("POST /api/client-log", s.postClientLog)
	mux.HandleFunc("/", s.staticOrHint)
	return mux
}

// ---------- 输出辅助：统一错误体 {error}，日志脱敏 ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeErr 统一错误体。err 文本只透传 Engine 的业务中文（无 Key 口径，
// Key 只在 providers.Build/日志 Redacted 侧出现，从不进这些路径）。
func writeErr(w http.ResponseWriter, r *http.Request, status int, err error) {
	slog.Warn("api 失败", "method", r.Method, "path", r.URL.Path,
		"status", status, "err", logging.ErrText(err, 200))
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// statusFor 只按哨兵分流 HTTP 码（409/404/503/400），不再看中文文案子串：
// 冲突/不存在/内部存储读错由 Engine/providers/providerctl 对应错误点包裹
// ErrConflict/ErrNotFound/ErrStorage，校验错默认 400；构建失败与 ProviderInUse/NoBackup
// 由调用方显式判 500/409。
func statusFor(err error) int {
	switch {
	case errors.Is(err, ErrConflict), errors.Is(err, ErrProviderInUse):
		return http.StatusConflict
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrUnknownProvider):
		return http.StatusNotFound
	case errors.Is(err, ErrStorage):
		return http.StatusServiceUnavailable
	default:
		return http.StatusBadRequest
	}
}

// decodeJSONBody 解请求体的唯一骨架：bodyLimit 字节上限、allowEOF=空 body/EOF 视为缺省（调用方用零值）；
// 其余非 JSON 一律 400「请求体非 JSON」，所有 JSON 入口（含 client log 的小上限）都走这里。
func decodeJSONBody(w http.ResponseWriter, r *http.Request, v any, bodyLimit int64, allowEOF bool) bool {
	return decodeJSONBodyOpts(w, r, v, bodyLimit, allowEOF, false)
}

// decodeStrictBody 同 decodeJSONBody，但拒未知字段（严格写契约端点用）。
func decodeStrictBody(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSONBodyOpts(w, r, v, 1<<20, false, true)
}

func decodeJSONBodyOpts(w http.ResponseWriter, r *http.Request, v any, bodyLimit int64, allowEOF, strict bool) bool {
	if allowEOF && (r.Body == nil || r.Body == http.NoBody) {
		return true
	}
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyLimit))
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(v); err != nil {
		if allowEOF && errors.Is(err, io.EOF) {
			return true
		}
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("请求体非 JSON: %v", err))
		return false
	}
	return true
}

// decodeOptionalBody 解可选请求体：空 body/NoBody/EOF 视为缺省（调用方用零值），
// 其余非 JSON 回 400（compact 等可选 mode 的入口共用）。
func decodeOptionalBody(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSONBody(w, r, v, 1<<20, true)
}

// requireProviders 是 providers 未启用守卫（main 未 SetProviders 时单测裸 Server 回 501）。
func (s *Server) requireProviders(w http.ResponseWriter, r *http.Request) bool {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return false
	}
	return true
}

// requireTools 是工具开关未启用守卫（main 未 SetToolsStore 时回 501）。
func (s *Server) requireTools(w http.ResponseWriter, r *http.Request) bool {
	if s.tools == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("工具开关未启用"))
		return false
	}
	return true
}

// requireUpdater 是在线更新未启用守卫（main 未 SetUpdater 时回 501）。
func (s *Server) requireUpdater(w http.ResponseWriter, r *http.Request) bool {
	if s.upd == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("在线更新未启用"))
		return false
	}
	return true
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSONBody(w, r, v, 1<<20, false)
}

// ---------- handlers ----------

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	// webBuild 派生自当前实际 index.html，供前端检测常驻标签页是否落后于新构建；
	// version 让更新交接窗口被轮询漏掉时（纯后端更新 webBuild 不变）也能认出已换新进程。
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": version.Version, "webBuild": s.webBuild()})
}

// 静态托管见 static.go（磁盘 web/dist → 内嵌 dist → 提示页三级回退）。
