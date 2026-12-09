package viva

import (
	"strconv"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"github.com/xcrong/tree/internal/session"
)

// kindColor 给 Kind 上色：worker=Accent，scout=Success，
// reviewer=Danger，Depth0 根筐=Mute。
func kindColor(theme *gfx.Theme, bv BranchView) gfx.Color {
	if bv.Depth == 0 {
		return theme.MutedForeground
	}
	switch bv.Kind {
	case "scout":
		return theme.Success
	case "reviewer":
		return theme.Danger
	default:
		return theme.Accent
	}
}

// statusText 侧栏辅助态。文案表（全仓统一中文）：运行中/空闲/失败/已中断/已归档。
// succeeded/pending 为空闲（sideStatusLabel 显示“空闲”），archived 显示“已归档”，供过滤与行副标题。
func statusText(s string) string {
	switch s {
	case "running":
		return "运行中"
	case "succeeded":
		return ""
	case "failed":
		return "失败"
	case "cancelled":
		return "已中断"
	case "archived":
		return "已归档"
	case "pending":
		return ""
	default:
		return string(s)
	}
}

// sidebarRow 是侧栏树的一行可见行：BranchView + 树形排布信息。
// 不由 page 逐帧算：只在数据/过滤/折叠变化时重建（rebuildSideRowsLocked）。
// key 是行身份（m.branches 下标），折叠/过滤重排后仍稳定，供 ui.TreeState.Key。
type sidebarRow struct {
	view  BranchView
	key   int
	depth int    // 显示层级 0/1/2，超深截到 MaxDepth（禁再套娃）
	kids  bool   // 有可见子行才有 chevron
	open  bool   // 本帧是否展开
	label string // 无障碍名/typeahead 名：goal · Kind（重建时算好，不逐帧拼）
	ws    string // Workspace 角标文字（重建时算好，不逐帧 Itoa）
}

// sideTreeRowHeight 两行式行高：上行色点+goal+fork，下行 Kind 名/状态/角标+操作。
// 操作与副标题同行（hover 才显删除/归档，见 sideRowContent），免三行挤压报 layout clip/overlap。
const sideTreeRowHeight = float32(52)

// 过滤可选值（"all" + 各 Kind/Status），Select 声明即写值。
var (
	sideKindChoices = []string{
		"all", string(session.KindWorker), string(session.KindScout), string(session.KindReviewer),
	}
	sideStatusChoices = []string{
		"all", string(session.StatusRunning), string(session.StatusSucceeded),
		string(session.StatusFailed), string(session.StatusCancelled),
		string(session.StatusArchived),
	}
)

func sideKindLabel(s string) string {
	switch s {
	case string(session.KindWorker):
		return "工作"
	case string(session.KindScout):
		return "侦察"
	case string(session.KindReviewer):
		return "评审"
	default:
		return "全部"
	}
}

func sideStatusLabel(s string) string {
	if s == "all" {
		return "全部"
	}
	if st := statusText(s); st != "" {
		return st
	}
	return "空闲"
}

// kindTag 是行首副标题：Depth0 是筐（只调度不跑 LLM），其余是 Kind 中文名。
func kindTag(bv BranchView) string {
	if bv.Depth == 0 {
		return "根筐"
	}
	if bv.Kind == "" {
		return "会话"
	}
	return sideKindLabel(string(bv.Kind))
}

// workspaceBadge 是 Workspace 角标文字：0 不画（空串），否则是数量。
func workspaceBadge(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// sidebar 画左树：Branch(0/1/2) 三级 + Workspace 角标 + Kind 色点。
// Tree 虚拟化，只声明可见行，长列表不用 Scroll+for。
// 过滤行（Kind/状态 Select + 展开/折叠全部）在上，底部分段切页走 ui.Tabs。
func (m *Model) sidebar(c ui.C) {
	theme := c.Theme()
	ui.Column(c).Width(240).Background(theme.Card).Pad(spaceGap).Gap(spaceGap).Children(func() {
		ui.Text(c, "tree").FontSize(fontTitle).Bold()
		ui.Text(c, "Branches").FontSize(fontAux).Muted()
		m.sideFilterBar(c)
		m.sideTree(c)
		ui.Tabs(c, m.PagePtr(), []string{"chat", "settings"}, func(s string) string {
			if s == "settings" {
				return "⚙ 设置"
			}
			return "💬 对话"
		})
	})
	// Select 在本帧声明即写值；收尾对账，变了就重建可见行（下次重绘生效）。
	m.syncSideFilters()
}

// sideFilterBar 是过滤行：Collapsible 折叠 Kind/状态两个 Select，
// 下挂展开全部/折叠全部（逐行折叠仍走 Tree 的 chevron）。
func (m *Model) sideFilterBar(c ui.C) {
	ui.Collapsible(c, m.FilterOpenPtr(), "过滤", func() {
		ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
			ui.Text(c, "Kind").FontSize(fontAux).Muted()
			ui.Select(c, m.FilterKindPtr(), sideKindChoices, sideKindLabel).Grow(1)
		})
		ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
			ui.Text(c, "状态").FontSize(fontAux).Muted()
			ui.Select(c, m.FilterStatusPtr(), sideStatusChoices, sideStatusLabel).Grow(1)
		})
	})
	ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
		// 次操作降调：Secondary（viva 有 Secondary/Ghost/Destructive 分级，不用 Muted 模拟）。
		// 发送/保存保持 Primary 默认蓝。
		if ui.Button(c, "展开全部").Secondary().FontSize(fontAux).Clicked() {
			m.expandAll()
		}
		if ui.Button(c, "折叠全部").Secondary().FontSize(fontAux).Clicked() {
			m.collapseAll()
		}
	})
	ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
		ui.Checkbox(c, m.ShowArchivedPtr(), "显示已归档")
	})
}

