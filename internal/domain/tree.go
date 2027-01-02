package domain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// TempWorkspaceDir 返回临时 Branch 的落盘工作区：空 Branch 建 Thread 时兜底。
// 按平台系统临时目录派生（Unix /tmp/tree、Windows %TEMP%\tree），保证
// filepath.IsAbs 成立——写死 "/tmp/tree" 在 Windows 非绝对路径，会被
// CreateBranch 的绝对路径校验拒绝（issue #7）。0755 幂等建目录由
// EnsureTempWorkspace 负责，失败由调用方处理。
func TempWorkspaceDir() string {
	return filepath.Join(os.TempDir(), "tree")
}

// IsTempWorkspacePath 判路径是否为程序分配的临时工作区（Clean 后相等）。
// 临时工作区是程序 Feature：OS 会清临时目录，落到它时必须幂等补建；
// 用户绑定的目录不在此列（目录消失是用户侧事实，静默建空目录会掩盖它）。
func IsTempWorkspacePath(path string) bool {
	if path == "" {
		return false
	}
	return filepath.Clean(path) == TempWorkspaceDir()
}

// EnsureWorkspacePath 保证工作区路径存在：仅临时工作区幂等 MkdirAll（0755），
// 其它路径原样放过返回 nil。失败回 error 由调用方决定报错还是降级。
func EnsureWorkspacePath(path string) error {
	if !IsTempWorkspacePath(path) {
		return nil
	}
	if err := os.MkdirAll(TempWorkspaceDir(), 0o755); err != nil {
		return fmt.Errorf("临时工作区建目录失败: %w", err)
	}
	return nil
}

// TempBranchTitle 是未绑定文件夹的 Branch 空标题回退：临时 Branch。
const TempBranchTitle = "临时 Branch"

// DefaultBranchTitle 返回空标题 Branch 的兜底标题：取路径末段。
// filepath.Base("/")=="/"，故把 "/" 与 ""、"." 一并回退临时名，
// 让在线 CreateBranch 与离线 tree open 的标题口径一致。
func DefaultBranchTitle(path string) string {
	title := filepath.Base(path)
	if title == "" || title == "." || title == "/" {
		return TempBranchTitle
	}
	return title
}

// NewBranch 构造落盘格式的 Branch：空标题走 DefaultBranchTitle（未绑定取临时名），
// ThreadIDs 为空数组，Workspaces 沿用传入切片（0 或 1 项）；ID 由调用方按序号规则给出，
// 使在线原子序号与离线 MaxBranchNum 推算共用同一构造与标题口径。
func NewBranch(id, title string, ws []Workspace) Branch {
	title = strings.TrimSpace(title)
	if title == "" {
		if len(ws) == 1 {
			title = DefaultBranchTitle(ws[0].Path)
		} else {
			title = TempBranchTitle
		}
	}
	return Branch{
		ID:         id,
		Title:      title,
		ThreadIDs:  []string{},
		Workspaces: ws,
	}
}

// EnsureTempWorkspace 幂等建临时工作区（0755），返回单项 Workspace。
// 失败返回 error，调用方回 500。
func EnsureTempWorkspace() (Workspace, error) {
	dir := TempWorkspaceDir()
	if err := EnsureWorkspacePath(dir); err != nil {
		return Workspace{}, err
	}
	return Workspace{Path: dir}, nil
}

// Branch 绑定单个目录（不可改），只装 Thread ID，不跑 LLM。
// Workspaces 只用第 0 个（>1 个直接报错）；为空表示临时 Branch，Thread 派生时落临时工作区。
// 调度域，跨 Branch 默认不共享 Workspace。
type Branch struct {
	ID        string
	Title     string
	ThreadIDs []string
	// Archived 是归档态（旧盘缺键=零值 false）：归档即整棵子树封存（见 Engine.ArchiveBranch），
	// 侧栏活跃树隐藏，归档管理里可取消归档（只恢复 Branch 自身，其下 Thread 保持归档）。
	Archived bool
	// Workspaces 是该 Branch 绑定的目录：只允许 0 或 1 个，不可改。
	Workspaces []Workspace
}

