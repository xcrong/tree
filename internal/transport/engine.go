package transport

import (
	"context"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/prompt"
)

// 事件类型与总线真源在 internal/events（engine 发布、transport 订阅，两边只依赖 events，
// engine 不反向 import transport）。这里仅保留 transport 内实际使用的别名，其余对外一律用 events.Event*。
type (
	Event         = events.Event
	Cursor        = events.Cursor
	AppendPayload = events.AppendPayload
	BlockInput    = events.BlockInput
	EventBus      = events.EventBus
)

const (
	EventThreadCreated   = events.EventThreadCreated
	EventTurnStarted     = events.EventTurnStarted
	EventToolStarted     = events.EventToolStarted
	EventTaskUpdated     = events.EventTaskUpdated
	EventThreadCompleted = events.EventThreadCompleted
	EventThreadDeleted   = events.EventThreadDeleted
	EventThreadArchived  = events.EventThreadArchived
	EventThreadSeen      = events.EventThreadSeen
	EventBranchDeleted   = events.EventBranchDeleted
	EventBranchArchived  = events.EventBranchArchived
	EventUpdateProgress  = events.EventUpdateProgress
)

// NewEventBus 新建总线（真源 events.NewEventBus）。
func NewEventBus() *EventBus {
	return events.NewEventBus()
}

// ThreadStore 是 HTTP 层需要的后端能力接口：按生产代码实际调用收窄
// （engine.Engine 直接满足本接口；旧 transport.Engine 全集接口已删）。
type ThreadStore interface {
	CreateBranch(ctx context.Context, title string, ws []domain.Workspace) (domain.Branch, error)
	DeleteBranch(branchID string) error
	// ArchiveBranch 归档/取消归档 Branch：归档级联归档整棵子树（允许运行中），取消归档只恢复 Branch 自身。
	ArchiveBranch(branchID string, archived bool) error
	GetBranch(id string) (domain.Branch, bool)
	ListBranches() []domain.Branch
	AttachThread(branchID, threadID string) error
	CreateThreadWithProviderEffort(ctx context.Context, title string, ws []domain.Workspace, providerID, model, thinkingEffort string) domain.Thread
	// ForkThread 从源主 Thread 指定 user 消息分叉出新主 Thread（继承该条之前的前缀与绑定，
	// 该条内容进输入草稿，不改源消息）。
	ForkThread(ctx context.Context, threadID string, messageIndex int) (domain.Thread, error)
	GetThread(id string) (domain.Thread, bool)
	GetSubThread(id string) (domain.SubThread, bool)
	// ReadThread/ReadSubThread 是读侧严格口径：存在但懒载入失败回带 ErrStorage 哨兵的读错，
	// 不存在回 ErrNotFound 口径（供取全量快照与回读，绝不返回零值/残缺快照）。
	ReadThread(id string) (domain.Thread, error)
	ReadSubThread(id string) (domain.SubThread, error)
	// ThreadExists/GetThreadMeta/GetSubThreadMeta 只读元数据不载入消息（供存在性校验与 workdir 解析）。
	ThreadExists(id string) bool
	GetThreadMeta(id string) (domain.Thread, bool)
	GetSubThreadMeta(id string) (domain.SubThread, bool)
	// ContextUsage 取上下文用量（used/limit/threshold/messages）；不存在回中文错（404 口径）。
	ContextUsage(threadID string) (domain.ContextUsage, error)
	PromptBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error)
	// SteerBlocks 空挡插入转向：跑中只落盘由当前 loop 消费，空闲时起新 loop。
	SteerBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error)
	// QueueBlocks 排队：跑中把提示词入 WakeQueue 等当前 turn 终态后起新 turn（回空 taskID），空闲直接起新 turn。
	QueueBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error)
	StoreDir() string
	Interrupt(threadID string) error
	// PauseThread/ResumeThread 协作式暂停：边界落 paused/suspended，用户恢复或重启自动续跑。
	PauseThread(threadID string) error
	ResumeThread(threadID string) error
	// AnswerAsk 受理 ask_user 回答：optionIndex>=0 点选，<0 时 freeText 自由输入。
	AnswerAsk(threadID, askID string, optionIndex int, freeText string) error
	DeleteThread(threadID string) error
	DeleteSubThread(subID string) error
	ArchiveThread(threadID string, archived bool) error
	ArchiveSubThread(subID string, archived bool) error
	// MarkThreadSeen 清顶层 Thread 未读并落盘发 thread.seen；MarkAllThreadsSeen 清全部未读，回清掉条数。
	MarkThreadSeen(threadID string) (bool, error)
	MarkAllThreadsSeen() (int, error)
	ListInbox() []domain.Thread
	// 边注评论（独立于消息流/meta.json，不 bump Rev）：列表/建/改/删，不存在或评论不存在带 ErrNotFound。
	ListComments(threadID string) ([]domain.Comment, error)
	CreateComment(threadID string, in domain.CommentInput) (domain.Comment, error)
	UpdateComment(threadID, commentID string, patch domain.CommentPatch) (domain.Comment, error)
	DeleteComment(threadID, commentID string) error
	// /btw 侧问（sidecar 落盘，独立于消息流/meta.json，不 bump Rev）：列表/起问/取消。
	ListBtw(threadID string) ([]domain.BtwRecord, error)
	AskBtw(threadID, recordID, question string) (domain.BtwRecord, error)
	CancelBtw(threadID, recordID string) (bool, error)
	SetThreadProviderWithEffort(threadID, providerID, model string, effort *string) error
	SetDraft(threadID, draft string) error
	ListThreads(includeArchived bool) []domain.Thread
	ListSubThreads(includeArchived bool) []domain.SubThread
	ListCommands(threadID string) ([]prompt.Command, error)
	CompactManual(threadID, mode string) (string, int, int, error)
	// ToolUsageReport 查询工具使用统计（先 flush 缓冲再查库）。
	ToolUsageReport(days int) (domain.ToolUseReport, error)
	// ToolUseRows 查询工具统计原始行（先 flush 缓冲再查库，分页上限在 domain clamp）。
	ToolUseRows(q domain.ToolUseRowsQuery) (domain.ToolUseRowsPage, error)
	// TurnUseRows 查询 turn 记录行（分页上限在 domain clamp）。
	TurnUseRows(q domain.TurnUseRowsQuery) (domain.TurnUseRowsPage, error)
	// TodayTurnSummary 汇总今日 turn 记录（侧栏 dash 今日完成/失败/用量）。
	TodayTurnSummary() (domain.TurnDaySummary, error)
}
