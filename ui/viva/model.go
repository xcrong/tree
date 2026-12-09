// Package viva 是 tree 的 GUI：左树 + 中消息流 + 底输入。
// 本包是唯一可 import viva 的地方；internal/* 永不 import viva（见 AGENTS.md §4）。
package viva

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/codeeditor"
	"github.com/vivaui/viva/ui/markdown"
	"github.com/vivaui/viva/ui/messagescroller"

	enginepkg "github.com/xcrong/tree/internal/engine"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/transport"
)

// RenderedMsg 是消息流中的一行，只读展示。
// Meta 放 usage 小字（tokens/耗时），ToolDone 区分 tool ▶/✓。
type RenderedMsg struct {
	Role     string // user|assistant|tool|reasoning|status
	Text     string
	IsErr    bool
	Meta     string
	ToolDone bool
}

// BranchView 是侧栏展示用的一行。
type BranchView struct {
	ID         string
	Goal       string
	Depth      int // 0/1/2
	Kind       session.SessionKind
	Status     session.Status
	Workspaces int
	CanFork    bool
	// 主页/工作台新增（不动现有字段语义）：
	// ParentID 供 thread 树挂载；HasDiff 供顶栏 Merge 亮灭；
	// WorkspacePath 供会话副标题/项目行/状态栏。
	// 注意：ApplyEvent 补发的行暂无这三者（事件只带 goal），后续迭代补齐。
	ParentID      string
	HasDiff       bool
	WorkspacePath string
}

func viewOf(b session.Branch) BranchView {
	goal := b.Goal
	if goal == "" {
		goal = b.ID
	}
	path := ""
	if len(b.Workspaces) > 0 {
		path = b.Workspaces[0].Path
	}
	return BranchView{
		ID:            b.ID,
		Goal:          goal,
		Depth:         b.Depth,
		Kind:          b.Kind,
		Status:        b.Status,
		Workspaces:    len(b.Workspaces),
		CanFork:       b.CanFork() == nil,
		ParentID:      b.ParentID,
		HasDiff:       len(b.Diff) > 0,
		WorkspacePath: path,
	}
}

// Model 是 GUI 的单一可变状态。page 每帧只读它，点哪改哪；
// 后台事件经 Invalidator.Post 回到 UI 线程再改它，page 内不起 goroutine。
type Model struct {
	mu              sync.Mutex
	engine          transport.Engine
	events          <-chan transport.Event
	unsub           func()
	inv             *app.Invalidator
	branchID        string
	feed            []RenderedMsg
	branches        []BranchView
	allProviders    []providers.CustomProvider // 全量（含 Key 来源，永不进快照/日志）
	providerIDs     []string                   // magpie 优先，供 Choice
	currentProvider string
	currentModel    string
	appliedProvider string
	appliedModel    string
	switcher        *SwitchableProvider
	draft           string
	status          string
	streamBuf       string
	turnStart       time.Time
	lastUsage       providers.Usage
	follow          bool
	scrollOffset    float32
	maxOffset       float32
	toolMode        string // Tool Activity 三档：standard|collapse|latest（见 messages.go）
	page            string // chat|settings

	settingsDefault  string
	settingsMaxSubs  string
	settingsMaxIters string
	newID            string
	newKind          string
	newBaseURL       string
	newModel         string
	newKeyEnv        string
	newKeyFile       string
	newKeyPlain      string
	settingsStatus   string

	// 侧栏树（sidebar.go）：branches → 可见行只在数据/过滤/折叠变化时重建，
	// page 逐帧只读；ui.Tree 虚拟化，禁 Scroll+for。
	tree              ui.TreeState
	sideRows          []sidebarRow
	sideNodeFn        func(int) ui.TreeNode
	sideLabelFn       func(int) string
	sideKind          string
	sideStatus        string
	sideKindApplied   string
	sideStatusApplied string
	sideCollapsed     map[string]bool
	filterOpen        ui.CollapsibleState

	stream     *messagescroller.State
	md         map[int]*markdown.State
	code       map[int]*codeeditor.Editor
	toolOpen   map[int]*ui.CollapsibleState
	toolGroup  map[int]*ui.CollapsibleState // Tool Activity 组，key 取组首 feed 下标
	reasonOpen map[int]*ui.CollapsibleState
	// 事件泵走 ui.Effect（dev/release 双通）：run 阻塞收 events，
	// page 每帧声明 ui.Effect(c, m.pump, m.pumpGen)，Take 到即 Apply
	// 然后 pumpGen++ 重挂。窗口线程外不再起手写 goroutine 碰窗口。
	// viva dev 下裸 Invalidator.Post 回调永不执行，故泵不再用 Post。
	pump      *ui.EffectState[transport.Event, int]
	pumpGen   int
	pumpArmed bool
	pumpOnce  sync.Once
	stopOnce  sync.Once
}

