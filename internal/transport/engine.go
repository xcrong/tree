package transport

import (
	"context"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/prompt"
)

// 事件类型与总线真源在 internal/events（engine 发布、transport 订阅，两边只依赖 events，
// engine 不反向 import transport）。这里保留别名，transport 内外调用面不变。
type (
	EventType           = events.EventType
	Event               = events.Event
	Cursor              = events.Cursor
	ToolFinishedPayload = events.ToolFinishedPayload
	BlockInput          = events.BlockInput
	EventBus            = events.EventBus
)

const (
	EventThreadCreated      = events.EventThreadCreated
	EventTurnStarted        = events.EventTurnStarted
	EventToolStarted        = events.EventToolStarted
	EventToolFinished       = events.EventToolFinished
	EventApprovalRequired   = events.EventApprovalRequired
	EventTaskUpdated        = events.EventTaskUpdated
	EventThreadCompleted    = events.EventThreadCompleted
	EventThreadFailed       = events.EventThreadFailed
	EventThreadInterrupted  = events.EventThreadInterrupted
	EventThreadTitleUpdated = events.EventThreadTitleUpdated
	EventThreadDeleted      = events.EventThreadDeleted
	EventThreadArchived     = events.EventThreadArchived
	EventThreadCompacted    = events.EventThreadCompacted
	EventThreadInflight     = events.EventThreadInflight
	EventBranchDeleted      = events.EventBranchDeleted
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
	GetBranch(id string) (domain.Branch, bool)
	ListBranches() []domain.Branch
	AttachThread(branchID, threadID string) error
	CreateThreadWithProviderEffort(ctx context.Context, title string, ws []domain.Workspace, providerID, model, thinkingEffort string) domain.Thread
	// ForkThread 从源主 Thread 指定 user 消息分叉出新主 Thread（继承前缀与绑定，不改源消息）。
	ForkThread(ctx context.Context, threadID string, messageIndex int) (domain.Thread, error)
	GetThread(id string) (domain.Thread, bool)
	GetSubThread(id string) (domain.SubThread, bool)
	// ContextUsage 取上下文用量（used/limit/threshold/messages）；不存在回中文错（404 口径）。
	ContextUsage(threadID string) (domain.ContextUsage, error)
	PromptBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error)
	// SteerBlocks 空挡插入转向：跑中只落盘由当前 loop 消费，空闲时起新 loop。
	SteerBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error)
	StoreDir() string
	Interrupt(threadID string) error
	DeleteThread(threadID string) error
	DeleteSubThread(subID string) error
	ArchiveThread(threadID string, archived bool) error
	ArchiveSubThread(subID string, archived bool) error
	SetThreadProviderWithEffort(threadID, providerID, model string, effort *string) error
	SetDraft(threadID, draft string) error
	ListThreads(includeArchived bool) []domain.Thread
	ListSubThreads(includeArchived bool) []domain.SubThread
	ListCommands(threadID string) ([]prompt.Command, error)
	CompactManual(threadID, mode string) (string, int, int, error)
}
