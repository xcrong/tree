// Package transport 追加的 Web 后端：REST + SSE + 静态托管。
//
// 只依赖标准库 + session/logging（import 铁律：internal/* 永不 import 任何 UI）。
// Engine 接口整体换新：Thread/SubThread 新类型，Branch 只剩项目筐。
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
	"time"

	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/session"
)

// ThreadStore 见 engine.go：transport.Engine 全集（engine.Engine 已实现，直接满足）。
// Server.eng 用它挂载 REST+SSE。

// Server 是 Web 后端：REST + SSE + 静态。零值不可用，请用 NewServer。
type Server struct {
	eng       ThreadStore
	bus       *EventBus
	staticDir string // ""=磁盘无 dist，非 API 走内嵌/提示页
	embedFS   fs.FS  // nil=无内嵌（dev 默认）；release 经 SetEmbeddedFS 注入
	handler   http.Handler
	provs     ProviderStore // nil=providers 接口未启用（main 必须 SetProviders）
	upd       Updater       // nil=在线更新未启用（main 组装时 SetUpdater）
}

// ProviderInfo 是 GET /api/providers 的一项：当前值标 Current。
// kind/baseUrl/keySource/model/modelProfiles 仅描述配置
// （keySource 为来源描述，永不含明文；model 为当前/推荐模型，非独立配置项）。
type ProviderInfo struct {
	ID            string            `json:"id"`
	Kind          string            `json:"kind,omitempty"`
	BaseURL       string            `json:"baseUrl,omitempty"`
	KeySource     string            `json:"keySource,omitempty"`
	Model         string            `json:"model,omitempty"`
	ModelProfiles []ModelProfileDTO `json:"modelProfiles,omitempty"`
	Current       bool              `json:"current"`
}

// ModelProfileDTO 是单模型结构化档案的传输形态。
// contextTokens/maxOutputTokens 为 0 表示未知（省略）；
// parallelToolCalls/systemPromptUpdates 为 nil 表示未知（省略）。
type ModelProfileDTO struct {
	ID                  string   `json:"id"`
	ContextTokens       int      `json:"contextTokens,omitempty"`
	MaxOutputTokens     int      `json:"maxOutputTokens,omitempty"`
	ThinkingOptions     []string `json:"thinkingOptions,omitempty"`
	ParallelToolCalls   *bool    `json:"parallelToolCalls,omitempty"`
	SystemPromptUpdates *bool    `json:"systemPromptUpdates,omitempty"`
}

// ProviderWrite 是 POST/PUT /api/providers 的写入体（transport DTO，不含 providers 依赖）。
// 更新时三 Key 全空=保持原样；ModelProfiles 为指针语义：
// 未传（nil）=保持原样，传了=整体替换（空数组清空档案，后端 400）。
// 模型不在此写：当前模型只经 POST /api/providers/current 与 [defaults].model 落盘。
type ProviderWrite struct {
	ID            string             `json:"id"`
	Kind          string             `json:"kind"`
	BaseURL       string             `json:"baseUrl"`
	ModelProfiles *[]ModelProfileDTO `json:"modelProfiles,omitempty"`
	APIKey        string             `json:"apiKey,omitempty"`
	APIKeyEnv     string             `json:"apiKeyEnv,omitempty"`
	APIKeyFile    string             `json:"apiKeyFile,omitempty"`
}

// KindDefaultDTO 是 defaults.kinds.<kind> 的供应商+模型引用。
type KindDefaultDTO struct {
	Provider       string `json:"provider,omitempty"`
	Model          string `json:"model,omitempty"`
	ThinkingEffort string `json:"thinkingEffort,omitempty"`
}

// DefaultsInfo 是 GET/PUT /api/config/defaults 的 DTO。
type DefaultsInfo struct {
	Provider string                    `json:"provider"`
	Model    string                    `json:"model,omitempty"`
	Kinds    map[string]KindDefaultDTO `json:"kinds,omitempty"`
}

// ModelDetailDTO 是模型发现详情：是否支持思考及档位，外加上下文与输出上限
// （未知时为 0，省略）。
type ModelDetailDTO struct {
	Model           string   `json:"model"`
	Reasoning       bool     `json:"reasoning"`
	ReasoningLevels []string `json:"reasoningLevels,omitempty"`
	ContextTokens   int      `json:"contextTokens,omitempty"`
	MaxOutputTokens int      `json:"maxOutputTokens,omitempty"`
}

// ProviderModelsResult 是 GET /api/providers/{id}/models 的回包。
type ProviderModelsResult struct {
	Models  []string         `json:"models"`
	Source  string           `json:"source"` // upstream|configured
	Error   string           `json:"error,omitempty"`
	Details []ModelDetailDTO `json:"details,omitempty"`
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
	GetDefaults() DefaultsInfo
	SetDefaults(d DefaultsInfo) (DefaultsInfo, error)
}

