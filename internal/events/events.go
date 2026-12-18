// Package events 是 engine 与 transport 共用的事件类型与内存总线（低层包，不依赖 transport）：
// engine 发布事件，transport 的 SSE 层订阅并序列化——两边只依赖本包，
// 避免 engine 核心层反向 import transport（AGENTS §2：前后端只经 transport/http 通信）。
package events

import (
	"sync"
	"time"

	"github.com/xcrong/tree/internal/domain"
)

// EventType 是事件名：统一 thread.* 一套（Thread 与 SubThread 共用，
// SubThread 事件多带 ParentThreadID 区分）。
type EventType string

const (
	EventThreadCreated      EventType = "thread.created"
	EventTurnStarted        EventType = "thread.turn_started"
	EventToolStarted        EventType = "thread.tool_started"
	EventToolFinished       EventType = "thread.tool_finished"
	EventApprovalRequired   EventType = "thread.approval_required" // 保留枚举（负向测试哨兵）；去权限门后 loop 永不发送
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
// text 块带 Text，image 块带 ImageID（附件 ID，经 OpenAttachment 反查 mime），
// quote 块带 Quote（引文摘录 + 评论 + 高亮定位锚，落盘成 Kind=text 且带 Quote 元数据的块）。
// 以 Kind 为准，其余字段忽略（text 带 quote / quote 带 text 都是各自的字段，混传不报错也不生效）。
type BlockInput struct {
	Kind    string      `json:"kind"`
	Text    string      `json:"text,omitempty"`
	ImageID string      `json:"imageId,omitempty"`
	Quote   *QuoteInput `json:"quote,omitempty"`
}

// QuoteInput 是 BlockInput.Kind=="quote" 的载荷（线上小写键；领域层 domain.QuoteInfo 不带 tag）。
type QuoteInput struct {
	Text    string            `json:"text,omitempty"`
	Comment string            `json:"comment,omitempty"`
	Anchor  *QuoteAnchorInput `json:"anchor,omitempty"`
}

// QuoteAnchorInput 是引用块的定位锚载荷（字段含义见 domain.QuoteAnchor）。
type QuoteAnchorInput struct {
	Seg    string `json:"seg,omitempty"`
	Block  string `json:"block,omitempty"`
	Lead   string `json:"lead,omitempty"`
	Tail   string `json:"tail,omitempty"`
	Prefix string `json:"prefix,omitempty"`
	Suffix string `json:"suffix,omitempty"`
}

// subscriberBuffer 是每个订阅者消费通道的容量（SSE handler 一次读一条写一条）。
const subscriberBuffer = 1024

// EventBus 是内存扇出，供 SSE 给所有 UI 订阅。
type EventBus struct {
	mu   sync.RWMutex
	subs map[chan Event]*subscriber
}

// subscriber 是一个订阅者的投递状态：消费通道 out + 终端事件积压槽位 + 补送 goroutine 状态。
//
// 为什么 Publish 不能对满缓冲订阅者同步等：发布方是 runLoop，completed/failed/interrupted
// 之后紧接 wakeParent，一个休眠标签页的 SSE 连接就能把整条父唤醒链拖慢 5s；等超了还丢事件，
// 前端失去 completed 的全量兜底而卡在 running。所以 Publish 对每个订阅者只做非阻塞投递：
//   - out 有空位：直接入队；
//   - out 满：非终端事件直接丢（由 completed 全量兜底）；终端事件进覆盖式槽位，
//     由补送 goroutine 在消费端腾出空间后送出，按 ThreadID 覆盖，只留每个 Thread 的最新终态。
//
// 取舍：溢出后补送的终端事件可能晚于之后直接入队的事件到达（跨 Thread 顺序不再严格），
// 但终端事件表达的是"该 Thread 的最终状态"，晚到只让前端多做一次 refresh，不会丢状态；
// 常态零 goroutine，只有真正出现满缓冲终端事件时才起补送 goroutine，Unsubscribe 会等它退出。
type subscriber struct {
	out chan Event

	mu      sync.Mutex
	pending []Event       // 终端事件积压槽位，按 ThreadID 覆盖（见 pushTerminalLocked）
	stopped bool          // Unsubscribe 已退订，禁止再向 out 发送
	running bool          // 补送 goroutine 在跑
	stop    chan struct{} // Unsubscribe 关闭，叫停补送
	done    chan struct{} // 补送 goroutine 退出时关闭（每次启动新建）
}

// NewEventBus 新建总线。
func NewEventBus() *EventBus {
	return &EventBus{subs: map[chan Event]*subscriber{}}
}

// Publish 广播，终端事件（completed/failed/interrupted）对活跃订阅者永不丢，且发布方不等慢订阅者：
// 先 RLock 拷贝订阅表即释放，投递全在锁外；out 满时非终端事件直接丢弃（丢失的增量由
// ThreadCompleted 全量兜底），终端事件进订阅者的覆盖式槽位由补送 goroutine 补送。
func (b *EventBus) Publish(e Event) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	terminal := e.Type == EventThreadCompleted ||
		e.Type == EventThreadFailed ||
		e.Type == EventThreadInterrupted
	b.mu.RLock()
	subs := make([]*subscriber, 0, len(b.subs))
	for _, s := range b.subs {
		subs = append(subs, s)
	}
	b.mu.RUnlock()
	for _, s := range subs {
		s.enqueue(e, terminal)
	}
}