// NewModel 组装 GUI 状态。root 为 Depth0 根筐（只展示不跑 LLM），
// chat 为 Engine 建好的 Depth1 会话分支（输入发往这里）。
// events 为 Engine.Subscribe() 建好的订阅通道，泵的 run 阻塞收它
// （select ctx.Done 收尾，不轮询）；OnClosed 经 StopEventPump 退订。
func NewModel(engine transport.Engine, root, chat session.Branch, provs []providers.CustomProvider, current string, events <-chan transport.Event) *Model {
	m := &Model{
		engine:           engine,
		events:           events,
		branchID:         chat.ID,
		branches:         []BranchView{viewOf(root), viewOf(chat)},
		allProviders:     append([]providers.CustomProvider(nil), provs...),
		currentProvider:  current,
		status:           "idle",
		follow:           true,
		toolMode:         toolModeStandard,
		page:             "chat",
		md:               map[int]*markdown.State{},
		code:             map[int]*codeeditor.Editor{},
		toolOpen:         map[int]*ui.CollapsibleState{},
		toolGroup:        map[int]*ui.CollapsibleState{},
		reasonOpen:       map[int]*ui.CollapsibleState{},
		settingsDefault:  current,
		settingsMaxSubs:  "4",
		settingsMaxIters: strconv.Itoa(enginepkg.DefaultMaxIters),
		newKind:          string(providers.KindResponses),
	}
	m.providerIDs = orderedProviderIDs(provs)
	if cp, err := providers.Find(provs, current); err == nil {
		m.currentModel = cp.Model
	}
	m.appliedProvider = m.currentProvider
	m.appliedModel = m.currentModel
	if m.settingsDefault == "" && len(m.providerIDs) > 0 {
		m.settingsDefault = m.providerIDs[0]
	}
	m.stream = &messagescroller.State{}
	m.stream.OnScroll = func(offset float32) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.scrollOffset = offset
		m.follow = false
	}
	// 事件泵：一次只取一条，Take 后 page 侧 pumpGen++ 重挂取下一条。
	// run 只阻塞收 NewModel 传入的订阅通道，不轮询，不碰 C/Box/Page。
	ch := events
	m.pump = ui.NewEffectKeyed[transport.Event, int](func(ctx context.Context, _ int) (transport.Event, error) {
		if ch == nil {
			<-ctx.Done()
			return transport.Event{}, ctx.Err()
		}
		select {
		case <-ctx.Done():
			return transport.Event{}, ctx.Err()
		case ev, ok := <-ch:
			if !ok {
				<-ctx.Done()
				return transport.Event{}, ctx.Err()
			}
			return ev, nil
		}
	})
	// 侧栏树：过滤默认全量、过滤行默认展开；TreeState 的 Node/Label/Key
	// 存成方法值一次（逐帧取方法值会分配），再按初始 root+chat 重建可见行；
	// 后续 SetBranches/ApplyEvent 各自补齐。
	m.sideKind, m.sideKindApplied = "all", "all"
	m.sideStatus, m.sideStatusApplied = "all", "all"
	m.filterOpen.Open = true
	m.sideNodeFn, m.sideLabelFn = m.sidebarNode, m.sidebarLabel
	m.tree.Key = m.sidebarKey
	m.tree.Label = m.sideLabelFn
	m.tree.Node = m.sideNodeFn
	m.rebuildSideRowsLocked()
	return m
}

// SetBranches 用恢复后的全量分支重建侧栏：root 首行 + 其余按传入序。
// NewModel 签名不动（多处单测在用），main 在 LoadBranches 后调一次补齐侧栏。
func (m *Model) SetBranches(root session.Branch, all []session.Branch) {
	m.mu.Lock()
	defer m.mu.Unlock()
	views := make([]BranchView, 0, len(all)+1)
	views = append(views, viewOf(root))
	for _, b := range all {
		views = append(views, viewOf(b))
	}
	m.branches = views
	m.rebuildSideRowsLocked()
}