// Usage 是 Thread 累计用量元数据：输入/输出/缓存命中（Hit）。
// 累计口径（多轮 tool 迭代累加，重启/重放不丢）；落盘在 Thread 头里，缺键按零值解码。
// LastTPS 是上一次 provider 流的输出生成速度（OutputTokens ÷ 流时长，含首 token 等待），
// 不是累计平均（累计含工具执行/间隔无意义）；0=未知。
type Usage struct {
	InputTokens  int
	OutputTokens int
	CachedTokens int
	LastTPS      float64
}

// Thread 是 Branch 下跑主 agent 的单位。
// 主 agent 全工具（worker 为主力），可派发 SubThread。
// Thread 模型只走底栏显式绑定，不看工种默认/全局/运行时快照（空绑定 = 未配置，不跑）。
type Thread struct {
	ID       string
	BranchID string
	Kind     ThreadKind
	Title    string
	Status   Status
	// PreArchiveStatus 是归档前一刻的 Status（归档时记录，取消归档后清空；空=无记录，旧盘缺键=零值解码）。
	// 归档后 Status 只剩单值 archived，取消归档要还原终态只能靠它落盘：后端是唯一真相，
	// 前端不再本地记忆（刷新/跨端一致）。
	PreArchiveStatus Status
	// ArchiveID 是「哪一次归档把本行封存」的归属标识（一次归档给整棵新增归档的子树盖同一个归档根 ID，
	// 取消归档只解封归属匹配的行，已归档行保留自己的归属）。旧盘缺键=空归属：
	// 解封空归属根时按空==空一并解封旧盘同批归档的后代（保留旧行为、不误伤新归属的行）；
	// 解封有归属的根时空归属后代不匹配，故旧盘早已单独归档的子不会被连带解封。
	ArchiveID string
	// DispatchedBySuper 是派发来源：由 Super Tree 的 tree_create_thread 创建时记下派发方 Super Thread ID
	// （空=非 Super 派发）。终态 succeeded 时据此向 Super 回传完成通知（只对派发出去的 Thread，
	// 不靠首条消息文本推断），同时据此把该 Thread 排除在人的收件箱外（终态/待答已回传 Super）；
	// 随轻头落盘，旧盘缺键=空。
	DispatchedBySuper string
	// PauseRequested 是已受理但还没在边界落盘的暂停请求（空=无请求；paused=用户手动暂停，
	// suspended=系统暂停）。落盘是唯一能跨崩溃存活的真相（旧盘缺键=零值=无请求）；
	// 崩溃落在「点暂停→边界落盘」之间时，重启靠它保住用户暂停意图（见 ResumeInterrupted）。
	PauseRequested  Status
	Messages        []Message
	Summary         string
	Diff            []byte
	Verdict         string // reviewer 专用：approve / request_changes（Thread 恒空）
	Workspaces      []Workspace
	Children        []string // 子 SubThreadIDs
	ProviderID      string   // 显式绑定供应商 ID（空=未配置，runLoop 直接判该 turn 失败）
	Model           string   // 显式绑定模型（空=用供应商档案首项）
	ThinkingEffort  string   // Thread 显式思考强度（空=历史未设，解析按模型档案默认首档；底栏可改）
	Usage           Usage    // 累计用量（状态栏 ↑ ↓ Hit 即读此，非瞬时 status）
	LastInputTokens int      // 上轮 provider 返回的输入总数（当前窗口真值；容量树 Used 即读此，估算只做占比；压缩后清零等下轮真值）
	Draft           string   // 未发送输入草稿（TipTap Doc JSON 字符串，空=无；前端 1s 节流+切 Thread 时 PUT，后端随 meta 落盘；发送成功清掉）
	// WakeQueue 是 SubThread 终态回调的持久化 FIFO：每项一个 done 块，父当前 turn 跑完才逐条起新 turn 消费，
	// 避免 done 插进父跑流 mid-task；取消/中断保留待后续，归档清空；随 meta.json 落盘。
	// 入队/出队发 thread.inflight_changed 并 bump Rev（界面据此显示「排队中」）。
	// 明细数组住 thread_big（见 ThreadBig）：big 未载入时这里是 nil，只有计数可信。
	WakeQueue []Block
	// BgJobs 是本 Thread 后台 exec 的持久化登记：running 条供上限/删除校验与启动清理孤儿，
	// 终态保留最近 8 条供去重与审计；不进 SubThread。登记/终态同走 thread.inflight_changed。
	BgJobs []BackgroundJob
	// PendingSteer 是跑中转向的持久化待注入队列：每项=一条入队时已盖章 At 的 user 消息，
	// 按入队顺序在消息流尾部稳定的空隙逐项落盘（保留各自 At，绝不合并、绝不插进正在流式的思考上方
	// 或 assistant toolcall/toolresult 之间）。入队/出队走 thread.inflight_changed 并 bump Rev。
	PendingSteer []Message
	// WakeQueueCount / RunningBgJobs / PendingSteerCount 是上面三个明细数组的计数镜像：
	// 数组已搬进 thread_big，未载入（bigLoaded=false）时数组是 nil，只有计数可信；
	// 已载入时数组是权威，计数由 SyncQueueCounts 从数组派生。
	WakeQueueCount    int
	RunningBgJobs     int
	PendingSteerCount int
	// Recaps 是本轮小结：键=该 turn 最后一条 assistant 消息在 Messages 中的下标
	//（消息流只追加所以下标稳定）；值是 LLM 生成的 1–2 句平白小结。仅展示用，绝不进模型上下文。
	Recaps map[int]string
	// Unread 是顶层 Thread 的「用户尚未看过的终态结果」标记（仅顶层 Thread，SubThread 恒零值）：
	// 终态 succeeded/failed 时置 true（Super 派发出去的 Thread 除外——其回执走 Super 的 done 块）；
	// 用户看到（MarkThreadSeen）/归档/新 turn 开始时清 false。
	// 落盘 meta.json 是唯一真相（旧盘缺键=零值 false），前端据此亮红点并列进收件箱。
	Unread bool
	// DoneAt 是最近一次终态完成时刻（UTC，零值=尚无终态）：收件箱倒序与完成时间展示用。
	DoneAt time.Time
	// TurnStartedAt 是当前（或最近一轮）turn 的开始时刻（UTC，零值=从未跑过/旧盘）：
	// 侧栏 dash 运行时长读它，running 时才展示；随轻头落盘，重启后仍可算时长。
	TurnStartedAt time.Time
	// PendingAsk 是 ask_user 挂起的待答问题（nil=无）：「等你决策」状态的唯一真相，
	// 随轻头落盘（刷新/重启后卡片原样恢复、仍可回答），经 SSE 同步；回答/作废/中断时清空。
	// 只住顶层 Thread：SubThread 不下发 ask_user（决策归口父 Thread，见 engine/ask.go）。
	PendingAsk *PendingAsk
	// Rev 是事件粒度版本（随 meta.json 落盘）：每个「发事件且改持久状态」的变更自增一次
	// （turn_started、每批工具结果 toolresult、compact(auto/手动)、重启修复、spawn 终态等）；
	// WakeQueue 入队/出队、BgJobs 登记/终态、PendingSteer 入队/出队也各算一次（走 thread.inflight_changed）；
	// assistant 正文落盘即 bump Rev 并发 thread.assistant_appended（持久事件），
	// 前端据此立即并进历史显示 pending 工具卡，不必等 tool_finished 或强刷快照。
	// 事件的 Rev/BaseRev 与前端快照守卫都读它；草稿不改 Rev。
	Rev uint64
	// MessageCount 是消息总条数快照：Messages 未载入时唯一可信口径，载入后等于 len(Messages)。
	MessageCount int
}

