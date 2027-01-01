// Package events 是 engine 与 transport 共用的事件类型与内存总线（低层包，不依赖 transport）：
// engine 发布事件，transport 的 SSE 层订阅并序列化——两边只依赖本包，
// 避免 engine 核心层反向 import transport（AGENTS §2：前后端只经 transport/http 通信）。
package events

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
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
	EventAssistantAppended  EventType = "thread.assistant_appended" // assistant 落盘即发（持久事件，带 Rev/BaseRev）
	EventToolStarted        EventType = "thread.tool_started"
	EventToolFinished       EventType = "thread.tool_finished"
	EventTaskUpdated        EventType = "thread.task_updated"
	EventThreadRetrying     EventType = "thread.retrying" // Payload 为 RetryPayload：可恢复错误重试中（瞬时事件不落盘）
	EventThreadCompleted    EventType = "thread.completed"
	EventThreadFailed       EventType = "thread.failed"
	EventThreadInterrupted  EventType = "thread.interrupted"   // Payload 为终态字符串：cancelled|interrupted|paused|suspended（与 domain.Status 值一致；前端缺失回退 cancelled）
	EventThreadTitleUpdated EventType = "thread.title_updated" // 标题并行生成完成（runLoop起手LLM精修，不再堵completed，前端refreshOne即可）
	EventThreadRecapUpdated EventType = "thread.recap_updated" // 轮末小结落库（持久事件，带 Rev/BaseRev；Payload 为 RecapPayload）
	EventThreadDeleted      EventType = "thread.deleted"
	EventThreadArchived     EventType = "thread.archived"         // Payload bool：true=归档，false=取消归档
	EventThreadSeen         EventType = "thread.seen"             // 用户已看到结果，未读清除；持久事件带 Rev/BaseRev；无 payload
	EventThreadCompacted    EventType = "thread.compacted"        // compact 完成（auto/手动），Payload 为压缩后模型窗口条数（与 CompactInfo.After 同口径）
	EventThreadInflight     EventType = "thread.inflight_changed" // 在途状态变更（WakeQueue 入队/出队、BgJobs 登记/终态），Payload 为 {wakeQueueCount,runningBgJobs} 计数；前端只据此拉一次快照
	EventThreadAskChanged   EventType = "thread.ask_changed"      // ask_user 待答问题变更（挂起/回答/作废），Payload 为 AskPayload；持久事件带 Rev/BaseRev
	EventBranchDeleted      EventType = "branch.deleted"          // ThreadID 为空、BranchID 为被删 Branch（各被删 Thread 的 thread.deleted 先行）
	EventBranchUpdated      EventType = "branch.updated"          // Branch 改名（ThreadID 为空、BranchID 为该 Branch、Payload 为新标题；前端据此刷 Branch 列表）
	EventBranchArchived     EventType = "branch.archived"         // Branch 归档/取消归档（ThreadID 为空、BranchID 为该 Branch、Payload bool：true=归档，false=取消归档；归档级联的 thread.archived 先行）
	// 边注评论三事件：不 bump Thread.Rev、不写 meta.json；created/updated Payload 为 domain.Comment，deleted 为 string(comment id)。
	EventThreadCommentCreated EventType = "thread.comment_created"
	EventThreadCommentUpdated EventType = "thread.comment_updated"
	EventThreadCommentDeleted EventType = "thread.comment_deleted"
	// /btw 侧问两事件：与评论事件同口径不 bump Thread.Rev、不进消息流（不带 Rev/BaseRev）。
	// btw_delta 是瞬时流式增量（不落盘，Payload 为 BtwDeltaPayload）；btw_record 在 running→终态时发（Payload 为 BtwRecordPayload）。
	EventThreadBtwDelta  EventType = "thread.btw_delta"
	EventThreadBtwRecord EventType = "thread.btw_record"
	// 软件更新进度/结果：ThreadID 为空，Payload 为 apicontract.UpdateProgress（瞬时事件不落盘；
	// 断线重连后经 GET /api/update/progress 查当前状态，不靠事件补发）。
	EventUpdateProgress EventType = "update.progress"
)

// BtwDeltaPayload 是 thread.btw_delta 的载荷：某 topic 某轮的流式增量（瞬时事件不落盘）。
// Kind 为空=正文增量（进 sidecar 的 answer）；"reasoning"=思考增量（只展示、不入历史）；
// "tool"=当前只读工具行走马灯（只展示、不入历史）。
type BtwDeltaPayload struct {
	RecordID  string `json:"recordId"`
	TurnIndex int    `json:"turnIndex"`
	Text      string `json:"text"`
	Kind      string `json:"kind,omitempty"`
}

