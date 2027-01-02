package engine

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// Engine 是最小可用后端链：prompt→runLoop。
// 单 Thread 串行；工具锁按 thread 独立（同 thread 写互斥读并行，不跨 thread 共享）；取消 DFS；失败重试该 Thread；写先存 Diff。
// 工具全自动放行，无审批。
type Engine struct {
	mu         sync.Mutex
	threads    map[string]*domain.Thread
	subThreads map[string]*domain.SubThread
	branches   map[string]*domain.Branch
	running    map[string]bool
	locks      map[string]*sync.Mutex
	cancels    map[string]context.CancelFunc
	// turnTask 记每个 Thread 当前 turn 的归属 taskID：成功收尾先清 running 与 defer 清理之间有窗口，
	// 窗口内新 turn 可抢跑登记；旧 loop 的 defer 凭归属不匹配不抹新 turn 的 running/cancels。
	turnTask map[string]string
	// pauseReq 记已请求但尚未在边界落盘的协作式暂停（paused=用户手动，suspended=系统性）的
	// 内存快路径，持 e.mu，懒初始化同 turnTask；消费点先读它决定落暂停态还是走原取消路径。
	// 它不跨崩溃：唯一可跨重启的真相是 Thread/SubThread.PauseRequested（两者恒同步写/清）。
	pauseReq map[string]domain.Status
	// subInterruptWake 记「被父 Thread 经 sub_interrupt 叫停、终态须回 WakeQueue」的子 id 集，
	// 持 e.mu，懒初始化。普通取消（用户点中断/归档）按设计不唤醒父；只有主线程自己叫停时
	// 它才需要一条可区分的 interrupted 回报来收口。子终态（成功/失败/取消/暂停）时消费并清除，
	// 不跨重启：重启后子按 interrupted/suspended 续跑或落态，不再补这条回报。
	subInterruptWake map[string]bool
	// superPending 记顶层 Thread 终态时被推迟的 Super 回调（threadID → 待补发记录，持 e.mu，懒初始化）：
	// 子单还在跑/唤醒队列未消费时本轮只落盘不回传，记下终态类型、那一跳 rev 与失败正文，
	// 等真正空闲再按原 rev 补发一次（见 supertree_store.go）。不跨重启。
	superPending map[string]superPendingNote
	// askWaiters 记 ask_user 挂起等待的回答通道（threadID → chan，缓冲 1，持 e.mu，懒初始化）：
	// 工具执行 goroutine 在此阻塞等 AnswerAsk/作废投递，不占模型轮次；问题本体落盘在
	// Thread.PendingAsk（刷新/重启恢复的真相），通道只是进程内唤醒。同一 Thread 至多一问。
	askWaiters map[string]chan askAnswer
	// visionDenied 记本进程内已被 provider 明确拒图的 provider+model（key 见 vision.go）：
	// 未声明 vision 的纯文本模型首次发图被拒后降级文本视图并记住，同会话不再重发。
	// 持 e.mu，懒初始化；不跨重启（重启后至多再撞一次并重新降级）。
	visionDenied map[string]bool
	// pauseWake 是暂停请求广播：requestPauseLocked 时 close 并换新，唤醒 ask_user 等待者
	// 复查自己的暂停态（协作式暂停不掐 ctx，阻塞等待者否则永远等不到边界）。持 e.mu。
	pauseWake chan struct{}
	// restarting 为 true 时（线上 bin 更新重启收尾，见 restart.go PrepareRestart）：
	// 新 prompt/steer/spawn 一律拒，取消落 suspended 而非 cancelled，
	// 子唤醒父只入 WakeQueue 不起新 loop（队列已落盘，新进程恢复时消费），保证 syscall.Exec 前盘面干净。
	restarting atomic.Bool
	// bgClosed 为程序停止受理门：ShutdownBgJobs 置位后不再受理新后台命令，AbortRestart 回滚时清除。
	bgClosed atomic.Bool
	// bgKillText 是 ShutdownBgJobs 记下的 killed 文案（重启/退出分开说，watcher 收尾路径读它）。
	bgKillText atomic.Value
	// llmJudge 是实验性 LLM 二判续跑开关（[defaults].llm_judge_continue，默认关）：
	// 关时零工具调用收尾直接成功，不再额外调一次判官模型。
	llmJudge atomic.Bool
	// retryCfg 是 provider 可恢复错误的重试策略（[defaults] 注入，默认见 DefaultRetryPolicy）：
	// 每次 Stream 失败都在 streamWithRetry 里按策略分类+退避，provider 层不再自带重试。
	retryCfg atomic.Value
	// autoThinkingEffort 是每 turn 自动判定思考强度开关（[defaults].auto_thinking_effort，默认关）：
	// 关时零额外调用；开时每 turn 起手判一次并只覆盖本 turn 请求，不写回落盘元信息。
	autoThinkingEffort atomic.Bool
	// sessionSalt 是本实例的随机盐（string）：派生对外会话标识（ChatReq.SessionID）用，
	// 有状态库时是库里持久值（domain.StateStore.InstanceSalt，跨重启不变），否则进程内随机。
	sessionSalt atomic.Value
	repoLocks   map[string]*sync.RWMutex // key 恒为 thread:ID，每 thread 独立一把，不跨 thread 共享

	// bgJobs 是在途后台 exec 的内存 runtime（jobID → runtime），由 e.mu 保护；落盘登记在 Thread.BgJobs。
	bgJobs map[string]*bgRuntime

	provider providers.Provider
	provMu   sync.RWMutex // provider 热切换锁：切换只影响新 turn，在跑 turn 保持旧实现
	registry *tools.Registry
	bus      *events.EventBus

	// 分模型绑定（见 provider_binding.go）：resolver 按供应商+模型构建并缓存
	// （端点格式绑模型，同一供应商不同模型可走不同协议实现），工种默认绑定给SubThread。
	bindingMu     sync.Mutex
	resolver      func(providerID, model string) (providers.Provider, error)
	providerCache map[providerModelKey]providers.Provider
	kindDefaults  map[domain.ThreadKind]ProviderRef

	idSeq   atomic.Int64
	taskSeq atomic.Int64
	// branchSeq 是Branch br_N 序列（与Thread th_ 序列互斥）。
	branchSeq atomic.Int64

	// persisted 是各Thread已落盘到 thread.jsonl 的消息条数（新布局消息流只追加）：
	// save 时只追加内存中超出该计数的尾部，计数随成功追加推进；消息流不重写（压缩也只追加压缩块），
	// 所以计数只增不减、内存恒不短于计数。
	// 未载入消息的 Thread 该值即盘上条数（LoadThreads 由 MessageCount 填）。
	// 由 e.mu 保护；LoadThreads 按载入条数初始化。
	persisted map[string]int
	// msgsLoaded 标记各 Thread/SubThread 的 Messages 是否已在内存（由 e.mu 保护）：
	// false 时 Messages 为空，任何变异或读消息路径须先经 ensureMsgsLocked 载入。
	msgsLoaded map[string]bool
	// bigLoaded 标记各 Thread/SubThread 的 thread_big 行（Summary/Diff/Draft + 队列明细
	// WakeQueue/BgJobs/PendingSteer）是否已从状态库载入（由 e.mu 保护）。不变量：
	//   - 已载入：三个数组是权威，轻头计数由 domain.SyncQueueCounts 从数组镜像；
	//   - 未载入：三个数组是 nil，只有轻头计数可信（启动/列表/计数路径一律不载 big）。
	// big 只在已载入时才随 StateDelta.Big 回写，避免未载入的零值把盘上大字段与队列清零。
	bigLoaded map[string]bool
	// bigLoadErr 记最近一次大字段懒载入的失败原因（由 e.mu 保护，key 存在＝会话在但大字段
	// 还没读成功）。它让上游能把「读失败」与「会话不存在」区分开（不误报 404），
	// 载入成功或会话被删即摘除。缺失即无失败记录，故与 bigLoaded 分离：失败不等于已载入。
	bigLoadErr map[string]error
	// msgsLoadErr 记最近一次消息流懒载入的失败原因（由 e.mu 保护，口径同 bigLoadErr）：
	// 消息流读失败同样是「会话在但读不出来」，不得伪装成 404 或静默当空历史继续跑；
	// 载入成功或会话被删即摘除，下次访问再重试读盘。
	msgsLoadErr map[string]error

	// 状态库脏集合（由 e.mu 保护）：单点变异只标脏，flushStateLocked 合成一个
	// StateDelta 在单事务内落盘；deleted* 在 Apply 中优先于写入。
	state           *domain.StateStore
	dirtyThreads    map[string]bool
	dirtyBig        map[string]bool
	dirtyBranches   map[string]bool
	dirtyComments   map[string][]domain.Comment // key=threadID，value=最终评论列表（空=删）
	deletedThreads  map[string]bool
	deletedBranches map[string]bool
	// txDepth 是批量事务嵌套深度（由 e.mu 保护）：>0 时 flushStateLocked 只攒脏集合、
	// 不落盘，由最外层 withTxLocked 结束时一次提交（见 persist.go withTxLocked）。
	txDepth int
	// stateCommits 记 flushStateLocked 成功提交次数（空集合早退不计），
	// 是「一次业务只提交一次」的包内计数钩子（测试断言用，也便于排障）。
	stateCommits int

	// storeDir Thread落盘目录（见 persist.go）；空=未启用，变异点保存为 no-op。
	storeDir string
	// storeOpenErr 记 SetStoreDir 打开状态库的失败原因：storeDir 非空但打开失败时
	// 不许当「空库」继续跑，LoadThreads 据此报错由启动方拒绝启动。
	storeOpenErr error

	// memArchives 是无落盘（headless 单测）时的版本化归档内存态；storeDir 非空一律走磁盘，
	// 缺失磁盘产物绝不回落内存（丢失产物不可静默成功）。由 e.mu 保护。
	memArchives map[string]domain.CompactArchive

	// codemodeOpts 是 [codemode] 配置的运行时快照（atomic.Value 存 codemodeOptions 值）：
	// buildReq 读取时不持 e.mu，热更新只影响后续请求。
	codemodeOpts atomic.Value
	// toolsOpts 是 [tools] 配置的运行时快照（atomic.Value 存 toolsOptions 值）：
	// 请求构建/执行点/发现面同源读取，热更新不影响已在执行中的调用。
	toolsOpts atomic.Value

	// codestores 是 codemode store()/load() 的跨调用内存层（threadID → key → JSON 值）：
	// storeDir 非空时经 <threadDir>/codemode/store.json 落盘并懒加载，重启后免丢；
	// codestoreLoaded 记录已尝试过磁盘加载的Thread，防每次调用重读盘。
	// 独立锁而非复用 e.mu：VM 执行期间不持Thread 锁，这里只护两张表自身。
	codestoreMu     sync.Mutex
	codestores      map[string]map[string]any
	codestoreLoaded map[string]bool

	// toolStatsMu 护工具使用统计缓冲区：攒够 64 条或距上次 flush 超过 2s 落盘。
	// 与 e.mu 不嵌套（先摘走缓冲，再短暂取 e.mu/StateStore），避免锁序反转。
	toolStatsMu         sync.Mutex
	toolStatsBuf        []domain.ToolUse
	toolStatsLastFlush  time.Time
	toolStatsLastRollup time.Time

	// /btw 侧问的运行时态：btwMu 护 btwRuns（按 threadID 记在跑的一轮）与 btwMem
	// （storeDir 为空时的内存历史兜底）。与 e.mu 分开：侧问不取 threadLock、不阻塞主 turn。
	btwMu   sync.Mutex
	btwRuns map[string]*btwRun
	btwMem  map[string]map[string]domain.BtwRecord

	// Super Tree 运行时态（见 supertree.go / supertree_store.go）：
	// superSeed 是新建 Thread 的缺省绑定种子（master 优先、回落全局默认，serve 经
	// providerctl.GetDefaults 注入）；superMu 护记忆/日历的内存兜底表、日历 ticker
	// 启停与通知去重集，与 e.mu 不嵌套持有（取数后释放再投递 WakeQueue）。
	superSeedMu      sync.RWMutex
	superSeed        func() ProviderRef
	superMu          sync.Mutex
	superMem         []domain.SuperMemoryEntry   // 无状态库时的记忆兜底（有库走 super_memory 桶）
	superCal         []domain.SuperCalendarEntry // 无状态库时的日历兜底（有库走 super_calendar 桶）
	superCalStop     chan struct{}               // 日历 ticker 停止信号（nil=未跑）
	superNotifySeen  map[string]bool             // 已投递的失败/needsUser 事件键（防重复投递）
	superNotifyOrder []string                    // 去重集 FIFO 序（有界淘汰）
}