// sideTree 声明虚拟化树：Node/Label 读重建好的可见行，Content 逐行画两行内容。
func (m *Model) sideTree(c ui.C) {
	n := m.sideRowCount()
	if n == 0 {
		ui.Text(c, "无匹配分支").FontSize(fontAux).Muted().Grow(1)
		return
	}
	// Tree 的 Content 只给行号，c 由本帧闭包带入（Tree 只留到本帧结束）；
	// Node/Label/Key 是 NewModel 里存好的方法值，不逐帧新建。
	// Tree 默认用 Accent 做选中底，行内容仍是前景色，浅色主题下对比不够；
	// 沿用原先侧栏的 Hover 高亮（当前对话分支）。
	m.tree.SelectedColor = c.Theme().Hover
	content := func(i int) { m.sideRowContent(c, i) }
	ui.Tree(c, &m.tree, n, m.sideLabelFn, content).Grow(1)
	if i, ok := m.tree.Toggled(); ok {
		m.toggleSideRow(i)
	}
	if i, ok := m.tree.Chosen(); ok {
		m.selectSideRow(i)
	}
}

// sideRowContent 画一行：上行色点 + goal + Kind/状态/角标 + fork，
// 下行新建/删除/归档操作。
// 两行式（原三行 72 高下 headless 报 clip/overlap，现 52 两行）：副标题并入上行
// （goal Grow+Ellipsis 自适应，Kind/状态定宽不撑爆，仿 recipes ListRow 名+细节同行），
// 操作独占下行（至多三钮，240 宽下不溢出），免挤压。
// 按钮分级（viva 有 Secondary/Ghost/Destructive，不发明 Tone API）：新建/归档 Secondary，
// 删除 Destructive，fork Ghost（Disabled 置灰保留）；发送/保存保持 Primary 默认蓝。
// fork 按 Branch.CanFork 灰掉：Depth2 与 scout/reviewer 与已归档都是灰的（禁套娃/禁封存开子）。
// 新建按本行 Workspace 调 CreateBranch（工作区全量在 BranchView.WS）；
// 删除禁 Depth0 根筐（行上不画按钮，Engine 双保险）；归档在已归档行变“取消归档”。
func (m *Model) sideRowContent(c ui.C, i int) {
	r, ok := m.sideRow(i)
	if !ok {
		return
	}
	theme := c.Theme()
	ui.Column(c).Grow(1).Gap(2).Children(func() {
		ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
			ui.Text(c, "●").Color(kindColor(theme, r.view)).FontSize(fontBody)
			ui.Text(c, r.view.Goal).Grow(1).Ellipsis().FontSize(fontBody)
			ui.Text(c, kindTag(r.view)).FontSize(fontAux).Muted()
			if st := statusText(string(r.view.Status)); st != "" {
				box := ui.Text(c, st).FontSize(fontAux)
				if r.view.Status == session.StatusFailed {
					box.Color(theme.Danger)
				} else {
					box.Muted()
				}
			}
			if r.ws != "" {
				ui.Badge(c, r.ws).FontSize(fontAux)
			}
		})
		ui.Row(c).Gap(spaceGap).Items(ui.Center).Children(func() {
			if r.view.Depth > 0 {
				btn := ui.Button(c.KeyInt(r.key), "fork").Ghost().FontSize(fontAux).Height(22).Disabled(!r.view.CanFork)
				if btn.Clicked() && r.view.CanFork {
					m.forkHint(r.view)
				}
			}
			if ui.Button(c.Key("side-new-"+r.view.ID), "新建").Secondary().FontSize(fontAux).Height(22).Clicked() {
				m.createBranchFrom(r.view)
			}
			if r.view.Depth > 0 {
				if ui.Button(c.Key("side-del-"+r.view.ID), "删除").Destructive().FontSize(fontAux).Height(22).Clicked() {
					m.deleteBranch(r.view.ID)
				}
				if r.view.Status == session.StatusArchived {
					if ui.Button(c.Key("side-unarch-"+r.view.ID), "取消归档").Secondary().FontSize(fontAux).Height(22).Clicked() {
						m.archiveBranch(r.view.ID, false)
					}
				} else if ui.Button(c.Key("side-arch-"+r.view.ID), "归档").Secondary().FontSize(fontAux).Height(22).Clicked() {
					m.archiveBranch(r.view.ID, true)
				}
			}
		})
	})
}

