// 中央工作区文件 tab：默认打开文件，切分支三者一起换，空态有引导。
package viva

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/ui"

	"github.com/xcrong/tree/internal/session"
)

// newFilesModel 建带真文件的 Model：TempDir 写一个文件，chat 工作区指向它。
func newFilesModel(t *testing.T, name, content string) (*Model, string) {
	t.Helper()
	ctx := context.Background()
	eng := newStubEngine()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	ws := []session.Workspace{{Path: dir}}
	chat := eng.CreateBranch(ctx, "main", ws)
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	m := NewModel(eng, root, chat, testProviders(), "magpie", eng.Subscribe())
	return m, dir
}

func openFilesDriver(t *testing.T, m *Model) (*app.Driver, *app.Invalidator) {
	t.Helper()
	light := gfx.LightTheme()
	page := ui.NewPage(ui.PageConfig{View: m.Page, Theme: &light})
	inv := new(app.Invalidator)
	driver, err := app.NewDriver(ui.Configure(page, app.Config{
		Title: "tree-files", Width: 900, Height: 600, Invalidator: inv,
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

// TestFilesDefaultTab 默认中央是文件：三 tab 在，文件 editor 有真文件内容。
func TestFilesDefaultTab(t *testing.T) {
	m, _ := newFilesModel(t, "hello.txt", "hello-file-content")
	if got := m.activeCenter(); got != centerTabFiles {
		t.Fatalf("默认中央 = %q, want files", got)
	}
	driver, _ := openFilesDriver(t, m)
	joined := snapshotTexts(driver)
	for _, want := range []string{"文件", "记录", "气泡", "hello-file-content"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("快照缺 %q，前 30 段：%q", want, firstN(snapshotTextsList(driver), 30))
		}
	}
	if _, ok := hitByLabel(driver, "文件"); !ok {
		t.Fatalf("缺文件 editor，现有 label：%q", hitLabels(driver))
	}
}

// TestFilesSwitchBranch 切分支三者一起换：文件 + 记录 + 气泡。
func TestFilesSwitchBranch(t *testing.T) {
	ctx := context.Background()
	eng := newStubEngine()
	dirA := t.TempDir()
	dirB := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirA, "a.txt"), []byte("content-A"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "b.txt"), []byte("content-B"), 0o600); err != nil {
		t.Fatal(err)
	}
	wsA := []session.Workspace{{Path: dirA}}
	wsB := []session.Workspace{{Path: dirB}}
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: wsA}
	brA := session.Branch{ID: "br_1", Depth: 1, Kind: session.KindWorker, Goal: "分支A", Workspaces: wsA,
		Messages: []session.Message{{Role: "user", Blocks: []session.Block{{Kind: "text", Text: "hello-A"}}}}}
	brB := session.Branch{ID: "br_2", Depth: 1, Kind: session.KindWorker, Goal: "分支B", Workspaces: wsB,
		Messages: []session.Message{{Role: "user", Blocks: []session.Block{{Kind: "text", Text: "hello-B"}}}}}
	_ = ctx
	m := NewModel(eng, root, brA, testProviders(), "magpie", eng.Subscribe())
	m.SetBranches(root, []session.Branch{brA, brB})
	m.HydrateFeedFromBranch(brA)
	m.syncActiveFile()
	if ent := m.activeFileEntry(); !strings.Contains(ent.Content, "content-A") {
		t.Fatalf("Hydrate A 后文件应是 A，实际 %+v", ent)
	}
	if got := m.RecordText(); !strings.Contains(got, "hello-A") {
		t.Fatalf("Hydrate A 后记录应是 A，实际 %q", got)
	}
	m.enterBranch("br_2")
	m.syncActiveFeed()
	m.syncActiveFile()
	if ent := m.activeFileEntry(); !strings.Contains(ent.Content, "content-B") || strings.Contains(ent.Content, "content-A") {
		t.Fatalf("切到 B 后文件应只有 B，实际 %+v", ent)
	}
	if got := m.RecordText(); !strings.Contains(got, "hello-B") || strings.Contains(got, "hello-A") {
		t.Fatalf("切到 B 后记录应只有 B，实际 %q", got)
	}
	if msgs := m.Messages(); len(msgs) == 0 || !strings.Contains(msgs[0].Text, "hello-B") {
		t.Fatalf("切到 B 后气泡应是 B，实际 %+v", msgs)
	}
	driver, inv := openFilesDriver(t, m)
	if got := snapshotTexts(driver); !strings.Contains(got, "content-B") {
		t.Fatalf("驱动帧缺 B 文件，前 30 段：%q", firstN(snapshotTextsList(driver), 30))
	}
	m.enterBranch("br_1")
	m.syncActiveFeed()
	m.syncActiveFile()
	inv.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if got := snapshotTexts(driver); !strings.Contains(got, "content-A") {
		t.Fatalf("切回 A 后驱动帧缺 A 文件，前 30 段：%q", firstN(snapshotTextsList(driver), 30))
	}
}