// runLoop 无迭代上限：直到无工具调用成功、provider 失败或取消才退出。

// New 组装 Engine。provider 必须为真 net/http+SSE 实现。
func New(p providers.Provider, bus *events.EventBus, reg *tools.Registry) *Engine {
	if bus == nil {
		bus = events.NewEventBus()
	}
	if reg == nil {
		reg = tools.NewRegistry()
	}
	e := &Engine{
		threads:         map[string]*domain.Thread{},
		subThreads:      map[string]*domain.SubThread{},
		branches:        map[string]*domain.Branch{},
		running:         map[string]bool{},
		locks:           map[string]*sync.Mutex{},
		cancels:         map[string]context.CancelFunc{},
		turnTask:        map[string]string{},
		pauseReq:        map[string]domain.Status{},
		askWaiters:      map[string]chan askAnswer{},
		pauseWake:       make(chan struct{}),
		repoLocks:       map[string]*sync.RWMutex{},
		bgJobs:          map[string]*bgRuntime{},
		provider:        p,
		registry:        reg,
		bus:             bus,
		providerCache:   map[providerModelKey]providers.Provider{},
		kindDefaults:    map[domain.ThreadKind]ProviderRef{},
		persisted:       map[string]int{},
		msgsLoaded:      map[string]bool{},
		bigLoaded:       map[string]bool{},
		bigLoadErr:      map[string]error{},
		msgsLoadErr:     map[string]error{},
		dirtyThreads:    map[string]bool{},
		dirtyBig:        map[string]bool{},
		dirtyBranches:   map[string]bool{},
		dirtyComments:   map[string][]domain.Comment{},
		deletedThreads:  map[string]bool{},
		deletedBranches: map[string]bool{},
		memArchives:     map[string]domain.CompactArchive{},
		codestores:      map[string]map[string]any{},
		codestoreLoaded: map[string]bool{},
		btwRuns:         map[string]*btwRun{},
		btwMem:          map[string]map[string]domain.BtwRecord{},
	}
	e.codemodeOpts.Store(codemodeOptions{Mode: prompt.CodemodeModeOn, InlineBudget: 0})
	e.retryCfg.Store(DefaultRetryPolicy())
	// 默认先装一个进程内随机盐（无状态库的路径也在用）；SetStoreDir 拿到状态库后
	// 会换成库里的持久盐。
	e.sessionSalt.Store(randomSessionSalt())
	return e
}

