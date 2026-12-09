// 中央记录 editor 回归：默认 editor 展示当前分支会话记录（含重启回填），
// 切分支跟着换，底栏仍可发消息。气泡三档口径不动，藏到次 tab。
package viva

import (
	"context"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/ui"

	"github.com/xcrong/tree/internal/session"
)

// newRecordModel 是 editor 测试的共通 Model：显式切到 record tab（中央默认已是文件）。
func newRecordModel(t *testing.T) *Model {
	t.Helper()
	ctx := context.Background()
	eng := newStubEngine()
	ws := []session.Workspace{{Path: t.TempDir()}}
	chat := eng.CreateBranch(ctx, "main", ws)
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	m := NewModel(eng, root, chat, testProviders(), "magpie", eng.Subscribe())
	m.mu.Lock()
	m.centerTab = centerTabRecord
	m.mu.Unlock()
	return m
}

func openRecordDriver(t *testing.T, m *Model) (*app.Driver, *app.Invalidator) {
	t.Helper()
	light := gfx.LightTheme()
	page := ui.NewPage(ui.PageConfig{View: m.Page, Theme: &light})
	inv := new(app.Invalidator)
	driver, err := app.NewDriver(ui.Configure(page, app.Config{
		Title: "tree-record", Width: 900, Height: 600, Invalidator: inv,
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	inv.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	return driver, inv
}

// TestRecordShowsHydratedFeed 回填回归（editor 版）：Hydrate 的历史进 editor，
// tool 只留名字行，toolresult 不进，reasoning 进 editor。
func TestRecordShowsHydratedFeed(t *testing.T) {
	m := newRecordModel(t)
	m.HydrateFeedFromBranch(session.Branch{
		ID: "br_1", Depth: 1, Kind: session.KindWorker, Goal: "main",
		Messages: []session.Message{
			{Role: "user", Blocks: []session.Block{{Kind: "text", Text: "hi"}}},
			{Role: "assistant", Blocks: []session.Block{
				{Kind: "reasoning", Text: "先想一下"},
				{Kind: "toolcall", Name: "list"},
				{Kind: "text", Text: "done"},
			}},
			{Role: "tool", Blocks: []session.Block{{Kind: "toolresult", Text: "big-output-should-not-show"}}},
		},
	})
	got := m.RecordText()
	for _, want := range []string{"hi", "list", "先想一下", "done"} {
		if !strings.Contains(got, want) {
			t.Fatalf("RecordText 缺 %q，实际 %q", want, got)
		}
	}
	if strings.Contains(got, "big-output-should-not-show") {
		t.Fatalf("toolresult 不应进 editor，实际 %q", got)
	}
	driver, _ := openRecordDriver(t, m)
	joined := snapshotTexts(driver)
	for _, want := range []string{"hi", "list", "先想一下", "done", "Tool Activity"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("快照缺 %q，前 30 段：%q", want, firstN(snapshotTextsList(driver), 30))
		}
	}
	if _, ok := hitByLabel(driver, "会话记录"); !ok {
		t.Fatalf("缺 editor（会话记录），现有 label：%q", hitLabels(driver))
	}
	if strings.Contains(joined, "big-output-should-not-show") {
		t.Fatalf("快照不应含 toolresult，前 30 段：%q", firstN(snapshotTextsList(driver), 30))
	}
}

// TestRecordSwitchBranch 切分支 editor 跟着换：SetBranches 预填各分支 feed，
// branchID 一切（enterBranch），下帧 editor 即换分支记录。
func TestRecordSwitchBranch(t *testing.T) {
	m := newRecordModel(t)
	ws := []session.Workspace{{Path: t.TempDir()}}
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	brA := session.Branch{ID: "br_1", Depth: 1, Kind: session.KindWorker, Goal: "分支A", Workspaces: ws,
		Messages: []session.Message{{Role: "user", Blocks: []session.Block{{Kind: "text", Text: "hello-A"}}}}}
	brB := session.Branch{ID: "br_2", Depth: 1, Kind: session.KindWorker, Goal: "分支B", Workspaces: ws,
		Messages: []session.Message{{Role: "user", Blocks: []session.Block{{Kind: "text", Text: "hello-B"}}}}}
	m.SetBranches(root, []session.Branch{brA, brB})
	m.HydrateFeedFromBranch(brA)
	if got := m.RecordText(); !strings.Contains(got, "hello-A") || strings.Contains(got, "hello-B") {
		t.Fatalf("Hydrate A 后 editor 应只有 A，实际 %q", got)
	}
	// 切到 B：enterBranch 只改 branchID，syncActiveFeed 换 feed（Page 首同逻辑）。
	m.enterBranch("br_2")
	m.syncActiveFeed()
	if got := m.RecordText(); !strings.Contains(got, "hello-B") || strings.Contains(got, "hello-A") {
		t.Fatalf("切到 B 后 editor 应只有 B，实际 %q", got)
	}
	// 驱动帧同样跟着换。
	driver, inv := openRecordDriver(t, m)
	if got := snapshotTexts(driver); !strings.Contains(got, "hello-B") {
		t.Fatalf("驱动帧缺 B，前 30 段：%q", firstN(snapshotTextsList(driver), 30))
	}
	m.enterBranch("br_1")
	m.syncActiveFeed()
	inv.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if got := snapshotTexts(driver); !strings.Contains(got, "hello-A") {
		t.Fatalf("切回 A 后驱动帧缺 A，前 30 段：%q", firstN(snapshotTextsList(driver), 30))
	}
}

// TestRecordToolModes editor 三档：Standard 全露，Collapse 组收成标题，
// Latest 只露最新；user/assistant 正文三档都在。
func TestRecordToolModes(t *testing.T) {
	m := newRecordModel(t)
	setFeed(m, []RenderedMsg{
		{Role: "user", Text: "跑两份测试"},
		{Role: "tool", Text: "run-a", ToolDone: true},
		{Role: "tool", Text: "run-b", ToolDone: true},
		{Role: "assistant", Text: "两份都过了"},
	})
	driver, _ := openRecordDriver(t, m)
	joined := snapshotTexts(driver)
	for _, want := range []string{"Tool Activity · 2", "run-a", "run-b", "两份都过了"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("Standard 缺 %q，前 30 段：%q", want, firstN(snapshotTextsList(driver), 30))
		}
	}
	clickLabel(t, driver, "Collapse All")
	joined = snapshotTexts(driver)
	if !strings.Contains(joined, "Tool Activity · 2") {
		t.Fatalf("Collapse All 后组头应保留，前 30 段：%q", firstN(snapshotTextsList(driver), 30))
	}
	for _, gone := range []string{"run-a", "run-b"} {
		if strings.Contains(joined, gone) {
			t.Fatalf("Collapse All 后组内行 %q 应折起，前 30 段：%q", gone, firstN(snapshotTextsList(driver), 30))
		}
	}
	if !strings.Contains(joined, "两份都过了") {
		t.Fatalf("Collapse All 折掉了正文，前 30 段：%q", firstN(snapshotTextsList(driver), 30))
	}
	clickLabel(t, driver, "Show Latest")
	joined = snapshotTexts(driver)
	if !strings.Contains(joined, "run-b") || strings.Contains(joined, "run-a") {
		t.Fatalf("Show Latest 应只露最新一行，前 30 段：%q", firstN(snapshotTextsList(driver), 30))
	}
	clickLabel(t, driver, "Standard")
	if got := snapshotTexts(driver); !strings.Contains(got, "run-a") || !strings.Contains(got, "run-b") {
		t.Fatalf("切回 Standard 后两行应都回来，前 30 段：%q", firstN(snapshotTextsList(driver), 30))
	}
}

// TestRecordHeadless 走 skill §5 的 headless 检查：帧无裁切/溢出、
// 三档选择器按可达名可点、editor 有对应控件。实窗（IME/焦点/GPU）不在单测范围。
func TestRecordHeadless(t *testing.T) {
	m := newRecordModel(t)
	setFeed(m, []RenderedMsg{
		{Role: "user", Text: "跑两份测试"},
		{Role: "tool", Text: "run-a", ToolDone: true},
		{Role: "tool", Text: "run-b", ToolDone: true},
		{Role: "assistant", Text: "两份都过了"},
	})
	light := gfx.LightTheme()
	page := ui.NewPage(ui.PageConfig{View: m.Page, Theme: &light})
	sess, err := headless.Open(ui.Configure(page, app.Config{
		Title: "tree-record-headless", Width: 900, Height: 600,
	}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)
	if err := sess.Expect("layout", "clean"); err != nil {
		t.Fatalf("layout 不干净：%v", err)
	}
	for _, label := range []string{"Standard", "Collapse All", "Show Latest"} {
		if _, ok := sess.Hit(label); !ok {
			t.Fatalf("三档选择器缺 %q，树：%q", label, sess.Tree(""))
		}
	}
	if !sess.HasText("Tool Activity · 2") {
		t.Fatalf("Standard 下缺工具组，文本：%q", firstN(sess.Texts(), 30))
	}
	if _, ok := sess.Hit("会话记录"); !ok {
		t.Fatalf("缺 editor（会话记录），树：%q", sess.Tree(""))
	}
	if err := sess.ClickLabel("Collapse All"); err != nil {
		t.Fatal(err)
	}
	if sess.HasText("run-a") || !sess.HasText("两份都过了") {
		t.Fatalf("Collapse All 后应为“组头在、组内行折”，文本：%q", firstN(sess.Texts(), 30))
	}
	if err := sess.Resize(720, 640); err != nil {
		t.Fatal(err)
	}
	if err := sess.Expect("layout", "clean"); err != nil {
		t.Fatalf("窄窗 layout 不干净：%v", err)
	}
}

// TestRecordSendKeepsEditor 底栏仍可发消息：Send 进 feed 即进 editor，快照可见。
func TestRecordSendKeepsEditor(t *testing.T) {
	ctx := context.Background()
	eng := newStubEngine()
	ws := []session.Workspace{{Path: t.TempDir()}}
	chat := eng.CreateBranch(ctx, "main", ws)
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	m := NewModel(eng, root, chat, testProviders(), "magpie", eng.Subscribe())
	m.mu.Lock()
	m.centerTab = centerTabRecord
	m.mu.Unlock()
	if err := m.Send("hello-record"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		select {
		case ev := <-m.events:
			m.ApplyEvent(ev)
		default:
			t.Fatalf("第 %d 条事件缺失", i)
		}
	}
	if got := m.RecordText(); !strings.Contains(got, "hello-record") {
		t.Fatalf("Send 后 RecordText 缺输入，实际 %q", got)
	}
	driver, _ := openRecordDriver(t, m)
	if got := snapshotTexts(driver); !strings.Contains(got, "hello-record") {
		t.Fatalf("Send 后快照缺输入，前 20 段：%q", firstN(snapshotTextsList(driver), 20))
	}
}