// AskOption 是 ask_user 的一个选项：Label 是点选回传模型的答案，Description 是可选说明。
type AskOption struct {
	Label       string
	Description string
}

// PendingAsk 是一次挂起的 ask_user 提问：ToolCallID 对应消息流里那条 toolcall 块
// （卡片据此定位原位渲染），ID 是回答接口的幂等/防串话标识（旧问题答案不得落到新问题上）。
type PendingAsk struct {
	ID            string
	ToolCallID    string
	Question      string
	Options       []AskOption
	AllowFreeText bool
	CreatedAt     time.Time
}

// NeedsUser 判顶层 Thread 是否在等用户决策（有挂起问题）：侧栏徽标/收件箱分级读它，
// 与 paused（等恢复）区分——paused 是用户自己停的，needsUser 是模型在等答案。
func (t *Thread) NeedsUser() bool { return t.PendingAsk != nil }

// BackgroundJob 是一条后台 exec 的落盘登记（meta.json 内，见 threadHeader）。
// Status 取值 running|completed|failed|timeout|killed|lost；HasExit=false 时 ExitCode 无意义。
type BackgroundJob struct {
	ID         string
	ToolCallID string
	Cmd        string
	Cwd        string
	OutputPath string
	PidPath    string
	ExitPath   string
	StartedAt  time.Time
	PID        int
	PGID       int
	TimeoutSec int
	Status     string
	ExitCode   int
	HasExit    bool
	ErrText    string
}