// TestFilesEmptyState 无文件时空态：标题 + 引导都在。
func TestFilesEmptyState(t *testing.T) {
	ctx := context.Background()
	eng := newStubEngine()
	dir := t.TempDir() // 空目录，无文件
	ws := []session.Workspace{{Path: dir}}
	chat := eng.CreateBranch(ctx, "main", ws)
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	m := NewModel(eng, root, chat, testProviders(), "magpie", eng.Subscribe())
	driver, _ := openFilesDriver(t, m)
	joined := snapshotTexts(driver)
	for _, want := range []string{"暂无工作区文件", "下方输入继续对话"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("空态缺 %q，前 30 段：%q", want, firstN(snapshotTextsList(driver), 30))
		}
	}
}

// TestFilesDiffDefault Diff 非空默认打开改动区：Diff 文本与文件内容同在。
func TestFilesDiffDefault(t *testing.T) {
	m, _ := newFilesModel(t, "app.txt", "file-body")
	ws := []session.Workspace{{Path: t.TempDir()}}
	// 手工补一个带 Diff 的分支行：SetBranches/Hydrate 同口径经 files 元数据带入。
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	br := session.Branch{ID: "br_9", Depth: 1, Kind: session.KindWorker, Goal: "改动分支",
		Workspaces: ws, Diff: []byte("call_id-diff-1"),
		Messages: []session.Message{{Role: "user", Blocks: []session.Block{{Kind: "text", Text: "hi-diff"}}}}}
	m.SetBranches(root, []session.Branch{br})
	m.HydrateFeedFromBranch(br)
	m.syncActiveFile()
	// 文件不在 br 的工作区（TempDir 空），补一个真文件进该分支目录再重选。
	if err := os.WriteFile(filepath.Join(ws[0].Path, "code.txt"), []byte("file-body"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	delete(m.files, "br_9")
	m.mu.Unlock()
	m.syncActiveFile()
	ent := m.activeFileEntry()
	if !ent.HasDiff || !strings.Contains(ent.DiffText, "call_id-diff-1") {
		t.Fatalf("Diff 元数据缺失，实际 %+v", ent)
	}
	driver, _ := openFilesDriver(t, m)
	joined := snapshotTexts(driver)
	for _, want := range []string{"改动", "call_id-diff-1", "file-body"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("改动区缺 %q，前 30 段：%q", want, firstN(snapshotTextsList(driver), 30))
		}
	}
}

// TestFilesHeadless 走 skill §5 的 headless 检查：三 tab 可点、帧干净、文件在。
func TestFilesHeadless(t *testing.T) {
	m, _ := newFilesModel(t, "hello.txt", "hello-file-content")
	light := gfx.LightTheme()
	page := ui.NewPage(ui.PageConfig{View: m.Page, Theme: &light})
	sess, err := headless.Open(ui.Configure(page, app.Config{
		Title: "tree-files-headless", Width: 900, Height: 600,
	}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)
	if err := sess.Expect("layout", "clean"); err != nil {
		t.Fatalf("layout 不干净：%v", err)
	}
	for _, label := range []string{"文件", "记录", "气泡"} {
		if _, ok := sess.Hit(label); !ok {
			t.Fatalf("缺 tab %q，树：%q", label, sess.Tree(""))
		}
	}
	if !sess.HasText("hello-file-content") {
		t.Fatalf("缺文件内容，文本：%q", firstN(sess.Texts(), 30))
	}
	if err := sess.ClickLabel("记录"); err != nil {
		t.Fatal(err)
	}
	if err := sess.ClickLabel("文件"); err != nil {
		t.Fatal(err)
	}
	if !sess.HasText("hello-file-content") {
		t.Fatalf("切回文件后缺内容，文本：%q", firstN(sess.Texts(), 30))
	}
	if err := sess.Resize(720, 640); err != nil {
		t.Fatal(err)
	}
	if err := sess.Expect("layout", "clean"); err != nil {
		t.Fatalf("窄窗 layout 不干净：%v", err)
	}
}
