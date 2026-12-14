package transport

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/prompt"
)

// EventType 是事件名：统一 thread.* 一套（Thread 与 SubThread 共用，
// SubThread 事件多带 ParentThreadID 区分）。
type EventType string

const (
	EventThreadCreated      EventType = "thread.created"
	EventTurnStarted        EventType = "thread.turn_started"
	EventToolStarted        EventType = "thread.tool_started"
	EventToolFinished       EventType = "thread.tool_finished"
	EventApprovalRequired   EventType = "thread.approval_required" // 保留枚举；去权限门后 loop 永不发送
	EventTaskUpdated        EventType = "thread.task_updated"
	EventThreadCompleted    EventType = "thread.completed"
	EventThreadFailed       EventType = "thread.failed"
	EventThreadInterrupted  EventType = "thread.interrupted"
	EventThreadTitleUpdated EventType = "thread.title_updated" // 标题并行生成完成（runLoop起手LLM精修，不再堵completed，前端refreshOne即可）
	EventThreadDeleted      EventType = "thread.deleted"
	EventThreadArchived     EventType = "thread.archived"  // Payload bool：true=归档，false=取消归档
	EventThreadCompacted    EventType = "thread.compacted" // compact 完成（auto/手动），Payload 为压缩后消息条数
	EventBranchDeleted      EventType = "branch.deleted"   // ThreadID 为空、BranchID 为被删 Branch（各被删 Thread 的 thread.deleted 先行）
)

// Event 是 Engine 发出的统一事件。
// ThreadID 是 Thread ID（Thread/SubThread 共用 th_ 序列）；ParentThreadID 仅 SubThread
// 事件非空（指向父 Thread）；BranchID 是 Branch ID（建 Branch/删 Branch时 ThreadID 为空）。
type Event struct {
	Type           EventType
	ThreadID       string
	ParentThreadID string
	BranchID       string
	TaskID         string
	CallID         string
	Payload        any
	At             time.Time
}

// ToolFinishedPayload 是 thread.tool_finished 的增量交接：本轮新落盘消息 + 落盘后总条数。
// 前端本地长度 + len(Messages) == Total 时直接 append，不再 GET 全量；
// 不等则回退全量（跑中 steer/丢事件等 divergent 场景），completed 仍全量兜底。
type ToolFinishedPayload struct {
	Messages []domain.Message `json:"messages"`
	Total    int              `json:"total"`
}

// BlockInput 是 POST /prompt 的有序块（Notion 式，按文档顺序落盘）：
// text 块带 Text，image 块带 ImageID（附件 ID，经 OpenAttachment 反查 mime）。
type BlockInput struct {
	Kind    string `json:"kind"`
	Text    string `json:"text,omitempty"`
	ImageID string `json:"imageId,omitempty"`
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

// EventBus 是内存扇出，供 SSE 给所有 UI 订阅。
type EventBus struct {
	mu   sync.RWMutex
	subs map[chan Event]struct{}
}

// NewEventBus 新建总线。
func NewEventBus() *EventBus {
	return &EventBus{subs: map[chan Event]struct{}{}}
}

// Publish 广播，终端事件（completed/failed/interrupted）永不丢：
// 先 RLock 拷贝订阅表即释放，发送全在锁外；终端事件锁外重试最多 5s，
// 仍满则丢弃并计数日志；TaskUpdated 等增量允许直接丢弃，
// 丢失的增量由 ThreadCompleted 全量兜底。
func (b *EventBus) Publish(e Event) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	terminal := e.Type == EventThreadCompleted ||
		e.Type == EventThreadFailed ||
		e.Type == EventThreadInterrupted
	b.mu.RLock()
	subs := make([]chan Event, 0, len(b.subs))
	for ch := range b.subs {
		subs = append(subs, ch)
	}
	b.mu.RUnlock()
	dropped := 0
	for _, ch := range subs {
		select {
		case ch <- e:
		default:
			if !terminal {
				continue
			}
			timer := time.NewTimer(5 * time.Second)
			select {
			case ch <- e:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			case <-timer.C:
				dropped++
			}
		}
	}
	if dropped > 0 {
		slog.Warn("事件总线丢弃终端事件", "type", string(e.Type), "thread", e.ThreadID, "task", e.TaskID, "dropped", dropped)
	}
}

// Subscribe 订阅，返回 buffered 通道；用 Unsubscribe 退订。
func (b *EventBus) Subscribe() <-chan Event {
	ch := make(chan Event, 1024)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch
}

// Unsubscribe 退订：只摘除不 close。
// Publish 已在锁外并发发送，close 会导致 send on closed panic；
// 摘除后订阅方停止接收即可，通道由 GC 回收。
func (b *EventBus) Unsubscribe(ch <-chan Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for c := range b.subs {
		if (<-chan Event)(c) == ch {
			delete(b.subs, c)
		}
	}
}