// SubThread 是由 Thread 派发的 SubThread。
// 只拿 Title + Workspace 路径约束包，不拿父全历史。
// 其模型只有两个来源：设置 SubThreads 页工种值；为空则用父 Thread 的显式绑定兜底；
// 两源都解析不出即未配置（该 turn 失败），不回落全局运行时快照。
// ProviderID/Model 只是侧栏展示快照（随工种默认/父绑定变化刷新），运行解析不看它。
type SubThread struct {
	ID             string
	ParentThreadID string
	BranchID       string
	Kind           ThreadKind
	Title          string
	Status         Status
	// PreArchiveStatus 口径同 Thread.PreArchiveStatus：取消归档按它还原归档前状态。
	PreArchiveStatus Status
	// ArchiveID 口径同 Thread.ArchiveID（单独归档的子有独立归属，不被父级取消归档连带解封）。
	ArchiveID string
	// PauseRequested 口径同 Thread.PauseRequested（SubThread 也可被 PauseThread 手动暂停）。
	PauseRequested    Status
	Messages          []Message
	Summary           string
	Diff              []byte
	Verdict           string // reviewer 专用：approve / request_changes
	Workspaces        []Workspace
	ProviderID        string         // 展示快照（spawn 时取工种默认/父 Thread 显式）
	Model             string         // 展示快照（口径同 ProviderID）
	ThinkingEffort    string         // spawn 时快照的思考强度（工种默认或父 Thread；空=历史未设，同上解析）
	Usage             Usage          // 累计用量（口径同 Thread.Usage）
	LastInputTokens   int            // 上轮 provider 返回的输入总数（口径同 Thread.LastInputTokens）
	Draft             string         // 未发送输入草稿（口径同 Thread.Draft）
	PendingSteer      []Message      // 跑中转向待注入队列（住 thread_big，未载入时 nil；口径同 Thread.PendingSteer）
	PendingSteerCount int            // PendingSteer 的计数镜像（口径同 Thread 的计数）
	Recaps            map[int]string // 本轮小结（键=该 turn 最后一条 assistant 消息下标；仅展示用，不进上下文）
	TurnStartedAt     time.Time      // 当前（或最近一轮）turn 开始时刻（口径同 Thread.TurnStartedAt）
	Rev               uint64         // per-thread 状态版本（口径同 Thread.Rev）
	// MessageCount 是消息总条数快照：Messages 未载入时唯一可信口径，载入后等于 len(Messages)。
	MessageCount int
}

// MaxRunningSubThreads 同一 Thread 下同时 running SubThread 上限，第 5 个拒绝。
const MaxRunningSubThreads = 4

// MaxRunningBgJobs 同一 Thread 同时 running 的后台 exec 上限，第 5 个拒绝。
const MaxRunningBgJobs = 4

// BgJobStatusRunning 是 BackgroundJob.Status 的「在途」字面量真源：计数镜像在 domain 内派生，
// 而 events 依赖 domain（反向不可），故真源下移到 domain、events 同值引用。
const BgJobStatusRunning = "running"

