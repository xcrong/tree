package viva

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/ui"

	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/transport"
)

// sidebarFixture 建一棵 0/1/2 三级样本树：
//
//	root(Depth0) ├ br_1 worker Depth1 ├ br_3 worker Depth2
//	             │                   └ br_4 reviewer Depth2
//	             └ br_2 scout Depth1
func sidebarFixture(t *testing.T) *Model {
	t.Helper()
	eng := newStubEngine()
	ws := []session.Workspace{{Path: t.TempDir()}}
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	all := []session.Branch{
		{ID: "br_1", ParentID: "root", Depth: 1, Kind: session.KindWorker, Goal: "实现侧栏", Status: session.StatusRunning, Workspaces: ws},
		{ID: "br_2", ParentID: "root", Depth: 1, Kind: session.KindScout, Goal: "调研 viva", Status: session.StatusSucceeded, Workspaces: ws},
		{ID: "br_3", ParentID: "br_1", Depth: 2, Kind: session.KindWorker, Goal: "补测试", Status: session.StatusFailed, Workspaces: ws},
		{ID: "br_4", ParentID: "br_1", Depth: 2, Kind: session.KindReviewer, Goal: "审 diff", Status: session.StatusSucceeded, Workspaces: ws},
	}
	m := NewModel(eng, root, all[0], testProviders(), "magpie", eng.Subscribe())
	m.SetBranches(root, all)
	return m
}

// TestSidebarTreeShape 拍平树：0/1/2 三级、Depth2/scout 禁 fork、
// 折叠/展开全部、Kind/状态过滤（命中子行把祖先顶开）。
func TestSidebarTreeShape(t *testing.T) {
	m := sidebarFixture(t)

	wantGoals := []string{"tree", "实现侧栏", "补测试", "审 diff", "调研 viva"}
	wantDepths := []int{0, 1, 2, 2, 1}
	if got := m.sideRowCount(); got != len(wantGoals) {
		t.Fatalf("可见行 = %d, want %d", got, len(wantGoals))
	}
	for i, goal := range wantGoals {
		r, ok := m.sideRow(i)
		if !ok {
			t.Fatalf("第 %d 行缺", i)
		}
		if r.view.Goal != goal || r.depth != wantDepths[i] {
			t.Errorf("第 %d 行 = %q depth %d, want %q depth %d", i, r.view.Goal, r.depth, goal, wantDepths[i])
		}
		if i == 0 && r.view.ID != "root" {
			t.Errorf("首行应是根筐，实际 %q", r.view.ID)
		}
	}

	// 禁套娃：Depth2 两条 + scout 都灰，worker Depth1 可 fork。
	canFork := map[string]bool{"br_1": true, "br_2": false, "br_3": false, "br_4": false}
	for i := 0; i < m.sideRowCount(); i++ {
		r, _ := m.sideRow(i)
		if want, ok := canFork[r.view.ID]; ok && r.view.CanFork != want {
			t.Errorf("%s CanFork = %v, want %v", r.view.ID, r.view.CanFork, want)
		}
	}

	// chevron 折叠 br_1 带走两条子行；展开全部回来。
	m.toggleSideRow(1)
	if got := m.sideRowCount(); got != 3 {
		t.Fatalf("折叠 br_1 后可见行 = %d, want 3", got)
	}
	m.expandAll()
	if got := m.sideRowCount(); got != 5 {
		t.Fatalf("展开全部后可见行 = %d, want 5", got)
	}
	// 折叠全部：只剩根筐（br_1/br_2 都被折起）。
	m.collapseAll()
	if got := m.sideRowCount(); got != 1 {
		t.Fatalf("折叠全部后可见行 = %d, want 1", got)
	}

	// Kind=scout：只剩命中的 br_2，根筐作为祖先被顶开（br_1 无命中子行，隐藏）。
	*m.FilterKindPtr() = string(session.KindScout)
	m.syncSideFilters()
	if got := m.sideRowCount(); got != 2 {
		t.Fatalf("Kind=scout 可见行 = %d, want 2（root+br_2）", got)
	}
	if r, _ := m.sideRow(1); r.view.ID != "br_2" {
		t.Fatalf("Kind=scout 第 1 行 = %q, want br_2", r.view.ID)
	}

	// 状态=failed：命中 br_3，祖先 br_1 被顶开（虽然 br_1 还是用户折过的）。
	*m.FilterKindPtr() = "all"
	*m.FilterStatusPtr() = string(session.StatusFailed)
	m.syncSideFilters()
	if got := m.sideRowCount(); got != 3 {
		t.Fatalf("状态=failed 可见行 = %d, want 3（root/br_1/br_3）", got)
	}
	if r, _ := m.sideRow(1); !r.open {
		t.Errorf("祖先行应被顶开，实际 %+v", r)
	}
}