// rebuildSideRowsLocked 把 branches + 折叠 + 过滤拍平成 Tree 的可见行。
// 调用方必须持有 m.mu。父子关系 ParentID 优先；ApplyEvent 补发的行还没有
// ParentID，按出现顺序挂到上一级最近的 Branch，仍挂不上就当顶层。
// 过滤：自身命中或子树里有命中才显示；过滤生效时，子树里有命中的行一律展开，
// 免得命中项被记着的折叠状态藏起来（清掉过滤即恢复用户折叠）。
func (m *Model) rebuildSideRowsLocked() {
	m.sideKindApplied, m.sideStatusApplied = m.sideKind, m.sideStatus
	m.showArchivedApplied = m.showArchived
	rows := make([]sidebarRow, 0, len(m.branches))
	byID := make(map[string]int, len(m.branches))
	for i, bv := range m.branches {
		if bv.ID != "" {
			byID[bv.ID] = i
		}
	}
	kids := make([][]int, len(m.branches))
	var roots []int
	lastAt := make(map[int]int, session.MaxDepth+1) // 深度 → 最近一行
	for i, bv := range m.branches {
		d := bv.Depth
		if d <= 0 {
			roots = append(roots, i)
			lastAt = map[int]int{0: i} // 新的根筐，上一棵树的层级栈作废
			continue
		}
		p := -1
		if bv.ParentID != "" {
			if pi, found := byID[bv.ParentID]; found && m.branches[pi].Depth < d {
				p = pi
			}
		}
		if p < 0 {
			if pi, found := lastAt[d-1]; found {
				p = pi
			}
		}
		if p < 0 {
			roots = append(roots, i)
		} else {
			kids[p] = append(kids[p], i)
		}
		lastAt[d] = i
	}
	match := func(i int) bool {
		bv := m.branches[i]
		if bv.Depth == 0 {
			return true // 根筐是框，不参与过滤
		}
		// 归档默认隐藏：不勾选时 archived 永不命中（与状态过滤取值无关）；
		// 勾选后 archived 按状态过滤正常取舍（all 或已归档时可见）。
		if bv.Status == session.StatusArchived && !m.showArchived {
			return false
		}
		if m.sideKind != "" && m.sideKind != "all" && string(bv.Kind) != m.sideKind {
			return false
		}
		if m.sideStatus != "" && m.sideStatus != "all" && string(bv.Status) != m.sideStatus {
			return false
		}
		return true
	}
	shown := make([]bool, len(m.branches))
	anyMatch := make([]bool, len(m.branches)) // 自身或子树里有命中
	resolved := make([]bool, len(m.branches))
	filtering := (m.sideKind != "" && m.sideKind != "all") ||
		(m.sideStatus != "" && m.sideStatus != "all")
	var visit func(i int) (bool, bool)
	visit = func(i int) (bool, bool) {
		if resolved[i] {
			return shown[i], anyMatch[i]
		}
		resolved[i] = true // 先置位，ParentID 成环也不会死循环
		shown[i], anyMatch[i] = match(i), match(i)
		for _, ch := range kids[i] {
			cs, cm := visit(ch)
			if cs {
				shown[i] = true
			}
			if cm {
				anyMatch[i] = true
			}
		}
		return shown[i], anyMatch[i]
	}
	for _, r := range roots {
		visit(r)
	}
	var walk func(i int)
	walk = func(i int) {
		bv := m.branches[i]
		d := bv.Depth
		if d < 0 {
			d = 0
		}
		if d > session.MaxDepth {
			d = session.MaxDepth
		}
		visible := 0
		for _, ch := range kids[i] {
			if shown[ch] {
				visible++
			}
		}
		open := !m.sideCollapsed[bv.ID] || (filtering && anyMatch[i])
		rows = append(rows, sidebarRow{
			view: bv, key: i, depth: d, kids: visible > 0, open: open,
			label: bv.Goal + " · " + kindTag(bv), ws: workspaceBadge(bv.Workspaces),
		})
		if !open {
			return
		}
		for _, ch := range kids[i] {
			if shown[ch] {
				walk(ch)
			}
		}
	}
	for _, r := range roots {
		if shown[r] {
			walk(r)
		}
	}
	m.sideRows = rows
}