// getProvider 取当前 provider：runLoop 每 turn 取一次快照，
// 在跑的 turn 不受切换影响。
func (e *Engine) getProvider() providers.Provider {
	e.provMu.RLock()
	defer e.provMu.RUnlock()
	return e.provider
}

// SetProvider 热切换 provider（不断事件泵）：新 turn 生效，
// 在跑的 turn 保持旧实现。nil 直接忽略，防误清。
func (e *Engine) SetProvider(p providers.Provider) {
	if p == nil {
		return
	}
	e.provMu.Lock()
	defer e.provMu.Unlock()
	e.provider = p
}

func (e *Engine) nextThreadID() string {
	return fmt.Sprintf("th_%d", e.idSeq.Add(1))
}

// convHandle 是 Thread/SubThread 在 e.mu 内的统一操作面（内部 adapter）：
// 字段指针直达Thread本体，save 闭包保留原 saveThread/SubThreadLocked 落盘口径，
// 调用方须持有 e.mu（与 save*Locked 同约定）。
type convHandle struct {
	id     string
	isSub  bool
	kind   domain.ThreadKind
	msgs   *[]domain.Message
	status *domain.Status
	// pauseReqd 是该会话落盘的暂停请求字段（见 domain.Thread.PauseRequested）。
	pauseReqd *domain.Status
	// preArchive 是归档前状态（取消归档按它还原，见 setArchivedLocked）。
	preArchive *domain.Status
	// archiveID 是本次归档的归属标识 / 解封时要求匹配的归属标识（见 setArchivedLocked）。
	archiveID *string
	summary   *string
	draft     *string
	pending   *[]domain.Message
	recaps    *map[int]string
	ws        []domain.Workspace
	parentID  string
	branchID  string
	save      func()
}

