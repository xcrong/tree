package providers

import (
	"os"
	"path/filepath"
	"testing"
)

// retry_* 配置往返：显式值（含 0=关重试 / 0=无上限）不丢；缺省段回落 DefaultRetryConfig。
func TestRetryConfigRoundTrip(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "k")
	base := CustomProvider{ID: "a", Kind: KindChat, BaseURL: "http://x", APIKeyEnv: "TREE_TEST_KEY", Model: "m",
		ModelProfiles: []ModelProfile{{ID: "m"}}}
	dir := t.TempDir()

	// 显式配置（含 0 值）：指针字段必须能把显式 0 与缺省区分开。
	p := filepath.Join(dir, "explicit.toml")
	cfg := Config{
		Providers: []CustomProvider{base}, DefaultProvider: "a", DefaultModel: "m",
		Retry: RetryConfig{Enabled: false, MaxRetries: 0, BaseDelayMs: 1200, MaxDelayMs: 0},
	}
	if err := SaveConfigFile(p, cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	back, err := LoadConfigFileFull(p)
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if back.Retry != cfg.Retry {
		t.Fatalf("retry 往返不一致: got %+v want %+v", back.Retry, cfg.Retry)
	}

	// 旧配置文件缺 retry_* 段：读回默认策略（开、20 次、500ms、5min）。
	q := filepath.Join(dir, "legacy.toml")
	body := `[providers.a]
kind = "chat"
base_url = "http://x"
api_key_env = "TREE_TEST_KEY"
[[providers.a.model_profiles]]
id = "m"

[defaults]
provider = "a"
`
	if err := os.WriteFile(q, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfigFileFull(q)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if got.Retry != DefaultRetryConfig() {
		t.Fatalf("缺省 retry 应为默认策略: got %+v want %+v", got.Retry, DefaultRetryConfig())
	}
}