// 哨兵错误供 ProviderStore 实现按 %w 包装，http 按 errors.Is 分流 404/400，
// 避免靠子串匹配文案（改文案即翻状态码）；旧串匹配保留作兼容回退。
var (
	ErrUnknownProvider    = errors.New("未知供应商")
	ErrModelNotInProfiles = errors.New("模型不在供应商的模型档案中")
)

// SetProviders 接上 provider 列表/切换（main 组装时调一次）。
func (s *Server) SetProviders(ps ProviderStore) { s.provs = ps }

// UpdateInfo 是 GET /api/version 的回包（小驼峰键）。
type UpdateInfo struct {
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion"`
	HasUpdate      bool   `json:"hasUpdate"`
	Cached         bool   `json:"cached"`
	CanRollback    bool   `json:"canRollback"`
	ReleaseName    string `json:"releaseName,omitempty"`
	ReleaseBody    string `json:"releaseBody,omitempty"`
	ReleaseURL     string `json:"releaseURL,omitempty"`
	PublishedAt    string `json:"publishedAt,omitempty"`
	Warning        string `json:"warning,omitempty"`
}

// UpdateResult 是 POST /api/update 与 POST /api/rollback 的回包。
type UpdateResult struct {
	Updated         bool   `json:"updated"`
	Version         string `json:"version,omitempty"`
	AlreadyUpToDate bool   `json:"alreadyUpToDate,omitempty"`
	Message         string `json:"message,omitempty"`
}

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
	s := &Server{eng: eng, bus: bus, staticDir: staticDir}
	s.handler = s.routes()
	return s
}

// Handler 返回已注册好的路由（api 优先，"/" 兜底静态/提示页）。
func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.health)
	// 项目筐：建/列/单。
	mux.HandleFunc("GET /api/branches", s.listBranches)
	mux.HandleFunc("POST /api/branches", s.createBranch)
	mux.HandleFunc("GET /api/branches/{branchId}", s.getBranch)
	mux.HandleFunc("DELETE /api/branches/{branchId}", s.removeBranch)
	// 筐下 Thread：建/列。
	mux.HandleFunc("GET /api/branches/{branchId}/threads", s.listBranchThreads)
	mux.HandleFunc("POST /api/branches/{branchId}/threads", s.createThread)
	// Thread/SubThread（共用 th_ 序列，单取/动作按 ID 分流）：
	// 取单、prompt、interrupt、删、归档、模型绑定（开子只走 agent spawn 工具，无手建口；工作区只随 Branch，不再单改）。
	mux.HandleFunc("GET /api/threads/{id}", s.getThread)
	mux.HandleFunc("POST /api/threads/{id}/prompt", s.prompt)
	mux.HandleFunc("POST /api/threads/{id}/steer", s.steer)
	mux.HandleFunc("POST /api/threads/{id}/attachments", s.uploadAttachment)
	mux.HandleFunc("GET /api/threads/{id}/attachments/{attId}", s.downloadAttachment)
	mux.HandleFunc("POST /api/threads/{id}/interrupt", s.interrupt)
	mux.HandleFunc("DELETE /api/threads/{id}", s.removeThread)
	mux.HandleFunc("POST /api/threads/{id}/archive", s.archive)
	mux.HandleFunc("PUT /api/threads/{id}/provider", s.setThreadProvider)
	mux.HandleFunc("POST /api/fs/pick", s.fsPick)
	mux.HandleFunc("GET /api/providers", s.listProviders)
	mux.HandleFunc("POST /api/providers", s.createProvider)
	mux.HandleFunc("PUT /api/providers/{id}", s.updateProvider)
	mux.HandleFunc("DELETE /api/providers/{id}", s.deleteProvider)
	mux.HandleFunc("GET /api/providers/{id}/models", s.providerModels)
	mux.HandleFunc("POST /api/providers/current", s.switchProvider)
	mux.HandleFunc("GET /api/config/defaults", s.getDefaults)
	mux.HandleFunc("PUT /api/config/defaults", s.setDefaults)
	mux.HandleFunc("GET /api/version", s.getVersion)
	mux.HandleFunc("POST /api/update", s.postUpdate)
	mux.HandleFunc("POST /api/rollback", s.postRollback)
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("/", s.staticOrHint)
	return mux
}

// ---------- DTO ----------

type workspaceDTO struct {
	Path     string   `json:"path"`
	Repo     string   `json:"repo"`
	Scope    []string `json:"scope"`
	ReadOnly bool     `json:"readOnly"`
}

// usageDTO 是 Thread/SubThread 元数据里的累计用量：输入/输出/缓存命中（Hit）。
// 后端 Go struct 无 json tag 时键首字母大写，前端解析时大小兼容；此处显式小驼峰。
type usageDTO struct {
	InputTokens  int `json:"inputTokens"`
	OutputTokens int `json:"outputTokens"`
	CachedTokens int `json:"cachedTokens"`
}