// HydrateFeedFromBranch 把已恢复的 Engine 分支历史回填进消息流。
// Engine.Messages 是唯一真相（user/assistant/tool 全在），Model.feed 只是展示。
// 重启前 feed 只活在内存，重启后必须重放一次，否则侧栏有分支、聊天是空的。
// 口径对齐 ApplyEvent：user/assistant 正文进 feed，tool 只留名字行（ToolDone=true），
// toolresult 输出不进 feed（live 时也不展示），reasoning 进 reasoning 行。
func (m *Model) HydrateFeedFromBranch(b session.Branch) {
	m.mu.Lock()
	defer m.mu.Unlock()
	feed := make([]RenderedMsg, 0, len(b.Messages))
	for _, msg := range b.Messages {
		switch msg.Role {
		case "user":
			var texts []string
			for _, blk := range msg.Blocks {
				if blk.Kind == "text" && strings.TrimSpace(blk.Text) != "" {
					texts = append(texts, blk.Text)
				}
			}
			if joined := strings.Join(texts, "\n"); strings.TrimSpace(joined) != "" {
				feed = append(feed, RenderedMsg{Role: "user", Text: joined})
			}
		case "assistant":
			var texts, reasonings []string
			for _, blk := range msg.Blocks {
				switch blk.Kind {
				case "text":
					if strings.TrimSpace(blk.Text) != "" {
						texts = append(texts, blk.Text)
					}
				case "reasoning":
					if strings.TrimSpace(blk.Text) != "" {
						reasonings = append(reasonings, blk.Text)
					}
				case "toolcall":
					name := blk.Name
					if name == "" {
						name = "tool"
					}
					feed = append(feed, RenderedMsg{Role: "tool", Text: name, ToolDone: true})
				}
			}
			if joined := strings.Join(reasonings, "\n"); strings.TrimSpace(joined) != "" {
				feed = append(feed, RenderedMsg{Role: "reasoning", Text: joined})
			}
			if joined := strings.Join(texts, "\n"); strings.TrimSpace(joined) != "" {
				feed = append(feed, RenderedMsg{Role: "assistant", Text: joined})
			}
		case "tool":
			// toolresult 输出 live 时也不进 feed，这里跳过，只保留 toolcall 行已展示的名字。
			// 失败也一样，避免重启后刷屏。
		default:
			// 未知 Role 宁可展示原文也不丢：兜底找 text 块。
			var texts []string
			for _, blk := range msg.Blocks {
				if blk.Kind == "text" && strings.TrimSpace(blk.Text) != "" {
					texts = append(texts, blk.Text)
				}
			}
			if joined := strings.Join(texts, "\n"); strings.TrimSpace(joined) != "" {
				feed = append(feed, RenderedMsg{Role: msg.Role, Text: joined})
			}
		}
	}
	m.feed = feed
	m.follow = true
}

// orderedProviderIDs 把 magpie 放首位，其余按原序。
func orderedProviderIDs(provs []providers.CustomProvider) []string {
	var out []string
	for _, p := range provs {
		if p.ID == "magpie" {
			out = append(out, p.ID)
		}
	}
	for _, p := range provs {
		if p.ID == "magpie" {
			continue
		}
		out = append(out, p.ID)
	}
	return out
}

// Page 是窗口的声明：左树 + 中内容（对话/设置） + 底输入。
// Theme 跟 PageConfig.Theme（nil 则跟系统），全程只用 c.Theme() tokens。
// 事件泵走 ui.Effect（dev/release 双通）：先声明再 Take，拿到即 Apply。
func (m *Model) Page(c ui.C) {
	m.pumpTick(c)
	if ui.Shortcut(c, ui.Primary, "enter") {
		m.sendDraft()
	}
	ui.Row(c).Fill().Children(func() {
		m.sidebar(c)
		ui.Column(c).Grow(1).Children(func() {
			m.topbar(c)
			if m.activePage() == "settings" {
				m.settings(c)
			} else {
				m.messages(c)
				m.chat(c)
			}
		})
	})
	// Choice/TextField 在本帧声明即写值；收尾统一对账，热切换 provider。
	m.applyProviderChangeIfNeeded()
}

func (m *Model) activePage() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.page == "settings" {
		return "settings"
	}
	return "chat"
}

// PagePtr 供 Tabs 绑定，声明即写值。
func (m *Model) PagePtr() *string { return &m.page }

// Messages 拷贝当前消息（page 逐帧读）。
func (m *Model) Messages() []RenderedMsg {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]RenderedMsg(nil), m.feed...)
}

// StreamingText 拷贝当前流式增量（打字机行用，不进 feed）。
func (m *Model) StreamingText() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.streamBuf
}