// label 返回归档/校验文案的对象前缀（含尾空格）。
func (h convHandle) label() string {
	if h.isSub {
		return "SubThread "
	}
	return "Thread "
}

// ensureBigLocked 保证 id 的 Summary/Diff/Draft 与队列明细（WakeQueue/BgJobs/PendingSteer）
// 已在内存（调用方须持有 e.mu）。不载入消息流：草稿保存走此路径，避免把未读消息拉进内存。
// 载入后数组是权威（计数只是镜像，ApplyBig 会重算）；未载入时数组是 nil、只有轻头计数可信。
// 读盘失败回 false 且不置 bigLoaded：内存此时还是零值/nil，一旦认定已载入，后续 save 的
// dirtyBig 路径会把零值写回 thread_big，把盘上的大字段与队列永久清零。
// 保持未载入＝永不回写（markBigDirtyLocked/flushStateLocked 都只认 bigLoaded），
// 下次访问再重试读盘：DB 恢复可读即可补上，不靠 save 路径反复打库。
// 读侧自愈：此时轻头计数与 big 明细首次同时可得，不符则按明细重算并标脏落盘 + slog.Warn 留痕。
func (e *Engine) ensureBigLocked(id string) bool {
	t, isT := e.threads[id]
	s, isS := e.subThreads[id]
	if !isT && !isS {
		return false
	}
	if e.bigLoaded[id] {
		return true
	}
	heal := false
	if e.state != nil {
		big, err := e.state.LoadBig(id)
		if err != nil {
			// 同一原因只 warn 一次：失败后每次访问都会重试，逐次刷屏会把日志淹掉。
			if prev := e.bigLoadErr[id]; prev == nil || prev.Error() != err.Error() {
				slog.Warn("Thread 大字段懒载入失败", "thread", id, "err", err.Error())
			}
			e.bigLoadErr[id] = err
			return false
		}
		if isT {
			heal = t.WakeQueueCount != len(big.WakeQueue) || t.RunningBgJobs != domain.CountRunningBgJobs(big.BgJobs) ||
				t.PendingSteerCount != len(big.PendingSteer)
			if heal {
				slog.Warn("Thread 队列计数与明细不符，按明细重算并回写", "thread", id,
					"wakeQueueCount", t.WakeQueueCount, "wakeQueue", len(big.WakeQueue),
					"runningBgJobs", t.RunningBgJobs, "runningBg", domain.CountRunningBgJobs(big.BgJobs),
					"pendingSteerCount", t.PendingSteerCount, "pendingSteer", len(big.PendingSteer))
			}
			t.ApplyBig(big)
		} else {
			heal = s.PendingSteerCount != len(big.PendingSteer)
			if heal {
				slog.Warn("SubThread 队列计数与明细不符，按明细重算并回写", "thread", id,
					"pendingSteerCount", s.PendingSteerCount, "pendingSteer", len(big.PendingSteer))
			}
			s.ApplyBig(big)
		}
	}
	delete(e.bigLoadErr, id)
	e.bigLoaded[id] = true
	if heal {
		e.healCountsLocked(id)
	}
	return true
}