// threadSummaryDTO 是 Thread/SubThread 列表项：Thread 的 parentThreadId 为空，
// SubThread 的 children 恒空（子会话禁开子）。
// 旧键 depth/parentId/goal 作废：goal→title，provider 别名作废（只留 providerId）。
type threadSummaryDTO struct {
	ID             string             `json:"id"`
	BranchID       string             `json:"branchId"`
	ParentThreadID string             `json:"parentThreadId,omitempty"`
	Kind           session.ThreadKind `json:"kind"`
	Title          string             `json:"title"`
	Status         session.Status     `json:"status"`
	ProviderID     string             `json:"providerId,omitempty"`
	Model          string             `json:"model,omitempty"`
	ThinkingEffort string             `json:"thinkingEffort"`
	Workspaces     []workspaceDTO     `json:"workspaces"`
	Usage          usageDTO           `json:"usage"`
}

type blockDTO struct {
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	ToolID string `json:"toolId"`
	Name   string `json:"name"`
	Args   string `json:"args"`
	IsErr  bool   `json:"isErr"`
}

type messageDTO struct {
	Role   string     `json:"role"`
	Blocks []blockDTO `json:"blocks"`
}

// threadDTO 是 Thread/SubThread 全量：摘要 + 子会话/消息/总结/audit。
type threadDTO struct {
	threadSummaryDTO
	Children []string     `json:"children"`
	Messages []messageDTO `json:"messages"`
	Summary  string       `json:"summary"`
	Verdict  string       `json:"verdict"`
}

// branchDTO 是项目筐：绑定单个项目文件夹（不可改）+ Thread ID。
type branchDTO struct {
	ID         string         `json:"id"`
	Title      string         `json:"title"`
	ThreadIDs  []string       `json:"threadIds"`
	Workspaces []workspaceDTO `json:"workspaces"`
}

type eventDTO struct {
	Type           string `json:"type"`
	ThreadID       string `json:"threadId,omitempty"`
	ParentThreadID string `json:"parentThreadId,omitempty"`
	BranchID       string `json:"branchId,omitempty"`
	TaskID         string `json:"taskId,omitempty"`
	CallID         string `json:"callId,omitempty"`
	Payload        any    `json:"payload"`
	At             string `json:"at"`
}

func toWorkspaceDTO(w session.Workspace) workspaceDTO {
	scope := w.Scope
	if scope == nil {
		scope = []string{}
	}
	return workspaceDTO{Path: w.Path, Repo: w.Repo, Scope: scope, ReadOnly: w.ReadOnly}
}

func toWorkspaces(ws []session.Workspace) []workspaceDTO {
	out := make([]workspaceDTO, 0, len(ws))
	for _, w := range ws {
		out = append(out, toWorkspaceDTO(w))
	}
	return out
}

func toUsage(u session.Usage) usageDTO {
	return usageDTO{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CachedTokens: u.CachedTokens}
}

func toThreadSummary(t session.Thread) threadSummaryDTO {
	return threadSummaryDTO{
		ID: t.ID, BranchID: t.BranchID, ParentThreadID: "",
		Kind: t.Kind, Title: t.Title, Status: t.Status,
		ProviderID: t.ProviderID, Model: t.Model, ThinkingEffort: t.ThinkingEffort, Workspaces: toWorkspaces(t.Workspaces),
		Usage: toUsage(t.Usage),
	}
}

func toSubThreadSummary(st session.SubThread) threadSummaryDTO {
	return threadSummaryDTO{
		ID: st.ID, BranchID: st.BranchID, ParentThreadID: st.ParentThreadID,
		Kind: st.Kind, Title: st.Title, Status: st.Status,
		ProviderID: st.ProviderID, Model: st.Model, ThinkingEffort: st.ThinkingEffort, Workspaces: toWorkspaces(st.Workspaces),
		Usage: toUsage(st.Usage),
	}
}

func toMessages(msgs []session.Message) []messageDTO {
	out := make([]messageDTO, 0, len(msgs))
	for _, m := range msgs {
		blocks := make([]blockDTO, 0, len(m.Blocks))
		for _, blk := range m.Blocks {
			if dto, ok := toBlockDTO(blk); ok {
				blocks = append(blocks, dto)
			}
		}
		out = append(out, messageDTO{Role: m.Role, Blocks: blocks})
	}
	return out
}

func toThread(t session.Thread) threadDTO {
	children := t.Children
	if children == nil {
		children = []string{}
	}
	return threadDTO{
		threadSummaryDTO: toThreadSummary(t),
		Children:         children, Messages: toMessages(t.Messages),
		Summary: t.Summary, Verdict: t.Verdict,
	}
}

