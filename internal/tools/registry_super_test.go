package tools

import (
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// TestSuperToolsRegisteredAndShaped 能力表 allowlist 里每个工具都已注册、
// 有参数形状尾注；专属工具描述标明 Super Tree only；只读口径与审计分类一致
// （观察类只读免审计，调度写类走审计）。
func TestSuperToolsRegisteredAndShaped(t *testing.T) {
	r := NewRegistry()
	readOnlyWant := map[string]bool{
		"tree_list": true, "tree_read": true, "tree_inbox": true,
		"tree_stats": true, "tree_search": true,
		"memory_search": true, "calendar_list": true,
	}
	for _, name := range domain.SuperToolAllowlist {
		def, ok := r.Get(name)
		if !ok {
			t.Fatalf("allowlist 工具 %s 未注册", name)
		}
		if ArgShapeTail(name) == "" {
			t.Fatalf("工具 %s 缺参数形状尾注", name)
		}
		if domain.IsSuperOnlyTool(name) && !strings.Contains(def.Description, "Super Tree only") {
			t.Fatalf("专属工具 %s 描述应标明 Super Tree only: %q", name, def.Description)
		}
		if want := readOnlyWant[name]; def.ReadOnly != want {
			t.Fatalf("工具 %s ReadOnly=%v,期望 %v", name, def.ReadOnly, want)
		}
	}
}

// TestSuperToolArgAliases 弱模型别名归一到正式名；删除 confirmed 故意无别名，
// 近义写法不得被归一成确认。
func TestSuperToolArgAliases(t *testing.T) {
	args := map[string]any{"threadId": "th_2", "text": "转向"}
	NormalizeArgs("tree_sub_steer", args)
	if args["subthreadId"] != "th_2" || args["message"] != "转向" {
		t.Fatalf("tree_sub_steer 别名未归一: %v", args)
	}
	args = map[string]any{"id": "th_1", "provider": "p1", "effort": "high"}
	NormalizeArgs("tree_set_model", args)
	if args["threadId"] != "th_1" || args["providerId"] != "p1" || args["thinkingEffort"] != "high" {
		t.Fatalf("tree_set_model 别名未归一: %v", args)
	}
	args = map[string]any{"id": "th_1", "confirm": true}
	NormalizeArgs("tree_delete_thread", args)
	if _, ok := args["confirmed"]; ok {
		t.Fatalf("confirmed 不得由别名归一产生: %v", args)
	}
	if args["threadId"] != "th_1" {
		t.Fatalf("tree_delete_thread id 别名未归一: %v", args)
	}
}