// enqueue 非阻塞投递一条事件：调用方（Publish）只拿订阅者自己的短锁，绝不等消费端。
func (s *subscriber) enqueue(e Event, terminal bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	// 非阻塞 send 放在锁内做：Unsubscribe 在同一把锁上置 stopped，
	// 保证 Unsubscribe 返回后不会再有事件落进 out（通道不 close，故无 panic 风险）。
	select {
	case s.out <- e:
		return
	default:
	}
	if !terminal {
		return
	}
	s.pushTerminalLocked(e)
}

// pushTerminalLocked 把终端事件放进覆盖式槽位（调用方持 s.mu）：
// 同一 Thread 只留最新终态（后到的 completed/failed/interrupted 覆盖前一条），
// 不同 Thread 各占一槽互不挤掉；槽位非空时补送 goroutine 必然在跑（见 deliver 退出条件）。
func (s *subscriber) pushTerminalLocked(e Event) {
	for i := range s.pending {
		if s.pending[i].ThreadID == e.ThreadID {
			s.pending[i] = e
			return
		}
	}
	s.pending = append(s.pending, e)
	if !s.running {
		s.running = true
		s.done = make(chan struct{})
		go s.deliver(s.done)
	}
}

// deliver 逐条把积压的终端事件送进 out：可能阻塞在满通道上，直到消费端腾出空间或被退订。
// 先摘下再送（不是先看后摘）：送的过程中同 Thread 再来终端事件会另占槽位排在后面，
// 最新终态一定是最后送达的那条；若先看后摘，送完再删除会把新终态当成已送而丢掉。
func (s *subscriber) deliver(done chan struct{}) {
	defer close(done)
	for {
		s.mu.Lock()
		if s.stopped || len(s.pending) == 0 {
			s.running = false
			s.mu.Unlock()
			return
		}
		ev := s.pending[0]
		s.pending = s.pending[1:]
		s.mu.Unlock()
		select {
		case s.out <- ev:
		case <-s.stop:
			return
		}
	}
}

// close 退订收尾：置 stopped、清积压、叫停补送并等它退出。
func (s *subscriber) close() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	s.pending = nil
	close(s.stop)
	done := s.done
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Subscribe 订阅，返回 buffered 通道；用 Unsubscribe 退订。
func (b *EventBus) Subscribe() <-chan Event {
	s := &subscriber{
		out:  make(chan Event, subscriberBuffer),
		stop: make(chan struct{}),
	}
	b.mu.Lock()
	b.subs[s.out] = s
	b.mu.Unlock()
	return s.out
}

// Unsubscribe 退订：摘除并停掉该订阅者的补送，只允许调用方自己停止接收，通道不 close。
// 通道不 close 是因为订阅方仍可能并发读，close 会 send on closed panic；
// 阻塞发送的补送 goroutine 由 stop 叫停，close 等它退出后才返回——
// 因此 Unsubscribe 返回后既不会再向该通道发送，也不留 goroutine。
func (b *EventBus) Unsubscribe(ch <-chan Event) {
	b.mu.Lock()
	var s *subscriber
	for c, cand := range b.subs {
		if (<-chan Event)(c) == ch {
			s = cand
			delete(b.subs, c)
		}
	}
	b.mu.Unlock()
	if s != nil {
		s.close()
	}
}
