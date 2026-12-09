// Package viva 是 tree 的 GUI：左树 + 中消息流 + 底输入。
// 本包是唯一可 import viva 的地方；internal/* 永不 import viva（见 AGENTS.md §4）。
package viva

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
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
	DiffText      string // Branch.Diff 原样（改动区底稿，无则空）
	WorkspacePath string
	// WS 是新建分支按行取工作区的全量（Repo/Scope/ReadOnly 都在内）：
	// 侧栏“新建”按当前行 Workspace 调 CreateBranch，避免只带 Path 丢约束。
	// ApplyEvent 补发的行暂无（事件只带 goal），后续迭代补齐。
	WS []session.Workspace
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
		DiffText:      string(b.Diff),
		WorkspacePath: path,
		WS:            append([]session.Workspace(nil), b.Workspaces...),
	}
}

// DisplayPath 展示用路径：WorkspacePath 存绝对不变（供逻辑），展示层用此 helper
// （~缩写 + 长路径取尾两级，不泄露 /Users/... 全路径）。
func (v BranchView) DisplayPath() string { return displayPath(v.WorkspacePath) }

// displayPath 把绝对路径转展示短径：~缩写家目录，长路径取尾两级（…/parent/name）。
// 空串回空；逻辑层仍用绝对路径，只展示层调用。
func displayPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if p == home {
			return "~"
		}
		if strings.HasPrefix(p, home+string(os.PathSeparator)) {
			p = "~" + strings.TrimPrefix(p, home)
		}
	}
	trim := strings.TrimSuffix(p, string(os.PathSeparator))
	parts := strings.Split(trim, string(os.PathSeparator))
	// 前导 / 或 ~ 占一段：总段数>4（或有效段>3）即算长路径，取尾两级。
	nonEmpty := 0
	for _, part := range parts {
		if part != "" {
			nonEmpty++
		}
	}
	if len(parts) > 4 || nonEmpty > 3 {
		tail := parts[len(parts)-2:]
		return "…" + string(os.PathSeparator) + filepath.Join(tail...)
	}
	return p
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
	// showArchived 侧栏是否显示已归档（默认隐藏）：Checkbox 声明即写值，
	// 收尾对账重建可见行；SetBranches 传全量，隐藏只在 rebuild 过滤。
	showArchived        bool
	showArchivedApplied bool
	sideCollapsed       map[string]bool
	filterOpen          ui.CollapsibleState

	stream     *messagescroller.State
	md         map[int]*markdown.State
	code       map[int]*codeeditor.Editor
	toolOpen   map[int]*ui.CollapsibleState
	toolGroup  map[int]*ui.CollapsibleState // Tool Activity 组，key 取组首 feed 下标
	reasonOpen map[int]*ui.CollapsibleState
	// 中央记录 editor（只读先行）：内容是 active 分支会话记录，来源即 feed。
	// feed 仍是唯一真相展示（Hydrate 回填含重启历史），record 只做文本呈现；
	// 分支切换经 feeds 换 feed，下帧 editor 跟着换。单 editor 常驻 model（指针稳定，
	// View 后不拷贝），只在窗口线程碰 Snapshot。
	record     *codeeditor.Editor
	feeds      map[string][]RenderedMsg // branchID → 该分支 feed（含回填+live），active 即 m.feed
	centerTab  string                   // 中央 tab：files|record|bubbles，默认 files
	feedBranch string                   // m.feed 当前归属的分支（切分支时换 feed 用）
	// 中央文件 tab（默认）：files[branchID] 存该分支工作区文件快照（元数据+选中+缓存），
	// 切分支经 syncActiveFile 换文件（不另调 Engine）。单 editor/diff 常驻 model（指针稳定）。
	files         map[string]fileState
	fileEditor    *codeeditor.Editor
	fileDiff      *codeeditor.Diff
	fileDiffPlain *codeeditor.Editor // 非 unified 审计 JSON 可读文本走 View（plain），与 DiffView 二选一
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
		status:           "空闲",
		follow:           true,
		toolMode:         toolModeStandard,
		page:             "chat",
		md:               map[int]*markdown.State{},
		code:             map[int]*codeeditor.Editor{},
		toolOpen:         map[int]*ui.CollapsibleState{},
		toolGroup:        map[int]*ui.CollapsibleState{},
		reasonOpen:       map[int]*ui.CollapsibleState{},
		record:           &codeeditor.Editor{},
		feeds:            map[string][]RenderedMsg{},
		centerTab:        centerTabFiles,
		feedBranch:       chat.ID,
		files:            map[string]fileState{},
		fileEditor:       &codeeditor.Editor{},
		fileDiff:         &codeeditor.Diff{},
		fileDiffPlain:    &codeeditor.Editor{},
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
// 另把各分支 Messages 按 Hydrate 同口径预填 feeds[ID]：中央 editor 切分支即换，
// 不另调 Engine。active 的 m.feed 本次不动，等 Hydrate 覆盖（main 紧随调一次）。
// 另补 files 元数据（Dir/ReadOnly/HasDiff/DiffText，选中与缓存保留）：中央文件切分支即换。
func (m *Model) SetBranches(root session.Branch, all []session.Branch) {
	m.mu.Lock()
	defer m.mu.Unlock()
	views := make([]BranchView, 0, len(all)+1)
	views = append(views, viewOf(root))
	for _, b := range all {
		views = append(views, viewOf(b))
	}
	m.branches = views
	if m.feeds == nil {
		m.feeds = map[string][]RenderedMsg{}
	}
	for _, b := range all {
		if b.ID == "" {
			continue
		}
		m.feeds[b.ID] = feedFromBranch(b)
	}
	if m.files == nil {
		m.files = map[string]fileState{}
	}
	for _, b := range append([]session.Branch{root}, all...) {
		if b.ID == "" {
			continue
		}
		meta := fileEntryFor(viewOf(b))
		if ent, ok := m.files[b.ID]; ok && ent.Dir == meta.Dir {
			ent.ReadOnly = meta.ReadOnly
			ent.HasDiff = meta.HasDiff
			ent.DiffText = meta.DiffText
			m.files[b.ID] = ent
		} else if _, ok := m.files[b.ID]; !ok {
			m.files[b.ID] = meta
		} else {
			m.files[b.ID] = meta
		}
	}
	// active 若已有 live 增量（Send 乐观行）则保留：只在 feeds 缺 active 时补空。
	if _, ok := m.feeds[m.branchID]; !ok {
		m.feeds[m.branchID] = append([]RenderedMsg(nil), m.feed...)
	}
	m.rebuildSideRowsLocked()
}

