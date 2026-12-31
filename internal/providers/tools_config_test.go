package providers

import (
	"os"
	"path/filepath"
	"testing"
)

func TestToolsConfigDisabledParseAndRoundtrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	// 未知工具名只 warn 不拒绝；重复/空白归一；顺序稳定。
	raw := "[tools]\ndisabled = [\" spawn \", \"unknown_tool\", \"spawn\", \"mcp_future_tool\"]\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFileFull(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"mcp_future_tool", "spawn", "unknown_tool"}
	if len(cfg.Tools.Disabled) != len(want) {
		t.Fatalf("[tools].disabled 解析不符: %v want %v", cfg.Tools.Disabled, want)
	}
	for i := range want {
		if cfg.Tools.Disabled[i] != want[i] {
			t.Fatalf("[tools].disabled 解析不符: %v want %v", cfg.Tools.Disabled, want)
		}
	}
	if err := SaveConfigFile(path, cfg); err != nil {
		t.Fatal(err)
	}
	again, err := LoadConfigFileFull(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Tools.Disabled) != len(want) {
		t.Fatalf("保存往返丢掉 [tools].disabled: %v want %v", again.Tools.Disabled, want)
	}
	for i := range want {
		if again.Tools.Disabled[i] != want[i] {
			t.Fatalf("保存往返不符: %v want %v", again.Tools.Disabled, want)
		}
	}
}