func toSubThread(st session.SubThread) threadDTO {
	return threadDTO{
		threadSummaryDTO: toSubThreadSummary(st),
		Children:         []string{}, Messages: toMessages(st.Messages),
		Summary: st.Summary, Verdict: st.Verdict,
	}
}

func toBranch(b session.Branch) branchDTO {
	ids := b.ThreadIDs
	if ids == nil {
		ids = []string{}
	}
	return branchDTO{ID: b.ID, Title: b.Title, ThreadIDs: ids, Workspaces: toWorkspaces(b.Workspaces)}
}

// isReasoningKind 思考三类：落盘保留续链透传值，下发前端一律剥离。
func isReasoningKind(kind string) bool {
	switch kind {
	case "reasoning", "reasoning_summary", "reasoning_encrypted":
		return true
	}
	return false
}

// toBlockDTO 把 session.Block 转下发 DTO（不改入参，落盘不断链）：
//   - reasoning_encrypted 直接过滤不发（加密原文永不到前端）；
//   - 思考三类 Args 置空（思考块的 Args 借道透传 Signature，旧盘同理）；
//   - Signature/Encrypted/Redacted 本就不在 DTO 字段里，天然不下发。
func toBlockDTO(blk session.Block) (blockDTO, bool) {
	if blk.Kind == "reasoning_encrypted" {
		return blockDTO{}, false
	}
	args := blk.Args
	if isReasoningKind(blk.Kind) {
		args = ""
	}
	return blockDTO{
		Kind: blk.Kind, Text: blk.Text, ToolID: blk.ToolID,
		Name: blk.Name, Args: args, IsErr: blk.IsErr,
	}, true
}

// sanitizePayload 守 SSE 下发口：Payload 若携带 Thread/SubThread（或已序列化
// 的 map 结构），同样走剥离口径，杜绝 signature/encrypted/redacted 外泄。
// 纯字符串/布尔/providers.StreamEvent 无透传字段（仅增量），原样透传。
func sanitizePayload(p any) any {
	switch v := p.(type) {
	case session.Thread:
		return toThread(v)
	case []session.Thread:
		out := make([]threadDTO, 0, len(v))
		for _, t := range v {
			out = append(out, toThread(t))
		}
		return out
	case session.SubThread:
		return toSubThread(v)
	case []session.SubThread:
		out := make([]threadDTO, 0, len(v))
		for _, st := range v {
			out = append(out, toSubThread(st))
		}
		return out
	case session.Block:
		if dto, ok := toBlockDTO(v); ok {
			return dto
		}
		return nil
	case []session.Block:
		out := make([]blockDTO, 0, len(v))
		for _, blk := range v {
			if dto, ok := toBlockDTO(blk); ok {
				out = append(out, dto)
			}
		}
		return out
	case session.Message:
		return messageDTO{Role: v.Role, Blocks: filterBlocks(v.Blocks)}
	case []session.Message:
		msgs := make([]messageDTO, 0, len(v))
		for _, m := range v {
			msgs = append(msgs, messageDTO{Role: m.Role, Blocks: filterBlocks(m.Blocks)})
		}
		return msgs
	case map[string]any:
		scrubReasoningMap(v)
		return v
	case []any:
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				scrubReasoningMap(m)
			}
		}
		return v
	default:
		return p
	}
}

func filterBlocks(blocks []session.Block) []blockDTO {
	out := make([]blockDTO, 0, len(blocks))
	for _, blk := range blocks {
		if dto, ok := toBlockDTO(blk); ok {
			out = append(out, dto)
		}
	}
	return out
}

// scrubReasoningMap 递归口径外的兜底：map 含思考 kind 时删透传键、清空 args。
func scrubReasoningMap(m map[string]any) {
	kind, _ := m["kind"].(string)
	if isReasoningKind(kind) {
		for _, k := range []string{"signature", "Signature", "encrypted", "Encrypted", "redacted", "Redacted"} {
			delete(m, k)
		}
		m["args"] = ""
		m["Args"] = ""
	}
	for _, v := range m {
		switch t := v.(type) {
		case map[string]any:
			scrubReasoningMap(t)
		case []any:
			for _, item := range t {
				if mm, ok := item.(map[string]any); ok {
					scrubReasoningMap(mm)
				}
			}
		}
	}
}

func fromEvent(e Event) eventDTO {
	at := e.At
	if at.IsZero() {
		at = time.Now()
	}
	return eventDTO{
		Type: string(e.Type), ThreadID: e.ThreadID,
		ParentThreadID: e.ParentThreadID, BranchID: e.BranchID,
		TaskID: e.TaskID, CallID: e.CallID,
		Payload: sanitizePayload(e.Payload), At: at.Format(time.RFC3339),
	}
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
// 正在跑/已归档/满员/深度上限/权限禁开子/供应商重复/当前/至少保留→409，
// 其余（含校验问题）→400。构建失败由调用方显式判 500。
func statusFor(err error) int {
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
		strings.Contains(msg, "已存在"),
		strings.Contains(msg, "当前"),
		strings.Contains(msg, "至少"):
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("请求体非 JSON: %v", err))
		return false
	}
	return true
}

