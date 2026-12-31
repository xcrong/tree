package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// 全内置工具 schema 首字段 description 且 required 首位；MCP 外部工具不注入。
func TestRegistryCallDescriptionInjected(t *testing.T) {
	r := NewRegistry()
	if len(r.List()) == 0 {
		t.Fatal("注册表为空")
	}
	for _, def := range r.List() {
		props, _ := def.Parameters["properties"].(map[string]any)
		schema, ok := props[CallDescriptionField].(map[string]any)
		if !ok || schema["type"] != "string" {
			t.Fatalf("%s 缺 description 首字段 schema: %v", def.Name, props)
		}
		desc, _ := schema["description"].(string)
		if !strings.Contains(desc, "one short sentence") || !strings.Contains(desc, "expected result") {
			t.Fatalf("%s description 说明应要求一句话+预期结果: %q", def.Name, desc)
		}
		req, _ := def.Parameters["required"].([]string)
		if len(req) == 0 || req[0] != CallDescriptionField {
			t.Fatalf("%s required 首位应为 description: %v", def.Name, def.Parameters["required"])
		}
	}
	// MCP handler 工具不注入：schema 归服务器所有。
	r.RegisterOrReplaceHandler(ToolDef{
		Name: "mcp_x_y", Handler: func(ctx context.Context, argsJSON string) (Result, error) { return Result{}, nil },
		Parameters: map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}},
	})
	mcpDef, _ := r.Get("mcp_x_y")
	props, _ := mcpDef.Parameters["properties"].(map[string]any)
	if _, exists := props[CallDescriptionField]; exists {
		t.Fatal("MCP 工具不应被注入 description")
	}
}

// 历史调用没有 description 照常执行；有 description 时提取并截断。
func TestCallDescriptionCompatAndExtract(t *testing.T) {
	if got := CallDescription(`{"path":"a.txt"}`); got != "" {
		t.Fatalf("历史调用无 description 应回空串: %q", got)
	}
	if got := CallDescription(`not json`); got != "" {
		t.Fatalf("坏 JSON 应回空串: %q", got)
	}
	if got := CallDescription(`{"description":"  跑测试，\n期望全绿  ","cmd":"go test"}`); got != "跑测试， 期望全绿" {
		t.Fatalf("description 提取不符: %q", got)
	}
	long := `{"description":"` + strings.Repeat("长", 200) + `"}`
	if got := CallDescription(long); len([]rune(got)) != CallDescriptionMaxRunes {
		t.Fatalf("description 应截断到 %d 字: %d", CallDescriptionMaxRunes, len([]rune(got)))
	}
	// 无 description 的历史 exec 调用照常执行（兼容旧会话）。
	th := &domain.Thread{Workspaces: []domain.Workspace{{Path: t.TempDir()}}}
	res, err := Execute(context.Background(), th, "exec", `{"cmd":"echo hi"}`)
	if err != nil || res.IsErr || !strings.Contains(res.Output, "hi") {
		t.Fatalf("历史调用应照常执行: res=%+v err=%v", res, err)
	}
	// 带 description 的调用同样照常执行（字段不参与逻辑）。
	res, err = Execute(context.Background(), th, "exec", `{"description":"打招呼","cmd":"echo hi"}`)
	if err != nil || res.IsErr || !strings.Contains(res.Output, "hi") {
		t.Fatalf("带 description 调用应照常执行: res=%+v err=%v", res, err)
	}
}
