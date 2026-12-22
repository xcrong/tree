package providers

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCodemodeConfigRoundtripAndValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	raw := "[codemode]\nmode = \"only\"\ninline_budget = 120\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFileFull(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Codemode.Mode != "only" || cfg.Codemode.InlineBudget != 120 {
		t.Fatalf("[codemode] 解析不符: %+v", cfg.Codemode)
	}
	if err := SaveConfigFile(path, cfg); err != nil {
		t.Fatal(err)
	}
	again, err := LoadConfigFileFull(path)
	if err != nil || again.Codemode != cfg.Codemode {
		t.Fatalf("保存往返失败: %+v err=%v", again.Codemode, err)
	}
	if err := ValidateCodemode(CodemodeConfig{Mode: "bogus"}); err == nil {
		t.Fatal("非法 mode 应报错")
	}
	if err := ValidateCodemode(CodemodeConfig{InlineBudget: -1}); err == nil {
		t.Fatal("负 inline_budget 应报错")
	}
}