// convReadErrLocked 返回该会话最近一次懒载入失败原因（大字段优先，其次消息流；调用方须持 e.mu）。
// 无失败记录回 nil（表示会话不存在或可正常载入）。
func (e *Engine) convReadErrLocked(id string) error {
	if err := e.bigLoadErr[id]; err != nil {
		return err
	}
	return e.msgsLoadErr[id]
}

// warnConvLoadFailureLocked 在会话存在但懒载入失败时 warn 留痕（调用方须持 e.mu）：
// 原 convLocked 失败分支多静默返回，读失败被当成「会话已删/已归档」而没有任何日志。
// 会话真不存在（无失败记录）时保持原有静默口径。
func (e *Engine) warnConvLoadFailureLocked(id, site string) {
	if err := e.convReadErrLocked(id); err != nil {
		slog.Warn("会话懒载入失败，跳过"+site, "thread", id, "err", err.Error())
	}
}

// convUnreachableErrLocked 是「取不到该会话」的统一错误构造（调用方须持有 e.mu）：
// 真不存在仍回 404 口径（文案逐字不变）；会话在但大字段/消息流读失败是内部读错，
// 不能伪装成不存在（用户会以为会话被删，且掩盖了存储故障需重试的事实），
// 故显式失败并带 ErrStorage 哨兵（transport 映射 503）与原始原因。
func (e *Engine) convUnreachableErrLocked(id string) error {
	if err := e.bigLoadErr[id]; err != nil {
		return fmt.Errorf("Thread %s 读取失败：状态库大字段载入出错（%v），稍后重试%w", id, err, apicontract.ErrStorage)
	}
	if err := e.msgsLoadErr[id]; err != nil {
		return fmt.Errorf("Thread %s 读取失败：消息流载入出错（%v），稍后重试%w", id, err, apicontract.ErrStorage)
	}
	return fmt.Errorf("Thread %s 不存在%w", id, apicontract.ErrNotFound)
}

// ensureMsgsLocked 保证 id 的消息流已在内存（调用方须持有 e.mu）。
// 未载入时按需读盘填回 Messages，并把已落盘计数校正为实际条数；读失败记入 msgsLoadErr 回 false，
// 下次访问重试读盘（成功即摘除失败记录并校正计数）。
func (e *Engine) ensureMsgsLocked(id string) bool {
	t, isT := e.threads[id]
	s, isS := e.subThreads[id]
	if !isT && !isS {
		return false
	}
	if !e.ensureBigLocked(id) {
		return false
	}
	if e.msgsLoaded[id] {
		return true
	}
	if e.storeDir == "" {
		e.msgsLoaded[id] = true
		delete(e.msgsLoadErr, id)
		return true
	}
	msgs, err := domain.LoadThreadMessages(e.storeDir, id)
	if err != nil {
		// 同一原因只 warn 一次：失败后每次访问都会重试，逐次刷屏会把日志淹掉。
		if prev := e.msgsLoadErr[id]; prev == nil || prev.Error() != err.Error() {
			slog.Warn("Thread 消息懒载入失败", "thread", id, "err", err.Error())
		}
		e.msgsLoadErr[id] = err
		return false
	}
	// 读侧自愈：消息流载入后与轻头 MessageCount 首次同时可得，不符按消息流重算并回写。
	heal := false
	if isT {
		if t.MessageCount != len(msgs) {
			slog.Warn("Thread 消息计数与消息流不符，按消息流重算并回写", "thread", id,
				"messageCount", t.MessageCount, "msgs", len(msgs))
			t.MessageCount = len(msgs)
			heal = true
		}
		t.Messages = msgs
	} else {
		if s.MessageCount != len(msgs) {
			slog.Warn("SubThread 消息计数与消息流不符，按消息流重算并回写", "thread", id,
				"messageCount", s.MessageCount, "msgs", len(msgs))
			s.MessageCount = len(msgs)
			heal = true
		}
		s.Messages = msgs
	}
	e.persisted[id] = len(msgs)
	e.msgsLoaded[id] = true
	delete(e.msgsLoadErr, id)
	if heal {
		e.healCountsLocked(id)
	}
	return true
}