// TestSidebarTreeDeclared 走真 painter/router：三级都在画面上，
// Depth2 的 fork 是 disabled，点 chevron 能收起子行。
func TestSidebarTreeDeclared(t *testing.T) {
	m := sidebarFixture(t)
	light := gfx.LightTheme()
	page := ui.NewPage(ui.PageConfig{View: m.Page, Theme: &light})
	inv := new(app.Invalidator)
	driver, err := app.NewDriver(ui.Configure(page, app.Config{
		Title: "tree-sidebar", Width: 900, Height: 900, Invalidator: inv,
	}), nil) // 高 900：三行式行高 72 下五行全进屏（虚拟化只声明屏内行，避免数 fork 数到一半）
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	driver.Snapshot()

	snap := driver.Snapshot()
	joined := strings.Join(snapshotTextsList(driver), "\n")
	for _, want := range []string{"Branches", "根筐", "实现侧栏", "补测试", "调研 viva", "审 diff", "worker", "scout", "reviewer", "展开全部", "折叠全部"} {
		if !strings.Contains(joined, want) {
			t.Errorf("侧栏画面缺 %q", want)
		}
	}

	// fork 按钮：br_1..br_4 各一个（根筐没有），其中 Depth2 两条 + scout 灰掉。
	forks, disabled := 0, 0
	var chevron gfx.Hit
	for _, h := range snap.Hits {
		switch {
		case h.Label == "fork":
			forks++
			if h.Disabled {
				disabled++
			}
		case strings.HasPrefix(h.Label, "实现侧栏") && h.Expandable:
			chevron = h
		}
	}
	if forks != 4 || disabled != 3 {
		t.Fatalf("fork 按钮 = %d（灰 %d），want 4（灰 3）", forks, disabled)
	}
	if chevron.ID.IsZero() {
		t.Fatalf("没找到 br_1 的 chevron hit")
	}
	if !chevron.Expanded {
		t.Fatalf("br_1 初始应展开")
	}

	// 点 chevron：Tree 报 Toggled，侧栏收起 br_3/br_4。
	if err := driver.Click(centerOf(chevron.Bounds)); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if got := m.sideRowCount(); got != 3 {
		t.Fatalf("点 chevron 后可见行 = %d, want 3", got)
	}
	if text := snapshotTexts(driver); strings.Contains(text, "补测试") {
		t.Fatalf("收起后画面还有子行：%q", text)
	}
	if text := snapshotTexts(driver); !strings.Contains(text, "调研 viva") {
		t.Fatalf("收起后侧栏没有剩下兄弟行")
	}
}

func centerOf(r gfx.Rect) (float32, float32) {
	return r.X + r.Width/2, r.Y + r.Height/2
}

// TestSidebarTreeLayout 用 headless 的 layout/expect 读真帧：两行式行不裁切、
// 不重叠，三级各行文字都在（只查侧栏，聊天区不在此断言）。
func TestSidebarTreeLayout(t *testing.T) {
	m := sidebarFixture(t)
	sess := openSidebarSession(t, m)
	if err := sess.Expect("layout", "clean"); err != nil {
		t.Errorf("排版：%v", err)
	}
	for _, want := range []string{"根筐", "实现侧栏", "补测试", "审 diff", "调研 viva", "展开全部", "折叠全部"} {
		if !sess.HasText(want) {
			t.Errorf("画面缺 %q", want)
		}
	}
}