// CountRunningBgJobs 数在途后台命令条数（engine 限流/inflight 事件、transport 快照与计数镜像同口径）。
func CountRunningBgJobs(jobs []BackgroundJob) int {
	n := 0
	for _, j := range jobs {
		if j.Status == BgJobStatusRunning {
			n++
		}
	}
	return n
}

// SyncQueueCounts 由内存明细数组重算 Thread 的三个计数，返回计数是否变化。
// 只许在数组已载入（bigLoaded 或新建会话）时调用：未载入时数组是 nil，拿它算会把计数误归零。
func (t *Thread) SyncQueueCounts() (changed bool) {
	wakeQueue, runningBg, pendingSteer := len(t.WakeQueue), CountRunningBgJobs(t.BgJobs), len(t.PendingSteer)
	if t.WakeQueueCount != wakeQueue || t.RunningBgJobs != runningBg || t.PendingSteerCount != pendingSteer {
		changed = true
	}
	t.WakeQueueCount, t.RunningBgJobs, t.PendingSteerCount = wakeQueue, runningBg, pendingSteer
	return changed
}

// SyncQueueCounts 口径同 Thread.SyncQueueCounts（SubThread 只有 PendingSteer 一种队列）。
func (s *SubThread) SyncQueueCounts() (changed bool) {
	n := len(s.PendingSteer)
	if s.PendingSteerCount != n {
		changed = true
		s.PendingSteerCount = n
	}
	return changed
}

// DefaultThreadTitle 新建 Thread 不填标题时的默认名：首轮完成前占位，
// 首轮成功后由 Engine 按首条 user 消息自动改写。
const DefaultThreadTitle = "NewThread"

type Status string

const (
	StatusPending     Status = "pending"
	StatusRunning     Status = "running"
	StatusSucceeded   Status = "succeeded"
	StatusFailed      Status = "failed"
	StatusCancelled   Status = "cancelled"
	StatusPaused      Status = "paused"      // 用户手动暂停：在边界停下，须用户恢复
	StatusSuspended   Status = "suspended"   // 系统性暂停（更新/重启/优雅退出）：在边界停下，新进程自动续跑
	StatusInterrupted Status = "interrupted" // 进程崩溃/强杀兜底：断点不在边界，恢复时按尾部形状修复后续跑（见 engine.ResumeInterrupted）
	StatusArchived    Status = "archived"
)

// RestorableAfterArchive 判归档前状态可否在取消归档时原样还原：
// 终态与 pending 可以；running（归档时正在跑，cancelDFS 已中断 loop）不行——没有任何 loop 在跑，
// 还原成 running 就是幽灵 running；paused/suspended 也不行——无 loop 可 resume，
// 还原后会显示「已暂停」却点恢复无源。不可还原的一律回落 pending（domain.StatusPending）。
func RestorableAfterArchive(s Status) bool {
	switch s {
	case StatusPending, StatusSucceeded, StatusFailed, StatusCancelled, StatusInterrupted:
		return true
	default:
		return false
	}
}

// ThreadKind 是 Thread/SubThread 的工种划分。
type ThreadKind string

const (
	KindWorker   ThreadKind = "worker"   // 实现，全工具（仅 Thread 可派发 SubThread）
	KindExplorer ThreadKind = "explorer" // 搜集，ReadOnly，禁止派发 SubThread
	KindReviewer ThreadKind = "reviewer" // 审 Diff，出 verdict，不自动合回
)

// KindSuper 是 Super Tree 的特殊工种：单例顶层 Thread（BranchID 空、无 Workspace），
// 只调度不执行（工具面见 capability.go 的 capSuperThread allowlist）。
// 故意不进 AllThreadKinds/ValidThreadKind 白名单：spawn 的 kind enum、工种默认配置
// 与设置页都由白名单派生，super 混进去会泄漏成「可派发/可配置的普通工种」；
// 它只能由 engine.EnsureSuperThread 幂等创建，落盘值 "super" 读盘原样保留。
const KindSuper ThreadKind = "super"

// SuperThreadTitle 是 Super Tree 单例的固定标题。
const SuperThreadTitle = "Super Tree"