// BtwRecordPayload 是 thread.btw_record 的载荷：running→终态时的完整 topic 记录。
type BtwRecordPayload struct {
	Record domain.BtwRecord `json:"record"`
}

// EventSchemaV 是事件信封的 schema 版本（Event.V 恒等于它）。
const EventSchemaV = 1

// Cursor 是事件流游标（SSE 断线续传入口）：Epoch 定位一次进程运行，Seq 定位其中的事件。
// Seq 从 1 起，零值（Seq==0，含 <epoch>-0 形态）表示「未知游标」，服务端按不可续传处理（发 resync）。
type Cursor struct {
	Epoch string
	Seq   uint64
}

// Event 是 Engine 发出的统一事件。
// ThreadID 是 Thread ID（Thread/SubThread 共用 th_ 序列）；ParentThreadID 仅 SubThread
// 事件非空（指向父 Thread）；BranchID 是 Branch ID（建 Branch/删 Branch时 ThreadID 为空）。
//
// 信封字段（由 EventBus.Publish 分配，engine 侧不要填）：
//   - V      schema 版本，恒 EventSchemaV（客户端只认同版本，新字段一律可选）；
//   - Seq    全局单调事件序号（进程内），SSE 游标与断线续传都读它；
//   - Epoch  进程启动随机 ID，重启后变化 → 旧游标判为不可续传（resync）。
//
// 持久事件自带该 Thread 的版本号（engine 填）：
//   - Rev     本次变更后的 Thread.Rev；BaseRev 变更前的 Thread.Rev。
//     前端仅当 baseRev == 本地 rev 才应用补丁，否则拉单 Thread 快照。
type Event struct {
	V              int
	Seq            uint64
	Epoch          string
	Rev            uint64
	BaseRev        uint64
	Type           EventType
	ThreadID       string
	ParentThreadID string
	BranchID       string
	TaskID         string
	CallID         string
	Payload        any
	At             time.Time
}

// BgJobStatusRunning 是 domain.BackgroundJob.Status 的「在途」字面量，真源在 domain
// （计数镜像在 domain 内派生，events 依赖 domain 反向不可）：engine 与 transport 同值引用。
const BgJobStatusRunning = domain.BgJobStatusRunning

// IsBgJobRunning 判定单条后台命令是否仍在途。
func IsBgJobRunning(j domain.BackgroundJob) bool {
	return j.Status == BgJobStatusRunning
}

// CountRunningBgJobs 数在途后台命令条数（engine 限流/inflight 事件与 transport 快照同口径）。
func CountRunningBgJobs(jobs []domain.BackgroundJob) int {
	return domain.CountRunningBgJobs(jobs)
}

// AppendPayload 是 thread.assistant_appended 与 thread.tool_finished 共用的增量交接：
// 本次新落盘消息 + 落盘后总条数。前端贴补丁需同时满足两个条件：事件信封的
// BaseRev 等于本地 rev（事件序列没漏），且本地条数 + len(Messages) == Total
// （载荷恰好是本地之后的尾部——消息流里有不进事件流的追加，rev 对得上不等于
// 本地就是服务端的前缀）。任一不满足就 GET 单 Thread 全量。
type AppendPayload struct {
	Messages []domain.Message `json:"messages"`
	Total    int              `json:"total"`
}

// RetryPayload 是 thread.retrying 的载荷：第 Attempt 次重试（1-based，上限 MaxAttempts）、
// 等待 DelayMs 毫秒后重发请求，Error 为本次失败原因（已截断）。瞬时事件不落盘。
type RetryPayload struct {
	Attempt     int    `json:"attempt"`
	MaxAttempts int    `json:"maxAttempts"`
	DelayMs     int    `json:"delayMs"`
	Error       string `json:"error,omitempty"`
}

// AskOptionPayload 是 ask_user 选项的线上形态（小写键，领域层 domain.AskOption 不带 tag）。
type AskOptionPayload struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// AskPayload 是 thread.ask_changed 的载荷：PendingAsk 非空=新问题挂起（卡片可答），
// 为空=问题已回答/作废/中断（卡片转已答/已作废态，答案正文走 toolresult 落盘）。
// 快照 DTO 的 pendingAsk 与它同形态，前端一份归一两处用。
type AskPayload struct {
	PendingAsk *PendingAskPayload `json:"pendingAsk"`
}

// PendingAskPayload 是待答问题的线上形态（与快照 DTO pendingAsk 同构）。
type PendingAskPayload struct {
	ID            string             `json:"id"`
	ToolCallID    string             `json:"toolCallId"`
	Question      string             `json:"question"`
	Options       []AskOptionPayload `json:"options"`
	AllowFreeText bool               `json:"allowFreeText,omitempty"`
	CreatedAt     string             `json:"createdAt,omitempty"`
}

