package engine

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// TestPromptBlocksOrder 覆盖有序块核心：[text,image,text] 与 [image,text] 两种序
// 按输入序落盘进 Messages，且 buildReq 拼出 data URL；非法附件中文错且不追加。
func TestPromptBlocksOrder(t *testing.T) {
	ctx := context.Background()
	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	store := t.TempDir()
	e.SetStoreDir(store)

	mkThread := func() (string, string) {
		th := e.CreateThread(ctx, "", []session.Workspace{{Path: t.TempDir()}})
		raw := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x01, 0x02}
		attID, err := session.SaveAttachment(store, th.ID, "a.png", "image/png", raw)
		if err != nil {
			t.Fatalf("SaveAttachment 失败: %v", err)
		}
		return th.ID, attID
	}

	// 交错序：[text,image,text] 原样落盘。
	thID, attID := mkThread()
	raw := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x01, 0x02}
	if _, err := e.PromptBlocks(ctx, thID, []BlockInput{
		{Kind: "text", Text: "先看"},
		{Kind: "image", ImageID: attID},
		{Kind: "text", Text: "再说"},
	}); err != nil {
		t.Fatalf("PromptBlocks 交错序失败: %v", err)
	}
	got, _ := e.GetThread(thID)
	if len(got.Messages) == 0 {
		t.Fatal("PromptBlocks 后应有 user 消息")
	}
	um := got.Messages[0]
	if len(um.Blocks) != 3 {
		t.Fatalf("交错序应为 3 块，实际 %d 块: %+v", len(um.Blocks), um.Blocks)
	}
	if um.Blocks[0].Kind != "text" || um.Blocks[0].Text != "先看" {
		t.Fatalf("首块应为 text 先看，实际 %+v", um.Blocks[0])
	}
	if um.Blocks[1].Kind != "image" || um.Blocks[1].Name != attID || um.Blocks[1].Args != "image/png" || um.Blocks[1].Text != "" {
		t.Fatalf("图块应为 {image, Name=attID, Args=mime, Text=\"\"}，实际 %+v", um.Blocks[1])
	}
	if um.Blocks[2].Kind != "text" || um.Blocks[2].Text != "再说" {
		t.Fatalf("尾块应为 text 再说，实际 %+v", um.Blocks[2])
	}

	// 逆序：[image,text] 原样落盘。
	thID2, attID2 := mkThread()
	if _, err := e.PromptBlocks(ctx, thID2, []BlockInput{
		{Kind: "image", ImageID: attID2},
		{Kind: "text", Text: "图在前"},
	}); err != nil {
		t.Fatalf("PromptBlocks 逆序失败: %v", err)
	}
	got2, _ := e.GetThread(thID2)
	um2 := got2.Messages[0]
	if len(um2.Blocks) != 2 || um2.Blocks[0].Kind != "image" || um2.Blocks[1].Kind != "text" {
		t.Fatalf("逆序应为 [image,text]，实际 %+v", um2.Blocks)
	}

	// buildReq：图块拼出 data URL 且内容一致；system 注入不带图。
	done := waitThread(t, e, thID, session.StatusSucceeded, 10*time.Second)
	_ = done
	req := e.buildReq(thID)
	if req == nil {
		t.Fatal("buildReq 返回 nil")
	}
	var found bool
	for _, m := range req.Messages {
		if m.Role == "system" {
			for _, b := range m.Blocks {
				if b.Kind == "image" {
					t.Fatal("system 注入不应带图")
				}
			}
			continue
		}
		for _, b := range m.Blocks {
			if b.Kind != "image" {
				continue
			}
			found = true
			if b.Name != attID {
				t.Fatalf("buildReq 图块 Name 应透传附件 ID，实际 %q", b.Name)
			}
			if b.Text != "" {
				t.Fatalf("buildReq 图块 Text 应留空，实际 %q", b.Text)
			}
			const prefix = "data:image/png;base64,"
			if !strings.HasPrefix(b.Args, prefix) {
				t.Fatalf("buildReq 图块 Args 应为 data URL 前缀 %q，实际 %.60q", prefix, b.Args)
			}
			dec, derr := base64.StdEncoding.DecodeString(strings.TrimPrefix(b.Args, prefix))
			if derr != nil {
				t.Fatalf("buildReq data URL base64 解码失败: %v", derr)
			}
			if string(dec) != string(raw) {
				t.Fatal("buildReq data URL 解码后与原图不一致")
			}
		}
	}
	if !found {
		t.Fatal("buildReq 未找到 image 块（data URL 拼装缺失）")
	}

	// 非法附件：中文错（含附件/图片）且不追加消息。
	th3 := e.CreateThread(ctx, "", []session.Workspace{{Path: t.TempDir()}})
	for _, bad := range []string{"att_xxxxxxxxxxxxxxxx.png", "bad-id"} {
		if _, err := e.PromptBlocks(ctx, th3.ID, []BlockInput{{Kind: "image", ImageID: bad}}); err == nil ||
			!(strings.Contains(err.Error(), "附件") || strings.Contains(err.Error(), "图片")) {
			t.Fatalf("非法附件 %q 应报含附件/图片的中文错，实际 err=%v", bad, err)
		}
	}
	got3, _ := e.GetThread(th3.ID)
	if len(got3.Messages) != 0 {
		t.Fatalf("非法附件应不追加消息，实际 %d 条", len(got3.Messages))
	}
	if got3.Status == session.StatusRunning {
		t.Fatal("非法附件拒绝后不应进 running")
	}

	// 全空 text+无合法图：400 口径中文错（含空/附件）且不追加。
	th4 := e.CreateThread(ctx, "", []session.Workspace{{Path: t.TempDir()}})
	for _, inputs := range [][]BlockInput{
		{},
		{{Kind: "text", Text: "   "}},
		{{Kind: "text", Text: ""}, {Kind: "text", Text: "  "}},
	} {
		if _, err := e.PromptBlocks(ctx, th4.ID, inputs); err == nil ||
			!(strings.Contains(err.Error(), "空") || strings.Contains(err.Error(), "附件")) {
			t.Fatalf("全空输入 %+v 应报含空/附件的中文错，实际 err=%v", inputs, err)
		}
	}
	got4, _ := e.GetThread(th4.ID)
	if len(got4.Messages) != 0 {
		t.Fatalf("全空输入应不追加消息，实际 %d 条", len(got4.Messages))
	}

	// kind 非法：中文错（含附件）。
	if _, err := e.PromptBlocks(ctx, th4.ID, []BlockInput{{Kind: "video", Text: "x"}}); err == nil ||
		!strings.Contains(err.Error(), "附件") {
		t.Fatalf("非法 kind 应报含附件的中文错，实际 err=%v", err)
	}

	// 纯 text 输入：单 text 块落盘。
	th5 := e.CreateThread(ctx, "", []session.Workspace{{Path: t.TempDir()}})
	if _, err := e.PromptBlocks(ctx, th5.ID, []BlockInput{{Kind: "text", Text: "纯文本"}}); err != nil {
		t.Fatalf("纯文本应成功: %v", err)
	}
	got5, _ := e.GetThread(th5.ID)
	if len(got5.Messages) != 1 || len(got5.Messages[0].Blocks) != 1 ||
		got5.Messages[0].Blocks[0].Kind != "text" || got5.Messages[0].Blocks[0].Text != "纯文本" {
		t.Fatalf("纯文本应只剩单 text 块，实际 %+v", got5.Messages)
	}
	waitThread(t, e, th5.ID, session.StatusSucceeded, 10*time.Second)

	// Prompt 单文本回归：等价于单 text 块。
	th6 := e.CreateThread(ctx, "", []session.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(ctx, th6.ID, "单文本"); err != nil {
		t.Fatalf("Prompt 应成功: %v", err)
	}
	got6, _ := e.GetThread(th6.ID)
	if len(got6.Messages) != 1 || len(got6.Messages[0].Blocks) != 1 ||
		got6.Messages[0].Blocks[0].Kind != "text" {
		t.Fatalf("Prompt 应只剩单 text 块，实际 %+v", got6.Messages)
	}
	waitThread(t, e, th6.ID, session.StatusSucceeded, 10*time.Second)

	// 标题推导排除图片：mime/alt 与思考流不得污染。
	titleMsgs := []session.Message{{Role: "user", Blocks: []session.Block{
		{Kind: "text", Text: "整理桌面"},
		{Kind: "image", Name: "att_xxxxxxxxxxxxxxxx.png", Args: "image/png", Text: "alt污染"},
		{Kind: "reasoning", Text: "思考污染"},
	}}}
	if got := firstUserText(titleMsgs); got != "整理桌面" {
		t.Fatalf("标题文本应只取 text/dispatch/done，实际 %q", got)
	}
}