// IsSuperKind 判工种是否为 Super Tree。
func IsSuperKind(k ThreadKind) bool { return k == KindSuper }

// IsSuper 判本 Thread 是否为 Super Tree 单例。
func (t *Thread) IsSuper() bool { return t != nil && t.Kind == KindSuper }

// LegacyKindScout 是只读工种改名前的历史落盘值（scout→explorer），
// 只在读盘时迁移，不属合法工种白名单（前端/接口仍拒收 scout）。
const LegacyKindScout ThreadKind = "scout"

// NormalizeThreadKind 把旧盘遗留工种名归一到当前白名单：scout→explorer，其余原样返回。
// 读盘归一后内存与后续 Sync 都是 explorer，防旧值被原样写回覆盖数据修正。
func NormalizeThreadKind(k ThreadKind) ThreadKind {
	if k == LegacyKindScout {
		return KindExplorer
	}
	return k
}

// Workspace 是范围不是拷贝。全 Thread 共享同一份磁盘 checkout。
type Workspace struct {
	Path     string
	Repo     string   // git remote 指纹，搬家后 Locate 用
	Scope    []string // 允许的路径前缀，空=全仓；仅展示/协议透传，运行时不做路径强制（见 internal/tools/exec.go resolveFor）
	ReadOnly bool     // 仅展示/协议透传，运行时不做路径强制（见 internal/tools/exec.go resolveFor）
}

// CloneWorkspaces 深拷 Workspace 切片：nil 保 nil，Scope 深拷。
func CloneWorkspaces(ws []Workspace) []Workspace {
	if ws == nil {
		return nil
	}
	out := make([]Workspace, len(ws))
	for i, w := range ws {
		out[i] = w
		out[i].Scope = append([]string(nil), w.Scope...)
	}
	return out
}

// firstWorkspacePath 取首个非空 Path 的 Workspace 路径（Thread/SubThread DefaultCWD 共用）。
func firstWorkspacePath(ws []Workspace) (string, bool) {
	for _, w := range ws {
		if w.Path != "" {
			return w.Path, true
		}
	}
	return "", false
}

// Block/Message 是内部统一表示，三协议只做转换.
// 思考三类与 providers.Block 同口径：reasoning=原文，reasoning_summary=摘要（Text），
// reasoning_encrypted=加密原文（Text 恒空）；Signature/Encrypted/Redacted 为后端透传
// 续链字段（anthropic 签名 / responses encrypted_content / anthropic redacted data），
// 落盘保留但永不下发前端（transport.toBranch 剥离）。
// compact=压缩落盘块（Role 恒为 user，单块独占一条消息，流里可有多个）：
//   - 默认 local 系（自动阈值/溢出/手动 /compact）：Text 为本地归档说明，规范文本源与
//     本地渲染 PNG 帧持久化在 ArchivePath 指向的版本化归档文件里（Version 为归档格式版本）；
//     Frames/OmittedChars 记帧数与显式省略字符数，模型请求构造时按视觉能力展开成文本视图或图像+文本；
//   - summary 系（旧 auto/soft）：Text 为 LLM 压缩摘要正文，模型侧以前缀 [History summary] 透传；
//   - snapshot 系（旧 snapshot）：Text 为空，模型侧由快照说明文代替，原文只在 SnapshotPath 文件里。
//
// 块是流里的普通一员：压缩发生时追加到当时流尾，之后的新消息接在它后面（留在发生的位置，不插进历史）。
// 模型窗口由 KeptFrom 起算（保留尾部 + 块 + 其后消息），窗口内的压缩块在拼请求时提到最前
// （摘要先于它所总结的历史），展示流顺序不受影响。
// Compact 为 nil 即非压缩块；非压缩块的配套字段恒空。
type CompactInfo struct {
	Mode         string // local|auto|soft|snapshot（local 为默认无 LLM 本地归档；其余为旧数据兼容）
	Before       int    // 压缩前模型窗口消息条数
	After        int    // 压缩后模型窗口消息条数
	At           string // 压缩时间 RFC3339
	SnapshotPath string // 旧 snapshot 模式的归档路径，其余为空
	ArchivePath  string // local/新 soft 的版本化归档文件名（相对 snapshots 目录）
	Version      int    // 归档格式版本（domain.CompactArchiveVersion），0=旧数据无归档
	Frames       int    // 归档中本地渲染的图像帧数
	OmittedChars int    // 归档中显式省略（丢弃）的字符数
	// KeptFrom 是本次压缩保留尾部首条的全局下标（模型窗口起点）。流 append-only、下标恒稳；
	// 只有持久化成功的压缩块才有值（见 engine.applyCompactLocked），无效值不参与切窗口。
	KeptFrom int
}

