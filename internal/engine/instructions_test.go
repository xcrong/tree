package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

// TestBuildReqInjectsAgentsMD Workspace 根的 AGENTS.md 必须成为首条 system 消息，
// 否则模型看不到Workspace 硬约束（tree 自改 web 时漂移出已废除 composer 的回归点）。
func TestBuildReqInjectsAgentsMD(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("AGENTS.md", "无独立 composer，尾空段落即输入位")

	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	// 同路径重复 Workspace 只应注入一份。
	th := e.CreateThread(context.Background(), "g", []domain.Workspace{{Path: dir}, {Path: dir}})
	req := e.buildReq(th.ID)
	if req == nil {
		t.Fatal("buildReq 返回 nil")
	}
	if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
		t.Fatalf("首条消息应为注入的 system，实际 %+v", req.Messages)
	}
	text := req.Messages[0].Blocks[0].Text
	if !strings.Contains(text, "<branch_context") {
		t.Fatalf("AGENTS.md 应包成 branch_context 段：%q", text)
	}
	if !strings.Contains(text, "无独立 composer") {
		t.Fatalf("system 消息缺 AGENTS.md 正文：%q", text)
	}
	if n := strings.Count(text, "无独立 composer"); n != 1 {
		t.Fatalf("重复 Workspace 应去重只注入一份，出现 %d 次：%q", n, text)
	}
}