// convLocked 按 ID 取统一句柄（调用方须持有 e.mu）；不存在或消息载入失败回 ok=false。
func (e *Engine) convLocked(id string) (convHandle, bool) {
	if !e.ensureMsgsLocked(id) {
		return convHandle{}, false
	}
	if t, ok := e.threads[id]; ok {
		return convHandle{id: id, kind: t.Kind, msgs: &t.Messages, status: &t.Status, pauseReqd: &t.PauseRequested, preArchive: &t.PreArchiveStatus, archiveID: &t.ArchiveID, summary: &t.Summary, draft: &t.Draft, pending: &t.PendingSteer, recaps: &t.Recaps, ws: t.Workspaces, branchID: t.BranchID, save: func() { e.saveThreadLocked(t) }}, true
	}
	if s, ok := e.subThreads[id]; ok {
		return convHandle{id: id, isSub: true, kind: s.Kind, msgs: &s.Messages, status: &s.Status, pauseReqd: &s.PauseRequested, preArchive: &s.PreArchiveStatus, archiveID: &s.ArchiveID, summary: &s.Summary, draft: &s.Draft, pending: &s.PendingSteer, recaps: &s.Recaps, ws: s.Workspaces, parentID: s.ParentThreadID, branchID: s.BranchID, save: func() { e.saveSubThreadLocked(s) }}, true
	}
	return convHandle{}, false
}

// stampMsg 给消息盖落盘时间章（RFC3339 UTC）：At 已有时不覆盖
// （appendAssistant 先盖章再追加，防止返回值副本丢时间）。
func stampMsg(m domain.Message) domain.Message {
	if m.At == "" {
		m.At = time.Now().UTC().Format(time.RFC3339)
	}
	return m
}

// appendMessageLocked 归档封存守卫 + 追加一条消息 + 落盘（appendToolResult/steer/restart 共用）。
func (e *Engine) appendMessageLocked(h convHandle, m domain.Message) bool {
	if *h.status == domain.StatusArchived {
		return false
	}
	*h.msgs = append(*h.msgs, stampMsg(m))
	h.save()
	return true
}

// threadLock 取单 Thread 串行锁（Thread 与SubThread共用一套锁表，统一 th_ 前缀不区分）。
func (e *Engine) threadLock(id string) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	l, ok := e.locks[id]
	if !ok {
		l = &sync.Mutex{}
		e.locks[id] = l
	}
	return l
}

// repoKey 取同 thread 锁的 key：恒为 thread:ID，彻底忽略 WS。
// 用户已明确选择去共享彻底独立、并发写后果自负：锁只保证同 thread 内
// 并行工具调用互不影响，不跨 thread 共享（同目录多 Thread 不再抢同一把锁）。
func repoKey(_ []domain.Workspace, threadID string) string {
	return "thread:" + threadID
}

// repoLockByKey 按 key 取锁（e.mu 内建锁，不做 IO，可持 e.mu 调）。
// key 即 thread:ID，每 thread 独立一把。
func (e *Engine) repoLockByKey(key string) *sync.RWMutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	l, ok := e.repoLocks[key]
	if !ok {
		l = &sync.RWMutex{}
		e.repoLocks[key] = l
	}
	return l
}

// Interrupt 取消运行：Thread ID 则中断自身及全部SubThread；SubThread ID 则只中断自身。
// Interrupt 不杀 background exec job：bg 不是 turn（其 ctx 由 WithoutCancel 派生），归档与删除才杀（见 ArchiveThread / DeleteThread）。
func (e *Engine) Interrupt(threadID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.threads[threadID]; !ok {
		if _, ok := e.subThreads[threadID]; !ok {
			return fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
		}
	}
	e.cancelDFS(threadID)
	// 清掉的暂停请求当场落盘：崩在「点了暂停又立刻中断」之间时，重启必须按中断语义
	// 走（interrupted → 续跑），而不是拿盘上陈旧的暂停请求把线程落成 paused。
	if err := e.flushStateLocked(); err != nil {
		slog.Warn("中断清暂停请求落盘失败", "thread", threadID, "err", err.Error())
	}
	return nil
}

func (e *Engine) cancelDFS(id string) {
	for _, cid := range e.collectSubtreeLocked(id) {
		// Interrupt/归档/删除都清残留暂停请求（内存快路径 + 落盘字段），避免下次新 turn 一开就撞上旧暂停。
		// 这里只标脏不 flush：调用方（Interrupt 自己 / 归档与删除的 withTxLocked）在同一次提交里落盘。
		e.clearPauseRequestLocked(cid)
		if cancel, ok := e.cancels[cid]; ok {
			cancel()
		}
	}
}

// pauseRequestFieldLocked 读目标会话落盘的暂停请求字段（空=无请求，调用方须持 e.mu）。
// 落盘字段是唯一可跨崩溃存活的真相，内存 pauseReq 只是快路径，两者恒同步写/清。
func (e *Engine) pauseRequestFieldLocked(id string) domain.Status {
	if t, ok := e.threads[id]; ok {
		return t.PauseRequested
	}
	if s, ok := e.subThreads[id]; ok {
		return s.PauseRequested
	}
	return ""
}

// setPauseRequestFieldLocked 把落盘暂停请求字段写成 status（调用方须持 e.mu），回是否真改过。
// 不落盘：写它的调用方要么自己 save（requestPauseLocked），要么在同一次状态变更的 save/事务里带出去。
func (e *Engine) setPauseRequestFieldLocked(id string, status domain.Status) bool {
	if t, ok := e.threads[id]; ok {
		if t.PauseRequested == status {
			return false
		}
		t.PauseRequested = status
		return true
	}
	if s, ok := e.subThreads[id]; ok {
		if s.PauseRequested == status {
			return false
		}
		s.PauseRequested = status
		return true
	}
	return false
}