// resolveThread 按 ID 取 Thread 或 SubThread 全量（共用 th_ 序列，先主后子）。
func (s *Server) resolveThread(id string) (threadDTO, bool) {
	if t, ok := s.eng.GetThread(id); ok {
		return toThread(t), true
	}
	if st, ok := s.eng.GetSubThread(id); ok {
		return toSubThread(st), true
	}
	return threadDTO{}, false
}

// ---------- handlers ----------

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// listBranches 列项目筐（无归档态，全量）。
func (s *Server) listBranches(w http.ResponseWriter, _ *http.Request) {
	all := s.eng.ListBranches()
	out := make([]branchDTO, 0, len(all))
	for _, b := range all {
		out = append(out, toBranch(b))
	}
	writeJSON(w, http.StatusOK, out)
}

// createBranch 建项目筐：POST /api/branches {title?,path?}（201）。
// path 为空表示临时会话；非空校验 Path 非空、绝对路径、存在且是目录，否则 400。
// 只建筐+落盘，不跑 loop；空标题已绑定取 path Base、未绑定取"临时会话"。
func (s *Server) createBranch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title string `json:"title"`
		Path  string `json:"path"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	var ws []session.Workspace
	if p := strings.TrimSpace(req.Path); p != "" {
		ws = []session.Workspace{{Path: p}}
	}
	b, err := s.eng.CreateBranch(r.Context(), strings.TrimSpace(req.Title), ws)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusCreated, toBranch(b))
}

func (s *Server) getBranch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("branchId")
	b, ok := s.eng.GetBranch(id)
	if !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("项目 %s 不存在", id))
		return
	}
	writeJSON(w, http.StatusOK, toBranch(b))
}

// removeBranch 删项目筐：DELETE /api/branches/{branchId}，级联删筐下整棵子树
// （运行中整单 409，不存在 404）。
func (s *Server) removeBranch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("branchId")
	if _, ok := s.eng.GetBranch(id); !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("项目 %s 不存在", id))
		return
	}
	if err := s.eng.DeleteBranch(id); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// listBranchThreads 列筐下 Thread 摘要（含归档，前端按 status 自行隐藏）。
func (s *Server) listBranchThreads(w http.ResponseWriter, r *http.Request) {
	branchID := r.PathValue("branchId")
	if _, ok := s.eng.GetBranch(branchID); !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("项目 %s 不存在", branchID))
		return
	}
	out := []threadSummaryDTO{}
	for _, t := range s.eng.ListThreads(true) {
		if t.BranchID == branchID {
			out = append(out, toThreadSummary(t))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// validateBinding 校验绑定的供应商存在性：空=继承回落跳过；
// provs 为 nil=接口未启用跳过。模型保持自由填（候选仅提示，不做白名单），
// 只拦错 ID 早 400，不落盘掩盖拼写错误。
func (s *Server) validateBinding(providerID, model string) error {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" || s.provs == nil {
		return nil
	}
	for _, p := range s.provs.ListProviders() {
		if p.ID == providerID {
			return nil
		}
	}
	return fmt.Errorf("供应商 %s 不存在", providerID)
}

// createThread 筐下建 Thread：POST /api/branches/{branchId}/threads
// {title?, providerId?, model?, thinkingEffort?}（201 全量，workspaces 已作废：只随 Branch，不再单传）。
// Thread 工作区从 Branch.Workspaces 快照拷贝派生；Branch 未绑定则兜底 /tmp/tree。
// 空标题回退 DefaultThreadTitle（runLoop起手并行LLM精修）；provider 别名已作废，只认 providerId。
func (s *Server) createThread(w http.ResponseWriter, r *http.Request) {
	branchID := r.PathValue("branchId")
	br, ok := s.eng.GetBranch(branchID)
	if !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("项目 %s 不存在", branchID))
		return
	}
	var req struct {
		Title          string `json:"title"`
		ProviderID     string `json:"providerId"`
		Model          string `json:"model"`
		ThinkingEffort string `json:"thinkingEffort"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if len(br.Workspaces) > 1 {
		writeErr(w, r, http.StatusInternalServerError, fmt.Errorf("项目 %s 绑定了多个文件夹", branchID))
		return
	}
	var ws []session.Workspace
	if len(br.Workspaces) == 1 {
		w := br.Workspaces[0]
		ws = []session.Workspace{{
			Path: w.Path, Repo: w.Repo,
			Scope:    append([]string(nil), w.Scope...),
			ReadOnly: w.ReadOnly,
		}}
	} else {
		tmp, err := session.EnsureTempWorkspace()
		if err != nil {
			writeErr(w, r, http.StatusInternalServerError, err)
			return
		}
		ws = []session.Workspace{tmp}
	}
	providerID := strings.TrimSpace(req.ProviderID)
	if err := s.validateBinding(providerID, strings.TrimSpace(req.Model)); err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	effort := strings.ToLower(strings.TrimSpace(req.ThinkingEffort))
	switch effort {
	case "", "off", "none", "minimal", "low", "medium", "high", "xhigh", "max":
	default:
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("思考强度非法 %q，应为空或 off|none|minimal|low|medium|high|xhigh|max", effort))
		return
	}
	t := s.eng.CreateThreadWithProviderEffort(r.Context(), strings.TrimSpace(req.Title), ws, providerID, strings.TrimSpace(req.Model), effort)
	if err := s.eng.AttachThread(branchID, t.ID); err != nil {
		writeErr(w, r, http.StatusInternalServerError, err)
		return
	}
	fresh, ok := s.eng.GetThread(t.ID)
	if !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("Thread %s 不存在", t.ID))
		return
	}
	writeJSON(w, http.StatusCreated, toThread(fresh))
}