type Block struct {
	Kind      string // text|reasoning|reasoning_summary|reasoning_encrypted|toolcall|toolresult|dispatch|done|image|compact（dispatch=父 Thread 派发给 SubThread 的首条指令，按 user 文本透传；done=SubThread 终态回父的一行完成提示，Name=SubThread ID供跳转，Text=完整结果供 provider 消费，展示层默认只显首行、展开卡显回报正文；image=图片附件引用，Name=attID，Args=mime，Text=alt，jsonl 只存引用不存 base64；compact=压缩落盘块，见 CompactInfo）
	Text      string // image 时为 alt 文本；compact-snapshot 时为空
	ToolID    string
	Name      string
	Args      string
	IsErr     bool
	Signature string       // anthropic thinking signature（仅后端透传）
	Encrypted string       // responses encrypted_content（仅后端透传）
	Redacted  string       // anthropic redacted_thinking data（仅后端透传）
	Compact   *CompactInfo // Kind==compact 时有效，否则 nil
	Quote     *QuoteInfo   // Kind==text 且为用户「引用前文 + 评论」块时有效，否则 nil
}

// QuoteAnchor 是引用块的高亮定位锚（纯展示元数据，不进模型上下文）：
// Seg=源段 segKey（前端 DOM #seg-<key>）；Block=源块 key（容器 data-block，空=段内任意块）；
// Lead/Tail=选区首/尾原文片段（已去空白；选区去空白后 ≤240 字时 Tail 为空，高亮终点=Lead 尾）；
// Prefix/Suffix=选区前后上下文（已去空白，≤32 字），同块内多次命中时用来消歧。
// 定位在渲染期按「去空白归一化后的文本搜索」现场算 Range，不存 DOM 偏移：
// markdown/KaTeX 渲染器换版会让偏移整体漂移，文本内容不会。
// 磁盘形态无 json tag（与 Block 其余字段同口径 PascalCase）；线上小写键由 events.QuoteInput
// 与 transport 的 quoteDTO 各写一份，领域层不背 wire 契约。
type QuoteAnchor struct {
	Seg    string
	Block  string
	Lead   string
	Tail   string
	Prefix string
	Suffix string
}

// QuoteInfo 是用户「引用前文 + 评论」块的结构化元数据：Kind 恒为 text，
// Block.Text 是模型侧文本（引文逐行 `> ` 前缀 + 空行 + 评论，见 QuotePromptText），
// Quote 存引文摘录/评论/定位锚，供历史侧渲染引用卡片与高亮被引用的前文。
// 前端 PromptBlock{kind:"quote"} 经 buildOrderedBlocksLocked 转成这个形态落盘；Quote 为 nil 即普通文本块。
type QuoteInfo struct {
	Text      string      // 引文摘录（展示+模型；截断上限由前端 quoteExcerpt 卡）
	Comment   string      // 用户评论（非空，校验在 buildOrderedBlocksLocked）
	Anchor    QuoteAnchor // 高亮定位锚（纯展示元数据）
	CommentID string      // 来源评论 ID，空=旧引用块无关联
}

// QuotePromptText 把引用块转成模型侧文本：引文逐行 `> ` 前缀（空行留 `>`，合法 GFM blockquote），
// 空行后接评论。截断在前端已完成，这里只做前缀化，避免两处各写一份上限口径。
func QuotePromptText(q QuoteInfo) string {
	var sb strings.Builder
	for _, line := range strings.Split(strings.ReplaceAll(q.Text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			sb.WriteString(">\n")
			continue
		}
		sb.WriteString("> ")
		sb.WriteString(line)
		sb.WriteString("\n")
	}
	sb.WriteString("\n")
	sb.WriteString(q.Comment)
	return sb.String()
}