// Branches 拷贝侧栏分支（page 逐帧读）。
func (m *Model) Branches() []BranchView {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]BranchView(nil), m.branches...)
}

// ActiveBranchID 是输入发往的分支。
func (m *Model) ActiveBranchID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.branchID
}

// DraftPtr 供 TextField 绑定（IME 原生）。
func (m *Model) DraftPtr() *string { return &m.draft }

// ToolModePtr 供 Tool Activity 三档 Choice 绑定，声明即写值。
func (m *Model) ToolModePtr() *string { return &m.toolMode }

// ProviderIDs 是配置里的供应商 ID（magpie 优先）。
func (m *Model) ProviderIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.providerIDs...)
}

// CurrentProviderPtr 供 Choice 绑定，声明即写值。
func (m *Model) CurrentProviderPtr() *string { return &m.currentProvider }

// CurrentModelPtr 供 composer 模型文本绑定，声明即写值。
func (m *Model) CurrentModelPtr() *string { return &m.currentModel }

// StatusLine 是顶栏状态。
func (m *Model) StatusLine() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

// UsageLine 是顶栏 usage 小字（tokens/耗时）。
func (m *Model) UsageLine() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return formatUsage(m.lastUsage, time.Since(m.turnStart), m.turnStart)
}

func (m *Model) setStatus(s string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status = s
}

// AttachSwitcher 接上热切换外壳（main 组装时调一次，测试可不调）。
func (m *Model) AttachSwitcher(s *SwitchableProvider) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.switcher = s
}

// SetUnsubscribe 登记泵的退订（main 在 OnClosed 里调 StopEventPump）。
func (m *Model) SetUnsubscribe(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unsub = fn
}

// applyProviderChangeIfNeeded 对账 Choice/模型文本的本帧写入：
// 变化则 Build+Swap 热生效，不断事件泵；失败回滚并置状态。
// 只在 UI 线程（Page 尾）调用。
func (m *Model) applyProviderChangeIfNeeded() {
	m.mu.Lock()
	cur, mod := m.currentProvider, strings.TrimSpace(m.currentModel)
	appliedID, appliedModel := m.appliedProvider, m.appliedModel
	all := append([]providers.CustomProvider(nil), m.allProviders...)
	sw := m.switcher
	m.mu.Unlock()
	if cur == "" || (cur == appliedID && mod == appliedModel) {
		return
	}
	cp, err := providers.Find(all, cur)
	if err != nil {
		m.mu.Lock()
		m.currentProvider = appliedID
		m.status = "未知供应商：" + cur
		m.mu.Unlock()
		return
	}
	if mod != "" {
		cp.Model = mod
	}
	built, berr := cp.Build(nil)
	if berr != nil {
		slog.Warn("供应商切换构建失败", "id", cp.ID, "err", logging.ErrText(berr, 300))
		m.mu.Lock()
		m.currentProvider = appliedID
		m.currentModel = appliedModel
		m.status = "供应商切换失败：" + logging.ErrText(berr, 200)
		m.mu.Unlock()
		return
	}
	if sw != nil {
		sw.Swap(built, cp.ID, cp.Model)
	}
	// 脱敏日志：Redacted 永不含明文。
	slog.Info("供应商已切换", "info", cp.Redacted())
	m.mu.Lock()
	m.appliedProvider = cp.ID
	m.appliedModel = cp.Model
	m.currentModel = cp.Model
	m.status = "供应商：" + cp.ID + " · " + cp.Model
	m.mu.Unlock()
}

// SwitchProvider 供 headless/外部直接切换（Choice 的等价物）：
// 只改 Model.currentProvider/currentModel + 重建引用，热生效，不断泵。
func (m *Model) SwitchProvider(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("供应商 ID 为空")
	}
	m.mu.Lock()
	all := append([]providers.CustomProvider(nil), m.allProviders...)
	sw := m.switcher
	m.mu.Unlock()
	cp, err := providers.Find(all, id)
	if err != nil {
		return err
	}
	built, berr := cp.Build(nil)
	if berr != nil {
		return berr
	}
	if sw != nil {
		sw.Swap(built, cp.ID, cp.Model)
	}
	slog.Info("供应商已切换", "info", cp.Redacted())
	m.mu.Lock()
	m.currentProvider = cp.ID
	m.currentModel = cp.Model
	m.appliedProvider = cp.ID
	m.appliedModel = cp.Model
	m.status = "供应商：" + cp.ID + " · " + cp.Model
	m.mu.Unlock()
	return nil
}

