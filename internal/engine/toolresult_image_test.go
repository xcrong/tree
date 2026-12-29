package engine

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

func boolPtr(b bool) *bool { return &b }

// 工具图片字节 → 附件落盘 + jsonl 仅存引用 → buildReq 按 vision 回读拼 data URL 的整条链。
func TestToolResultImageAttachmentChain(t *testing.T) {
	store := t.TempDir()
	p := providers.NewChatProvider("http://127.0.0.1:1", "vis", "", nil)
	p.ModelProfiles = []providers.ModelProfile{{ID: "vis", Vision: providers.CloneBoolPtr(boolPtr(true))}, {ID: "txt", Vision: providers.CloneBoolPtr(boolPtr(false))}}
	e := New(p, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(store)
	th := e.CreateThread(context.Background(), "img", []domain.Workspace{{Path: t.TempDir()}})

	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")
	res := tools.Result{Output: "Read image file a.png [image/png].", Image: png, ImageMIME: "image/png"}
	msg, _, ok := e.appendToolResult(th.ID, "c1", "read", res)
	if !ok || len(msg.Blocks) != 1 {
		t.Fatalf("appendToolResult 失败: ok=%v msg=%+v", ok, msg)
	}
	blk := msg.Blocks[0]
	if blk.Kind != "toolresult" || blk.ToolID != "c1" || blk.IsErr || blk.Text != res.Output ||
		!strings.HasPrefix(blk.Name, "att_") || !strings.HasSuffix(blk.Name, ".png") || blk.Args != "image/png" {
		t.Fatalf("toolresult 块形状错误: %+v", blk)
	}
	got, mime, err := domain.OpenAttachment(store, th.ID, blk.Name)
	if err != nil || mime != "image/png" || string(got) != string(png) {
		t.Fatalf("附件回放错误: err=%v mime=%q len=%d", err, mime, len(got))
	}
	jsonl, err := os.ReadFile(filepath.Join(store, th.ID, "thread.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(jsonl), base64.StdEncoding.EncodeToString(png)) || !strings.Contains(string(jsonl), blk.Name) {
		t.Fatalf("jsonl 应只存引用不含 base64: %s", jsonl)
	}

	// vision 模型：buildReq 凭 attID 拼 data URL。
	req := e.buildReq(th.ID)
	wantURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	if len(req.ToolImages["c1"]) != 1 || req.ToolImages["c1"][0] != wantURL {
		t.Fatalf("vision 请求缺 tool 图片: %+v", req.ToolImages)
	}

	// 无 vision 模型：只留文本，历史块引用仍在。
	if err := e.SetThreadProvider(th.ID, testProviderID, "txt"); err != nil {
		t.Fatal(err)
	}
	plain := e.buildReq(th.ID)
	if len(plain.ToolImages) != 0 {
		t.Fatalf("非 vision 请求不应带 tool 图片: %+v", plain.ToolImages)
	}
	for _, m := range plain.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "toolresult" && b.ToolID == "c1" && b.Text != res.Output {
				t.Fatalf("非 vision 模型应见占位文本，实际 %+v", b)
			}
		}
	}

	// 附件缺失：降级文本占位，不炸请求。
	if err := e.SetThreadProvider(th.ID, testProviderID, "vis"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(store, th.ID, "attachments", blk.Name)); err != nil {
		t.Fatal(err)
	}
	degraded := e.buildReq(th.ID)
	if len(degraded.ToolImages) != 0 {
		t.Fatalf("附件缺失不应带图: %+v", degraded.ToolImages)
	}
}
