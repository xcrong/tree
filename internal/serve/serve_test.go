package serve

import (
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