// PendingAskToPayload 把领域待答问题转线上形态（nil 原样回 nil）。
func PendingAskToPayload(p *domain.PendingAsk) *PendingAskPayload {
	if p == nil {
		return nil
	}
	opts := make([]AskOptionPayload, 0, len(p.Options))
	for _, o := range p.Options {
		opts = append(opts, AskOptionPayload{Label: o.Label, Description: o.Description})
	}
	out := &PendingAskPayload{
		ID: p.ID, ToolCallID: p.ToolCallID, Question: p.Question,
		Options: opts, AllowFreeText: p.AllowFreeText,
	}
	if !p.CreatedAt.IsZero() {
		out.CreatedAt = p.CreatedAt.UTC().Format(time.RFC3339)
	}
	return out
}

// RecapPayload 是 thread.recap_updated 的载荷：Index 为该轮最后一条 assistant 消息下标，
// Text 为小结正文；小写 json tag 走 sanitizePayload 原样透传。
type RecapPayload struct {
	Index int    `json:"index"`
	Text  string `json:"text"`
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
	Text      string            `json:"text,omitempty"`
	Comment   string            `json:"comment,omitempty"`
	Anchor    *QuoteAnchorInput `json:"anchor,omitempty"`
	CommentID string            `json:"commentId,omitempty"`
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

// windowCap 是回放窗口容量（条）：SSE 断线重连最多回放这么多事件，更早的游标
// 判为不可续传（Next 报 gap / SubscribeSince 报 resync），由前端全量刷新兜底。
const windowCap = 4096

// EventBus 是事件扇出 + 有界回放窗口，供 SSE 给所有 UI 订阅。
//
// 为什么不是「每订阅者一个通道」的纯扇出：SSE 断线重连要补上断线期间漏掉的事件，
// 而慢订阅者又绝不能拖慢发布方（发布方是 runLoop，completed/failed/interrupted 之后
// 紧接 wakeParent，一个休眠标签页就能把整条父唤醒链拖住）。所以事件一律先进有序
// 回放窗口（Seq 全局递增），订阅者按游标自己从窗口取：Publish 只做「入窗口 + 唤醒」，
// 不碰任何订阅者状态，永远不阻塞；慢订阅者落后超过窗口只是丢增量（Next 报 gap），
// 状态由快照兜底——不存在「哪类事件必须补送」的特殊照顾。
type EventBus struct {
	mu     sync.Mutex
	epoch  string        // 进程启动随机 ID（NewEventBus 生成一次，永不变）
	head   uint64        // 已发布的最大 Seq（0=还没发布过）
	window []Event       // 回放窗口：window 里依次是最新的 len(window) 条事件（环形写，见 appendLocked）
	ring   int           // 窗口写满后最旧事件的槽位（未满时恒 0）
	wake   chan struct{} // 有事件发布时 close 并换新，唤醒所有阻塞的 Next
}

// NewEventBus 新建总线：每次新建都换一个随机 Epoch（重启即换，旧游标一律判不可续传）。
func NewEventBus() *EventBus {
	return &EventBus{
		epoch: newEpoch(),
		wake:  make(chan struct{}),
	}
}

// newEpoch 生成 8 字节随机 hex 作 epoch：读系统熵失败（极罕见）时退化成纳秒时间戳，
// 仍保证同机不同次启动取值不同——epoch 只用来区分「是不是同一次运行」。
func newEpoch() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		binary.LittleEndian.PutUint64(buf[:], uint64(time.Now().UnixNano()))
	}
	return hex.EncodeToString(buf[:])
}

// Publish 发布一条事件：填信封（Seq 全局 +1、Epoch、V），追加进回放窗口，唤醒所有订阅者。
// 发布方绝不等任何订阅者：窗口满只是让最旧的事件失去续传资格（慢订阅者随后拿到 gap）。
func (b *EventBus) Publish(e Event) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	b.mu.Lock()
	b.head++
	e.Seq = b.head
	e.Epoch = b.epoch
	e.V = EventSchemaV
	b.appendLocked(e)
	// 唤醒 = 关掉当前 wake 并换新；阻塞的 Next 立刻返回，解锁后再判窗口，不会漏事件。
	close(b.wake)
	b.wake = make(chan struct{})
	b.mu.Unlock()
}