// clearPauseRequestLocked 作废暂停请求：内存快路径与落盘字段一起清，并标脏（调用方须持 e.mu）。
// 回落盘字段是否真被清过（决定要不要落盘）。自己 flush 会多一次提交，故只标脏——
// 由调用方那次状态变更的同一次 save/事务落盘；没有后续 save 的（Interrupt、runLoop defer）自己补 flush。
func (e *Engine) clearPauseRequestLocked(id string) bool {
	delete(e.pauseReq, id)
	if !e.setPauseRequestFieldLocked(id, "") {
		return false
	}
	e.markConvDirtyLocked(id)
	return true
}

// requestPauseLocked 登记暂停请求并写落盘字段（调用方须持 e.mu）。
// 只登记、不掐在途 provider 流与前台工具：暂停是协作式的，等当前这一步（模型这一轮输出 /
// 工具批次）跑完，由 runLoop 在迭代间隙落盘暂停态——半截思考被 cancel 掐断即丢弃，
// 暂停不该毁掉模型已经想完的内容。手动暂停与系统暂停（Ctrl+C / ta stop / 更新重启收尾）
// 同走此处；唯一的硬停是 Interrupt（cancelDFS）。
// 这里同时写落盘字段（内存快路径只为读快）：用户点了暂停返回 200 时意图已经在盘上，
// 崩溃/强杀后重启由 ResumeInterrupted 按它落态，不会被当成普通 interrupted 自动续跑。
func (e *Engine) requestPauseLocked(id string, status domain.Status) {
	if e.pauseReq == nil {
		e.pauseReq = map[string]domain.Status{}
	}
	e.pauseReq[id] = status
	// 广播唤醒 ask_user 等待者复查暂停态（见 Engine.pauseWake）。
	if e.pauseWake != nil {
		close(e.pauseWake)
		e.pauseWake = make(chan struct{})
	}
	if e.setPauseRequestFieldLocked(id, status) {
		// withTxLocked 内只标脏（SuspendAll 批量请求合成一次提交），外面是一次单点 save。
		if t, ok := e.threads[id]; ok {
			e.saveThreadLocked(t)
		} else if s, ok := e.subThreads[id]; ok {
			e.saveSubThreadLocked(s)
		}
	}
}

// pauseStatus 是 pauseStatusLocked 的自带加锁版本（循环非临界区调用点用）。
func (e *Engine) pauseStatus(id string) domain.Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.pauseStatusLocked(id)
}

// pauseStatusLocked 读暂停请求的目标状态（空=无暂停请求，调用方须持 e.mu）。
// 内存表缺登记（半途崩溃后的新进程）时以落盘字段为准，别让暂停意图被读漏。
func (e *Engine) pauseStatusLocked(id string) domain.Status {
	if status, ok := e.pauseReq[id]; ok {
		return status
	}
	return e.pauseRequestFieldLocked(id)
}

// takePauseLocked 取出并清掉暂停请求（调用方须持 e.mu）。
// 内存与落盘字段一起清，但这里故意不标脏不 flush：紧接着的 finishPausedLocked 把「状态落成
// paused/suspended」与「字段清空」放进同一把锁的同一次 save 落盘——中途被别的 flush 抢先写成
// 「请求已清、状态还在 running」会把用户的暂停意图丢掉（正是本次要修的那类窗口）。
func (e *Engine) takePauseLocked(id string) (domain.Status, bool) {
	status, ok := e.pauseReq[id]
	if !ok {
		// 内存表缺登记而盘字段还在：以落盘字段为准。
		if field := e.pauseRequestFieldLocked(id); field != "" {
			status, ok = field, true
		}
	}
	delete(e.pauseReq, id)
	if ok {
		e.setPauseRequestFieldLocked(id, "")
	}
	return status, ok
}

// PauseThread 请求在边界暂停单个 Thread/SubThread：只登记 paused，不掐在途流/工具，
// 不级联子树（子继续跑，done 落父 WakeQueue 待恢复后消费）；实际落盘由 loop 的迭代间隙消费。
func (e *Engine) PauseThread(threadID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	h, ok := e.convLocked(threadID)
	if !ok {
		return e.convUnreachableErrLocked(threadID)
	}
	if *h.status == domain.StatusArchived {
		return fmt.Errorf("%s%s 已归档，不能暂停%w", h.label(), threadID, apicontract.ErrConflict)
	}
	if !e.running[threadID] || *h.status != domain.StatusRunning {
		return fmt.Errorf("%s%s 未在运行，不能暂停%w", h.label(), threadID, apicontract.ErrConflict)
	}
	e.requestPauseLocked(threadID, domain.StatusPaused)
	return nil
}

