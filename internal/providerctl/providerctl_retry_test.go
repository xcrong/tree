package providerctl

import (
	"testing"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/providers"
)

// 旧客户端 PUT defaults 省略 retryEnabled（nil）不得默默关掉重试；显式 false 才关并落盘。
func TestSetDefaultsRetryEnabledPointerSemantics(t *testing.T) {
	c := testCtl(t)
	if d := c.GetDefaults(); d.RetryEnabled == nil || !*d.RetryEnabled {
		t.Fatalf("默认 retryEnabled 应为 true: %v", d.RetryEnabled)
	}
	off := false
	out, err := c.SetDefaults(apicontract.DefaultsInfo{Provider: "a", RetryEnabled: &off})
	if err != nil {
		t.Fatalf("SetDefaults 失败: %v", err)
	}
	if out.RetryEnabled == nil || *out.RetryEnabled {
		t.Fatalf("显式 false 回包应为 false: %v", out.RetryEnabled)
	}
	// 省略 retryEnabled 的旧客户端：保持已关，不悄悄回开也不悄悄误关。
	if _, err := c.SetDefaults(apicontract.DefaultsInfo{Provider: "a"}); err != nil {
		t.Fatalf("SetDefaults 失败: %v", err)
	}
	if d := c.GetDefaults(); d.RetryEnabled == nil || *d.RetryEnabled {
		t.Fatalf("省略 retryEnabled 应保持 false: %v", d.RetryEnabled)
	}
	cfg, err := providers.LoadConfigFileFull(c.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Retry.Enabled {
		t.Fatalf("落盘 retry_enabled 应保持 false: %+v", cfg.Retry)
	}
	// 缺省态下省略 retryEnabled（nil）也不得把开着的重试误关。
	c2 := testCtl(t)
	if _, err := c2.SetDefaults(apicontract.DefaultsInfo{Provider: "a"}); err != nil {
		t.Fatalf("SetDefaults 失败: %v", err)
	}
	if cfg, err := providers.LoadConfigFileFull(c2.cfgPath); err != nil || !cfg.Retry.Enabled {
		t.Fatalf("省略 retryEnabled 不应关掉默认开启的重试: %+v err=%v", cfg.Retry, err)
	}
}