// Send 把一行输入发往 Engine：先乐观落本地，再调 Prompt。
func (m *Model) Send(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	m.mu.Lock()
	branchID := m.branchID
	m.feed = append(m.feed, RenderedMsg{Role: "user", Text: text})
	m.follow = true
	m.turnStart = time.Now()
	m.lastUsage = providers.Usage{}
	m.mu.Unlock()
	if _, err := m.engine.Prompt(context.Background(), branchID, text); err != nil {
		slog.Warn("发送失败", "branch", branchID, "textLen", len(text), "err", logging.ErrText(err, 500))
		m.mu.Lock()
		m.feed = append(m.feed, RenderedMsg{Role: "status", Text: "发送失败：" + err.Error(), IsErr: true})
		m.status = "发送失败"
		m.mu.Unlock()
		return err
	}
	slog.Info("发送已受理", "branch", branchID, "textLen", len(text))
	m.setStatus("running…")
	return nil
}

func (m *Model) sendDraft() {
	m.mu.Lock()
	text := strings.TrimSpace(m.draft)
	m.draft = ""
	m.mu.Unlock()
	if text == "" {
		return
	}
	if err := m.Send(text); err != nil {
		m.setStatus("发送失败：" + err.Error())
	}
}

// isTerminal 终端事件永不丢：completed/failed/interrupted。
func isTerminal(ev transport.Event) bool {
	return ev.Type == transport.EventBranchCompleted ||
		ev.Type == transport.EventBranchFailed ||
		ev.Type == transport.EventBranchInterrupted
}

// ApplyEvent 把一条 Engine 事件并入展示状态，只在 UI 线程调用。
func (m *Model) ApplyEvent(ev transport.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch ev.Type {
	case transport.EventBranchCreated:
		goal, _ := ev.Payload.(string)
		if goal == "" {
			goal = ev.BranchID
		}
		m.branches = append(m.branches, BranchView{
			ID: goalID(ev.BranchID, goal), Goal: goal,
			Depth: 1, Kind: session.KindWorker,
			Status:     session.StatusPending,
			Workspaces: 1, CanFork: true,
		})
		// 事件只带 goal，没有 ParentID/Workspace 路径：行先按 Depth1 挂在
		// 最近的上级下（rebuild 里有兜底），后续迭代补齐字段。
		m.rebuildSideRowsLocked()
		m.status = "新分支：" + goal
	case transport.EventTurnStarted:
		m.status = "running…"
		m.turnStart = time.Now()
		m.lastUsage = providers.Usage{}
	case transport.EventTaskUpdated:
		switch p := ev.Payload.(type) {
		case providers.StreamEvent:
			switch p.Type {
			case "usage":
				m.lastUsage = p.Usage
			case "tool_args_delta", "done":
				// 工具参数增量不进正文，done 无文本。
			default:
				m.streamBuf += p.Text
			}
		case string:
			if p != "" {
				if m.streamBuf != "" {
					m.streamBuf += "\n"
				}
				m.streamBuf += p
			}
		}
		m.status = "running…"
	case transport.EventToolStarted:
		m.flushStreamLocked()
		name, _ := ev.Payload.(string)
		if name == "" {
			name = "tool"
		}
		m.feed = append(m.feed, RenderedMsg{Role: "tool", Text: name})
		m.status = "running tool: " + name
		if m.follow {
			m.scrollOffset = m.maxOffset
		}
	case transport.EventToolFinished:
		m.markLastToolDoneLocked()
		m.status = "running…"
	case transport.EventBranchCompleted:
		// 全量文本优先：Payload 是 runLoop 的权威 msg.Text()，
		// 流式增量丢包时仍能显示完整回包，避免只剩半截 streamBuf。
		full, _ := ev.Payload.(string)
		var text string
		if strings.TrimSpace(full) != "" {
			text = full
			m.streamBuf = ""
		} else {
			text = m.streamBuf
			m.streamBuf = ""
		}
		if strings.TrimSpace(text) != "" {
			m.feed = append(m.feed, RenderedMsg{
				Role: "assistant", Text: text,
				Meta: formatUsage(m.lastUsage, time.Since(m.turnStart), m.turnStart),
			})
		}
		m.status = "idle"
		m.setBranchStatusLocked(ev.BranchID, session.StatusSucceeded)
		if m.follow {
			m.scrollOffset = m.maxOffset
		}
	case transport.EventBranchFailed:
		m.flushStreamLocked()
		msg := "分支失败"
		if s, ok := ev.Payload.(string); ok && strings.TrimSpace(s) != "" {
			msg = s
		}
		m.feed = append(m.feed, RenderedMsg{Role: "status", Text: msg, IsErr: true})
		m.status = "failed"
		m.setBranchStatusLocked(ev.BranchID, session.StatusFailed)
	case transport.EventBranchInterrupted:
		m.flushStreamLocked()
		m.status = "interrupted"
		m.setBranchStatusLocked(ev.BranchID, session.StatusCancelled)
	}
}

