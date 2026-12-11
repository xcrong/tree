package engine

import (
	"context"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// 发送即清草稿：Prompt/Steer 受理与消息落盘同一次 save，后来的
// getThread/turn_started 补拉不再带回陈旧 draft，前端清编辑器后不复活。
func TestPromptAndSteerClearDraft(t *testing.T) {
	srv := scriptedServer(t, providers.KindChat)
	bus := transport.NewEventBus()
	e := New(buildProvider(t, providers.KindChat, srv), bus, tools.NewRegistry())
	dir := t.TempDir()

	th := e.CreateThread(context.Background(), "草稿清理", []session.Workspace{{Path: dir}})
	const draft = `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"未发送草稿"}]}]}`
	if err := e.SetDraft(th.ID, draft); err != nil {
		t.Fatalf("SetDraft 失败: %v", err)
	}

	if _, err := e.PromptBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "hi"}}); err != nil {
		t.Fatalf("PromptBlocks 失败: %v", err)
	}
	if got, _ := e.GetThread(th.ID); got.Draft != "" {
		t.Fatalf("Prompt 后草稿未清，Draft=%q", got.Draft)
	}

	// 跑中 steer（空挡插入分支）同样清草稿。
	if err := e.SetDraft(th.ID, draft); err != nil {
		t.Fatalf("跑中 SetDraft 失败: %v", err)
	}
	if _, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "追一句"}}); err != nil {
		t.Fatalf("SteerBlocks 失败: %v", err)
	}
	if got, _ := e.GetThread(th.ID); got.Draft != "" {
		t.Fatalf("Steer 后草稿未清，Draft=%q", got.Draft)
	}

	// 跑完落盘不把草稿带回来。
	done := waitThread(t, e, th.ID, session.StatusSucceeded, 10*time.Second)
	if done.Draft != "" {
		t.Fatalf("终态草稿复活，Draft=%q", done.Draft)
	}
}
