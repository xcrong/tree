package transport

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/xcrong/tree/internal/session"
)

// EventType 是事件名。
type EventType string

const (
	EventBranchCreated     EventType = "branch.created"
	EventTurnStarted       EventType = "turn.started"
	EventToolStarted       EventType = "tool.started"
	EventToolFinished      EventType = "tool.finished"
	EventApprovalRequired  EventType = "approval_required" // 保留枚举；去权限门后 loop 不再发送
	EventTaskUpdated       EventType = "task.updated"
	EventBranchCompleted   EventType = "branch.completed"
	EventBranchFailed      EventType = "branch.failed"
	EventBranchInterrupted EventType = "branch.interrupted"
	EventBranchDeleted     EventType = "branch.deleted"
	EventBranchArchived    EventType = "branch.archived" // Payload bool：true=归档，false=取消归档
)

// Event 是 Engine 发出的统一事件。
type Event struct {
	Type     EventType
	BranchID string
	ParentID string
	TaskID   string
	CallID   string
	Payload  any
	At       time.Time
}

// Engine 是后端接口（engine.Engine 实现，供 transport 挂载 REST+SSE）。
// Approve 为形式 no-op（无审批门控，任意 callID 返回 nil）。
// Delete/Archive 是侧栏最小集：Delete 级联删整棵子树（每分支 map+落盘文件删，
// 只对子树根做父 Children 摘除，每被删分支各发一条 branch.deleted 先子后父；
// Depth0 根筐不可删，子树内任一分支正在跑则整单拒绝）；
// Archive 第二参 true=归档（状态标 archived，文件留盘，默认隐藏），
// false=取消归档（状态回 pending）。归档禁 Prompt/禁 spawn（灰掉）。
type Engine interface {
	CreateBranch(ctx context.Context, goal string, ws []session.Workspace) session.Branch
	CreateBranchWithProvider(ctx context.Context, goal string, ws []session.Workspace, providerID, model string) session.Branch
	Spawn(ctx context.Context, parentID, name, task string, kind session.SessionKind) (session.Branch, string, error)
	SpawnWithProvider(ctx context.Context, parentID, name, task string, kind session.SessionKind, providerID, model string) (session.Branch, string, error)
	GetBranch(id string) (session.Branch, bool)
	Prompt(ctx context.Context, branchID, text string) (string, error)
	Approve(ctx context.Context, callID string, ok bool) error
	Interrupt(branchID string) error
	DeleteBranch(branchID string) error
	ArchiveBranch(branchID string, archived bool) error
	// SetWorkspaces 整体替换分支工作区（空分支事后绑定的补救口）。
	SetWorkspaces(branchID string, ws []session.Workspace) error
	Subscribe() <-chan Event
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
// 丢失的增量由 BranchCompleted 全量兜底。
func (b *EventBus) Publish(e Event) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	terminal := e.Type == EventBranchCompleted ||
		e.Type == EventBranchFailed ||
		e.Type == EventBranchInterrupted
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
		slog.Warn("事件总线丢弃终端事件", "type", string(e.Type), "branch", e.BranchID, "task", e.TaskID, "dropped", dropped)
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
