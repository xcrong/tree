package engine

import (
	"testing"

	"github.com/xcrong/tree/internal/providers"
)

// 拒图记忆：标记后同 provider+model 命中，异模型不命中；reqHasImages 只认真带图。
func TestVisionDeniedMemory(t *testing.T) {
	e := &Engine{}
	if e.visionDeniedFor(nil, "m1") {
		t.Fatal("未标记不应命中")
	}
	e.markVisionDenied(nil, "m1")
	if !e.visionDeniedFor(nil, "m1") {
		t.Fatal("标记后应命中")
	}
	if e.visionDeniedFor(nil, "m2") {
		t.Fatal("异模型不应命中")
	}
	if reqHasImages(&providers.ChatReq{}) {
		t.Fatal("空请求不带图")
	}
	if !reqHasImages(&providers.ChatReq{ToolImages: map[string][]string{"c1": {"data:image/png;base64,x"}}}) {
		t.Fatal("ToolImages 应判带图")
	}
	req := &providers.ChatReq{Messages: []providers.Message{{Role: "user", Blocks: []providers.Block{{Kind: "image"}}}}}
	if !reqHasImages(req) {
		t.Fatal("image 块应判带图")
	}
}
