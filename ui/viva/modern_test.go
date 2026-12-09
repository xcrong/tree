package viva

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/transport"
)

// TestTerminalEventShowsAssistant 终端事件必达：发 BranchCompleted 必须
// feed 出 assistant 且状态回 idle（回归： responses 成功但窗口卡 running…）。
func TestTerminalEventShowsAssistant(t *testing.T) {
	ctx := context.Background()
	eng := newStubEngine()
	ws := []session.Workspace{{Path: t.TempDir()}}
	chat := eng.CreateBranch(ctx, "main", ws)
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	m := NewModel(eng, root, chat, testProviders(), "magpie", eng.Subscribe())

	m.ApplyEvent(transport.Event{Type: transport.EventTurnStarted, BranchID: chat.ID})
	if got := m.StatusLine(); got != "running…" {
		t.Fatalf("turnStarted 后状态 = %q, want running…", got)
	}
	m.ApplyEvent(transport.Event{
		Type: transport.EventBranchCompleted, BranchID: chat.ID, Payload: "0123456789 assistant 回包共48字0123456789 assistant 回包共48字",
	})
	found := false
	for _, msg := range m.Messages() {
		if msg.Role == "assistant" && strings.Contains(msg.Text, "assistant 回包") {
			found = true
		}
	}
	if !found {
		t.Fatalf("终端事件后 feed 无 assistant，现有：%+v", m.Messages())
	}
	if got := m.StatusLine(); got != "idle" {
		t.Fatalf("终端事件后状态 = %q, want idle", got)
	}
}

// TestComposerSwitchProvider composer 切 provider + 发一句进 feed（headless）。
func TestComposerSwitchProvider(t *testing.T) {
	ctx := context.Background()
	eng := newStubEngine()
	ws := []session.Workspace{{Path: t.TempDir()}}
	chat := eng.CreateBranch(ctx, "main", ws)
	root := session.Branch{ID: "root", Depth: 0, Goal: "tree", Status: session.StatusPending, Workspaces: ws}
	provs := []providers.CustomProvider{
		{ID: "magpie", Kind: providers.KindResponses, BaseURL: "http://127.0.0.1:3425", Model: "group/great", APIKeyEnv: "MAGPIE_KEY"},
		{ID: "local", Kind: providers.KindChat, BaseURL: "http://127.0.0.1:9999", Model: "test", APIKeyEnv: "LOCAL_KEY"},
	}
	m := NewModel(eng, root, chat, provs, "magpie", eng.Subscribe())
	m.mu.Lock()
	m.centerTab = centerTabRecord
	m.mu.Unlock()

	if err := m.SwitchProvider("local"); err != nil {
		t.Fatal(err)
	}
	if ids := m.ProviderIDs(); len(ids) != 2 || ids[0] != "magpie" {
		t.Fatalf("provider 顺序应 magpie 优先，实际 %+v", ids)
	}
	light := gfx.LightTheme()
	page := ui.NewPage(ui.PageConfig{View: m.Page, Theme: &light})
	inv := new(app.Invalidator)
	driver, err := app.NewDriver(ui.Configure(page, app.Config{
		Title: "tree-test-switch", Width: 900, Height: 600, Invalidator: inv,
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)

	if err := m.Send("hello switch"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		select {
		case ev := <-m.events:
			inv.Post(func() { m.ApplyEvent(ev) })
		default:
			t.Fatalf("第 %d 条事件缺失", i)
		}
	}
	inv.Invalidate()
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	foundUser, foundReply := false, false
	for _, msg := range m.Messages() {
		if msg.Role == "user" && strings.Contains(msg.Text, "hello switch") {
			foundUser = true
		}
		if msg.Role == "assistant" && strings.Contains(msg.Text, "hello switch") {
			foundReply = true
		}
	}
	if !foundUser || !foundReply {
		t.Fatalf("切换后 feed 缺失，user=%v reply=%v，现有 %+v", foundUser, foundReply, m.Messages())
	}
	var texts []string
	for _, tx := range driver.Snapshot().Texts {
		texts = append(texts, tx.Value)
	}
	joined := strings.Join(texts, "\n")
	if !strings.Contains(joined, "hello switch") {
		t.Fatalf("快照里没有输入，前 20 段：%q", firstN(texts, 20))
	}
}

// TestSettingsSaveRoundTrip 设置页保存 TOML round-trip；Key 明文永不进 Redacted/展示。
func TestSettingsSaveRoundTrip(t *testing.T) {
	provs := []providers.CustomProvider{
		{ID: "magpie", Kind: providers.KindResponses, BaseURL: "http://127.0.0.1:3425", Model: "group/great", APIKeyEnv: "MAGPIE_KEY"},
		{ID: "local", Kind: providers.KindChat, BaseURL: "http://127.0.0.1:9999", Model: "test", APIKey: "plain-secret"},
	}
	path := t.TempDir() + "/config.toml"
	if err := SaveConfigFile(path, provs, "magpie", 4, 32); err != nil {
		t.Fatal(err)
	}
	loaded, def, maxSubs, maxIters, err := LoadSettingsFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if def != "magpie" || maxSubs != 4 {
		t.Fatalf("默认值回读错误：def=%q max=%d", def, maxSubs)
	}
	if maxIters != 32 {
		t.Fatalf("max_iters 回读错误：got %d want 32", maxIters)
	}
	if len(loaded) != 2 {
		t.Fatalf("供应商数 = %d, want 2", len(loaded))
	}
	for _, cp := range loaded {
		if got := cp.Redacted(); strings.Contains(got, "plain-secret") {
			t.Fatalf("Redacted 泄露明文：%q", got)
		}
	}
	magpie, err := providers.Find(loaded, "magpie")
	if err != nil {
		t.Fatal(err)
	}
	if magpie.Model != "group/great" || keySourceLabel(magpie) != "api_key_env:MAGPIE_KEY" {
		t.Fatalf("magpie 回读错误：%+v key=%s", magpie, keySourceLabel(magpie))
	}
}

// TestSettingsLoadOldFileWithoutMaxIters 老配置文件缺 max_iters 时回落默认 32。
func TestSettingsLoadOldFileWithoutMaxIters(t *testing.T) {
	path := t.TempDir() + "/config.toml"
	raw := "[providers.magpie]\nkind = \"responses\"\nbase_url = \"http://127.0.0.1:3425\"\nmodel = \"group/great\"\napi_key_env = \"MAGPIE_KEY\"\n\n[defaults]\nprovider = \"magpie\"\nmax_running_subs = 4\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, _, maxIters, err := LoadSettingsFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if maxIters != 32 {
		t.Fatalf("缺省 max_iters 应回落 32，实际 %d", maxIters)
	}
}