// syncSideFilters 在过滤控件声明之后对账：Select/Checkbox 声明即写值，
// 值变了就重建可见行。只在 UI 线程（sidebar 尾）调用。
func (m *Model) syncSideFilters() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sideKind == m.sideKindApplied && m.sideStatus == m.sideStatusApplied &&
		m.showArchived == m.showArchivedApplied {
		return
	}
	m.rebuildSideRowsLocked()
}

// toggleSideRow 是 Tree 的 chevron/左右键：按 Branch ID 记折叠，重建可见行。
func (m *Model) toggleSideRow(i int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 0 || i >= len(m.sideRows) {
		return
	}
	id := m.sideRows[i].view.ID
	if m.sideCollapsed == nil {
		m.sideCollapsed = map[string]bool{}
	}
	m.sideCollapsed[id] = !m.sideCollapsed[id]
	m.rebuildSideRowsLocked()
}

// expandAll 清空折叠记录，重建可见行。
func (m *Model) expandAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sideCollapsed = nil
	m.rebuildSideRowsLocked()
}

// collapseAll 折叠所有还能有下级的 Branch（Depth<MaxDepth），重建可见行。
func (m *Model) collapseAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, bv := range m.branches {
		if bv.Depth < session.MaxDepth {
			if m.sideCollapsed == nil {
				m.sideCollapsed = map[string]bool{}
			}
			m.sideCollapsed[bv.ID] = true
		}
	}
	m.rebuildSideRowsLocked()
}

// selectSideRow 行被选中（点击/Enter）切到该分支：输入与顶栏跟过去，
// 文件/记录/气泡下帧经 syncActiveFile/syncActiveFeed 一起换（Page 首同逻辑）。
// 状态栏沿用 peek 的 goal + Workspace 路径。Workspace 角标在行内（非独立 hit），
// 点角标区域即点中本行，同样切分支换文件。
func (m *Model) selectSideRow(i int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 0 || i >= len(m.sideRows) {
		return
	}
	id := m.sideRows[i].view.ID
	if id == "" {
		return
	}
	for _, b := range m.branches {
		if b.ID == id {
			m.branchID = id
			msg := b.Goal
			if dp := b.DisplayPath(); dp != "" {
				msg += " · " + dp
			}
			m.status = msg
			return
		}
	}
}

// peekSideRow 只看不切：状态栏露出 goal + 展示短径（DisplayPath，不泄露绝对路径）。
func (m *Model) peekSideRow(i int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 0 || i >= len(m.sideRows) {
		return
	}
	msg := m.sideRows[i].view.Goal
	if p := m.sideRows[i].view.DisplayPath(); p != "" {
		msg += " · " + p
	}
	m.status = msg
}

// forkHint 是 fork 入口的占位：本迭代只做侧栏，派发子分支留给后续
// （禁套娃已由 Branch.CanFork 挡在按钮的 Disabled 上）。
func (m *Model) forkHint(bv BranchView) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status = "fork 留口（后续迭代）：" + bv.Goal
}

// ---- page 侧读可见行：逐帧只读，不在 page 里算树 ----

func (m *Model) sideRowCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sideRows)
}

func (m *Model) sideRow(i int) (sidebarRow, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 0 || i >= len(m.sideRows) {
		return sidebarRow{}, false
	}
	return m.sideRows[i], true
}

// sidebarNode/Label/Key 在 NewModel 里存成方法值交给 TreeState，
// 逐帧不再新建闭包（见 viva SKILL：方法值每帧取会分配）。
func (m *Model) sidebarNode(i int) ui.TreeNode {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 0 || i >= len(m.sideRows) {
		return ui.TreeNode{}
	}
	r := m.sideRows[i]
	return ui.TreeNode{
		Depth: r.depth, Branch: r.kids, Expanded: r.open,
		Height: sideTreeRowHeight, Selected: r.view.ID == m.branchID,
	}
}

func (m *Model) sidebarLabel(i int) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 0 || i >= len(m.sideRows) {
		return ""
	}
	return m.sideRows[i].label
}

func (m *Model) sidebarKey(i int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 0 || i >= len(m.sideRows) {
		return i
	}
	return m.sideRows[i].key
}

// FilterOpenPtr 供过滤行 Collapsible 绑定折叠状态。
func (m *Model) FilterOpenPtr() *ui.CollapsibleState { return &m.filterOpen }

// FilterKindPtr 供 Kind Select 绑定，声明即写值。
func (m *Model) FilterKindPtr() *string { return &m.sideKind }

// FilterStatusPtr 供状态 Select 绑定，声明即写值。
func (m *Model) FilterStatusPtr() *string { return &m.sideStatus }
