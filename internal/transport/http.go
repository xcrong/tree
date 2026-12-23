// Package transport 追加的 Web 后端：REST + SSE + 静态托管。
//
// 依赖：标准库 + internal/domain、internal/events、internal/logging、internal/mcp、
// internal/prompt；providers 与 engine 经接口反转（ProviderStore/ThreadStore），本包不 import
// 它们（import 铁律：internal/* 永不 import 任何 UI）。
// Engine 接口整体换新：Thread/SubThread 新类型，Branch 只剩Branch。
// 旧三级以前的形态（/api/branches/{id}/prompt|spawn|interrupt|archive/workspaces、
// branch.* 事件、depth/parentId/goal JSON 键、provider 别名）全部作废，不做兼容。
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
	"strings"

	"github.com/xcrong/tree/internal/logging"
)

// ThreadStore 见 engine.go：HTTP 层实际需要的 Engine 子集（engine.Engine 直接满足）。
// Server.eng 用它挂载 REST+SSE。

// Server 是 Web 后端：REST + SSE + 静态。零值不可用，请用 NewServer。
type Server struct {
	eng          ThreadStore
	bus          *EventBus
	staticDir    string // ""=磁盘无 dist，非 API 走内嵌/提示页
	embedFS      fs.FS  // nil=无内嵌（dev 默认）；release 经 SetEmbeddedFS 注入
	handler      http.Handler
	provs        ProviderStore       // nil=providers 接口未启用（main 必须 SetProviders）
	upd          Updater             // nil=在线更新未启用（main 组装时 SetUpdater）
	mcpStore     MCPStore            // nil=MCP 未启用（main 组装时 SetMCP；未启用时列表返回空不 404）
	term         *terminalInstances  // 常驻终端管理器（unix 实现；非 unix 为 nil）
	idem         *idemCache          // 命令幂等缓存（Idempotency-Key；见 http_idempotency.go）
	trustedHosts map[string]struct{} // 显式信任的 Host 名（小写，--trusted-host；见 http_origin_guard.go）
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

// 哨兵错误供 ProviderStore/Updater 实现按 %w 包装，http 按 errors.Is 分流状态码，
// 避免靠文案子串定码（改文案即翻状态码）。
var (
	ErrUnknownProvider    = errors.New("未知供应商")
	ErrModelNotInProfiles = errors.New("模型不在供应商的模型档案中")
	ErrProviderBuild      = errors.New("构建供应商失败")
	// ErrProviderInUse 是 DELETE 拒绝（当前供应商/删空/被全局默认或 defaults.kinds 引用）：
	// 语义归 409，四条单一哨兵，免得靠中文子串一半命中一半落 400。
	ErrProviderInUse = errors.New("供应商正在被引用")
	ErrNoBackup      = errors.New("没有可回滚的备份（未找到 .backup 文件，可能尚未更新过）")
	// ErrConflict 供显式标记状态冲突（409）：优先包装此哨兵，避免靠中文子串定码。
	ErrConflict = errors.New("状态冲突")
)

// SetProviders 接上 provider 列表/切换（main 组装时调一次）。
func (s *Server) SetProviders(ps ProviderStore) { s.provs = ps }

// Updater 是在线更新能力：main 侧实现（网络/GitHub/替换/重启），
// transport 只定接口不实现（仿照 ProviderStore + SetProviders 模式）。
type Updater interface {
	CheckUpdate(ctx context.Context, force bool) (UpdateInfo, error)
	PerformUpdate(ctx context.Context) (UpdateResult, error)
	Rollback(ctx context.Context) (UpdateResult, error)
	ScheduleRestart()
}

// SetUpdater 接上在线更新（main 组装时调一次，nil=未启用，路由回 501）。
func (s *Server) SetUpdater(u Updater) { s.upd = u }

// NewServer 组装。bus 传 engine 共用的同一条 EventBus（SSE 才能收到 turn/tool 事件）；
// bus 为 nil 时新建一条（只防 panic，事件会是空的，main 必须传同一条）。
// staticDir 为空则自动找 web/dist（cwd 优先，其次二进制所在目录），找不到走内嵌/提示页。
// 内嵌 dist 另经 SetEmbeddedFS 注入（release 单二进制），静态回退见 static.go。
func NewServer(eng ThreadStore, bus *EventBus, staticDir string) *Server {
	if bus == nil {
		bus = NewEventBus()
	}
	if staticDir == "" {
		staticDir = resolveStaticDir("")
	}
	s := &Server{eng: eng, bus: bus, staticDir: staticDir, idem: newIdemCache()}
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
	// Branch：建/列/单。
	mux.HandleFunc("GET /api/branches", s.listBranches)
	mux.HandleFunc("POST /api/branches", s.createBranch)
	mux.HandleFunc("GET /api/branches/{branchId}", s.getBranch)
	mux.HandleFunc("DELETE /api/branches/{branchId}", s.removeBranch)
	// Branch 下 Thread：建/列。
	mux.HandleFunc("GET /api/branches/{branchId}/threads", s.listBranchThreads)
	mux.HandleFunc("POST /api/branches/{branchId}/threads", s.createThread)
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
	mux.HandleFunc("POST /api/threads/{id}/git/stage", s.gitStage)
	mux.HandleFunc("POST /api/threads/{id}/git/unstage", s.gitUnstage)
	mux.HandleFunc("POST /api/threads/{id}/git/discard", s.gitDiscard)
	mux.HandleFunc("POST /api/threads/{id}/git/hunk", s.gitHunk)
	mux.HandleFunc("POST /api/threads/{id}/git/conflict", s.gitConflict)
	mux.HandleFunc("POST /api/threads/{id}/git/commit", s.gitCommit)
	mux.HandleFunc("GET /api/threads/{id}/git/history", s.gitHistory)
	mux.HandleFunc("GET /api/threads/{id}/git/commit/{rev}", s.gitCommitDetail)
	mux.HandleFunc("GET /api/threads/{id}/git/commit/{rev}/diff", s.gitCommitDiff)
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
	mux.HandleFunc("POST /api/threads/{id}/fork", s.idempotent(s.forkThread))
	mux.HandleFunc("GET /api/threads/{id}/commands", s.listCommands)
	mux.HandleFunc("GET /api/threads/{id}/files", s.listWorkspaceFiles)
	mux.HandleFunc("POST /api/threads/{id}/compact", s.idempotent(s.compactThread))
	mux.HandleFunc("POST /api/threads/{id}/attachments", s.uploadAttachment)
	mux.HandleFunc("GET /api/threads/{id}/attachments/{attId}", s.downloadAttachment)
	mux.HandleFunc("POST /api/threads/{id}/interrupt", s.interrupt)
	mux.HandleFunc("DELETE /api/threads/{id}", s.removeThread)
	mux.HandleFunc("POST /api/threads/{id}/archive", s.archive)
	mux.HandleFunc("PUT /api/threads/{id}/provider", s.setThreadProvider)
	mux.HandleFunc("PUT /api/threads/{id}/draft", s.setDraft)
	mux.HandleFunc("POST /api/fs/pick", s.fsPick)
	mux.HandleFunc("GET /api/providers", s.listProviders)
	mux.HandleFunc("POST /api/providers", s.createProvider)
	mux.HandleFunc("PUT /api/providers/{id}", s.updateProvider)
	mux.HandleFunc("DELETE /api/providers/{id}", s.deleteProvider)
	mux.HandleFunc("GET /api/providers/{id}/models", s.providerModels)
	mux.HandleFunc("POST /api/providers/models/preview", s.previewProviderModels)
	mux.HandleFunc("POST /api/providers/current", s.switchProvider)
	mux.HandleFunc("GET /api/config/defaults", s.getDefaults)
	mux.HandleFunc("PUT /api/config/defaults", s.setDefaults)
	mux.HandleFunc("GET /api/mcp/servers", s.listMCPServers)
	mux.HandleFunc("GET /api/version", s.getVersion)
	mux.HandleFunc("POST /api/update", s.postUpdate)
	mux.HandleFunc("POST /api/rollback", s.postRollback)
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

// statusFor 把 Engine/供应商中文错映射成 HTTP 码：不存在/未知供应商→404，
// 正在跑/已归档/满员/深度上限/权限禁开子/供应商重复或删空→409，
// 其余（含校验问题）→400。构建失败由调用方显式判 500（ErrProviderBuild）。
// 只作最后兜底：有哨兵的拒绝分支（ErrProviderInUse→409 等）由调用方先按 errors.Is 判掉，
// 文案一改不会翻状态码；409 子串只认完整冲突语境，宽泛的「已存在」「至少」不再命中，
// 否则「工作区 Path 须指向已存在的目录」「消息为空：至少一段…」这类校验错会被误判 409。
func statusFor(err error) int {
	if errors.Is(err, ErrConflict) {
		return http.StatusConflict
	}
	msg := err.Error()
	switch {
	// 种类校验是 400，必须先于“未知供应商”判（其子串会误命中种类错）。
	case strings.Contains(msg, "未知供应商种类"):
		return http.StatusBadRequest
	case strings.Contains(msg, "不存在"),
		strings.Contains(msg, "未知供应商"),
		strings.Contains(msg, "找不到"):
		return http.StatusNotFound
	case strings.Contains(msg, "正在跑"),
		strings.Contains(msg, "已归档"),
		strings.Contains(msg, "已满"),
		strings.Contains(msg, "最大深度"),
		strings.Contains(msg, "禁止"),
		strings.Contains(msg, "重复"),
		strings.Contains(msg, "当前供应商"),
		(strings.Contains(msg, "供应商") && strings.Contains(msg, "已存在")),
		strings.Contains(msg, "至少保留一个供应商"):
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

// decodeJSONBody 解请求体的唯一骨架：bodyLimit 字节上限、allowEOF=空 body/EOF 视为缺省（调用方用零值）；
// 其余非 JSON 一律 400「请求体非 JSON」，所有 JSON 入口（含 client log 的小上限）都走这里。
func decodeJSONBody(w http.ResponseWriter, r *http.Request, v any, bodyLimit int64, allowEOF bool) bool {
	if allowEOF && (r.Body == nil || r.Body == http.NoBody) {
		return true
	}
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyLimit))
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
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// 静态托管见 static.go（磁盘 web/dist → 内嵌 dist → 提示页三级回退）。