// feedFromBranch 是 Hydrate/ SetBranches 共用的回填口径：Engine.Messages 是唯一真相，
// Model.feed 只是展示。user/assistant 正文进 feed，tool 只留名字行（ToolDone=true），
// toolresult 输出不进 feed（live 时也不展示），reasoning 进 reasoning 行。
func feedFromBranch(b session.Branch) []RenderedMsg {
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
	return feed
}

// HydrateFeedFromBranch 把已恢复的 Engine 分支历史回填进消息流。
// Engine.Messages 是唯一真相（user/assistant/tool 全在），Model.feed 只是展示。
// 重启前 feed 只活在内存，重启后必须重放一次，否则侧栏有分支、聊天是空的。
// 口径见 feedFromBranch；另同步 feeds[ID]，中央 editor 下帧即换。
// 另同步 files[ID] 元数据（选中与缓存保留），中央文件下帧经 syncActiveFile 即换。
func (m *Model) HydrateFeedFromBranch(b session.Branch) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.feed = feedFromBranch(b)
	if m.feeds == nil {
		m.feeds = map[string][]RenderedMsg{}
	}
	if b.ID != "" {
		m.feeds[b.ID] = append([]RenderedMsg(nil), m.feed...)
		// Hydrate 即切到该分支的 feed（main 启动恢复 active 用）。
		m.branchID = b.ID
		m.feedBranch = b.ID
		if m.files == nil {
			m.files = map[string]fileState{}
		}
		meta := fileEntryFor(viewOf(b))
		if ent, ok := m.files[b.ID]; ok && ent.Dir == meta.Dir {
			ent.ReadOnly = meta.ReadOnly
			ent.HasDiff = meta.HasDiff
			ent.DiffText = meta.DiffText
			m.files[b.ID] = ent
		} else if _, ok := m.files[b.ID]; !ok {
			m.files[b.ID] = meta
		} else {
			m.files[b.ID] = meta
		}
	}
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
// 中央默认是工作区文件（files.go），记录/气泡退为次 tab（record/messages 口径不动）。
// Theme 跟 PageConfig.Theme（nil 则跟系统），全程只用 c.Theme() tokens。
// 事件泵走 ui.Effect（dev/release 双通）：先声明再 Take，拿到即 Apply。
func (m *Model) Page(c ui.C) {
	m.pumpTick(c)
	if ui.Shortcut(c, ui.Primary, "enter") {
		m.sendDraft()
	}
	// 分支切换跟换 feed+文件：enterBranch 只改 branchID（messages.go 不动），
	// 这里按 branchID 切 feed（feeds 预填自 SetBranches/Hydrate）与文件
	// （files 预填自 SetBranches/Hydrate），文件/记录/气泡三者同生效。
	m.syncActiveFeed()
	m.syncActiveFile()
	ui.Row(c).Fill().Children(func() {
		m.sidebar(c)
		ui.Column(c).Grow(1).Children(func() {
			m.topbar(c)
			if m.activePage() == "settings" {
				m.settings(c)
			} else {
				m.centerTabs(c)
				switch m.activeCenter() {
				case centerTabBubbles:
					m.messages(c)
				case centerTabRecord:
					m.recordView(c)
				default:
					m.fileView(c)
				}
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
// 已归档分支禁发：active 已归档直接拒（Engine.Prompt 同口径双保险）。
// feed 与 feeds[active] 同步，中央 editor 下帧即见。
func (m *Model) Send(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	m.mu.Lock()
	branchID := m.branchID
	for _, b := range m.branches {
		if b.ID == branchID && b.Status == session.StatusArchived {
			m.mu.Unlock()
			m.setStatus("已归档，取消归档后可发")
			return fmt.Errorf("分支 %s 已归档，取消归档后可发", branchID)
		}
	}
	m.feed = append(m.feed, RenderedMsg{Role: "user", Text: text})
	m.syncFeedsLocked()
	m.follow = true
	m.turnStart = time.Now()
	m.lastUsage = providers.Usage{}
	m.mu.Unlock()
	if _, err := m.engine.Prompt(context.Background(), branchID, text); err != nil {
		slog.Warn("发送失败", "branch", branchID, "textLen", len(text), "err", logging.ErrText(err, 500))
		m.mu.Lock()
		m.feed = append(m.feed, RenderedMsg{Role: "status", Text: "发送失败：" + err.Error(), IsErr: true})
		m.syncFeedsLocked()
		m.status = "发送失败"
		m.mu.Unlock()
		return err
	}
	slog.Info("发送已受理", "branch", branchID, "textLen", len(text))
	m.setStatus("运行中…")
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

// createBranchFrom 按行工作区新建顶层会话：调 Engine.CreateBranch，
// 侧栏补行并切 active + 回填（新分支消息为空，回填即清空 feed）。
// WS 为空回退首路径，仍为空回退 active 行，仍无传 nil（Engine 照收）。
// 事件泵稍后也会送 branch.created，ApplyEvent 同 ID 幂等不重行。
func (m *Model) createBranchFrom(v BranchView) {
	ws := append([]session.Workspace(nil), v.WS...)
	if len(ws) == 0 {
		if v.WorkspacePath != "" {
			ws = []session.Workspace{{Path: v.WorkspacePath}}
		} else {
			m.mu.Lock()
			for _, b := range m.branches {
				if b.ID == m.branchID && len(b.WS) > 0 {
					ws = append([]session.Workspace(nil), b.WS...)
					break
				}
			}
			m.mu.Unlock()
		}
	}
	goal := "新会话 " + time.Now().Format("15:04:05")
	nb := m.engine.CreateBranch(context.Background(), goal, ws)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files == nil {
		m.files = map[string]fileState{}
	}
	if _, ok := m.files[nb.ID]; !ok {
		m.files[nb.ID] = fileEntryFor(viewOf(nb))
	}
	for _, b := range m.branches {
		if b.ID == nb.ID {
			m.branchID = nb.ID
			m.feed = nil
			m.follow = true
			m.status = "新分支：" + nb.Goal
			m.rebuildSideRowsLocked()
			return
		}
	}
	m.branches = append(m.branches, viewOf(nb))
	m.branchID = nb.ID
	m.feed = nil
	m.follow = true
	m.status = "新分支：" + nb.Goal
	m.rebuildSideRowsLocked()
}

// deleteBranch 删分支：Engine 删 map+文件+父摘除，侧栏摘行。
// 删的是 active 则切到首个非归档 Depth>0 分支（没有则根筐）并清空 feed
// （transport 最小接口无 GetBranch，历史回填待后续迭代，重启后对齐）。
func (m *Model) deleteBranch(id string) {
	goal := id
	m.mu.Lock()
	for _, b := range m.branches {
		if b.ID == id {
			goal = b.Goal
			break
		}
	}
	m.mu.Unlock()
	if err := m.engine.DeleteBranch(id); err != nil {
		m.mu.Lock()
		m.status = "删除失败：" + err.Error()
		m.mu.Unlock()
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := make([]BranchView, 0, len(m.branches))
	for _, b := range m.branches {
		if b.ID != id {
			kept = append(kept, b)
		}
	}
	m.branches = kept
	if m.files != nil {
		delete(m.files, id)
	}
	m.rebuildSideRowsLocked()
	if m.branchID == id {
		next := ""
		for _, b := range m.branches {
			if b.Depth > 0 && b.Status != session.StatusArchived {
				next = b.ID
				break
			}
		}
		if next == "" {
			for _, b := range m.branches {
				if b.Depth == 0 {
					next = b.ID
					break
				}
			}
		}
		if next != "" {
			m.branchID = next
		}
		m.feed = nil
		m.follow = true
		m.status = "已删分支 " + goal + "，已切走"
		return
	}
	m.status = "已删分支 " + goal
}

// archiveBranch 归档/取消归档：Engine 标状态，侧栏改状态重建
// （默认隐藏/勾选后显现）。归档不断 active（Send 会拦），取消后即恢复。
func (m *Model) archiveBranch(id string, archived bool) {
	if err := m.engine.ArchiveBranch(id, archived); err != nil {
		m.mu.Lock()
		if archived {
			m.status = "归档失败：" + err.Error()
		} else {
			m.status = "取消归档失败：" + err.Error()
		}
		m.mu.Unlock()
		return
	}
	want := session.StatusPending
	if archived {
		want = session.StatusArchived
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.branches {
		if m.branches[i].ID == id {
			m.branches[i].Status = want
			probe := session.Branch{Depth: m.branches[i].Depth, Kind: m.branches[i].Kind, Status: want}
			m.branches[i].CanFork = probe.CanFork() == nil
			break
		}
	}
	m.rebuildSideRowsLocked()
	if archived {
		m.status = "已归档（默认隐藏，勾选显示后可取消）"
	} else {
		m.status = "已取消归档"
	}
}

// ShowArchivedPtr 供“显示已归档”Checkbox 绑定，声明即写值。
func (m *Model) ShowArchivedPtr() *bool { return &m.showArchived }

// isTerminal 终端事件永不丢：completed/failed/interrupted。
func isTerminal(ev transport.Event) bool {
	return ev.Type == transport.EventBranchCompleted ||
		ev.Type == transport.EventBranchFailed ||
		ev.Type == transport.EventBranchInterrupted
}

// ApplyEvent 把一条 Engine 事件并入展示状态，只在 UI 线程调用。
// feed 变动后同步 feeds[active]，中央 editor 下帧即见；
// files 缺项即补空（中央文件下帧经 syncActiveFile 即换）。
func (m *Model) ApplyEvent(ev transport.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch ev.Type {
	case transport.EventBranchCreated:
		goal, _ := ev.Payload.(string)
		if goal == "" {
			goal = ev.BranchID
		}
		id := goalID(ev.BranchID, goal)
		// 幂等：本地 createBranchFrom 已补行时事件再到不重行（只收状态）。
		for _, b := range m.branches {
			if b.ID == id {
				m.status = "新分支：" + goal
				return
			}
		}
		m.branches = append(m.branches, BranchView{
			ID: id, Goal: goal,
			Depth: 1, Kind: session.KindWorker,
			Status:     session.StatusPending,
			Workspaces: 1, CanFork: true,
		})
		// 事件只带 goal，没有 ParentID/Workspace 路径：行先按 Depth1 挂在
		// 最近的上级下（rebuild 里有兜底），后续迭代补齐字段。
		// 新分支 feed 起空，editor 切过去即空记录。
		if m.feeds == nil {
			m.feeds = map[string][]RenderedMsg{}
		}
		if id := goalID(ev.BranchID, goal); id != "" {
			if _, ok := m.feeds[id]; !ok {
				m.feeds[id] = nil
			}
			if m.files == nil {
				m.files = map[string]fileState{}
			}
			if _, ok := m.files[id]; !ok {
				m.files[id] = fileState{}
			}
		}
		m.rebuildSideRowsLocked()
		m.status = "新分支：" + goal
	case transport.EventBranchDeleted:
		kept := make([]BranchView, 0, len(m.branches))
		for _, b := range m.branches {
			if b.ID != ev.BranchID {
				kept = append(kept, b)
			}
		}
		m.branches = kept
		if m.files != nil {
			delete(m.files, ev.BranchID)
		}
		m.rebuildSideRowsLocked()
		if m.branchID == ev.BranchID {
			next := ""
			for _, b := range m.branches {
				if b.Depth > 0 && b.Status != session.StatusArchived {
					next = b.ID
					break
				}
			}
			if next == "" {
				for _, b := range m.branches {
					if b.Depth == 0 {
						next = b.ID
						break
					}
				}
			}
			if next != "" {
				m.branchID = next
			}
			m.feed = nil
			m.follow = true
			m.status = "分支已删，已切走"
		} else {
			m.status = "分支已删"
		}
	case transport.EventBranchArchived:
		archived, _ := ev.Payload.(bool)
		want := session.StatusPending
		if archived {
			want = session.StatusArchived
		}
		for i := range m.branches {
			if m.branches[i].ID == ev.BranchID {
				m.branches[i].Status = want
				probe := session.Branch{Depth: m.branches[i].Depth, Kind: m.branches[i].Kind, Status: want}
				m.branches[i].CanFork = probe.CanFork() == nil
				break
			}
		}
		m.rebuildSideRowsLocked()
		if archived {
			m.status = "分支已归档"
		} else {
			m.status = "分支已取消归档"
		}
	case transport.EventTurnStarted:
		m.status = "运行中…"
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
		m.status = "运行中…"
	case transport.EventToolStarted:
		m.flushStreamLocked()
		name, _ := ev.Payload.(string)
		if name == "" {
			name = "tool"
		}
		m.feed = append(m.feed, RenderedMsg{Role: "tool", Text: name})
		m.syncFeedsLocked()
		m.status = "运行中：" + name
		if m.follow {
			m.scrollOffset = m.maxOffset
		}
	case transport.EventToolFinished:
		m.markLastToolDoneLocked()
		m.syncFeedsLocked()
		m.status = "运行中…"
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
		m.syncFeedsLocked()
		m.status = "空闲"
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
		m.syncFeedsLocked()
		m.status = "失败"
		m.setBranchStatusLocked(ev.BranchID, session.StatusFailed)
	case transport.EventBranchInterrupted:
		m.flushStreamLocked()
		m.status = "已中断"
		m.setBranchStatusLocked(ev.BranchID, session.StatusCancelled)
	}
	// 中断/失败也可能带 flush（streamBuf 落 feed）：统一同步一次，保证 editor 不丢。
	// flush 为空时 sync 是空拷贝的覆盖？sync 只在 feed 侧写，此处补一次无害。
	m.syncFeedsLocked()
}

// syncFeedsLocked 把 active 的 m.feed 存进 feeds[branchID]。调用方须持有 m.mu。
func (m *Model) syncFeedsLocked() {
	if m.feeds == nil {
		m.feeds = map[string][]RenderedMsg{}
	}
	if m.branchID == "" {
		return
	}
	m.feeds[m.branchID] = append([]RenderedMsg(nil), m.feed...)
	m.feedBranch = m.branchID
}

// syncActiveFeed 在 Page 首（UI 线程）把 m.feed 对齐到 branchID：
// enterBranch 只改 branchID（messages.go 不动），这里换 feed，editor/气泡同生效。
// 若本帧 branchID 已切走：先存老 feed，再装新分支 feed（无则空），follow 置 true。
func (m *Model) syncActiveFeed() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.branchID == m.feedBranch {
		return
	}
	if m.feeds == nil {
		m.feeds = map[string][]RenderedMsg{}
	}
	if m.feedBranch != "" {
		m.feeds[m.feedBranch] = append([]RenderedMsg(nil), m.feed...)
	}
	if f, ok := m.feeds[m.branchID]; ok {
		m.feed = append([]RenderedMsg(nil), f...)
	} else {
		m.feed = nil
		m.feeds[m.branchID] = nil
	}
	m.feedBranch = m.branchID
	m.follow = true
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
			// archived 翻转 fork 灰度：状态事件也要同步 CanFork。
			probe := session.Branch{Depth: m.branches[i].Depth, Kind: m.branches[i].Kind, Status: s}
			m.branches[i].CanFork = probe.CanFork() == nil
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
