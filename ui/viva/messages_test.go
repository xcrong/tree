package viva

import (
	"context"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/transport"
)

// scrollHarness 塞 N 条长消息的 raport：滚动区必溢出（Max>0），follow 贴底。
func scrollHarness(t *testing.T, n int) (*Model, *app.Driver, *app.Invalidator) {
	t.Helper()
	ctx := context.Background()
	eng := newStubEngine()
	ws := []session.Workspace{{Path: t.TempDir()}}
	chat := eng.CreateBranch(ctx, "main", ws)
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	m := NewModel(eng, root, chat, testProviders(), "magpie", eng.Subscribe())

	m.mu.Lock()
	for k := 0; k < n; k++ {
		m.feed = append(m.feed, RenderedMsg{
			Role: "assistant",
			Text: strings.Repeat("长消息内容。", 20) + "尾部-" + strings.Repeat("0", k%3),
		})
	}
	m.feed[len(m.feed)-1].Text += "FINAL-MARK"
	m.follow = true
	m.mu.Unlock()

	light := gfx.LightTheme()
	page := ui.NewPage(ui.PageConfig{View: m.Page, Theme: &light})
	inv := new(app.Invalidator)
	driver, err := app.NewDriver(ui.Configure(page, app.Config{
		Title: "tree-scroll", Width: 900, Height: 600, Invalidator: inv,
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	inv.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	return m, driver, inv
}

func offsetOf(m *Model) (off, max float32, follow bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.scrollOffset, m.maxOffset, m.follow
}

// TestMessageScrollWheel 滚动回归：30 条长消息溢出后 follow 贴底（Max>0 且
// offset==Max、尾部在快照里）；滚轮上滚 offset 变小；滚回底部尾部重现。
// 全程不配 Config.OnScroll——ui.Scroll 由 RouteWheel 直达。
func TestMessageScrollWheel(t *testing.T) {
	m, driver, _ := scrollHarness(t, 30)

	off, max, follow := offsetOf(m)
	if max <= 0 {
		t.Fatalf("maxOffset = %g, want > 0（30 条长消息应溢出）", max)
	}
	if !follow || off != max {
		t.Fatalf("初绘 offset=%g max=%g follow=%v, want 贴底", off, max, follow)
	}
	if got := snapshotTexts(driver); !strings.Contains(got, "FINAL-MARK") {
		t.Fatalf("贴底后快照缺尾部，前 20 段：%q", firstN(snapshotTextsList(driver), 20))
	}

	if err := driver.Scroll(gfx.ScrollEvent{X: 600, Y: 250, DeltaY: -240, Precise: true}); err != nil {
		t.Fatal(err)
	}
	off2, _, follow2 := offsetOf(m)
	if follow2 {
		t.Fatalf("上滚后 follow 仍 true（引擎应 detach）")
	}
	if off2 >= off {
		t.Fatalf("上滚后 offset=%g 未变小（原 %g）", off2, off)
	}

	if err := driver.Scroll(gfx.ScrollEvent{X: 600, Y: 250, DeltaY: 24000, Precise: true}); err != nil {
		t.Fatal(err)
	}
	off3, max3, _ := offsetOf(m)
	if off3 != max3 {
		t.Fatalf("滚到底 offset=%g max=%g, want 相等", off3, max3)
	}
	if got := snapshotTexts(driver); !strings.Contains(got, "FINAL-MARK") {
		t.Fatalf("回底后快照缺尾部，前 20 段：%q", firstN(snapshotTextsList(driver), 20))
	}
}

func snapshotTextsList(driver *app.Driver) []string {
	var out []string
	for _, tx := range driver.Snapshot().Texts {
		out = append(out, tx.Value)
	}
	return out
}

func snapshotTexts(driver *app.Driver) string {
	return strings.Join(snapshotTextsList(driver), "\n")
}

// foldHarness 塞 subagent 卡 + 3 连 agent 行 + 分支链接的 raport。
func foldHarness(t *testing.T) (*Model, *app.Driver, *app.Invalidator) {
	t.Helper()
	ctx := context.Background()
	eng := newStubEngine()
	ws := []session.Workspace{{Path: t.TempDir()}}
	chat := eng.CreateBranch(ctx, "main", ws)
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	m := NewModel(eng, root, chat, testProviders(), "magpie", eng.Subscribe())

	m.mu.Lock()
	m.branches = append(m.branches, BranchView{
		ID: "br_sub", Goal: "scout-1", Depth: 2,
		Kind: session.KindScout, Status: session.StatusRunning, Workspaces: 1, CanFork: true,
	})
	m.feed = []RenderedMsg{
		{Role: "user", Text: "查登录链路"},
		{Role: "subagent", Text: "scout-1\n查登录链路，只读"},
		{Role: "agent", Text: "agent-note-1"},
		{Role: "agent", Text: "agent-note-2"},
		{Role: "agent", Text: "agent-note-3"},
		{Role: "subagent_done", Text: "scout-1\n定位到 session.go\n第二行细节"},
		{Role: "assistant", Text: "结论见 [回分支](branch:br_sub)\n\n1. 第一步\n2. 第二步\n\n- 点一\n- 点二\n\n参考 [文档](https://example.com/x)"},
	}
	m.follow = true
	m.mu.Unlock()

	light := gfx.LightTheme()
	page := ui.NewPage(ui.PageConfig{View: m.Page, Theme: &light})
	inv := new(app.Invalidator)
	driver, err := app.NewDriver(ui.Configure(page, app.Config{
		Title: "tree-fold", Width: 900, Height: 600, Invalidator: inv,
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	inv.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	return m, driver, inv
}

func hitByLabel(driver *app.Driver, label string) (gfx.Hit, bool) {
	for _, h := range driver.Snapshot().Hits {
		if h.Label == label && !h.ID.IsZero() {
			return h, true
		}
	}
	return gfx.Hit{}, false
}

func hitByRole(driver *app.Driver, role gfx.Role) (gfx.Hit, bool) {
	for _, h := range driver.Snapshot().Hits {
		if h.Role == role && !h.ID.IsZero() {
			return h, true
		}
	}
	return gfx.Hit{}, false
}

func clickCenter(t *testing.T, driver *app.Driver, h gfx.Hit) {
	t.Helper()
	x := h.Bounds.X + h.Bounds.Width/2
	y := h.Bounds.Y + h.Bounds.Height/2
	if err := driver.Click(x, y); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
}

// TestExchangeGroupFold 折叠回归：exchange 组默认收起（成员不在快照），
// 点开展开后成员出现。
func TestExchangeGroupFold(t *testing.T) {
	_, driver, _ := foldHarness(t)

	joined := snapshotTexts(driver)
	for _, want := range []string{"Exchanged 3 agent messages ›", "✓ Subagent scout-1 回来：定位到 session.go", "Subagent created: scout-1 ›"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("快照缺标题 %q，前 30 段：%q", want, firstN(snapshotTextsList(driver), 30))
		}
	}
	if strings.Contains(joined, "agent-note-2") {
		t.Fatalf("exchange 组默认应收起，成员不应进快照")
	}

	grp, ok := hitByLabel(driver, "Exchanged 3 agent messages ›")
	if !ok {
		t.Fatalf("exchange 组头无命中；现有 label：%q", hitLabels(driver))
	}
	clickCenter(t, driver, grp)
	if got := snapshotTexts(driver); !strings.Contains(got, "agent-note-2") {
		t.Fatalf("展开 exchange 组后缺成员，前 30 段：%q", firstN(snapshotTextsList(driver), 30))
	}
}

// TestSubagentCardFold subagent 创建卡：点开展示详情与进分支按钮，点进分支切换。
// 先滚到顶部，避免展开后 follow 贴底把卡顶出视口。
func TestSubagentCardFold(t *testing.T) {
	m, driver, _ := foldHarness(t)

	if err := driver.Scroll(gfx.ScrollEvent{X: 600, Y: 250, DeltaY: -24000, Precise: true}); err != nil {
		t.Fatal(err)
	}
	created, ok := hitByLabel(driver, "Subagent created: scout-1 ›")
	if !ok {
		t.Fatalf("subagent 卡头无命中；现有 label：%q", hitLabels(driver))
	}
	clickCenter(t, driver, created)
	if got := snapshotTexts(driver); !strings.Contains(got, "查登录链路，只读") {
		t.Fatalf("展开 subagent 卡后缺详情，前 30 段：%q", firstN(snapshotTextsList(driver), 30))
	}
	enter, ok := hitByLabel(driver, "进分支")
	if !ok {
		t.Fatalf("展开后缺进分支按钮；现有 label：%q", hitLabels(driver))
	}
	before := m.ActiveBranchID()
	clickCenter(t, driver, enter)
	if got := m.ActiveBranchID(); got == before || findTestBranch(t, m, got) != "scout-1" {
		t.Fatalf("点进分支后 active=%q, want 指向 scout-1 的分支（原 %q）", got, before)
	}
}

// TestSubagentDoneCard 完成卡标题含 Summary 一行，点开展示全文。
func TestSubagentDoneCard(t *testing.T) {
	_, driver, _ := foldHarness(t)
	done, ok := hitByLabel(driver, "✓ Subagent scout-1 回来：定位到 session.go")
	if !ok {
		t.Fatalf("完成卡头无命中；现有 label：%q", hitLabels(driver))
	}
	clickCenter(t, driver, done)
	if got := snapshotTexts(driver); !strings.Contains(got, "第二行细节") {
		t.Fatalf("展开完成卡后缺全文，前 30 段：%q", firstN(snapshotTextsList(driver), 30))
	}
}

func findTestBranch(t *testing.T, m *Model, id string) string {
	t.Helper()
	for _, b := range m.Branches() {
		if b.ID == id {
			return b.Goal
		}
	}
	return ""
}

func hitLabels(driver *app.Driver) []string {
	var out []string
	for _, h := range driver.Snapshot().Hits {
		if h.Label != "" {
			out = append(out, h.Label)
		}
	}
	return out
}

// TestBranchChipsEnterBranch 分支入口：markdown 编号列表/bullets/行内链接按
// 组件渲染（条目与 http 链接命中进快照）；正文里的 [回分支](branch:br_sub)
// 因 safeLink 只放行 http(s)/mailto 而按正文渲染，导航走同伴“进分支”按钮；
// 点 http 链接不误切分支。
func TestBranchChipsEnterBranch(t *testing.T) {
	m, driver, _ := foldHarness(t)

	joined := snapshotTexts(driver)
	for _, want := range []string{"第一步", "第二步", "点一", "文档", "回分支"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("markdown 组件渲染缺 %q，前 30 段：%q", want, firstN(snapshotTextsList(driver), 30))
		}
	}
	link, ok := hitByRole(driver, gfx.RoleLink)
	if !ok || link.Label != "文档" {
		t.Fatalf("行内 http 链接无 RoleLink 命中（label=文档）")
	}
	before := m.ActiveBranchID()
	clickCenter(t, driver, link)
	if got := m.ActiveBranchID(); got != before {
		t.Fatalf("点 http 外链误切分支：%q -> %q", before, got)
	}

	chip, ok := hitByLabel(driver, "进分支：scout-1 ›")
	if !ok {
		t.Fatalf("分支同伴按钮无命中；现有 label：%q", hitLabels(driver))
	}
	clickCenter(t, driver, chip)
	if got := m.ActiveBranchID(); got != "br_sub" || got == before {
		t.Fatalf("点进分支后 active=%q, want br_sub（原 %q）", got, before)
	}
}

// TestSubagentToolRowName tool 行 subagent 前缀同样成卡，普通 tool 行保持原折叠。
func TestSubagentToolRowName(t *testing.T) {
	name, ok := subagentToolName("subagent: scout-9")
	if !ok || name != "scout-9" {
		t.Fatalf("subagentToolName = %q,%v, want scout-9,true", name, ok)
	}
	if _, ok := subagentToolName("read"); ok {
		t.Fatalf("普通 tool 名不应判成 subagent")
	}
	if _, _, ok := func() (string, string, bool) {
		n, d := splitNameBody("scout-1\n定位到 session.go\n第二行细节")
		return n, d, n == "scout-1"
	}(); !ok {
		t.Fatalf("splitNameBody 首行解名失败")
	}

	// 普通 tool 行仍走 toolRow（▶/✓ 折叠），不断言画法，只断言分类函数。
	var _ = transport.EventBranchCreated
}
