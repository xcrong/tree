package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// TestMissingDescriptionRejected 顶层内置工具漏写 description 时响亮拒绝并附
// 期望形状（非 strict 网关不校验 required，弱模型会整批漏写）；带 description
// 照常执行。codemode 嵌套调用不走 runTools，嵌套可选不受此拦截影响。
func TestMissingDescriptionRejected(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "描述强制", []domain.Workspace{{Path: t.TempDir()}})

	calls := []providers.Block{{Kind: "toolcall", ToolID: "c_missing", Name: "exec", Args: `{"cmd":"echo hi"}`}}
	if ok := e.runTools(context.Background(), th.ID, "task_1", calls); !ok {
		t.Fatal("拒绝应回 toolresult 继续 loop")
	}
	got, _ := e.GetThread(th.ID)
	found := false
	for _, m := range got.Messages {
		for _, b := range m.Blocks {
			if b.ToolID == "c_missing" {
				found = true
				if !b.IsErr || !strings.Contains(b.Text, `missing required first argument "description"`) || !strings.Contains(b.Text, "Expected exec args:") {
					t.Fatalf("缺 description 应 IsErr 并附期望形状，实际: %+v", b)
				}
				if strings.Contains(b.Text, "hi") && !strings.Contains(b.Text, "description") {
					t.Fatalf("缺 description 不应执行命令: %+v", b)
				}
			}
		}
	}
	if !found {
		t.Fatal("未找到拒绝 toolresult")
	}

	calls = []providers.Block{{Kind: "toolcall", ToolID: "c_ok", Name: "exec", Args: `{"description":"打招呼，期望输出 hi","cmd":"echo hi"}`}}
	if ok := e.runTools(context.Background(), th.ID, "task_2", calls); !ok {
		t.Fatal("带 description 应继续 loop")
	}
	got, _ = e.GetThread(th.ID)
	found = false
	for _, m := range got.Messages {
		for _, b := range m.Blocks {
			if b.ToolID == "c_ok" {
				found = true
				if b.IsErr || !strings.Contains(b.Text, "hi") {
					t.Fatalf("带 description 应照常执行，实际: %+v", b)
				}
			}
		}
	}
	if !found {
		t.Fatal("未找到执行 toolresult")
	}
}