// TestSidebarEventRow Engine 补发的 branch.created 也进树：行没有 ParentID，
// 依旧挂在根筐下（Depth1），不用等 SetBranches 全量重建。
func TestSidebarEventRow(t *testing.T) {
	m := sidebarFixture(t)
	m.expandAll()
	m.ApplyEvent(transport.Event{Type: transport.EventBranchCreated, BranchID: "br_5", Payload: "新活"})

	n := m.sideRowCount()
	if n != 6 {
		t.Fatalf("补发一行后可见行 = %d, want 6", n)
	}
	last, ok := m.sideRow(n - 1)
	if !ok || last.view.Goal != "新活" || last.depth != 1 {
		t.Fatalf("末行 = %+v, want goal 新活 depth 1", last)
	}
	root, _ := m.sideRow(0)
	if !root.open || !root.kids {
		t.Errorf("根筐应带子行且展开，实际 %+v", root)
	}
}

// TestSidebarFilterSelect 走真输入：点 Kind 下拉选 scout，声明即写值 + 收尾对账
// 把可见行重建成 root+br_2；再选回全部恢复五行。
func TestSidebarFilterSelect(t *testing.T) {
	m := sidebarFixture(t)
	sess := openSidebarSession(t, m)
	chooseKind := func(option string) {
		t.Helper()
		var kind gfx.Hit
		for _, h := range sess.Driver().Snapshot().Hits {
			if h.Role == gfx.RoleCombobox && (kind.ID.IsZero() || h.Bounds.Y < kind.Bounds.Y) {
				kind = h // 两个 Select 的可读名都是当前值，取最上面那个 = Kind
			}
		}
		if kind.ID.IsZero() {
			t.Fatalf("没找到 Kind 下拉")
		}
		if err := sess.Click(centerOf(kind.Bounds)); err != nil {
			t.Fatal(err)
		}
		if err := sess.ClickLabel(option); err != nil {
			t.Fatalf("选 %q：%v", option, err)
		}
	}

	chooseKind("scout")
	if got := *m.FilterKindPtr(); got != string(session.KindScout) {
		t.Fatalf("Kind 下拉写值 = %q, want scout", got)
	}
	if got := m.sideRowCount(); got != 2 {
		t.Fatalf("Kind=scout 后可见行 = %d, want 2（root+br_2）", got)
	}

	chooseKind("全部")
	if got := m.sideRowCount(); got != 5 {
		t.Fatalf("选回全部后可见行 = %d, want 5", got)
	}
}

// TestSidebarFoldButtons 走真输入：折叠全部/展开全部两个按钮真的动了树。
func TestSidebarFoldButtons(t *testing.T) {
	m := sidebarFixture(t)
	sess := openSidebarSession(t, m)
	if err := sess.ClickLabel("折叠全部"); err != nil {
		t.Fatal(err)
	}
	if got := m.sideRowCount(); got != 1 {
		t.Fatalf("折叠全部后可见行 = %d, want 1", got)
	}
	if err := sess.ClickLabel("展开全部"); err != nil {
		t.Fatal(err)
	}
	if got := m.sideRowCount(); got != 5 {
		t.Fatalf("展开全部后可见行 = %d, want 5", got)
	}
}

// openSidebarSession 用 headless 起同一个 page，返回可整体读帧与点控件的会话。
func openSidebarSession(t *testing.T, m *Model) *headless.Session {
	t.Helper()
	light := gfx.LightTheme()
	cfg := ui.Configure(ui.NewPage(ui.PageConfig{View: m.Page, Theme: &light}), app.Config{
		Title: "tree-sidebar", Width: 900, Height: 600,
	})
	sess, err := headless.Open(cfg, nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)
	return sess
}
