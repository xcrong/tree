package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/transport"
)

func testCtl(t *testing.T) *ProviderCtl {
	t.Helper()
	dir := t.TempDir()
	return &ProviderCtl{
		current:      "a",
		model:        "m1",
		cfgPath:      filepath.Join(dir, "config.toml"),
		swap:         func(providers.Provider) {},
		kindDefaults: map[string]providers.ProviderRef{},
		all: []providers.CustomProvider{{
			ID: "a", Kind: providers.KindChat, BaseURL: "http://x", APIKey: "k",
			DefaultModel: "m1", ModelProfiles: []providers.ModelProfile{{ID: "m1"}, {ID: "m2"}},
		}},
	}
}

func strPtr(s string) *string { return &s }

func profilesPtr(dtos ...transport.ModelProfileDTO) *[]transport.ModelProfileDTO {
	out := append([]transport.ModelProfileDTO(nil), dtos...)
	return &out
}

// TestProviderCtlCreate 新建要求至少 1 个档案，成功落盘且可回读。
func TestProviderCtlCreate(t *testing.T) {
	c := testCtl(t)
	got, err := c.CreateProvider(transport.ProviderWrite{
		ID: "b", Kind: "chat", BaseURL: "http://y", APIKey: "k",
		DefaultModel: strPtr("m2"), ModelProfiles: profilesPtr(
			transport.ModelProfileDTO{ID: "m2", ContextTokens: 1000},
		),
	})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if got.DefaultModel != "m2" || len(got.ModelProfiles) != 1 || got.ModelProfiles[0].ContextTokens != 1000 {
		t.Fatalf("创建回包不对: %+v", got)
	}
	// 无档案拒绝。
	if _, err := c.CreateProvider(transport.ProviderWrite{ID: "c", Kind: "chat", BaseURL: "http://y", APIKey: "k"}); err == nil {
		t.Fatal("无档案新建应被拒")
	}
	// defaultModel 指向不存在档案拒绝。
	if _, err := c.CreateProvider(transport.ProviderWrite{ID: "d", Kind: "chat", BaseURL: "http://y", APIKey: "k",
		DefaultModel: strPtr("ghost"), ModelProfiles: profilesPtr(transport.ModelProfileDTO{ID: "m2"})}); err == nil {
		t.Fatal("defaultModel 非法新建应被拒")
	}
	// 落盘可被 LoadConfigFileFull 回读。
	cfg, err := providers.LoadConfigFileFull(c.cfgPath)
	if err != nil {
		t.Fatalf("落盘回读失败: %v", err)
	}
	b, err := providers.Find(cfg.Providers, "b")
	if err != nil {
		t.Fatal(err)
	}
	if b.DefaultModel != "m2" || len(b.ModelProfiles) != 1 || b.ModelProfiles[0].ContextTokens != 1000 {
		t.Fatalf("落盘往返不对: %+v", b)
	}
}