// appendLocked 把 e 写进有界窗口（调用方持 b.mu）：未满就追加，满了覆盖最旧槽位
// （环形 O(1)，不搬 4096 条）；被覆盖的事件从此不可续传。
func (b *EventBus) appendLocked(e Event) {
	if len(b.window) < windowCap {
		b.window = append(b.window, e)
		return
	}
	b.window[b.ring] = e
	b.ring = (b.ring + 1) % windowCap
}

// firstSeqLocked 返回窗口里最旧事件的 Seq；窗口为空时返回 head+1（没有可回放的事件）。
func (b *EventBus) firstSeqLocked() uint64 {
	if len(b.window) == 0 {
		return b.head + 1
	}
	return b.head - uint64(len(b.window)) + 1
}

// atLocked 取窗口里 Seq 为 seq 的事件（调用方已确认 firstSeqLocked() <= seq <= head）。
func (b *EventBus) atLocked(seq uint64) Event {
	return b.window[(b.ring+int(seq-b.firstSeqLocked()))%windowCap]
}

// Head 返回当前最新游标（Epoch + 已发布的最大 Seq）：快照响应据此带 X-Event-Cursor。
func (b *EventBus) Head() Cursor {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Cursor{Epoch: b.epoch, Seq: b.head}
}

// Epoch 返回本次运行的随机 epoch（重启即变）。
func (b *EventBus) Epoch() string { return b.epoch }

// Subscription 是一次游标订阅：Next 按 Seq 严格递增地取事件，Close 退订。
// 只被一个调用方使用（一条 SSE 连接），自身不起 goroutine，不 Close 也只是放着不干活。
type Subscription struct {
	bus    *EventBus
	next   uint64        // 下一条期望的 Seq（b.mu 保护）
	closed bool          // 已 Close（b.mu 保护）
	done   chan struct{} // Close 时 close，唤醒阻塞在 Next 上的调用方
}

// SubscribeSince 订阅「c 之后」的事件。resync=true 表示 c 不可续传
// （Epoch 不同 / c.Seq 落后窗口基址 / 零值），此时订阅从当前 head 起实时，
// 调用方应先发一条 resync 控制帧。
func (b *EventBus) SubscribeSince(c Cursor) (sub *Subscription, resync bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// 可续传 ⇔ 同一次运行（同 epoch）、Seq>0（首条为 1，<epoch>-0 属零值游标）、c 不超前（<= head）、
	// 且 c 之后的事件都还在窗口里（窗口最旧 Seq 为 first 时，c 至少要到 first-1 才能把 first..head 一路取全）。
	if c.Seq > 0 && c.Epoch == b.epoch && c.Seq <= b.head && c.Seq >= b.firstSeqLocked()-1 {
		return &Subscription{bus: b, next: c.Seq + 1, done: make(chan struct{})}, false
	}
	return &Subscription{bus: b, next: b.head + 1, done: make(chan struct{})}, true
}

// Start 返回订阅的实际起点游标（下一条待取事件的前一条）。
// 发 resync 帧时必须报这个游标，而不是订阅前另外取的 Head()：两者之间发布的事件
// 不会被本订阅投递，报成「你已经有」会让客户端白吃一帧空缺。
func (s *Subscription) Start() Cursor {
	s.bus.mu.Lock()
	defer s.bus.mu.Unlock()
	return Cursor{Epoch: s.bus.epoch, Seq: s.next - 1}
}

// Next 阻塞等下一个事件（按 Seq 严格递增）。
//   - ok=true：拿到 ev；
//   - ok=false, gap=false：ctx 结束或 sub 已 Close；
//   - ok=false, gap=true：订阅者太慢，下一事件已被窗口淘汰——调用方应发 resync 并重新
//     SubscribeSince（该订阅作废，继续调用 Next 只会再报 gap）。
func (s *Subscription) Next(ctx context.Context) (ev Event, gap bool, ok bool) {
	b := s.bus
	for {
		b.mu.Lock()
		if s.closed {
			b.mu.Unlock()
			return Event{}, false, false
		}
		if s.next < b.firstSeqLocked() {
			b.mu.Unlock()
			return Event{}, true, false
		}
		if s.next <= b.head {
			ev := b.atLocked(s.next)
			s.next++
			b.mu.Unlock()
			return ev, false, true
		}
		wake := b.wake
		b.mu.Unlock()
		// 解锁之后再等：发布方 close(wake) 即唤醒；close 前后发生的发布也不会漏（醒来重判窗口）。
		select {
		case <-wake:
		case <-s.done:
			return Event{}, false, false
		case <-ctx.Done():
			return Event{}, false, false
		}
	}
}

// Close 退订（幂等）：唤醒阻塞的 Next，此后不再收到事件。
func (s *Subscription) Close() {
	s.bus.mu.Lock()
	defer s.bus.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.done)
}