// formatUsage usage 小字：无数据时空串；只记 tokens 数与耗时，不记正文/Key。
func formatUsage(u providers.Usage, elapsed time.Duration, start time.Time) string {
	if start.IsZero() {
		return ""
	}
	if u.InputTokens == 0 && u.OutputTokens == 0 && elapsed <= 0 {
		return ""
	}
	el := ""
	if elapsed > 0 {
		el = " · " + elapsed.Round(100*time.Millisecond).String()
	}
	return fmt.Sprintf("in %d / out %d%s", u.InputTokens, u.OutputTokens, el)
}

func goalID(id, goal string) string {
	if id != "" {
		return id
	}
	return goal
}

func (m *Model) flushStream() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.flushStreamLocked()
}

func (m *Model) flushStreamLocked() {
	if m.streamBuf == "" {
		return
	}
	m.feed = append(m.feed, RenderedMsg{Role: "assistant", Text: m.streamBuf})
	m.streamBuf = ""
	if m.follow {
		m.scrollOffset = m.maxOffset
	}
}

func (m *Model) markLastToolDoneLocked() {
	for i := len(m.feed) - 1; i >= 0; i-- {
		if m.feed[i].Role == "tool" && !m.feed[i].ToolDone {
			m.feed[i].ToolDone = true
			return
		}
	}
}

func (m *Model) setBranchStatusLocked(id string, s session.Status) {
	changed := false
	for i := range m.branches {
		if m.branches[i].ID == id {
			m.branches[i].Status = s
			changed = true
		}
	}
	// 状态过滤按 Status 取舍行，状态一变可见行就得重拍。
	if changed {
		m.rebuildSideRowsLocked()
	}
}

// pumpTick 是事件泵在窗口线程的一半：声明 Effect 等一条事件，
// Take 到即在窗口线程 ApplyEvent 然后 pumpGen++ 重挂取下一条。
// Effect 结果落地自带重绘，viva dev（reload worker）/release 双通。
// 未经 StartEventPump 武装时直接返回，兼容只用 ApplyEvent 的旧单测。
func (m *Model) pumpTick(c ui.C) {
	m.mu.Lock()
	armed := m.pumpArmed
	pump := m.pump
	gen := m.pumpGen
	m.mu.Unlock()
	if !armed || pump == nil {
		return
	}
	ui.Effect(c, pump, gen)
	ev, err, ok := pump.Take()
	if !ok {
		return
	}
	if err == nil {
		if isTerminal(ev) {
			slog.Info("应用终端事件", "type", string(ev.Type), "branch", ev.BranchID, "task", ev.TaskID)
		}
		m.ApplyEvent(ev)
	}
	m.mu.Lock()
	if m.pumpGen == gen {
		m.pumpGen++
	}
	m.mu.Unlock()
}

// StartEventPump 武装 Effect 事件泵：仅置位，窗口线程的 pumpTick
// 负责声明 ui.Effect(c, m.pump, m.pumpGen) 并 Take 后 Apply。
// 本函数内不再起手写 goroutine 碰窗口，dev 下 Post 不可用问题即消失。
// 由 main 调用一次，page 内不另起；语义上仍与 StopEventPump 配对。
func (m *Model) StartEventPump(inv *app.Invalidator) {
	m.mu.Lock()
	if m.events == nil || m.pump == nil {
		m.mu.Unlock()
		return
	}
	if inv != nil {
		m.inv = inv
	}
	m.mu.Unlock()
	m.pumpOnce.Do(func() {
		m.mu.Lock()
		m.pumpArmed = true
		m.mu.Unlock()
	})
}

// StopEventPump 与 StartEventPump 配对：viva dev 热重载换 worker 时退订，
// 关闭订阅通道让 Effect 的 run 看到 closed 后随窗口 ctx 收尾，
// 避免泄漏与重复投递。
func (m *Model) StopEventPump() {
	m.stopOnce.Do(func() {
		m.mu.Lock()
		fn := m.unsub
		m.mu.Unlock()
		if fn != nil {
			fn()
		}
	})
}
