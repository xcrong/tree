package serve

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/xcrong/tree/internal/providers"
)

// TestInitialProviderDegradesWithoutUsableProvider 守 issue #6：无可用供应商不得阻塞启动。
// 空列表与构建失败都应降级为 nil provider + 空 current（引擎发消息时报无 provider），
// 让服务照常起来、用户进设置页补配；健康配置则正常选中构建。
func TestInitialProviderDegradesWithoutUsableProvider(t *testing.T) {
	if p, id, model := initialProvider(nil, ""); p != nil || id != "" || model != "" {
		t.Fatalf("空列表应降级 nil/空/空，实际 p=%v id=%q model=%q", p, id, model)
	}
	broken := []providers.CustomProvider{{
		ID: "a", Kind: providers.KindChat, BaseURL: "http://x", Model: "m1",
		ModelProfiles: []providers.ModelProfile{{ID: "m1"}},
	}}
	if p, id, model := initialProvider(broken, "a"); p != nil || id != "" || model != "" {
		t.Fatalf("构建失败应降级 nil/空/空，实际 p=%v id=%q model=%q", p, id, model)
	}
	ok := []providers.CustomProvider{{
		ID: "a", Kind: providers.KindChat, BaseURL: "http://x", APIKey: "k", Model: "m1",
		ModelProfiles: []providers.ModelProfile{{ID: "m1"}},
	}}
	if p, id, model := initialProvider(ok, "a"); p == nil || id != "a" || model != "m1" {
		t.Fatalf("健康配置应正常构建，实际 p=%v id=%q model=%q", p, id, model)
	}
}

// TestStartBindsBeforeLoadAndReleasesOnFailure 锁交接窗口修复：先占端口再读配置/开库，
// 且绑定成功后任一步失败都释放监听，避免端口被新进程自己占着不放。
func TestStartBindsBeforeLoadAndReleasesOnFailure(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".config", "tree")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// 非合法 TOML：loadFullConfig 必失败，且不会走到开状态库。
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("[defaults\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()

	if _, err := Start(Options{Addr: addr}); err == nil {
		t.Fatal("坏配置应返回错误")
	}
	rebound, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("Start 失败后监听未释放: %v", err)
	}
	_ = rebound.Close()
}