// TestProviderCtlUpdatePointer 指针语义：未传保持、空数组清空（400）、
// 非法 defaultModel 400、合法整体替换 200。
func TestProviderCtlUpdatePointer(t *testing.T) {
	c := testCtl(t)

	// 未传保持。
	got, err := c.UpdateProvider("a", transport.ProviderWrite{BaseURL: "http://z"})
	if err != nil {
		t.Fatalf("未传更新失败: %v", err)
	}
	if len(got.ModelProfiles) != 2 || got.DefaultModel != "m1" {
		t.Fatalf("未传应保持原样: %+v", got)
	}
	if got.BaseURL != "http://z" {
		t.Fatalf("baseUrl 应更新: %+v", got)
	}

	// 空数组清空档案 → Validate 无档案 400 口径（此处为 error）。
	if _, err := c.UpdateProvider("a", transport.ProviderWrite{ModelProfiles: profilesPtr()}); err == nil ||
		!strings.Contains(err.Error(), "模型档案") {
		t.Fatalf("空数组清空应因无档案被拒，实际 %v", err)
	}

	// defaultModel 非法 → 400 口径。
	if _, err := c.UpdateProvider("a", transport.ProviderWrite{DefaultModel: strPtr("ghost")}); err == nil ||
		!strings.Contains(err.Error(), "不在模型档案中") {
		t.Fatalf("非法 defaultModel 应被拒，实际 %v", err)
	}

	// 空串清除默认模型 → 200。
	got, err = c.UpdateProvider("a", transport.ProviderWrite{DefaultModel: strPtr("")})
	if err != nil {
		t.Fatalf("清空默认模型失败: %v", err)
	}
	if got.DefaultModel != "" {
		t.Fatalf("空串应清除默认模型: %+v", got)
	}

	// 合法整体替换 → 200（档案数变化、默认指向新档案）。
	got, err = c.UpdateProvider("a", transport.ProviderWrite{
		DefaultModel: strPtr("m9"),
		ModelProfiles: profilesPtr(
			transport.ModelProfileDTO{ID: "m9", MaxOutputTokens: 500},
		),
	})
	if err != nil {
		t.Fatalf("整体替换失败: %v", err)
	}
	if got.DefaultModel != "m9" || len(got.ModelProfiles) != 1 || got.ModelProfiles[0].MaxOutputTokens != 500 {
		t.Fatalf("整体替换不对: %+v", got)
	}
}

// TestProviderCtlFetchModels details 补上下文/输出上限；上游失败回 configured。
func TestProviderCtlFetchModels(t *testing.T) {
	body := `{"data":[{"id":"m1","reasoning":true,"reasoning_levels":["low"],"context_length":64000,"max_output_tokens":8000}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	c := testCtl(t)
	c.all[0].BaseURL = srv.URL
	res, err := c.FetchProviderModels("a")
	if err != nil {
		t.Fatalf("拉模型失败: %v", err)
	}
	if res.Source != "upstream" || len(res.Models) != 1 || res.Models[0] != "m1" {
		t.Fatalf("上游回包不对: %+v", res)
	}
	if len(res.Details) != 1 || res.Details[0].ContextTokens != 64000 || res.Details[0].MaxOutputTokens != 8000 {
		t.Fatalf("details 应补上下文/输出上限: %+v", res.Details)
	}
	if !res.Details[0].Reasoning || len(res.Details[0].ReasoningLevels) != 1 {
		t.Fatalf("details 思考信息丢失: %+v", res.Details)
	}

	// 上游 500 → 回 configured + error，仍 200 口径（此处 Source/err 断言）。
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte("boom"))
	}))
	defer bad.Close()
	c.all[0].BaseURL = bad.URL
	res, err = c.FetchProviderModels("a")
	if err != nil {
		t.Fatalf("失败回退不应返回 error: %v", err)
	}
	if res.Source != "configured" || res.Error == "" || len(res.Models) != 2 {
		t.Fatalf("失败应回 configured: %+v", res)
	}
}

// TestProviderInfoShape 回包 JSON 键按新形状（defaultModel/modelProfiles），
// 旧键 model/models/thinkingEffort/modelEfforts 不得出现。
func TestProviderInfoShape(t *testing.T) {
	c := testCtl(t)
	raw, err := json.Marshal(c.ListProviders()[0])
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, k := range []string{`"defaultModel"`, `"modelProfiles"`} {
		if !strings.Contains(s, k) {
			t.Fatalf("回包缺新键 %s: %s", k, s)
		}
	}
	for _, k := range []string{`"model":`, `"models":`, `"thinkingEffort"`, `"modelEfforts"`} {
		if strings.Contains(s, k) {
			t.Fatalf("回包不应含旧键 %s: %s", k, s)
		}
	}
	if !strings.Contains(s, `"id":"m1"`) {
		t.Fatalf("档案 ID 应透出: %s", s)
	}
}
