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

// actionFixture 小树：root + br_1 worker + br_2 scout（够画三行动作行）。
func actionFixture(t *testing.T) *Model {
	t.Helper()
	eng := newStubEngine()
	ws := []session.Workspace{{Path: t.TempDir()}}
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	all := []session.Branch{
		{ID: "br_1", ParentID: "root", Depth: 1, Kind: session.KindWorker, Goal: "主活", Status: session.StatusSucceeded, Workspaces: ws, Children: []string{}},
		{ID: "br_2", ParentID: "root", Depth: 1, Kind: session.KindScout, Goal: "调研", Status: session.StatusSucceeded, Workspaces: ws},
	}
	m := NewModel(eng, root, all[0], testProviders(), "magpie", eng.Subscribe())
	m.SetBranches(root, all)
	// 桩序号对手：手摆的 br_1/br_2 进桩 map 并把 seq 置 2，后续 CreateBranch 从 br_3 起不撞号。
	eng.seq = 2
	for _, b := range all {
		eng.branches[b.ID] = b
	}
	return m
}

// TestSidebarNewDeleteArchive 侧栏三动作模型语义：新建补行切 active+回填空，
// 删除摘 map/行（root 不可删，删 active 自动切走），归档默认隐藏、勾选显现、
// 可取消，archived 禁发/禁 fork。
func TestSidebarNewDeleteArchive(t *testing.T) {
	m := actionFixture(t)
	if got := m.sideRowCount(); got != 3 {
		t.Fatalf("初始可见行 = %d, want 3", got)
	}

	// 新建：按 br_1 行工作区，补行 + 切 active + 回填（新分支无消息，feed 清空）。
	var src BranchView
	for _, b := range m.Branches() {
		if b.ID == "br_1" {
			src = b
		}
	}
	m.createBranchFrom(src)
	if got := m.sideRowCount(); got != 4 {
		t.Fatalf("新建后可见行 = %d, want 4", got)
	}
	newID := m.ActiveBranchID()
	if newID == "" || newID == "br_1" || newID == "root" {
		t.Fatalf("新建后 active 应切到新分支，实际 %q", newID)
	}
	if n := len(m.Messages()); n != 0 {
		t.Fatalf("新分支回填应清空 feed，实际 %d 条", n)
	}
	var newView BranchView
	for _, b := range m.Branches() {
		if b.ID == newID {
			newView = b
		}
	}
	if newView.WorkspacePath == "" {
		t.Fatalf("新建应继承行工作区，实际 %+v", newView)
	}
	if newView.Status != session.StatusPending || !newView.CanFork {
		t.Fatalf("新分支应 pending 且可 fork，实际 %+v", newView)
	}

	// 事件幂等：泵稍后送到同 ID 的 branch.created 不重行。
	before := len(m.Branches())
	m.ApplyEvent(newBranchCreatedEvent(newID, newView.Goal))
	if got := len(m.Branches()); got != before {
		t.Fatalf("重复 branch.created 应幂等，行数 %d -> %d", before, got)
	}

	// 删除：新建分支删掉，map/行都没，active 切走（原 active 已删）。
	m.deleteBranch(newID)
	if got := m.sideRowCount(); got != 3 {
		t.Fatalf("删除后可见行 = %d, want 3", got)
	}
	if got := m.ActiveBranchID(); got == newID {
		t.Fatalf("删 active 后应切走，实际仍 %q", got)
	}
	if n := len(m.Messages()); n != 0 {
		t.Fatalf("切走后 feed 应清空（无 GetBranch 回填），实际 %d 条", n)
	}
	for _, b := range m.Branches() {
		if b.ID == newID {
			t.Fatalf("删除后行还在: %+v", b)
		}
	}

	// root 不可删：状态报失败，行数不动。
	m.deleteBranch("root")
	if got := m.sideRowCount(); got != 3 {
		t.Fatalf("删 root 后可见行 = %d, want 3（不可删）", got)
	}
	if st := m.StatusLine(); !strings.Contains(st, "失败") {
		t.Fatalf("删 root 状态应报失败，实际 %q", st)
	}

	// 归档：行默认隐藏，文件（stub 内存）状态 archived，fork 灰掉。
	m.archiveBranch("br_1", true)
	if got := m.sideRowCount(); got != 2 {
		t.Fatalf("归档后可见行 = %d, want 2（root+br_2）", got)
	}
	av, ok := findBranchView(m, "br_1")
	if !ok || av.Status != session.StatusArchived {
		t.Fatalf("归档后状态应为 archived，实际 %+v", av)
	}
	if av.CanFork {
		t.Fatalf("归档后 fork 应灰掉，实际 %+v", av)
	}

	// 已归档禁发。
	m.enterBranch("br_1")
	if err := m.Send("hi"); err == nil || !strings.Contains(err.Error(), "归档") {
		t.Fatalf("archived 发送应禁，实际 err=%v", err)
	}

	// 勾选显示：archived 行带着“已归档”回来，可取消。
	*m.ShowArchivedPtr() = true
	m.syncSideFilters()
	if got := m.sideRowCount(); got != 3 {
		t.Fatalf("勾选显示后可见行 = %d, want 3", got)
	}
	m.archiveBranch("br_1", false)
	if av, _ := findBranchView(m, "br_1"); av.Status != session.StatusPending || !av.CanFork {
		t.Fatalf("取消归档应回 pending 且恢复 fork，实际 %+v", av)
	}
	if got := m.sideRowCount(); got != 3 {
		t.Fatalf("取消归档后可见行 = %d, want 3", got)
	}

	// 远端事件：删除/归档同样并入（多客户端同泵）。
	m.ApplyEvent(newBranchDeletedEvent("br_2"))
	if got := m.sideRowCount(); got != 2 {
		t.Fatalf("远端删除后可见行 = %d, want 2", got)
	}
	m.ApplyEvent(newBranchArchivedEvent("br_1", true))
	*m.ShowArchivedPtr() = false
	m.syncSideFilters()
	if got := m.sideRowCount(); got != 1 {
		t.Fatalf("远端归档+默认隐藏后可见行 = %d, want 1（仅 root）", got)
	}
}