// getThread 取 Thread 或 SubThread 全量（共用 th_ 序列，先主后子）。
func (s *Server) getThread(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dto, ok := s.resolveThread(id)
	if !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("Thread %s 不存在", id))
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

func (s *Server) prompt(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Blocks []BlockInput `json:"blocks"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	// 无兼容：只收有序 blocks；缺 blocks 即 400（未知键直接忽略）。
	if len(req.Blocks) == 0 {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("blocks 为空：至少一段非空文本或一个合法附件图片"))
		return
	}
	taskID, err := s.eng.PromptBlocks(r.Context(), id, req.Blocks)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"taskId": taskID})
}

// steer 空挡插入：收有序 blocks（同 prompt 口径），调 eng.SteerBlocks。
// 空闲行为同 prompt（200 新 taskId）；跑中只追加落盘（200 空 taskId），当前 loop 在下一迭代边界消费，不 cancel。
// 缺 blocks 400，校验/映射口径同 prompt。
func (s *Server) steer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Blocks []BlockInput `json:"blocks"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	// 无兼容：只收有序 blocks；缺 blocks 即 400（未知键直接忽略）。
	if len(req.Blocks) == 0 {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("blocks 为空：至少一段非空文本或一个合法附件图片"))
		return
	}
	taskID, err := s.eng.SteerBlocks(r.Context(), id, req.Blocks)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"taskId": taskID})
}

// uploadAttachment 上传单张图片：POST /api/threads/{id}/attachments
// （multipart form，字段名 image/file 二选一兼容，filename 仅提示）。
// mime 白名单 image/png|image/jpeg|image/webp（part 头或嗅探），单文件 5MB 拦
// （经 session.SaveAttachment 配额口径）；成功 201 {attId,mime,size,url}。
func (s *Server) uploadAttachment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.eng.GetThread(id); !ok {
		if _, ok := s.eng.GetSubThread(id); !ok {
			writeErr(w, r, http.StatusNotFound, fmt.Errorf("Thread %s 不存在", id))
			return
		}
	}
	// multipart 开销上浮：6MB 截断，超限由尺寸口径转 400。
	r.Body = http.MaxBytesReader(w, r.Body, 6<<20)
	if err := r.ParseMultipartForm(6 << 20); err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("multipart 解析失败: %v", err))
		return
	}
	var fdata io.Reader
	var fname, partCT string
	var fcloser io.Closer
	got := false
	for _, field := range []string{"image", "file"} {
		f, hdr, ferr := r.FormFile(field)
		if ferr != nil {
			continue
		}
		fdata = f
		fcloser = f
		fname = hdr.Filename
		partCT = hdr.Header.Get("Content-Type")
		got = true
		break
	}
	if !got {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("缺少图片字段（image/file 二选一）"))
		return
	}
	defer fcloser.Close()
	data, err := io.ReadAll(io.LimitReader(fdata, session.MaxAttachmentBytes+1))
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("图片读取失败: %v", err))
		return
	}
	if len(data) == 0 {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("图片为空"))
		return
	}
	if len(data) > session.MaxAttachmentBytes {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("会话 %s 附件过大（%d 字节，上限 %d）", id, len(data), session.MaxAttachmentBytes))
		return
	}
	mime := normalizeImageMIME(partCT, data)
	if mime == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("附件 mime 非法 %q，仅支持 image/png,image/jpeg,image/webp", partCT))
		return
	}
	attID, err := session.SaveAttachment(s.eng.StoreDir(), id, fname, mime, data)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"attId": attID, "mime": mime, "size": len(data),
		"url": "/api/threads/" + id + "/attachments/" + attID,
	})
}

