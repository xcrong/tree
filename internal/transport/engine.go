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

// Engine 是后端接口（engine.Engine 实现，供 transport 挂载 REST+SSE）。
// 无审批门控，Approve 为 engine 侧形式 no-op（transport 无路由调用）。
// DeleteBranch 级联删 Branch 与其下整棵子树（每个 Thread map+落盘目录删、Branch 文件删，
// 每被删 Thread 各发一条 thread.deleted 先子后父，最后一条 branch.deleted）；
// 子树任一 Thread running 则整单拒绝。DeleteThread 级联删 Thread 与其 SubThread（每个 Thread map+落盘目录删，Branch ThreadIDs 摘除，
// 每被删 Thread 各发一条 thread.deleted 先子后父）；DeleteSubThread 删单个 SubThread
// （父 Thread Children 摘除，单条 deleted 带父 Thread）；归档禁 Prompt/禁止派发 SubThread。
// BlockInput 是 POST /prompt 的有序块（Notion 式，按文档顺序落盘）：
// text 块带 Text，image 块带 ImageID（附件 ID，经 OpenAttachment 反查 mime）。
type BlockInput struct {
	Kind    string `json:"kind"`
	Text    string `json:"text,omitempty"`
	ImageID string `json:"imageId,omitempty"`
}

type Engine interface {
	CreateBranch(ctx context.Context, title string, ws []domain.Workspace) (domain.Branch, error)
	DeleteBranch(branchID string) error
	GetBranch(id string) (domain.Branch, bool)
	ListBranches() []domain.Branch
	AttachThread(branchID, threadID string) error
	CreateThread(ctx context.Context, title string, ws []domain.Workspace) domain.Thread
	CreateThreadWithProvider(ctx context.Context, title string, ws []domain.Workspace, providerID, model string) domain.Thread
	CreateThreadWithProviderEffort(ctx context.Context, title string, ws []domain.Workspace, providerID, model, thinkingEffort string) domain.Thread
	SpawnSubThread(ctx context.Context, threadID, title, task string, kind domain.ThreadKind) (domain.SubThread, string, error)
	GetThread(id string) (domain.Thread, bool)
	GetSubThread(id string) (domain.SubThread, bool)
	// ContextUsage 取上下文用量（used/limit/threshold/messages），按服务端 usage 真值（上轮 InputTokens），
	// 供 GET /api/threads/{id}/context；不存在回中文错（404 口径）。
	ContextUsage(threadID string) (domain.ContextUsage, error)
	Prompt(ctx context.Context, threadID, text string) (string, error)
	// PromptBlocks 是唯一图文入口：按 inputs 顺序组 domain.Blocks 落盘
	// （text 块存 trim 后非空原文；image 块 {Kind:"image",Name:attID,Args:mime,Text:""}）。
	// 校验：至少一段非空 text 或一个合法 image 块，否则中文错（含空/附件，400 口径）；
	// 附件读不到/非法直接中文错（400 口径含附件/图片）；kind 非法同口径 400。
	PromptBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error)
	// SteerBlocks 空挡插入转向：跑中只追加 user 消息落盘返空 taskID，由当前 loop 在下一迭代
	// 边界自然消费（不 cancel）；空闲时行为同 Prompt（起新 loop 返新 taskID）。
	// 校验口径同 PromptBlocks（空/附件非法 400，归档 409，不存在 404，无工作区 400）。
	SteerBlocks(ctx context.Context, threadID string, inputs []BlockInput) (string, error)
	// StoreDir 暴露 engine 落盘根（附件经 domain.Save/OpenAttachment 直读写，
	// Server 不持 dir 依赖，只经此口取根）。
	StoreDir() string
	Interrupt(threadID string) error
	Revert(threadID string, keepMsgs int) error
	DeleteThread(threadID string) error
	DeleteSubThread(subID string) error
	ArchiveThread(threadID string, archived bool) error
	ArchiveSubThread(subID string, archived bool) error
	// SetThreadProvider 只改 Thread 显式（底栏用）；SubThread 拒绝，模型走设置 SubThreads。
	SetThreadProvider(threadID, providerID, model string) error
	// SetThreadProviderWithEffort 原子写 provider/model/思考强度（三字段同传）；effort nil=不动强度。
	// 校验失败/SubThread/不存在整体拒绝，不落盘部分字段。
	SetThreadProviderWithEffort(threadID, providerID, model string, effort *string) error
	// SetThreadThinkingEffort 只改 Thread 思考强度；SubThread 拒绝，强度走设置 SubThreads 工种默认。
	SetThreadThinkingEffort(threadID, effort string) error
	// SetDraft 写该 Thread 未发送输入草稿（TipTap Doc JSON 字符串，空=清除；Thread/SubThread 共用）。
	// 归档不拦；不存在/超限/非 JSON 对象回中文错。
	SetDraft(threadID, draft string) error
	ListThreads(includeArchived bool) []domain.Thread
	ListSubThreads(includeArchived bool) []domain.SubThread
	LoadThreads(includeArchived bool) error
	// ListCommands 列该 Thread 工作区的可用斜杠命令（供输入框 / 补全）。
	// 不存在回中文错（404 口径）。
	ListCommands(threadID string) ([]prompt.Command, error)
	// CompactManual 手动压缩：mode 空/snapshot 走无 LLM 快照硬切，soft 走 LLM 摘要压缩。
	// 成功回规范化 mode 与压缩前后消息条数；归档/不存在/消息过少/正在跑回中文错。
	CompactManual(threadID, mode string) (string, int, int, error)
	Subscribe() <-chan Event
}

// ThreadStore 是 HTTP 层需要的 Engine 能力子集：按生产代码实际调用收窄
// （transport.Engine 全集定义与 engine 实现不动，engine.Engine 直接满足本接口）。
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