func findBranchView(m *Model, id string) (BranchView, bool) {
	for _, b := range m.Branches() {
		if b.ID == id {
			return b, true
		}
	}
	return BranchView{}, false
}

// 事件小构造：远端同泵并入的删除/归档/新建事件。
func newBranchCreatedEvent(id, goal string) transport.Event {
	return transport.Event{Type: transport.EventBranchCreated, BranchID: id, Payload: goal}
}

func newBranchDeletedEvent(id string) transport.Event {
	return transport.Event{Type: transport.EventBranchDeleted, BranchID: id}
}

func newBranchArchivedEvent(id string, archived bool) transport.Event {
	return transport.Event{Type: transport.EventBranchArchived, BranchID: id, Payload: archived}
}

func countForks(sess *headless.Session) (total, disabled int) {
	for _, h := range sess.Snapshot().Hits {
		if h.Label == "fork" {
			total++
			if h.Disabled {
				disabled++
			}
		}
	}
	return total, disabled
}

// TestSidebarActionButtons 走真帧：三行动作按钮都在画面上，排版干净；
// 点“新建”真多一行并切 active；已归档行的 fork 是 disabled。
func TestSidebarActionButtons(t *testing.T) {
	m := actionFixture(t)
	light := gfx.LightTheme()
	cfg := ui.Configure(ui.NewPage(ui.PageConfig{View: m.Page, Theme: &light}), app.Config{
		Title: "tree-actions", Width: 900, Height: 900,
	})
	sess, err := headless.Open(cfg, nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)
	if err := sess.Expect("layout", "clean"); err != nil {
		t.Fatalf("动作行排版：%v", err)
	}
	for _, want := range []string{"新建", "删除", "归档", "显示已归档"} {
		if !sess.HasText(want) {
			t.Fatalf("画面缺 %q，文本：%q", want, firstN(sess.Texts(), 30))
		}
	}
	// 根筐行没有删除/归档（不可删/不可归档），只有新建。
	if sess.HasText("取消归档") {
		t.Fatalf("无归档时不应有“取消归档”，文本：%q", firstN(sess.Texts(), 30))
	}

	before := m.ActiveBranchID()
	if err := sess.ClickLabel("新建"); err != nil {
		t.Fatal(err)
	}
	if got := m.sideRowCount(); got != 4 {
		t.Fatalf("点新建后可见行 = %d, want 4", got)
	}
	if got := m.ActiveBranchID(); got == before {
		t.Fatalf("点新建后 active 未切走，仍 %q", got)
	}
	if err := sess.Expect("layout", "clean"); err != nil {
		t.Fatalf("新建一行后排版：%v", err)
	}

	// 归档一行：该行 fork 变灰（disabled），行默认隐藏后勾选回来有“取消归档”。
	// fixture 里 br_2 scout 的 fork 本就灰 1 个；归档 br_1 后应再灰 1 个。
	// 点过新建后共 3 个 fork（root 无）：br_1 可点，br_2 灰，新分支可点。
	if total, disabled := countForks(sess); total != 3 || disabled != 1 {
		t.Fatalf("归档前 fork = %d（灰 %d），want 3（灰 1，scout）", total, disabled)
	}
	m.archiveBranch("br_1", true)
	if err := sess.Frame(); err != nil {
		t.Fatal(err)
	}
	*m.ShowArchivedPtr() = true
	m.syncSideFilters()
	if err := sess.Frame(); err != nil {
		t.Fatal(err)
	}
	if !sess.HasText("取消归档") {
		t.Fatalf("勾选显示后应有“取消归档”，文本：%q", firstN(sess.Texts(), 30))
	}
	if err := sess.Expect("layout", "clean"); err != nil {
		t.Fatalf("归档显现后排版：%v", err)
	}
	if total, disabled := countForks(sess); total != 3 || disabled != 2 {
		t.Fatalf("归档显现后 fork = %d（灰 %d），want 3（灰 2，scout+已归档）", total, disabled)
	}
}
