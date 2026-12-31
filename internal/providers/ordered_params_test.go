package providers

import (
	"strings"
	"testing"
)

// properties 与 required 里 description 恒排第一（模型先写意图再填参）。
func TestOrderedToolParamsDescriptionFirst(t *testing.T) {
	params := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"cmd":         map[string]any{"type": "string"},
			"cwd":         map[string]any{"type": "string"},
			"description": map[string]any{"type": "string", "description": "one short sentence"},
		},
		"required": []string{"cmd", "description"},
	}
	got := string(orderedToolParams(params))
	propsIdx := strings.Index(got, `"properties":{`)
	descIdx := strings.Index(got, `"description":{`)
	cmdIdx := strings.Index(got, `"cmd":{`)
	if propsIdx < 0 || descIdx != propsIdx+len(`"properties":{`) || cmdIdx < descIdx {
		t.Fatalf("properties 首字段应为 description: %s", got)
	}
	if !strings.Contains(got, `"required":["description","cmd"]`) {
		t.Fatalf("required 首位应为 description: %s", got)
	}
	// 无 description 的 schema（MCP）顺序不变、照常序列化。
	plain := string(orderedToolParams(map[string]any{
		"type":       "object",
		"properties": map[string]any{"q": map[string]any{"type": "string"}},
		"required":   []string{"q"},
	}))
	if !strings.Contains(plain, `"required":["q"]`) {
		t.Fatalf("无 description schema 应原样: %s", plain)
	}
	if got := string(orderedToolParams(nil)); !strings.Contains(got, `"properties":{}`) {
		t.Fatalf("nil params 应回空 object schema: %s", got)
	}
}
