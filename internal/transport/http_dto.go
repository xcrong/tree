package transport

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/textutil"
)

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
// parallelToolCalls/systemPromptUpdates 为 nil 表示未知（省略）；
// vision=true 才允许压缩归档向该模型附加本地图像帧。
type ModelProfileDTO struct {
	ID string `json:"id"`
	// Kind 是该模型端点格式（chat|responses|anthropic）；空=跟随供应商默认 kind。
	Kind                string   `json:"kind,omitempty"`
	ContextTokens       int      `json:"contextTokens,omitempty"`
	MaxOutputTokens     int      `json:"maxOutputTokens,omitempty"`
	ThinkingOptions     []string `json:"thinkingOptions,omitempty"`
	ParallelToolCalls   *bool    `json:"parallelToolCalls,omitempty"`
	SystemPromptUpdates *bool    `json:"systemPromptUpdates,omitempty"`
	Vision              bool     `json:"vision,omitempty"`
}

// ProviderWrite 是 POST/PUT /api/providers 的写入体（transport DTO，不含 providers 依赖）。
// 更新时三 Key 全空=保持原样；ModelProfiles 为指针语义：
// 未传（nil）=保持原样，传了=整体替换（空数组清空档案，后端 400）。
// Kind 同为指针：未传（nil）=保持原供应商默认；显式空字符串=清除默认（自动，逐模型指定）；传值=覆盖。
// 模型不在此写：当前模型只经 POST /api/providers/current 与 [defaults].model 落盘。
type ProviderWrite struct {
	ID            string             `json:"id"`
	Kind          *string            `json:"kind"`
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
// LLMJudgeContinue 是实验性 LLM 二判续跑开关（[defaults].llm_judge_continue，缺省 false=关）。
type DefaultsInfo struct {
	Provider         string                    `json:"provider"`
	Model            string                    `json:"model,omitempty"`
	LLMJudgeContinue bool                      `json:"llmJudgeContinue"`
	Kinds            map[string]KindDefaultDTO `json:"kinds,omitempty"`
}

// ModelDetailDTO 是模型发现详情：是否支持思考及档位，外加上下文与输出上限
// （未知时为 0，省略）。DisplayName/模态/工具/免费/原生端点为网关扩展展示字段，不落盘。
// Vision 由发现详情 modalities.input 是否含 image 推导（供档案生成与刷新，不单独落盘）。
type ModelDetailDTO struct {
	Model            string   `json:"model"`
	DisplayName      string   `json:"displayName,omitempty"`
	Reasoning        bool     `json:"reasoning"`
	ReasoningLevels  []string `json:"reasoningLevels,omitempty"`
	ContextTokens    int      `json:"contextTokens,omitempty"`
	MaxOutputTokens  int      `json:"maxOutputTokens,omitempty"`
	InputModalities  []string `json:"inputModalities,omitempty"`
	OutputModalities []string `json:"outputModalities,omitempty"`
	ToolCall         *bool    `json:"toolCall,omitempty"`
	Free             bool     `json:"free,omitempty"`
	NativeEndpoints  []string `json:"nativeEndpoints,omitempty"`
	Vision           bool     `json:"vision,omitempty"`
}

// ProviderModelsResult 是 GET /api/providers/{id}/models 的回包。
type ProviderModelsResult struct {
	Models  []string         `json:"models"`
	Source  string           `json:"source"` // upstream|configured
	Error   string           `json:"error,omitempty"`
	Details []ModelDetailDTO `json:"details,omitempty"`
}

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

// ---------- DTO ----------

type workspaceDTO struct {
	Path     string   `json:"path"`
	Repo     string   `json:"repo"`
	Scope    []string `json:"scope"`
	ReadOnly bool     `json:"readOnly"`
}

// usageDTO 是 Thread/SubThread 元数据里的累计用量：输入/输出/缓存命中（Hit）+ 上轮生成速度 LastTPS。
// 后端 Go struct 无 json tag 时键首字母大写，前端解析时大小兼容；此处显式小驼峰。
type usageDTO struct {
	InputTokens  int     `json:"inputTokens"`
	OutputTokens int     `json:"outputTokens"`
	CachedTokens int     `json:"cachedTokens"`
	LastTPS      float64 `json:"lastTps,omitempty"`
}

// threadSummaryDTO 是 Thread/SubThread 列表项：Thread 的 parentThreadId 为空，
// SubThread 的 children 恒空（SubThread 禁止派发）。
// 旧键 depth/parentId/goal 作废：goal→title，provider 别名作废（只留 providerId）。
//
// rev 是该 Thread 的状态版本（随 meta.json 落盘）：前端拿快照里的 rev 与本地 rev 比，
// 对不上就重拉快照（事件只带增量，rev 对不上说明漏了事件）。
type threadSummaryDTO struct {
	ID             string            `json:"id"`
	BranchID       string            `json:"branchId"`
	ParentThreadID string            `json:"parentThreadId,omitempty"`
	Kind           domain.ThreadKind `json:"kind"`
	Title          string            `json:"title"`
	Status         domain.Status     `json:"status"`
	Rev            uint64            `json:"rev"`
	ProviderID     string            `json:"providerId,omitempty"`
	Model          string            `json:"model,omitempty"`
	ThinkingEffort string            `json:"thinkingEffort"`
	Workspaces     []workspaceDTO    `json:"workspaces"`
	Usage          usageDTO          `json:"usage"`
	MessageCount   int               `json:"messageCount"`
	// 在途计数（0 省略，列表项与全量都带）：排队等父空闲消费的回调条数 / 运行中的后台 exec 个数。
	// 侧栏与底栏徽标只读这两个数，明细只在全量快照里（见 threadDTO）。
	WakeQueueCount int `json:"wakeQueueCount,omitempty"`
	RunningBgJobs  int `json:"runningBgJobs,omitempty"`
}

type blockDTO struct {
	Kind    string      `json:"kind"`
	Text    string      `json:"text"`
	ToolID  string      `json:"toolId"`
	Name    string      `json:"name"`
	Args    string      `json:"args"`
	IsErr   bool        `json:"isErr"`
	Compact *compactDTO `json:"compact,omitempty"`
	// Quote 是「引用前文 + 评论」块（Kind==text）的结构化元数据：引文/评论/高亮定位锚。
	Quote *quoteDTO `json:"quote,omitempty"`
}

// quoteDTO 是引用块元数据的下发形态（逐字段值拷贝，与 compactDTO 同范式：
// 线上小写键与磁盘 PascalCase 解耦，DTO 也不把 domain 指针递给下游）。
type quoteDTO struct {
	Text    string     `json:"text"`
	Comment string     `json:"comment"`
	Anchor  *anchorDTO `json:"anchor,omitempty"`
}

// anchorDTO 是引用块高亮定位锚的下发形态。
type anchorDTO struct {
	Seg    string `json:"seg,omitempty"`
	Block  string `json:"block,omitempty"`
	Lead   string `json:"lead,omitempty"`
	Tail   string `json:"tail,omitempty"`
	Prefix string `json:"prefix,omitempty"`
	Suffix string `json:"suffix,omitempty"`
}

// compactDTO 是压缩落盘块的结构化元数据（Kind==compact 时有效）：
// mode=local|auto|soft|snapshot（local 为默认本地归档，其余为旧数据兼容）；
// before/after 为压缩前后消息条数；at 为压缩时间 RFC3339；
// snapshotPath 只在旧 snapshot 模式有值；archivePath/version/frames/omittedChars 描述版本化本地归档。
type compactDTO struct {
	Mode         string `json:"mode"`
	Before       int    `json:"before,omitempty"`
	After        int    `json:"after,omitempty"`
	At           string `json:"at,omitempty"`
	SnapshotPath string `json:"snapshotPath,omitempty"`
	ArchivePath  string `json:"archivePath,omitempty"`
	Version      int    `json:"version,omitempty"`
	Frames       int    `json:"frames,omitempty"`
	OmittedChars int    `json:"omittedChars,omitempty"`
}

type messageDTO struct {
	Role   string     `json:"role"`
	Blocks []blockDTO `json:"blocks"`
	At     string     `json:"at,omitempty"`
}

// threadDTO 是 Thread/SubThread 全量：摘要 + SubThread/消息/总结/audit。
// draft 为未发送输入草稿（TipTap Doc JSON 原样透传，空=无；列表摘要不带，只在全量里带）。
type threadDTO struct {
	threadSummaryDTO
	Children []string        `json:"children"`
	Messages []messageDTO    `json:"messages"`
	Summary  string          `json:"summary"`
	Verdict  string          `json:"verdict"`
	Draft    json.RawMessage `json:"draft,omitempty"`
	// 在途明细（空省略，只在全量里带）：排队等父空闲消费的回调 + 后台 exec 登记。
	WakeQueue []wakeQueueItemDTO `json:"wakeQueue,omitempty"`
	BgJobs    []bgJobDTO         `json:"bgJobs,omitempty"`
}

// wakeQueueItemDTO 是排队中的一条唤醒回调：只下发展示所需的身份与首行标签。
// done 块正文（domain.Block.Text）后面还带着子任务全文/日志预览与日志绝对路径，
// 绝不整段透出——正文等它出队落成消息后再走 messages。
type wakeQueueItemDTO struct {
	Name   string `json:"name"`            // done 块 Name：SubThread ID 或后台 job ID
	Source string `json:"source"`          // subthread | exec（由 done 块 Args 判定）
	Label  string `json:"label,omitempty"` // done 块正文首行（≤120 字符）
}

// bgJobDTO 是后台 exec 的展示形态：不下发 OutputPath/PidPath/ExitPath/Cwd/PID/PGID，
// 绝对路径与进程号只留服务端与当次 toolresult（要日志正文另走按需读接口）。
type bgJobDTO struct {
	ID         string `json:"id"`
	ToolCallID string `json:"toolCallId,omitempty"`
	Cmd        string `json:"cmd"`
	Status     string `json:"status"` // running|completed|failed|timeout|killed|lost
	StartedAt  string `json:"startedAt,omitempty"`
	TimeoutSec int    `json:"timeoutSec,omitempty"`
	HasExit    bool   `json:"hasExit,omitempty"`
	ExitCode   int    `json:"exitCode,omitempty"`
	ErrText    string `json:"errText,omitempty"`
}

// branchDTO 是 Branch：绑定单个目录（不可改）+ Thread ID。
// threadIds 恒为全量顶层 Thread ID（含归档）；activeThreadCount 是后端按真实状态
// 统计的未归档顶层 Thread 数，侧栏 Branch 行只读它，不依赖前端是否展开。
type branchDTO struct {
	ID                string         `json:"id"`
	Title             string         `json:"title"`
	ThreadIDs         []string       `json:"threadIds"`
	ActiveThreadCount int            `json:"activeThreadCount"`
	Workspaces        []workspaceDTO `json:"workspaces"`
}

// eventDTO 是 SSE 事件帧的 data 载荷：既有业务字段，也有信封字段。
//
// 信封（见 events.Event）：
//   - v         schema 版本，恒有值（客户端只认同版本，新字段一律可选）；
//   - seq/epoch 全局序号 + 本次运行随机 ID，拼成 SSE 帧的 id: <epoch>-<seq>；
//   - rev/baseRev 持久事件对应的 Thread 版本（引擎填），前端仅当 baseRev == 本地 rev
//     才应用补丁，否则拉单 Thread 快照；非持久事件（如 branch.deleted）为 0，不占键；
//   - commandId  触发该事件的命令幂等键（客户端带过来的那个），呼应请求用。
type eventDTO struct {
	V              int    `json:"v"`
	Seq            uint64 `json:"seq"`
	Epoch          string `json:"epoch"`
	Rev            uint64 `json:"rev,omitempty"`
	BaseRev        uint64 `json:"baseRev,omitempty"`
	CommandID      string `json:"commandId,omitempty"`
	Type           string `json:"type"`
	ThreadID       string `json:"threadId,omitempty"`
	ParentThreadID string `json:"parentThreadId,omitempty"`
	BranchID       string `json:"branchId,omitempty"`
	TaskID         string `json:"taskId,omitempty"`
	CallID         string `json:"callId,omitempty"`
	Payload        any    `json:"payload"`
	At             string `json:"at"`
}

func toWorkspaceDTO(w domain.Workspace) workspaceDTO {
	scope := w.Scope
	if scope == nil {
		scope = []string{}
	}
	return workspaceDTO{Path: w.Path, Repo: w.Repo, Scope: scope, ReadOnly: w.ReadOnly}
}

func toWorkspaces(ws []domain.Workspace) []workspaceDTO {
	out := make([]workspaceDTO, 0, len(ws))
	for _, w := range ws {
		out = append(out, toWorkspaceDTO(w))
	}
	return out
}

func toUsage(u domain.Usage) usageDTO {
	return usageDTO{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CachedTokens: u.CachedTokens, LastTPS: u.LastTPS}
}

func toThreadSummary(t domain.Thread) threadSummaryDTO {
	return threadSummaryDTO{
		ID: t.ID, BranchID: t.BranchID, ParentThreadID: "",
		Kind: t.Kind, Title: t.Title, Status: t.Status, Rev: t.Rev,
		ProviderID: t.ProviderID, Model: t.Model, ThinkingEffort: t.ThinkingEffort, Workspaces: toWorkspaces(t.Workspaces),
		Usage: toUsage(t.Usage), MessageCount: len(t.Messages),
		WakeQueueCount: len(t.WakeQueue), RunningBgJobs: countRunningBgJobs(t.BgJobs),
	}
}

func toSubThreadSummary(st domain.SubThread) threadSummaryDTO {
	return threadSummaryDTO{
		ID: st.ID, BranchID: st.BranchID, ParentThreadID: st.ParentThreadID,
		Kind: st.Kind, Title: st.Title, Status: st.Status, Rev: st.Rev,
		ProviderID: st.ProviderID, Model: st.Model, ThinkingEffort: st.ThinkingEffort, Workspaces: toWorkspaces(st.Workspaces),
		Usage: toUsage(st.Usage), MessageCount: len(st.Messages),
	}
}

func toMessages(msgs []domain.Message) []messageDTO {
	out := make([]messageDTO, 0, len(msgs))
	for _, m := range msgs {
		blocks := make([]blockDTO, 0, len(m.Blocks))
		for _, blk := range m.Blocks {
			if dto, ok := toBlockDTO(blk); ok {
				blocks = append(blocks, dto)
			}
		}
		out = append(out, messageDTO{Role: m.Role, Blocks: blocks, At: m.At})
	}
	return out
}

// draftJSON 校验草稿字符串：合法非空才下发（非法草稿不回显，防前端灌坏文档）。
func draftJSON(draft string) json.RawMessage {
	if draft != "" && json.Valid([]byte(draft)) {
		return json.RawMessage(draft)
	}
	return nil
}

func toThread(t domain.Thread) threadDTO {
	children := t.Children
	if children == nil {
		children = []string{}
	}
	return threadDTO{
		threadSummaryDTO: toThreadSummary(t),
		Children:         children, Messages: toMessages(t.Messages),
		Summary: t.Summary, Verdict: t.Verdict, Draft: draftJSON(t.Draft),
		WakeQueue: toWakeQueue(t.WakeQueue), BgJobs: toBgJobs(t.BgJobs),
	}
}

func toSubThread(st domain.SubThread) threadDTO {
	return threadDTO{
		threadSummaryDTO: toSubThreadSummary(st),
		Children:         []string{}, Messages: toMessages(st.Messages),
		Summary: st.Summary, Verdict: st.Verdict, Draft: draftJSON(st.Draft),
	}
}

// countRunningBgJobs 与 engine.inflightCounts 同口径：只数 status=="running" 的登记
// （状态字面量与 engine/bgjobs.go 的 bgJobStatusRunning 一致，transport 不 import engine）。
func countRunningBgJobs(jobs []domain.BackgroundJob) int {
	n := 0
	for _, j := range jobs {
		if j.Status == "running" {
			n++
		}
	}
	return n
}

// toWakeQueue 把排队中的唤醒块转成展示项：只取身份与正文首行，正文其余部分（子任务全文、
// 日志预览、日志绝对路径）不下发——它出队落成消息后自会走 messages。
func toWakeQueue(blocks []domain.Block) []wakeQueueItemDTO {
	if len(blocks) == 0 {
		return nil
	}
	out := make([]wakeQueueItemDTO, 0, len(blocks))
	for _, blk := range blocks {
		source := "subthread"
		if blk.Args == "exec" {
			source = "exec"
		}
		out = append(out, wakeQueueItemDTO{Name: blk.Name, Source: source, Label: wakeLabel(blk.Text)})
	}
	return out
}

// wakeLabel 取正文首行并截断（唤醒块首行是身份串：SubThread th_x (title) completed /
// Background exec bg_x (cmd) completed）。
func wakeLabel(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return textutil.TruncRunes(strings.TrimSpace(line), 120)
}

// toBgJobs 把后台 exec 登记转成展示形态；终态条目的 exitCode 只在 hasExit 时才有意义。
func toBgJobs(jobs []domain.BackgroundJob) []bgJobDTO {
	if len(jobs) == 0 {
		return nil
	}
	out := make([]bgJobDTO, 0, len(jobs))
	for _, j := range jobs {
		dto := bgJobDTO{
			ID: j.ID, ToolCallID: j.ToolCallID, Cmd: j.Cmd, Status: j.Status,
			TimeoutSec: j.TimeoutSec, HasExit: j.HasExit, ErrText: j.ErrText,
		}
		if j.HasExit {
			dto.ExitCode = j.ExitCode
		}
		if !j.StartedAt.IsZero() {
			dto.StartedAt = j.StartedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, dto)
	}
	return out
}

// toBranch 按 activeIDs（未归档主 Thread 真值集）统计活跃顶层 Thread 数；
// threadIds 仍带全量，删除级联文案等继续用全量口径。
func toBranch(b domain.Branch, activeIDs map[string]bool) branchDTO {
	ids := b.ThreadIDs
	if ids == nil {
		ids = []string{}
	}
	n := 0
	for _, id := range ids {
		if activeIDs[id] {
			n++
		}
	}
	return branchDTO{ID: b.ID, Title: b.Title, ThreadIDs: ids, ActiveThreadCount: n, Workspaces: toWorkspaces(b.Workspaces)}
}

// isReasoningKind 思考三类：落盘保留续链透传值，下发前端一律剥离。
func isReasoningKind(kind string) bool {
	switch kind {
	case "reasoning", "reasoning_summary", "reasoning_encrypted":
		return true
	}
	return false
}

// toBlockDTO 把 domain.Block 转下发 DTO（不改入参，落盘不断链）：
//   - reasoning_encrypted 直接过滤不发（加密原文永不到前端）；
//   - 思考三类 Args 置空（思考块的签名/加密字段本就不在 DTO，不下发前端）；
//   - Signature/Encrypted/Redacted 本就不在 DTO 字段里，天然不下发。
func toBlockDTO(blk domain.Block) (blockDTO, bool) {
	if blk.Kind == "reasoning_encrypted" {
		return blockDTO{}, false
	}
	args := blk.Args
	if isReasoningKind(blk.Kind) {
		args = ""
	}
	dto := blockDTO{
		Kind: blk.Kind, Text: blk.Text, ToolID: blk.ToolID,
		Name: blk.Name, Args: args, IsErr: blk.IsErr,
	}
	if blk.Compact != nil {
		dto.Compact = &compactDTO{
			Mode: blk.Compact.Mode, Before: blk.Compact.Before, After: blk.Compact.After,
			At: blk.Compact.At, SnapshotPath: blk.Compact.SnapshotPath,
			ArchivePath: blk.Compact.ArchivePath, Version: blk.Compact.Version,
			Frames: blk.Compact.Frames, OmittedChars: blk.Compact.OmittedChars,
		}
	}
	if blk.Quote != nil {
		a := blk.Quote.Anchor
		dto.Quote = &quoteDTO{
			Text: blk.Quote.Text, Comment: blk.Quote.Comment,
			Anchor: &anchorDTO{
				Seg: a.Seg, Block: a.Block, Lead: a.Lead,
				Tail: a.Tail, Prefix: a.Prefix, Suffix: a.Suffix,
			},
		}
	}
	return dto, true
}

// sanitizePayload 守 SSE 下发口：Payload 若携带 Thread/SubThread（或已序列化
// 的 map 结构），同样走剥离口径，杜绝 signature/encrypted/redacted 外泄。
// 纯字符串/布尔/providers.StreamEvent 无透传字段（仅增量），原样透传。
func sanitizePayload(p any) any {
	switch v := p.(type) {
	case ToolFinishedPayload:
		return map[string]any{"messages": toMessages(v.Messages), "total": v.Total}
	case *ToolFinishedPayload:
		if v == nil {
			return nil
		}
		return map[string]any{"messages": toMessages(v.Messages), "total": v.Total}
	case domain.Thread:
		return toThread(v)
	case []domain.Thread:
		out := make([]threadDTO, 0, len(v))
		for _, t := range v {
			out = append(out, toThread(t))
		}
		return out
	case domain.SubThread:
		return toSubThread(v)
	case []domain.SubThread:
		out := make([]threadDTO, 0, len(v))
		for _, st := range v {
			out = append(out, toSubThread(st))
		}
		return out
	case domain.Block:
		if dto, ok := toBlockDTO(v); ok {
			return dto
		}
		return nil
	case []domain.Block:
		return filterBlocks(v)
	case domain.Message:
		// 复用 toMessages：单条也要带上 At（手搓 messageDTO 会漏掉时间戳）。
		return toMessages([]domain.Message{v})[0]
	case []domain.Message:
		return toMessages(v)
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

func filterBlocks(blocks []domain.Block) []blockDTO {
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
		V: e.V, Seq: e.Seq, Epoch: e.Epoch,
		Rev: e.Rev, BaseRev: e.BaseRev, CommandID: e.CommandID,
		Type: string(e.Type), ThreadID: e.ThreadID,
		ParentThreadID: e.ParentThreadID, BranchID: e.BranchID,
		TaskID: e.TaskID, CallID: e.CallID,
		Payload: sanitizePayload(e.Payload), At: at.Format(time.RFC3339),
	}
}