type Message struct {
	Role   string // user|assistant|tool
	Blocks []Block
	// At 为落盘到达时间（RFC3339 UTC），由 engine 在追加时盖章；空=未盖章（前端不显示时间）。
	At string
}

// AllThreadKinds 列出全部合法工种（顺序即 UI/schema 顺序）。
func AllThreadKinds() []ThreadKind {
	return []ThreadKind{KindWorker, KindExplorer, KindReviewer}
}

// ValidThreadKind 判工种是否为 worker|explorer|reviewer（白名单真源，providers/tools/engine 均由此派生）。
func ValidThreadKind(k ThreadKind) bool {
	return k == KindWorker || k == KindExplorer || k == KindReviewer
}

// ValidateSubThread checks the SubThread: ParentThreadID + Kind must be non-empty with a valid Kind.
func (s *SubThread) ValidateSubThread() error {
	if s.ParentThreadID == "" {
		return fmt.Errorf("SubThread ParentThreadID must not be empty")
	}
	if s.Kind == "" {
		return fmt.Errorf("SubThread Kind must not be empty")
	}
	if !ValidThreadKind(s.Kind) {
		return fmt.Errorf("Invalid SubThread Kind: %q", string(s.Kind))
	}
	return nil
}

// CanSpawnSubThread: only worker can spawn children; explorer/reviewer are denied.
// Archived Threads cannot spawn (must unarchive first).
// Super Tree 显式拒绝：它派活走 tree_create_thread 建顶层 Thread，不开 SubThread（三层锁死）。
func (t *Thread) CanSpawnSubThread() error {
	if t.IsSuper() {
		return fmt.Errorf("Super Tree cannot spawn SubThreads; use tree_create_thread to dispatch a top-level Thread")
	}
	if t.Status == StatusArchived {
		return fmt.Errorf("Archived threads cannot spawn children, unarchive first")
	}
	if t.Kind == KindExplorer || t.Kind == KindReviewer {
		return fmt.Errorf("%s cannot spawn children", t.Kind)
	}
	return nil
}

// DefaultCWD returns the first Workspace when a tool omits its path. Read-only display only,
// never blocks writes; OS permissions are authoritative.
// 临时工作区是程序分配的（TempWorkspaceDir），OS 清临时目录后在此幂等补建，保证目录恒存在。
func (t *Thread) DefaultCWD() (string, error) {
	if p, ok := firstWorkspacePath(t.Workspaces); ok {
		if err := EnsureWorkspacePath(p); err != nil {
			return "", err
		}
		return p, nil
	}
	return "", fmt.Errorf("No Workspace, cross-repo calls must pass an explicit path")
}

// DefaultCWD returns the first Workspace when a tool omits its path. Read-only display only,
// never blocks writes; OS permissions are authoritative.
// 临时工作区口径同 Thread.DefaultCWD。
func (s *SubThread) DefaultCWD() (string, error) {
	if p, ok := firstWorkspacePath(s.Workspaces); ok {
		if err := EnsureWorkspacePath(p); err != nil {
			return "", err
		}
		return p, nil
	}
	return "", fmt.Errorf("No Workspace, cross-repo calls must pass an explicit path")
}

// CheckRunningSubThreadLimit caps running SubThreads per Thread at 4; the 5th is rejected.
// No real queue: callers retry later on rejection (UI hints, never blocks a queue).
func CheckRunningSubThreadLimit(running int) error {
	if running >= MaxRunningSubThreads {
		return fmt.Errorf("Same-Thread running limit reached (%d), retry later", MaxRunningSubThreads)
	}
	return nil
}

// CheckRunningBgJobLimit caps running background exec jobs per Thread at 4; the 5th is rejected.
func CheckRunningBgJobLimit(running int) error {
	if running >= MaxRunningBgJobs {
		return fmt.Errorf("Same-Thread running background exec limit reached (%d), retry later", MaxRunningBgJobs)
	}
	return nil
}