// downloadAttachment 回读单张图片：GET /api/threads/{id}/attachments/{attId}。
// 按 mime 设 Content-Type，二进制直回；thread 不存在 404，attID 非法 400，
// 文件缺失 404（越权=跨 thread 读自然落空→404）。防 ../ 逃逸经 session 校验。
func (s *Server) downloadAttachment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	attID := r.PathValue("attId")
	if _, ok := s.eng.GetThread(id); !ok {
		if _, ok := s.eng.GetSubThread(id); !ok {
			writeErr(w, r, http.StatusNotFound, fmt.Errorf("Thread %s 不存在", id))
			return
		}
	}
	data, mime, err := session.OpenAttachment(s.eng.StoreDir(), id, attID)
	if err != nil {
		msg := err.Error()
		// 缺文件（跨 thread 越权同口径）→404；ID 非法/目录未启用→400。
		if strings.Contains(msg, "no such file") || strings.Contains(msg, "not exist") ||
			strings.Contains(msg, "读失败") {
			writeErr(w, r, http.StatusNotFound, fmt.Errorf("附件 %s 不存在", attID))
			return
		}
		writeErr(w, r, statusFor(err), err)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// normalizeImageMIME 定上传 mime：part 头优先（归一 image/jpg→jpeg），
// 空或 octet-stream 则嗅探；非白名单回 "" 由调用方 400。
func normalizeImageMIME(partCT string, data []byte) string {
	ct := strings.TrimSpace(strings.SplitN(partCT, ";", 2)[0])
	ct = strings.ToLower(ct)
	if ct == "image/jpg" {
		ct = "image/jpeg"
	}
	if ct == "" || ct == "application/octet-stream" {
		sniffed := http.DetectContentType(data)
		sniffed = strings.TrimSpace(strings.SplitN(sniffed, ";", 2)[0])
		ct = strings.ToLower(sniffed)
		if ct == "image/jpg" {
			ct = "image/jpeg"
		}
	}
	switch ct {
	case "image/png", "image/jpeg", "image/webp":
		return ct
	default:
		return ""
	}
}

func (s *Server) interrupt(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.eng.Interrupt(id); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Server) removeThread(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.eng.GetThread(id); ok {
		if err := s.eng.DeleteThread(id); err != nil {
			writeErr(w, r, statusFor(err), err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	if _, ok := s.eng.GetSubThread(id); ok {
		if err := s.eng.DeleteSubThread(id); err != nil {
			writeErr(w, r, statusFor(err), err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	writeErr(w, r, http.StatusNotFound, fmt.Errorf("Thread %s 不存在", id))
}

func (s *Server) archive(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Archived bool `json:"archived"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if _, ok := s.eng.GetThread(id); ok {
		if err := s.eng.ArchiveThread(id, req.Archived); err != nil {
			writeErr(w, r, statusFor(err), err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	if _, ok := s.eng.GetSubThread(id); ok {
		if err := s.eng.ArchiveSubThread(id, req.Archived); err != nil {
			writeErr(w, r, statusFor(err), err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	writeErr(w, r, http.StatusNotFound, fmt.Errorf("Thread %s 不存在", id))
}

// setThreadProvider 只改主会话显式（底栏用）：provider 为空且 model 非空 400；子会话 400 去设置 Subagents。
func (s *Server) setThreadProvider(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		ProviderID     string  `json:"providerId"`
		Model          string  `json:"model"`
		ThinkingEffort *string `json:"thinkingEffort,omitempty"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	providerID := strings.TrimSpace(req.ProviderID)
	model := strings.TrimSpace(req.Model)
	if providerID == "" && model != "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("provider 为空时 model 须为空"))
		return
	}
	// 复用创建时的校验口径：只拦错 ID，模型保持自由填。
	if err := s.validateBinding(providerID, model); err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	// 三字段一次原子写：强度非法时 provider/model 不落盘（effort 未传=nil 不动存量）。
	if err := s.eng.SetThreadProviderWithEffort(id, providerID, model, req.ThinkingEffort); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	dto, ok := s.resolveThread(id)
	if !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("Thread %s 不存在", id))
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// listProviders 返回 provider 列表（id/model + 当前值标 Current）。
// 未接 SetProviders 时 501：main 必须组装，单测裸 Server 允许缺省。
func (s *Server) listProviders(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	out := s.provs.ListProviders()
	if out == nil {
		out = []ProviderInfo{}
	}
	writeJSON(w, http.StatusOK, out)
}

// switchProvider 切底栏当前 provider+模型（不断事件泵）：{id, model?}（model 为空守该供应商当前值）。
// 同时把选择写回 [defaults].provider/model 落盘，重启由配置还原；主会话只走显式>快照。
// 未知 id →404，模型不在档案/构建失败 →400/500；在跑 turn 保持旧实现。
func (s *Server) switchProvider(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	var req struct {
		ID    string `json:"id"`
		Model string `json:"model"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.ID) == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("id 为空"))
		return
	}
	info, err := s.provs.SwitchProvider(strings.TrimSpace(req.ID), strings.TrimSpace(req.Model))
	if err != nil {
		switch {
		case errors.Is(err, ErrUnknownProvider),
			strings.Contains(err.Error(), "未知供应商"):
			writeErr(w, r, http.StatusNotFound, err)
		case errors.Is(err, ErrModelNotInProfiles),
			strings.Contains(err.Error(), "不在供应商"):
			writeErr(w, r, http.StatusBadRequest, err)
		default:
			writeErr(w, r, http.StatusInternalServerError, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// ---------- providers CRUD + models + defaults ----------

// createProvider 新建供应商：POST /api/providers（201，重复 ID 409，校验问题 400）。
func (s *Server) createProvider(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	var req ProviderWrite
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.ID) == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("id 为空"))
		return
	}
	info, err := s.provs.CreateProvider(req)
	if err != nil {
		if strings.Contains(err.Error(), "构建供应商") {
			writeErr(w, r, http.StatusInternalServerError, err)
			return
		}
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

// updateProvider 更新供应商：PUT /api/providers/{id}（不存在 404，校验 400）。
// 三 Key 全空=保持原样（由 ProviderStore 实现）。
func (s *Server) updateProvider(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	id := r.PathValue("id")
	var req ProviderWrite
	if !decodeBody(w, r, &req) {
		return
	}
	info, err := s.provs.UpdateProvider(id, req)
	if err != nil {
		if strings.Contains(err.Error(), "构建供应商") {
			writeErr(w, r, http.StatusInternalServerError, err)
			return
		}
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// deleteProvider 删除供应商：DELETE /api/providers/{id}。
// 不存在 404；删 current 或删至空 409。
func (s *Server) deleteProvider(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	id := r.PathValue("id")
	if err := s.provs.DeleteProvider(id); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// providerModels 拉模型列表：GET /api/providers/{id}/models。
// 不存在 404；上游成功 {models,source:"upstream"}，失败 {models:已配置列表,
// source:"configured",error} 且 200（由 ProviderStore 兜底）。
func (s *Server) providerModels(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	id := r.PathValue("id")
	res, err := s.provs.FetchProviderModels(id)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	if res.Models == nil {
		res.Models = []string{}
	}
	writeJSON(w, http.StatusOK, res)
}

// getDefaults 读默认绑定：GET /api/config/defaults。
func (s *Server) getDefaults(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	writeJSON(w, http.StatusOK, s.provs.GetDefaults())
}

// setDefaults 写默认绑定：PUT /api/config/defaults（校验问题 400）。
func (s *Server) setDefaults(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	var req DefaultsInfo
	if !decodeBody(w, r, &req) {
		return
	}
	out, err := s.provs.SetDefaults(req)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------- 在线更新（Updater 未注入时 501，由 main 组装） ----------

// getVersion 查更新：GET /api/version（?force=1 强制刷新，默认读 20 分钟缓存）。
func (s *Server) getVersion(w http.ResponseWriter, r *http.Request) {
	if s.upd == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("在线更新未启用"))
		return
	}
	force := r.URL.Query().Get("force") == "1"
	info, err := s.upd.CheckUpdate(r.Context(), force)
	if err != nil {
		writeErr(w, r, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// postUpdate 执行更新：POST /api/update。无更新回 200 {alreadyUpToDate:true}
// （不 500）；真正更新成功后先写 200 再异步 ScheduleRestart（500ms 后原地重启，
// 不让重启掐掉响应）。
func (s *Server) postUpdate(w http.ResponseWriter, r *http.Request) {
	if s.upd == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("在线更新未启用"))
		return
	}
	res, err := s.upd.PerformUpdate(r.Context())
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, res)
	if res.Updated {
		go s.upd.ScheduleRestart()
	}
}

// postRollback 回滚到上版：POST /api/rollback。无 .backup 回 409 中文错。
func (s *Server) postRollback(w http.ResponseWriter, r *http.Request) {
	if s.upd == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("在线更新未启用"))
		return
	}
	res, err := s.upd.Rollback(r.Context())
	if err != nil {
		if strings.Contains(err.Error(), "备份") {
			writeErr(w, r, http.StatusConflict, err)
			return
		}
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, res)
	if res.Updated {
		go s.upd.ScheduleRestart()
	}
}

// events 是全局 SSE 流：data: {type,threadId?,parentThreadId?,branchId?,taskId?,callId?,payload,at}。
// 心跳 25s 防代理掐线；客户端断开即退订（bus.Unsubscribe 只摘除不 close）。
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, r, http.StatusInternalServerError, fmt.Errorf("SSE 不可用"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	sub := s.bus.Subscribe()
	defer s.bus.Unsubscribe(sub)
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-sub:
			raw, err := json.Marshal(fromEvent(ev))
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// 静态托管见 static.go（磁盘 web/dist → 内嵌 dist → 提示页三级回退）。
