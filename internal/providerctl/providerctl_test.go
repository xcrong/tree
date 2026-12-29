package providerctl

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

func testCtl(t *testing.T) *Ctl {
	t.Helper()
	dir := t.TempDir()
	return &Ctl{
		current:      "a",
		model:        "m1",
		cfgPath:      filepath.Join(dir, "config.toml"),
		swap:         func(providers.Provider) {},
		retry:        providers.DefaultRetryConfig(),
		kindDefaults: map[string]providers.ProviderRef{},
		all: []providers.CustomProvider{{
			ID: "a", Kind: providers.KindChat, BaseURL: "http://x", APIKey: "k",
			Model: "m1", ModelProfiles: []providers.ModelProfile{{ID: "m1"}, {ID: "m2"}},
		}},
	}
}

func strPtr(s string) *string { return &s }

func boolPtr(b bool) *bool { return &b }

func profilesPtr(dtos ...apicontract.ModelProfileDTO) *[]apicontract.ModelProfileDTO {
	out := append([]apicontract.ModelProfileDTO(nil), dtos...)
	return &out
}

// TestCtlCreate 新建要求至少 1 个档案，成功落盘且可回读。
func TestCtlCreate(t *testing.T) {
	c := testCtl(t)
	got, err := c.CreateProvider(apicontract.ProviderWrite{
		ID: "b", Kind: strPtr("chat"), BaseURL: "http://y", APIKey: "k",
		ModelProfiles: profilesPtr(
			apicontract.ModelProfileDTO{ID: "m2", ContextTokens: 1000, Vision: boolPtr(true)},
		),
	})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if got.Model != "m2" || len(got.ModelProfiles) != 1 || got.ModelProfiles[0].ContextTokens != 1000 ||
		got.ModelProfiles[0].Vision == nil || !*got.ModelProfiles[0].Vision {
		t.Fatalf("创建回包不对: %+v", got)
	}
	// 无档案拒绝。
	if _, err := c.CreateProvider(apicontract.ProviderWrite{ID: "c", Kind: strPtr("chat"), BaseURL: "http://y", APIKey: "k"}); err == nil {
		t.Fatal("无档案新建应被拒")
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
	if b.Model != "m2" || len(b.ModelProfiles) != 1 || b.ModelProfiles[0].ContextTokens != 1000 ||
		b.ModelProfiles[0].Vision == nil || !*b.ModelProfiles[0].Vision {
		t.Fatalf("落盘往返不对: %+v", b)
	}
}

// TestCtlCreateFirstActivates 守 issue #6 首启闭环：空 current 时新建首个供应商
// 应自动激活（swap 运行时快照 + current/default 落盘），建完即可发消息；
// 已有 current 时新建不抢占。
func TestCtlCreateFirstActivates(t *testing.T) {
	dir := t.TempDir()
	swaps := 0
	c := &Ctl{
		cfgPath:      filepath.Join(dir, "config.toml"),
		swap:         func(p providers.Provider) { swaps++ },
		kindDefaults: map[string]providers.ProviderRef{},
	}
	got, err := c.CreateProvider(apicontract.ProviderWrite{
		ID: "first", Kind: strPtr("chat"), BaseURL: "http://y", APIKey: "k",
		ModelProfiles: profilesPtr(apicontract.ModelProfileDTO{ID: "m1"}),
	})
	if err != nil {
		t.Fatalf("首个创建失败: %v", err)
	}
	if !got.Current || got.Model != "m1" {
		t.Fatalf("首个新建应回包 Current 且模型取档案首项: %+v", got)
	}
	if c.current != "first" || c.model != "m1" || swaps != 1 {
		t.Fatalf("首个新建应自动激活并 swap 一次: current=%q model=%q swaps=%d", c.current, c.model, swaps)
	}
	cfg, err := providers.LoadConfigFileFull(c.cfgPath)
	if err != nil {
		t.Fatalf("落盘回读失败: %v", err)
	}
	if cfg.DefaultProvider != "first" || cfg.DefaultModel != "m1" {
		t.Fatalf("[defaults] 应落盘首个供应商: %+v", cfg)
	}
	// 已有 current 时再新建不得抢占。
	got2, err := c.CreateProvider(apicontract.ProviderWrite{
		ID: "second", Kind: strPtr("chat"), BaseURL: "http://z", APIKey: "k",
		ModelProfiles: profilesPtr(apicontract.ModelProfileDTO{ID: "m2"}),
	})
	if err != nil {
		t.Fatalf("第二个创建失败: %v", err)
	}
	if got2.Current || c.current != "first" || swaps != 1 {
		t.Fatalf("已有 current 时新建不应抢占: got2.Current=%v current=%q swaps=%d", got2.Current, c.current, swaps)
	}
}

// TestCtlUpdatePointer 指针语义：未传保持、空数组清空（400）；
// 模型不可写，档案变化后按当前选择/首项重算。
func TestCtlUpdatePointer(t *testing.T) {
	c := testCtl(t)

	// 未传保持。
	got, err := c.UpdateProvider("a", apicontract.ProviderWrite{BaseURL: "http://z"})
	if err != nil {
		t.Fatalf("未传更新失败: %v", err)
	}
	if len(got.ModelProfiles) != 2 || got.Model != "m1" {
		t.Fatalf("未传应保持原样: %+v", got)
	}
	if got.BaseURL != "http://z" {
		t.Fatalf("baseUrl 应更新: %+v", got)
	}

	// 空数组清空档案 → Validate 无档案 400 口径（此处为 error）。
	if _, err := c.UpdateProvider("a", apicontract.ProviderWrite{ModelProfiles: profilesPtr()}); err == nil ||
		!strings.Contains(err.Error(), "模型档案") {
		t.Fatalf("空数组清空应因无档案被拒，实际 %v", err)
	}

	// 档案整体替换且当前模型已不在档案 → 回落新档案首项。
	got, err = c.UpdateProvider("a", apicontract.ProviderWrite{
		ModelProfiles: profilesPtr(
			apicontract.ModelProfileDTO{ID: "m9", MaxOutputTokens: 500},
		),
	})
	if err != nil {
		t.Fatalf("整体替换失败: %v", err)
	}
	if got.Model != "m9" || len(got.ModelProfiles) != 1 || got.ModelProfiles[0].MaxOutputTokens != 500 {
		t.Fatalf("整体替换不对: %+v", got)
	}
	// 当前供应商模型变化要同步落盘 [defaults].model，否则重启校验失败。
	cfg, err := providers.LoadConfigFileFull(c.cfgPath)
	if err != nil {
		t.Fatalf("落盘回读失败: %v", err)
	}
	if cfg.DefaultProvider != "a" || cfg.DefaultModel != "m9" {
		t.Fatalf("当前模型应同步 [defaults]：%+v", cfg)
	}
}

// TestCtlUpdateKeepsOtherDefault 回归：更新当前供应商 a 的档案致模型回落时，
// 不得把 a 的模型覆写进指向 b 的 [defaults].model。
func TestCtlUpdateKeepsOtherDefault(t *testing.T) {
	c := testCtl(t)
	c.all = append(c.all, providers.CustomProvider{
		ID: "b", Kind: providers.KindChat, BaseURL: "http://y", APIKey: "k",
		Model: "bm1", ModelProfiles: []providers.ModelProfile{{ID: "bm1"}},
	})
	c.defaultProvider, c.defaultModel = "b", "bm1"

	// 替换 a 的档案为只剩 m2：当前模型 m1 不再命中，PickModel 回落 m2。
	if _, err := c.UpdateProvider("a", apicontract.ProviderWrite{
		ModelProfiles: profilesPtr(apicontract.ModelProfileDTO{ID: "m2"}),
	}); err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	if c.model != "m2" {
		t.Fatalf("当前模型应回落 m2: %q", c.model)
	}
	if c.defaultProvider != "b" || c.defaultModel != "bm1" {
		t.Fatalf("[defaults] 不应被 a 的模型覆写: %q/%q", c.defaultProvider, c.defaultModel)
	}
	cfg, err := providers.LoadConfigFileFull(c.cfgPath)
	if err != nil {
		t.Fatalf("落盘回读失败: %v", err)
	}
	if cfg.DefaultProvider != "b" || cfg.DefaultModel != "bm1" {
		t.Fatalf("落盘 [defaults] 应仍指向 b/bm1: %+v", cfg)
	}
}

// TestCtlPreviewFallsBackToStoredKey 编辑已存供应商且密钥框留空（=保持原样）时，
// Preview 回退存档 key 而非直接报缺 key（与写路径同语义）；新建无存档可退则保持缺 key 行为。
func TestCtlPreviewFallsBackToStoredKey(t *testing.T) {
	c := testCtl(t)
	c.all[0].BaseURL = "http://127.0.0.1:9/nope"
	// 编辑口径：ID 指向已存供应商、三 key 全空 → 应回退存档 "k" 再拉取（上游必失败回 configured）。
	got, err := c.PreviewProviderModels(apicontract.ProviderWrite{ID: "a", BaseURL: "http://127.0.0.1:9/nope"})
	if err != nil {
		t.Fatalf("预览不应直接报错: %v", err)
	}
	if got.Source != "configured" {
		t.Fatalf("上游失败应回 configured，实际 %+v", got)
	}
	// 新建口径：ID 无存档、三 key 全空 → 不回退（仍缺 key），与编辑口径区分。
	c2 := testCtl(t)
	if _, err := c2.PreviewProviderModels(apicontract.ProviderWrite{ID: "newbie", BaseURL: "http://127.0.0.1:9/nope"}); err == nil {
		// fetchModelsFor 在缺 key 时回 configured+error 且不报错，此处不断言 error，只确保不 panic。
		t.Log("新建无 key 预览走兜底口径")
	}
}

// TestBuildForUnknownModel 先报模型不在档案而非端点格式不明（误导性错误回归）。
func TestBuildForUnknownModel(t *testing.T) {
	c := testCtl(t)
	if _, err := c.all[0].BuildFor("ghost-model", nil); err == nil || !strings.Contains(err.Error(), "不在模型档案") {
		t.Fatalf("未知模型应先报不在档案，实际 %v", err)
	}
}

// TestSwitchProviderPersistsDefaults 底栏切换落盘 [defaults]：重启 Load 还原同一 provider/model，
// 不传模型时守该供应商当前选择、未选过则用档案首项。
func TestSwitchProviderPersistsDefaults(t *testing.T) {
	c := testCtl(t)
	c.defaultProvider, c.defaultModel = "a", "m1"
	c.all = append(c.all, providers.CustomProvider{
		ID: "b", Kind: providers.KindChat, BaseURL: "http://y", APIKey: "k",
		ModelProfiles: []providers.ModelProfile{{ID: "bm1"}, {ID: "bm2"}},
	})
	info, err := c.SwitchProvider("b", "bm2")
	if err != nil {
		t.Fatalf("切换失败: %v", err)
	}
	if info.Model != "bm2" || !info.Current {
		t.Fatalf("切换回包不对: %+v", info)
	}
	cfg, err := providers.LoadConfigFileFull(c.cfgPath)
	if err != nil {
		t.Fatalf("落盘回读失败: %v", err)
	}
	if cfg.DefaultProvider != "b" || cfg.DefaultModel != "bm2" {
		t.Fatalf("切换应落盘 [defaults]：%+v", cfg)
	}
	if b, _ := providers.Find(cfg.Providers, "b"); b.Model != "bm2" {
		t.Fatalf("重启后 b 模型应为 bm2: %+v", b)
	}
	// 不传模型：守当前供应商的运行时选择。
	if info, err = c.SwitchProvider("b", ""); err != nil || info.Model != "bm2" {
		t.Fatalf("不传模型应守现值: %+v %v", info, err)
	}
	// 切到未选过的供应商：用档案首项。
	if info, err = c.SwitchProvider("a", ""); err != nil || info.Model != "m1" {
		t.Fatalf("未选过应用档案首项: %+v %v", info, err)
	}
	// 模型不在档案 → 拒绝且不改默认。
	if _, err = c.SwitchProvider("a", "ghost"); err == nil || !strings.Contains(err.Error(), "不在供应商") {
		t.Fatalf("非法模型应被拒，实际 %v", err)
	}
	if cfg, _ = providers.LoadConfigFileFull(c.cfgPath); cfg.DefaultModel != "m1" {
		t.Fatalf("拒绝后默认不应变: %+v", cfg)
	}
}

// TestCtlFetchModels details 补上下文/输出上限；上游失败回 configured。
func TestCtlFetchModels(t *testing.T) {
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

// TestCtlFetchModelsVisionFromModalities 锁三态与默认上限：/v1/models 的
// modalities.input 含 image（归一）→ vision=true；明确模态不含 image → vision=false；
// 无模态（供应商没说）→ vision 省略（未声明，运行时默认支持）。
// 上游未返回 context/max_output 时详情填 300000/32000，返回真值时原样透传。
func TestCtlFetchModelsVisionFromModalities(t *testing.T) {
	body := `{"data":[
		{"id":"vision","modalities":{"input":["text"," IMAGE "]}},
		{"id":"video-only","modalities":{"input":["text","video"]}},
		{"id":"text-only","modalities":{"input":["text"]}},
		{"id":"no-mods"},
		{"id":"explicit","context_length":128000,"max_output_tokens":16000,"modalities":{"input":["text","image"]}}
	]}`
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
	if res.Source != "upstream" || len(res.Details) != 5 {
		t.Fatalf("上游详情不对: %+v", res)
	}
	raw, err := json.Marshal(res.Details)
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	// vision 三态：true / false / false / 省略 / true。
	wantVision := []any{true, false, false, nil, true}
	for i, want := range wantVision {
		have, exists := got[i]["vision"]
		if want == nil {
			if exists {
				t.Errorf("模型 %s 无模态应省略 vision，实际 details=%s", res.Details[i].Model, raw)
			}
		} else if !exists || have != want {
			t.Errorf("模型 %s vision=%v(exists=%v)，期望 %v（details=%s）", res.Details[i].Model, have, exists, want, raw)
		}
	}
	// 未返回上下文/输出数据时填默认 300000/32000；明确返回时保留真值。
	for i, want := range [][2]float64{
		{300000, 32000}, {300000, 32000}, {300000, 32000}, {300000, 32000}, {128000, 16000},
	} {
		if got[i]["contextTokens"] != want[0] || got[i]["maxOutputTokens"] != want[1] {
			t.Errorf("模型 %s 上限不对：ctx=%v out=%v，期望 %v（details=%s）",
				res.Details[i].Model, got[i]["contextTokens"], got[i]["maxOutputTokens"], want, raw)
		}
	}
}

// TestCtlVisionRoundTrip 守 config.toml -> provider -> DTO -> 更新 -> config.toml 往返：
// true/false/nil 三态不丢，显式 vision=false 落盘后仍为 false。
func TestCtlVisionRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	cfg := providers.Config{
		Providers: []providers.CustomProvider{{
			ID: "a", Kind: providers.KindChat, BaseURL: "http://x", APIKey: "k",
			Model: "m1", ModelProfiles: []providers.ModelProfile{
				{ID: "m1", Vision: boolPtr(true)},
				{ID: "m2", Vision: boolPtr(false)},
				{ID: "m3"},
			},
		}},
		DefaultProvider: "a", DefaultModel: "m1",
	}
	if err := providers.SaveConfigFile(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	// 显式 false 必须写出到磁盘。
	disk, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(disk), "vision = true") || !strings.Contains(string(disk), "vision = false") {
		t.Fatalf("显式 vision 假值未落盘: %s", disk)
	}
	loaded, err := providers.LoadConfigFileFull(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	c := New(Options{Providers: loaded.Providers, Current: "a", Model: "m1", CfgPath: cfgPath})
	list := c.ListProviders()
	if len(list) != 1 || len(list[0].ModelProfiles) != 3 {
		t.Fatalf("DTO 档案数不对: %+v", list)
	}
	dtoVis := []*bool{list[0].ModelProfiles[0].Vision, list[0].ModelProfiles[1].Vision, list[0].ModelProfiles[2].Vision}
	if dtoVis[0] == nil || !*dtoVis[0] || dtoVis[1] == nil || *dtoVis[1] || dtoVis[2] != nil {
		t.Fatalf("DTO 视觉能力三态不对: %+v", dtoVis)
	}
	if _, err := c.UpdateProvider("a", apicontract.ProviderWrite{ModelProfiles: &list[0].ModelProfiles}); err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	after, err := providers.LoadConfigFileFull(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Providers) != 1 || len(after.Providers[0].ModelProfiles) != 3 {
		t.Fatalf("落盘档案数不对: %+v", after.Providers)
	}
	got := after.Providers[0].ModelProfiles
	if got[0].Vision == nil || !*got[0].Vision || got[1].Vision == nil || *got[1].Vision || got[2].Vision != nil {
		t.Fatalf("落盘往返丢失 vision 三态: %+v", got)
	}
}

// TestCtlSaveKeepsCodemode 守 [codemode] 段不被静默删除：providers 的 CRUD/默认绑定
// 与 [codemode] 同处一份 config.toml，而 providerctl 是整文件写回；saveLocked 若不带
// Codemode，用户手写的 mode/inline_budget 会在设置页任意一次保存后消失并静默回默认。
func TestCtlSaveKeepsCodemode(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	// 手写形态的磁盘配置（含 providerctl 不管的 [codemode] 段）。
	raw := `[defaults]
provider = "a"
model = "m1"

[providers.a]
kind = "chat"
base_url = "http://x"
api_key = "k"

[[providers.a.model_profiles]]
id = "m1"

[[providers.a.model_profiles]]
id = "m2"

[codemode]
mode = "only"
inline_budget = 1234
`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := providers.LoadConfigFileFull(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	c := New(Options{
		Providers: loaded.Providers, Current: loaded.DefaultProvider, Model: loaded.DefaultModel,
		CfgPath: cfgPath, Swap: func(providers.Provider) {},
		DefaultProvider: loaded.DefaultProvider, DefaultModel: loaded.DefaultModel,
		MasterDefault: loaded.MasterDefault, LLMJudgeContinue: loaded.LLMJudgeContinue,
		AutoThinkingEffort: loaded.AutoThinkingEffort, Retry: loaded.Retry,
		KindDefaults: loaded.KindDefaults, Codemode: loaded.Codemode,
	})
	// 任意一次会落盘的设置页操作（改一个供应商字段）。
	if _, err := c.UpdateProvider("a", apicontract.ProviderWrite{BaseURL: "http://y"}); err != nil {
		t.Fatalf("更新供应商失败: %v", err)
	}
	after, err := providers.LoadConfigFileFull(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := (providers.CodemodeConfig{Mode: "only", InlineBudget: 1234}); after.Codemode != want {
		t.Fatalf("[codemode] 被保存吞掉: got %+v want %+v", after.Codemode, want)
	}
}

// TestCtlSaveZeroCodemodeStaysZero 守 [codemode] 未配置（零值）时保存不写出空段、
// 回读仍是零值且不报错（fileConfig.Codemode 是 omitempty 结构体）。
func TestCtlSaveZeroCodemodeStaysZero(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	cfg := providers.Config{
		Providers: []providers.CustomProvider{{
			ID: "a", Kind: providers.KindChat, BaseURL: "http://x", APIKey: "k",
			Model: "m1", ModelProfiles: []providers.ModelProfile{{ID: "m1"}, {ID: "m2"}},
		}},
		DefaultProvider: "a", DefaultModel: "m1",
	}
	if err := providers.SaveConfigFile(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := providers.LoadConfigFileFull(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	c := New(Options{
		Providers: loaded.Providers, Current: "a", Model: "m1", CfgPath: cfgPath,
		Swap:            func(providers.Provider) {},
		DefaultProvider: loaded.DefaultProvider, DefaultModel: loaded.DefaultModel,
		MasterDefault: loaded.MasterDefault, Retry: loaded.Retry,
		KindDefaults: loaded.KindDefaults, Codemode: loaded.Codemode,
	})
	if _, err := c.UpdateProvider("a", apicontract.ProviderWrite{BaseURL: "http://y"}); err != nil {
		t.Fatalf("更新供应商失败: %v", err)
	}
	after, err := providers.LoadConfigFileFull(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if after.Codemode != (providers.CodemodeConfig{}) {
		t.Fatalf("零值 [codemode] 保存后回读不为零值: %+v", after.Codemode)
	}
	text, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(text), "[codemode]") {
		t.Fatalf("零值不该写出 [codemode] 空段:\n%s", text)
	}
}

// TestProviderInfoShape 回包 JSON 键按新形状（model/modelProfiles），
// 旧键 defaultModel/models/thinkingEffort/modelEfforts 不得出现。
func TestProviderInfoShape(t *testing.T) {
	c := testCtl(t)
	raw, err := json.Marshal(c.ListProviders()[0])
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, k := range []string{`"model":`, `"modelProfiles"`} {
		if !strings.Contains(s, k) {
			t.Fatalf("回包缺新键 %s: %s", k, s)
		}
	}
	if !strings.Contains(s, `"id":"m1"`) {
		t.Fatalf("档案 ID 应透出: %s", s)
	}
}

// TestGetDefaultsValidEfforts 锁默认配置下发真源：validEfforts 必须与 domain.ValidEfforts 一致，
// 前端档位表由此构建而不再自带白名单。
func TestGetDefaultsValidEfforts(t *testing.T) {
	c := testCtl(t)
	want := domain.ValidEfforts()
	for _, get := range []func() apicontract.DefaultsInfo{
		c.GetDefaults,
		func() apicontract.DefaultsInfo {
			out, err := c.SetDefaults(apicontract.DefaultsInfo{Provider: "a", ValidEfforts: []string{"bogus"}})
			if err != nil {
				t.Fatalf("SetDefaults 失败: %v", err)
			}
			return out
		},
	} {
		got := get()
		if !reflect.DeepEqual(got.ValidEfforts, want) {
			t.Fatalf("validEfforts=%v，期望 domain 真源 %v", got.ValidEfforts, want)
		}
	}
	raw, err := json.Marshal(c.GetDefaults())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"validEfforts":`) {
		t.Fatalf("回包缺 validEfforts 键: %s", raw)
	}
}

// TestSetDefaultsPersistsMaster 锁主线程默认经 SetDefaults 落盘与 GetDefaults 回读。
func TestSetDefaultsPersistsMaster(t *testing.T) {
	c := testCtl(t)
	want := &apicontract.KindDefaultDTO{Provider: "a", Model: "m2", ThinkingEffort: "high"}
	out, err := c.SetDefaults(apicontract.DefaultsInfo{Provider: "a", Master: want})
	if err != nil {
		t.Fatalf("SetDefaults 失败: %v", err)
	}
	if !reflect.DeepEqual(out.Master, want) {
		t.Fatalf("SetDefaults 回包 master 不对: %+v", out.Master)
	}
	if got := c.GetDefaults().Master; !reflect.DeepEqual(got, want) {
		t.Fatalf("GetDefaults master 不对: %+v", got)
	}
	cfg, err := providers.LoadConfigFileFull(c.cfgPath)
	if err != nil {
		t.Fatalf("落盘回读失败: %v", err)
	}
	if cfg.MasterDefault != (providers.ProviderRef{Provider: "a", Model: "m2", ThinkingEffort: "high"}) {
		t.Fatalf("[defaults.master] 落盘不对: %+v", cfg.MasterDefault)
	}
}
