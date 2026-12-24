package providers

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

// 锁定缺陷 1：defaults.kinds.*.model 非空时必须命中该供应商的模型档案，
// 错配应直接报错，不允许靠 PickModel 静默回落首张档案。
func TestValidateKindDefaultsModelMustHitProfile(t *testing.T) {
	provs := []CustomProvider{{ID: "a", Kind: KindChat, BaseURL: "http://x", APIKeyEnv: "TREE_TEST_KEY",
		Model: "m1", ModelProfiles: []ModelProfile{{ID: "m1"}, {ID: "m2"}}}}
	if err := ValidateKindDefaults(map[string]ProviderRef{"worker": {Provider: "a", Model: "m2"}}, provs); err != nil {
		t.Fatalf("命中档案的 kind 模型应合法: %v", err)
	}
	if err := ValidateKindDefaults(map[string]ProviderRef{"worker": {Provider: "a", Model: "wm"}}, provs); err == nil {
		t.Fatal("defaults.kinds.worker 模型不在档案中应报错，不允许静默回落首档案")
	}
}

// 锁定缺陷 2：废弃键 default_model 告警只应在 TOML 键位触发，
// base_url / 模型 ID / 注释中的字面量不得误报。
func TestLoadConfigFileFullDeprecatedKeyWarning(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "k")
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	dir := t.TempDir()
	// 非键位出现 default_model：注释、base_url、模型 ID、[defaults].model 的值。
	clean := filepath.Join(dir, "clean.toml")
	cleanBody := `# default_model = "legacy"
[providers.a]
kind = "chat"
base_url = "http://x/default_model"
api_key_env = "TREE_TEST_KEY"
[[providers.a.model_profiles]]
id = "default_model"

[defaults]
provider = "a"
model = "default_model"
`
	if err := os.WriteFile(clean, []byte(cleanBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfigFileFull(clean); err != nil {
		t.Fatalf("合法配置应加载: %v", err)
	}
	if strings.Contains(buf.String(), "default_model 已废弃忽略") {
		t.Fatalf("非键位字面量误触发废弃键告警: %s", buf.String())
	}

	// 真废弃键：providers.*.default_model 应告警。
	legacy := filepath.Join(dir, "legacy.toml")
	legacyBody := `[providers.a]
kind = "chat"
base_url = "http://x"
api_key_env = "TREE_TEST_KEY"
default_model = "default_model"
[[providers.a.model_profiles]]
id = "default_model"
`
	if err := os.WriteFile(legacy, []byte(legacyBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfigFileFull(legacy); err != nil {
		t.Fatalf("含废弃键的配置应加载: %v", err)
	}
	if !strings.Contains(buf.String(), "default_model 已废弃忽略") {
		t.Fatalf("真废弃键未触发告警: %s", buf.String())
	}
}

// TOML 解析：providers 表（含模型档案）与用户真实 config 同形。
func TestLoadConfigFileTOML(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	body := `[providers.magpie]
kind = "responses"
base_url = "http://127.0.0.1:3425"
api_key_env = "MAGPIE_KEY"
[[providers.magpie.model_profiles]]
id = "group/great"
context_tokens = 200000

[providers.local]
kind = "chat"
base_url = "http://127.0.0.1:9999"
api_key = "plain-local"
[[providers.local.model_profiles]]
id = "test"

[defaults]
provider = "magpie"
`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFileFull(p)
	all, def := cfg.Providers, cfg.DefaultProvider
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if def != "magpie" {
		t.Fatalf("默认供应商错误: %q", def)
	}
	magpie, err := Find(all, "magpie")
	if err != nil {
		t.Fatalf("找不到 magpie: %v", err)
	}
	if magpie.Kind != KindResponses || magpie.BaseURL != "http://127.0.0.1:3425" || magpie.Model != "group/great" {
		t.Fatalf("magpie 解析错误: %+v", magpie)
	}
	if len(magpie.ModelProfiles) != 1 || magpie.ModelProfiles[0].ContextTokens != 200000 {
		t.Fatalf("magpie 档案解析错误: %+v", magpie.ModelProfiles)
	}
	t.Setenv("MAGPIE_KEY", "k-magpie")
	k, plain, err := magpie.ResolveKey()
	if err != nil || k != "k-magpie" || plain {
		t.Fatalf("magpie Key 应走 env: %q %v %v", k, plain, err)
	}
	local, err := Find(all, "local")
	if err != nil {
		t.Fatal(err)
	}
	if _, plain, err := local.ResolveKey(); err != nil || !plain {
		t.Fatalf("local 应命中明文: %v %v", plain, err)
	}
	if _, err := Find(all, "nope"); err == nil {
		t.Fatal("未知 ID 应报错")
	}
	if _, err := LoadConfigFileFull(p + ".missing"); err == nil {
		t.Fatal("缺失文件应报错")
	}
	// 旧配置（只有 model/models、无档案）不再合法：直接忽略旧键，Validate 报错提示重配。
	old := filepath.Join(t.TempDir(), "old.toml")
	oldBody := "[providers.a]\nkind=\"chat\"\nbase_url=\"http://x\"\nmodel=\"m\"\nmodels=[\"m\"]\napi_key_env=\"TREE_TEST_KEY\"\n\n[defaults]\nprovider=\"a\"\n"
	if err := os.WriteFile(old, []byte(oldBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfigFileFull(old); err == nil || !strings.Contains(err.Error(), "模型档案") {
		t.Fatalf("旧配置应因无档案被拒，实际 %v", err)
	}
}

// 真实默认路径有文件时应能认出 magpie（无文件则跳过；旧形状未重配也跳过）。
// TestLoadConfigFileFullProfilesKinds 覆盖 Full 加载：档案直读、模型由 [defaults].model
// 派生、kind defaults、旧格式（无档案）报错、非法 kind 报错、空列表跳过存在性校验。
func TestLoadConfigFileFullProfilesKinds(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "k")
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	body := `[providers.a]
kind = "chat"
base_url = "http://x"
api_key_env = "TREE_TEST_KEY"
[[providers.a.model_profiles]]
id = "m1"
thinking_options = [" Low ", "medium", "low", ""]
[[providers.a.model_profiles]]
id = "m2"

[providers.b]
kind = "responses"
base_url = "http://y"
api_key_env = "TREE_TEST_KEY"
[[providers.b.model_profiles]]
id = "bm1"

[defaults]
provider = "a"
model = "m2"

[defaults.kinds.worker]
provider = "a"
model = "m1"

[defaults.kinds.explorer]
provider = "b"
`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFileFull(p)
	if err != nil {
		t.Fatalf("Full 解析失败: %v", err)
	}
	if cfg.DefaultProvider != "a" || cfg.DefaultModel != "m2" {
		t.Fatalf("默认不对: %+v", cfg)
	}
	a, err := Find(cfg.Providers, "a")
	if err != nil {
		t.Fatal(err)
	}
	if a.Model != "m2" {
		t.Fatalf("当前供应商模型应取 [defaults].model，实际 %+v", a)
	}
	if got := a.ProfileFor("m1"); got == nil || strings.Join(got.ThinkingOptions, ",") != "low,medium" {
		t.Fatalf("档案 thinking_options 应规范化去重保序，实际 %+v", got)
	}
	if a.ProfileFor("m2") == nil || a.ProfileFor("nope") != nil {
		t.Fatalf("ProfileFor 精确匹配错误: %+v", a.ModelProfiles)
	}
	b, err := Find(cfg.Providers, "b")
	if err != nil {
		t.Fatal(err)
	}
	if b.Model != "bm1" || len(b.ModelProfiles) != 1 {
		t.Fatalf("b 解析错误: %+v", b)
	}
	if cfg.KindDefaults["worker"] != (ProviderRef{Provider: "a", Model: "m1"}) {
		t.Fatalf("worker 默认不对: %+v", cfg.KindDefaults)
	}
	if cfg.KindDefaults["explorer"] != (ProviderRef{Provider: "b"}) {
		t.Fatalf("explorer 默认不对: %+v", cfg.KindDefaults)
	}
	// 旧格式（只有 model/models、无档案）不再兼容：直接报错提示重配。
	old := filepath.Join(dir, "old.toml")
	if err := os.WriteFile(old, []byte("[providers.a]\nkind=\"chat\"\nbase_url=\"http://x\"\nmodel=\"m\"\nmodels=[\"m\"]\napi_key_env=\"TREE_TEST_KEY\"\n\n[defaults]\nprovider=\"a\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfigFileFull(old); err == nil || !strings.Contains(err.Error(), "模型档案") {
		t.Fatalf("旧格式应因无档案被拒，实际 %v", err)
	}
	// 非法 kind 报错。
	bad := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(bad, []byte("[providers.a]\nkind=\"chat\"\nbase_url=\"http://x\"\napi_key_env=\"TREE_TEST_KEY\"\n[[providers.a.model_profiles]]\nid=\"m\"\n\n[defaults]\nprovider=\"a\"\n\n[defaults.kinds.boss]\nprovider=\"a\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfigFileFull(bad); err == nil || !strings.Contains(err.Error(), "kind 非法") {
		t.Fatalf("非法 kind 应报错，实际 %v", err)
	}
	// 空列表跳过存在性校验（只查 kind 白名单）。
	if err := ValidateKindDefaults(map[string]ProviderRef{"worker": {Provider: "any"}}, nil); err != nil {
		t.Fatalf("空列表应跳过存在性校验: %v", err)
	}
	if err := ValidateKindDefaults(map[string]ProviderRef{"boss": {Provider: "any"}}, nil); err == nil {
		t.Fatal("空列表下非法 kind 仍应报错")
	}
	// 历史错配：[defaults].model 不命中档案应 warn 回落首档案、不再硬失败。
	ghost := filepath.Join(dir, "ghost.toml")
	ghostBody := `[providers.a]
kind = "chat"
base_url = "http://x"
api_key_env = "TREE_TEST_KEY"
[[providers.a.model_profiles]]
id = "m1"
[[providers.a.model_profiles]]
id = "m2"

[providers.b]
kind = "responses"
base_url = "http://y"
api_key_env = "TREE_TEST_KEY"
[[providers.b.model_profiles]]
id = "bm1"

[defaults]
provider = "a"
model = "ghost"
`
	if err := os.WriteFile(ghost, []byte(ghostBody), 0o600); err != nil {
		t.Fatal(err)
	}
	gcfg, err := LoadConfigFileFull(ghost)
	if err != nil {
		t.Fatalf("历史错配配置应加载成功: %v", err)
	}
	if gcfg.DefaultModel != "" {
		t.Fatalf("错配 model 应回落清空，实际 %q", gcfg.DefaultModel)
	}
	ga, err := Find(gcfg.Providers, "a")
	if err != nil {
		t.Fatal(err)
	}
	if ga.Model != "m1" {
		t.Fatalf("供应商 a 模型应回落首档案 m1，实际 %+v", ga)
	}
	gb, err := Find(gcfg.Providers, "b")
	if err != nil {
		t.Fatal(err)
	}
	if gb.Model != "bm1" {
		t.Fatalf("供应商 b 不应受影响，实际 %+v", gb)
	}
}

// TestSaveConfigFileRoundTrip 覆盖写回：往返一致、0600、目录自动建、ID 排序。
func TestSaveConfigFileRoundTrip(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "k")
	cfg := Config{
		Providers: []CustomProvider{
			{ID: "b", Kind: KindResponses, BaseURL: "http://y", Model: "bm", APIKeyEnv: "TREE_TEST_KEY",
				ModelProfiles: []ModelProfile{{ID: "bm"}}},
			{ID: "a", Kind: KindChat, BaseURL: "http://x", Model: "am", APIKeyEnv: "TREE_TEST_KEY",
				ModelProfiles: []ModelProfile{{ID: "am", ThinkingOptions: []string{"low"}}, {ID: "am2"}}},
		},
		DefaultProvider: "a", DefaultModel: "am",
		KindDefaults: map[string]ProviderRef{"worker": {Provider: "a", Model: "am2"}},
	}
	nested := filepath.Join(t.TempDir(), "sub", "dir", "config.toml")
	if err := SaveConfigFile(nested, cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	fi, err := os.Stat(nested)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("权限应为 0600，实际 %o", fi.Mode().Perm())
	}
	back, err := LoadConfigFileFull(nested)
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if len(back.Providers) != 2 || back.Providers[0].ID != "a" || back.Providers[1].ID != "b" {
		t.Fatalf("ID 应排序且往返一致: %+v", back.Providers)
	}
	if back.DefaultProvider != "a" || back.DefaultModel != "am" {
		t.Fatalf("默认往返不对: %+v", back)
	}
	if back.KindDefaults["worker"] != (ProviderRef{Provider: "a", Model: "am2"}) {
		t.Fatalf("kinds 往返不对: %+v", back.KindDefaults)
	}
	// 保存前校验：非法种类应拒绝。
	bad := cfg
	bad.Providers = append(append([]CustomProvider(nil), cfg.Providers...), CustomProvider{ID: "x", Kind: "bad", BaseURL: "http://z", APIKeyEnv: "TREE_TEST_KEY", ModelProfiles: []ModelProfile{{ID: "m"}}})
	if err := SaveConfigFile(filepath.Join(t.TempDir(), "bad.toml"), bad); err == nil {
		t.Fatal("非法种类保存应拒绝")
	}
}

// TestConfigProfilesRoundTrip 含 model_profiles 的 TOML Load→Save→Load 往返：
// parallel=false/system=false 假值不丢失、nil 不写出；非法配置被拒。
func TestConfigProfilesRoundTrip(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "k")
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	body := `[providers.a]
kind = "chat"
base_url = "http://x"
api_key_env = "TREE_TEST_KEY"
[[providers.a.model_profiles]]
id = "m1"
context_tokens = 128000
max_output_tokens = 16000
thinking_options = [" Low ", "medium", "low"]
parallel_tool_calls = false
system_prompt_updates = false
[[providers.a.model_profiles]]
id = "m2"

[providers.b]
kind = "responses"
base_url = "http://y"
api_key_env = "TREE_TEST_KEY"
[[providers.b.model_profiles]]
id = "bm"

[defaults]
provider = "a"
`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFileFull(p)
	if err != nil {
		t.Fatalf("含 model_profiles 的配置应加载: %v", err)
	}
	a, err := Find(cfg.Providers, "a")
	if err != nil {
		t.Fatal(err)
	}
	if a.Model != "m1" {
		t.Fatalf("模型应由档案首项派生，实际 %+v", a)
	}
	m1 := a.ProfileFor("m1")
	if m1 == nil {
		t.Fatalf("m1 档案缺失: %+v", a.ModelProfiles)
	}
	if m1.ContextTokens != 128000 || m1.MaxOutputTokens != 16000 {
		t.Fatalf("上下限应读入，实际 %+v", m1)
	}
	if strings.Join(m1.ThinkingOptions, ",") != "low,medium" {
		t.Fatalf("档位应规范化去重保序，实际 %+v", m1.ThinkingOptions)
	}
	if m1.ParallelToolCalls == nil || *m1.ParallelToolCalls {
		t.Fatalf("parallel=false 假值应保留，实际 %+v", m1.ParallelToolCalls)
	}
	if m1.SystemPromptUpdates == nil || *m1.SystemPromptUpdates {
		t.Fatalf("system=false 假值应保留，实际 %+v", m1.SystemPromptUpdates)
	}
	m2 := a.ProfileFor("m2")
	if m2 == nil || m2.ParallelToolCalls != nil || m2.SystemPromptUpdates != nil {
		t.Fatalf("未设的指针字段应为 nil，实际 %+v", m2)
	}
	// 旧配置（无档案字段、b）不再零值兼容：b 有档案所以合法；单独验无档案被拒见下。
	b, err := Find(cfg.Providers, "b")
	if err != nil {
		t.Fatal(err)
	}
	if b.Model != "bm" || len(b.ModelProfiles) != 1 {
		t.Fatalf("b 解析错误: %+v", b)
	}
	// Load→Save→Load 值不丢。
	p2 := filepath.Join(dir, "roundtrip.toml")
	if err := SaveConfigFile(p2, cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	if _, err := os.ReadFile(p2); err != nil {
		t.Fatal(err)
	}
	// nil 指针不写出：回读后仍为 nil（语义口径，不锁 toml 引号风格）。
	back, err := LoadConfigFileFull(p2)
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	a2, err := Find(back.Providers, "a")
	if err != nil {
		t.Fatal(err)
	}
	m1b := a2.ProfileFor("m1")
	if m1b == nil || m1b.ContextTokens != 128000 || m1b.MaxOutputTokens != 16000 ||
		strings.Join(m1b.ThinkingOptions, ",") != "low,medium" ||
		m1b.ParallelToolCalls == nil || *m1b.ParallelToolCalls ||
		m1b.SystemPromptUpdates == nil || *m1b.SystemPromptUpdates {
		t.Fatalf("往返后档案丢失，实际 %+v", m1b)
	}
	if m2b := a2.ProfileFor("m2"); m2b == nil || m2b.ParallelToolCalls != nil || m2b.SystemPromptUpdates != nil {
		t.Fatalf("往返后 nil 应保持 nil，实际 %+v", m2b)
	}
	// Build 把档案赋到 Provider 实例。
	built, err := a.Build(nil)
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	chat, ok := built.(*ChatProvider)
	if !ok || len(chat.ModelProfiles) != 2 || profileForModel(chat.ModelProfiles, "m1") == nil {
		t.Fatalf("Build 应透传档案，实际 %+v", built)
	}
	// 非法逐项被 Validate 拒。
	base := CustomProvider{ID: "t", Kind: KindChat, BaseURL: "http://x", APIKeyEnv: "TREE_TEST_KEY",
		Model: "m", ModelProfiles: []ModelProfile{{ID: "m"}}}
	noProf := base
	noProf.ModelProfiles = nil
	if err := noProf.Validate(); err == nil {
		t.Fatal("无档案应被拒")
	}
	dup := base
	dup.ModelProfiles = []ModelProfile{{ID: "m"}, {ID: " m "}}
	if err := dup.Validate(); err == nil {
		t.Fatal("重复档案 ID 应被拒")
	}
	neg := base
	neg.ModelProfiles = []ModelProfile{{ID: "m", ContextTokens: -1}}
	if err := neg.Validate(); err == nil {
		t.Fatal("负 context_tokens 应被拒")
	}
	negOut := base
	negOut.ModelProfiles = []ModelProfile{{ID: "m", MaxOutputTokens: -5}}
	if err := negOut.Validate(); err == nil {
		t.Fatal("负 max_output_tokens 应被拒")
	}
	badOpt := base
	badOpt.ModelProfiles = []ModelProfile{{ID: "m", ThinkingOptions: []string{"has space"}}}
	if err := badOpt.Validate(); err == nil {
		t.Fatal("含空白的档位应被拒")
	}
	badComma := base
	badComma.ModelProfiles = []ModelProfile{{ID: "m", ThinkingOptions: []string{"a,b"}}}
	if err := badComma.Validate(); err == nil {
		t.Fatal("含逗号的档位应被拒")
	}
	badLong := base
	badLong.ModelProfiles = []ModelProfile{{ID: "m", ThinkingOptions: []string{strings.Repeat("x", 33)}}}
	if err := badLong.Validate(); err == nil {
		t.Fatal("超长档位应被拒")
	}
	badDef := base
	badDef.Model = "ghost"
	if err := badDef.Validate(); err == nil {
		t.Fatal("Model 指向不存在档案应被拒")
	}
	emptyDef := base
	emptyDef.Model = ""
	if err := emptyDef.Validate(); err != nil {
		t.Fatalf("Model 为空=未设，应合法: %v", err)
	}
	if !domain.ValidEffort(" HIGH ") || !domain.ValidEffort("on") || domain.ValidEffort("banana") {
		t.Fatal("ValidEffort 应规范化后判定（含 on 白名单）")
	}
}

// TestModelProfileKindPerModel 覆盖端点格式绑模型：TOML 逐模型 kind 往返、
// 生效优先级（档案 > 供应商默认）、BuildFor 按模型选实现、供应商默认空时逐模型必填、非法值拒绝。
func TestModelProfileKindPerModel(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "k")
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	body := `[providers.gw]
kind = "chat"
base_url = "http://127.0.0.1:3425"
api_key_env = "TREE_TEST_KEY"
[[providers.gw.model_profiles]]
id = "opencode-go/muse-ember-1.1-free"
kind = "responses"
[[providers.gw.model_profiles]]
id = "zaiwen/deepseek-flash"

[defaults]
provider = "gw"
`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFileFull(p)
	if err != nil {
		t.Fatalf("逐模型 kind 解析失败: %v", err)
	}
	gw, err := Find(cfg.Providers, "gw")
	if err != nil {
		t.Fatal(err)
	}
	if got := gw.EffectiveKindFor("opencode-go/muse-ember-1.1-free"); got != KindResponses {
		t.Fatalf("档案 kind 应优先，实际 %q", got)
	}
	if got := gw.EffectiveKindFor("zaiwen/deepseek-flash"); got != KindChat {
		t.Fatalf("未指定应跟随供应商默认，实际 %q", got)
	}
	// BuildFor 按模型选实现类型（不能只按供应商 kind）。
	pr, err := gw.BuildFor("opencode-go/muse-ember-1.1-free", nil)
	if err != nil {
		t.Fatalf("BuildFor responses 失败: %v", err)
	}
	if _, ok := pr.(*ResponsesProvider); !ok {
		t.Fatalf("仅 responses 模型应构建 ResponsesProvider，实际 %T", pr)
	}
	pc, err := gw.BuildFor("zaiwen/deepseek-flash", nil)
	if err != nil {
		t.Fatalf("BuildFor chat 失败: %v", err)
	}
	if _, ok := pc.(*ChatProvider); !ok {
		t.Fatalf("跟随默认模型应构建 ChatProvider，实际 %T", pc)
	}
	// Save→Load 往返保留逐模型 kind。
	if err := SaveConfigFile(p, cfg); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}
	cfg2, err := LoadConfigFileFull(p)
	if err != nil {
		t.Fatalf("往返 Load 失败: %v", err)
	}
	gw2, _ := Find(cfg2.Providers, "gw")
	if pr2 := gw2.ProfileFor("opencode-go/muse-ember-1.1-free"); pr2 == nil || pr2.Kind != KindResponses {
		t.Fatalf("往返后逐模型 kind 应保留，实际 %+v", pr2)
	}
	// 供应商默认空 + 档案未指定 kind：Validate 拒绝。
	autoNoKind := CustomProvider{ID: "auto", Kind: KindAuto, BaseURL: "http://x", APIKeyEnv: "TREE_TEST_KEY",
		ModelProfiles: []ModelProfile{{ID: "m"}}}
	if err := autoNoKind.Validate(); err == nil {
		t.Fatal("供应商默认空且档案未指定 kind 应被拒")
	}
	autoOK := CustomProvider{ID: "auto", Kind: KindAuto, BaseURL: "http://x", APIKeyEnv: "TREE_TEST_KEY",
		ModelProfiles: []ModelProfile{{ID: "m", Kind: KindAnthropic}}}
	if err := autoOK.Validate(); err != nil {
		t.Fatalf("逐模型指定 kind 应合法: %v", err)
	}
	// 非法逐模型 kind 拒绝（值与供应商级一致）。
	badKind := CustomProvider{ID: "t", Kind: KindChat, BaseURL: "http://x", APIKeyEnv: "TREE_TEST_KEY",
		ModelProfiles: []ModelProfile{{ID: "m", Kind: "banana"}}}
	if err := badKind.Validate(); err == nil {
		t.Fatal("非法逐模型 kind 应被拒")
	}
}

// 旧配置 [defaults.kinds.scout] 读盘归一为 explorer：不得因旧工种键让整份配置加载失败。
// 同时存在 explorer 时保留当前键，忽略旧键。
func TestLoadConfigMigratesLegacyScoutKindDefault(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "k")
	dir := t.TempDir()
	p := filepath.Join(dir, "legacy.toml")
	body := `[providers.a]
kind = "chat"
base_url = "http://x"
api_key_env = "TREE_TEST_KEY"
[[providers.a.model_profiles]]
id = "m1"

[defaults]
provider = "a"

[defaults.kinds.scout]
provider = "a"
model = "m1"
thinking_effort = " High "
`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFileFull(p)
	if err != nil {
		t.Fatalf("含旧工种键的配置应可加载: %v", err)
	}
	if _, old := cfg.KindDefaults["scout"]; old {
		t.Fatalf("旧键 scout 不应出现在 KindDefaults: %+v", cfg.KindDefaults)
	}
	if got := cfg.KindDefaults["explorer"]; got != (ProviderRef{Provider: "a", Model: "m1", ThinkingEffort: "high"}) {
		t.Fatalf("旧键 scout 应归一为 explorer，实际 %+v", cfg.KindDefaults)
	}
	both := filepath.Join(dir, "both.toml")
	body2 := body + `
[defaults.kinds.explorer]
provider = "a"
model = "m1"
`
	if err := os.WriteFile(both, []byte(body2), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg2, err := LoadConfigFileFull(both)
	if err != nil {
		t.Fatalf("新旧工种键并存应可加载: %v", err)
	}
	if got := cfg2.KindDefaults["explorer"].ThinkingEffort; got != "" {
		t.Fatalf("并存时应保留当前 explorer 键并忽略旧 scout，实际 %+v", cfg2.KindDefaults)
	}
}

// TestKindDefaultThinkingEffortRoundTrip 工种默认 thinking_effort 的 Load→Save→Load 往返与非法拒绝。
func TestKindDefaultThinkingEffortRoundTrip(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "k")
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	body := `[providers.a]
kind = "chat"
base_url = "http://x"
api_key_env = "TREE_TEST_KEY"
[[providers.a.model_profiles]]
id = "m1"

[defaults]
provider = "a"

[defaults.kinds.worker]
provider = "a"
model = "m1"
thinking_effort = " High "

[defaults.kinds.explorer]
provider = "a"
`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFileFull(p)
	if err != nil {
		t.Fatalf("含工种 thinking_effort 的配置应加载: %v", err)
	}
	if got := cfg.KindDefaults["worker"].ThinkingEffort; got != "high" {
		t.Fatalf("工种强度应规范化读入，实际 %q", got)
	}
	if got := cfg.KindDefaults["explorer"].ThinkingEffort; got != "" {
		t.Fatalf("旧工种默认应零值兼容，实际 %q", got)
	}
	p2 := filepath.Join(dir, "roundtrip.toml")
	if err := SaveConfigFile(p2, cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	back, err := LoadConfigFileFull(p2)
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if got := back.KindDefaults["worker"].ThinkingEffort; got != "high" {
		t.Fatalf("往返后工种强度丢失，实际 %q", got)
	}
	// 非法工种强度被拒（连 provider 为空的条目也校验）。
	if err := ValidateKindDefaults(map[string]ProviderRef{"worker": {Provider: "a", ThinkingEffort: "banana"}}, cfg.Providers); err == nil {
		t.Fatal("非法工种 thinking_effort 应被拒")
	}
	if err := ValidateKindDefaults(map[string]ProviderRef{"explorer": {ThinkingEffort: "banana"}}, cfg.Providers); err == nil {
		t.Fatal("provider 为空的非法工种强度也应被拒")
	}
}

// TestMasterDefaultLoadSaveAndValidation 锁 [defaults.master] 的读/写往返、档案外模型报错与老配置播种。
func TestMasterDefaultLoadSaveAndValidation(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "k")
	dir := t.TempDir()
	provs := []CustomProvider{{
		ID: "a", Kind: KindChat, BaseURL: "http://x", APIKeyEnv: "TREE_TEST_KEY",
		Model: "m1", ModelProfiles: []ModelProfile{{ID: "m1", ThinkingOptions: []string{"low", "high"}}, {ID: "m2"}},
	}}
	master := ProviderRef{Provider: "a", Model: "m2", ThinkingEffort: "high"}
	p := filepath.Join(dir, "master.toml")
	if err := SaveConfigFile(p, Config{Providers: provs, DefaultProvider: "a", DefaultModel: "m1", MasterDefault: master}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	back, err := LoadConfigFileFull(p)
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if back.MasterDefault != master {
		t.Fatalf("master 往返不对: %+v", back.MasterDefault)
	}
	if err := ValidateMasterDefault(ProviderRef{Provider: "a", Model: "ghost"}, provs); err == nil || !strings.Contains(err.Error(), "defaults.master") {
		t.Fatalf("档案外模型应报 defaults.master 错，实际 %v", err)
	}
	if err := ValidateMasterDefault(ProviderRef{Provider: "a", ThinkingEffort: "banana"}, provs); err == nil || !strings.Contains(err.Error(), "defaults.master") {
		t.Fatalf("非法强度应报 defaults.master 错，实际 %v", err)
	}
	// 迁移播种：老配置未设 [defaults.master] 时归一到 [defaults].provider/model。
	legacy := filepath.Join(dir, "legacy.toml")
	if err := os.WriteFile(legacy, []byte("[providers.a]\nkind=\"chat\"\nbase_url=\"http://x\"\napi_key_env=\"TREE_TEST_KEY\"\n[[providers.a.model_profiles]]\nid=\"m1\"\n[[providers.a.model_profiles]]\nid=\"m2\"\n\n[defaults]\nprovider=\"a\"\nmodel=\"m2\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lcfg, err := LoadConfigFileFull(legacy)
	if err != nil {
		t.Fatalf("老配置应加载: %v", err)
	}
	if lcfg.MasterDefault != (ProviderRef{Provider: "a", Model: "m2"}) {
		t.Fatalf("老配置 master 应播种为全局当前选择，实际 %+v", lcfg.MasterDefault)
	}
	// 全局 model 为空时取该供应商派生 Model（首档案）。
	legacy2 := filepath.Join(dir, "legacy2.toml")
	if err := os.WriteFile(legacy2, []byte("[providers.a]\nkind=\"chat\"\nbase_url=\"http://x\"\napi_key_env=\"TREE_TEST_KEY\"\n[[providers.a.model_profiles]]\nid=\"m1\"\n\n[defaults]\nprovider=\"a\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lcfg2, err := LoadConfigFileFull(legacy2)
	if err != nil {
		t.Fatalf("老配置应加载: %v", err)
	}
	if lcfg2.MasterDefault != (ProviderRef{Provider: "a", Model: "m1"}) {
		t.Fatalf("老配置 master 应播种为档案首项，实际 %+v", lcfg2.MasterDefault)
	}
}