// ResumeThread 恢复 paused/suspended 的 Thread/SubThread，起新 turn 续跑（从已落盘历史重建请求）。
func (e *Engine) ResumeThread(threadID string) error {
	e.mu.Lock()
	h, ok := e.convLocked(threadID)
	if !ok {
		err := e.convUnreachableErrLocked(threadID)
		e.mu.Unlock()
		return err
	}
	if *h.status != domain.StatusPaused && *h.status != domain.StatusSuspended {
		e.mu.Unlock()
		return fmt.Errorf("%s%s 状态为 %s，不能恢复%w", h.label(), threadID, *h.status, apicontract.ErrConflict)
	}
	// 恢复会让子单重新占一个 running 位（铁律：同父 ≤4）：满员时直接拒，
	// 校验在动任何状态之前——拒绝不得把 status 置成 running、不得作废残留暂停请求，
	// 也不得留下半改的内存态（下次父下有空位再恢复）。
	if err := e.checkParentRunningSlotLocked(threadID); err != nil {
		e.mu.Unlock()
		slog.Warn("恢复拒绝：同父 running SubThread 已满员", "thread", threadID, "err", err.Error())
		return err
	}
	// 恢复即作废残留暂停请求（内存与落盘字段），随下面 h.save() 同一次落盘出去。
	e.clearPauseRequestLocked(threadID)
	*h.status = domain.StatusRunning
	runCtx, taskID := e.startTurnLocked(context.Background(), threadID)
	h.save()
	e.mu.Unlock()
	slog.Info("恢复暂停 Thread", "thread", threadID, "task", taskID)
	go e.runLoop(runCtx, threadID, taskID)
	return nil
}

// setStatus 置状态并推进该 Thread 的版本（版本随同一次 meta 落盘），返回 (变更前, 变更后) 供事件带出。
// 为什么不先 setStatus 再单独 bump+save：状态一旦可被外部观察到（轮询 GetThread），
// 再多写一次 meta 就会把「终态之后还在写盘」的窗口拉长（测试 TempDir 清理、备份脚本都能撞上）。
// 归档封存（只有 Archive 能解封）时不动状态也不动版本，返回 (0,0)。
func (e *Engine) setStatus(id string, s domain.Status) (base, rev uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.setStatusLocked(id, s)
}

// setStatusLocked 是 setStatus 的已持锁版本（调用方须持 e.mu），供需要把状态变更与另一处
// 改动（如清暂停请求字段）放进同一次 save 的调用方使用（见 finishPausedLocked）。
func (e *Engine) setStatusLocked(id string, s domain.Status) (base, rev uint64) {
	if t, ok := e.threads[id]; ok {
		// 归档封存：只有 Archive 方法能解封，runLoop 成功/失败/取消尾态不得覆盖。
		if t.Status == domain.StatusArchived && s != domain.StatusArchived {
			return 0, 0
		}
		t.Status = s
		base, rev = e.bumpRevLocked(id)
		e.saveThreadLocked(t)
		return base, rev
	}
	if sub, ok := e.subThreads[id]; ok {
		if sub.Status == domain.StatusArchived && s != domain.StatusArchived {
			return 0, 0
		}
		sub.Status = s
		base, rev = e.bumpRevLocked(id)
		e.saveSubThreadLocked(sub)
		return base, rev
	}
	return 0, 0
}

// addUsage 累计用量进 Thread/SubThread 元数据并落盘（多轮 tool 迭代累加）。
// prov.Stream 回调里调（此时未持 e.mu，加锁安全）；失败只 warn 不影响主流程。
// Usage 累加存累计；LastInputTokens 覆盖存当前窗口真值（容量树 Used 与 compact 阈值即读此）；
// LastTPS 覆盖为本次流的输出生成速度（elapsed=调用方自 provStart 的流时长），无输出或无时长不更新。
func (e *Engine) addUsage(id string, u providers.Usage, elapsed time.Duration) {
	if u.InputTokens == 0 && u.OutputTokens == 0 && u.CachedTokens == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if t, ok := e.threads[id]; ok {
		t.Usage.InputTokens += u.InputTokens
		t.Usage.OutputTokens += u.OutputTokens
		t.Usage.CachedTokens += u.CachedTokens
		if u.InputTokens > 0 {
			t.LastInputTokens = u.InputTokens
		}
		if elapsed > 0 && u.OutputTokens > 0 {
			t.Usage.LastTPS = float64(u.OutputTokens) / elapsed.Seconds()
		}
		e.saveThreadLocked(t)
		return
	}
	if s, ok := e.subThreads[id]; ok {
		s.Usage.InputTokens += u.InputTokens
		s.Usage.OutputTokens += u.OutputTokens
		s.Usage.CachedTokens += u.CachedTokens
		if u.InputTokens > 0 {
			s.LastInputTokens = u.InputTokens
		}
		if elapsed > 0 && u.OutputTokens > 0 {
			s.Usage.LastTPS = float64(u.OutputTokens) / elapsed.Seconds()
		}
		e.saveSubThreadLocked(s)
	}
}
