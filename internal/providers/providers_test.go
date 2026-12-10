package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// replayFixture 把 testdata/*.sse.jsonl（每行 {event,data}）以真 SSE 形式回放。
func replayFixture(t *testing.T, name string) *httptest.Server {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("读 fixture 失败: %v", err)
	}
	type frame struct {
		Event string `json:"event"`
		Data  string `json:"data"`
	}
	var frames []frame
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var f frame
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			t.Fatalf("fixture 行解析失败: %v", err)
		}
		frames = append(frames, f)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("fixture 扫描失败: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl, _ := w.(http.Flusher)
		for _, f := range frames {
			if f.Event != "" {
				_, _ = w.Write([]byte("event: " + f.Event + "\n"))
			}
			_, _ = w.Write([]byte("data: " + f.Data + "\n\n"))
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func baseReq() ChatReq {
	return ChatReq{
		Model: "test-model",
		Messages: []Message{
			{Role: "user", Blocks: []Block{{Kind: "text", Text: "列一下目录"}}},
		},
		Tools: []ToolDef{{Name: "read", Description: "读文件"}},
	}
}

// Chat：按 index 拼 arguments，真走 httptest 网络栈。
func TestChatStreamIndexMerge(t *testing.T) {
	srv := replayFixture(t, "chat.sse.jsonl")
	p := NewChatProvider(srv.URL, "m", "k", srv.Client())
	msg, err := p.Stream(context.Background(), baseReq(), nil)
	if err != nil {
		t.Fatalf("chat stream 失败: %v", err)
	}
	if msg.Text() != "你好，我是" {
		t.Fatalf("文本拼接错误: %q", msg.Text())
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 || calls[0].ToolID != "call_abc" || calls[0].Name != "read" {
		t.Fatalf("toolcall 解析错误: %+v", calls)
	}
	if calls[0].Args != `{"path":"a.txt"}` {
		t.Fatalf("arguments 按 index 拼接错误: %q", calls[0].Args)
	}
}

// Responses：区分 id vs call_id，输出必须用 call_id。
func TestResponsesStreamCallID(t *testing.T) {
	srv := replayFixture(t, "responses.sse.jsonl")
	p := NewResponsesProvider(srv.URL, "m", "k", srv.Client())
	var gotUsage Usage
	msg, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) {
		if e.Type == "usage" {
			gotUsage = e.Usage
		}
	})
	if err != nil {
		t.Fatalf("responses stream 失败: %v", err)
	}
	if msg.Text() != "正在列目录" {
		t.Fatalf("文本拼接错误: %q", msg.Text())
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 || calls[0].ToolID != "call_xyz" || calls[0].Name != "list" {
		t.Fatalf("call_id 区分错误: %+v", calls)
	}
	if calls[0].Args != `{"path":"."}` {
		t.Fatalf("arguments 拼接错误: %q", calls[0].Args)
	}
	if gotUsage.InputTokens != 10 || gotUsage.OutputTokens != 20 {
		t.Fatalf("usage 错误: %+v", gotUsage)
	}
}

// Anthropic：thinking+signature 原样回传，tool_result 伪装 user 只测请求侧。
func TestAnthropicStreamThinking(t *testing.T) {
	srv := replayFixture(t, "anthropic.sse.jsonl")
	p := NewAnthropicProvider(srv.URL, "m", "k", srv.Client())
	var gotUsage Usage
	msg, err := p.Stream(context.Background(), baseReq(), func(e StreamEvent) {
		if e.Type == "usage" {
			gotUsage = e.Usage
		}
	})
	if err != nil {
		t.Fatalf("anthropic stream 失败: %v", err)
	}
	var think *Block
	for _, b := range msg.Blocks {
		if b.Kind == "reasoning" {
			c := b
			think = &c
		}
	}
	if think == nil || think.Text != "先想一下" || think.Signature != "sig_123" {
		t.Fatalf("thinking+signature 回传错误: %+v", msg.Blocks)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 || calls[0].ToolID != "toolu_1" || calls[0].Name != "exec" || calls[0].Args != `{"cmd":"ls"}` {
		t.Fatalf("tool_use 解析错误: %+v", calls)
	}
	if gotUsage.InputTokens != 5 || gotUsage.OutputTokens != 7 {
		t.Fatalf("usage 错误: %+v", gotUsage)
	}
}

// Anthropic 请求侧：toolresult 必须伪装成 user。
func TestAnthropicToolResultAsUser(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 解码失败不 panic：保持 gotBody nil，后续断言报错而非崩。
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
	}))
	defer srv.Close()
	p := NewAnthropicProvider(srv.URL, "m", "k", srv.Client())
	req := ChatReq{Model: "m", Messages: []Message{
		{Role: "assistant", Blocks: []Block{{Kind: "toolcall", ToolID: "toolu_1", Name: "exec", Args: `{"cmd":"ls"}`}}},
		{Role: "tool", Blocks: []Block{{Kind: "toolresult", ToolID: "toolu_1", Text: "ok"}}},
	}}
	_, err := p.Stream(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("stream 失败: %v", err)
	}
	if gotBody == nil {
		t.Fatal("未收到请求体")
	}
	raw, ok := gotBody["messages"]
	if !ok {
		t.Fatalf("请求体缺 messages: %v", gotBody)
	}
	msgs, ok := raw.([]any)
	if !ok {
		t.Fatalf("messages 非数组: %T %v", raw, raw)
	}
	if len(msgs) != 2 {
		t.Fatalf("消息数错误: %v", gotBody["messages"])
	}
	second, ok := msgs[1].(map[string]any)
	if !ok {
		t.Fatalf("第二条消息非对象: %T %v", msgs[1], msgs[1])
	}
	if second["role"] != "user" {
		t.Fatalf("tool_result 必须伪装 user，实际: %v", second["role"])
	}
}

// 429 退避：首字节前可重试。
func TestChatRetryOn429(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	p := NewChatProvider(srv.URL, "m", "k", srv.Client())
	if _, err := p.Stream(context.Background(), baseReq(), nil); err != nil {
		t.Fatalf("429 后应重试成功: %v", err)
	}
	if n != 2 {
		t.Fatalf("应请求 2 次，实际 %d", n)
	}
}

// CustomProvider：Key 三选一，api_key > api_key_file > api_key_env。
func TestCustomProviderEnvKey(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "secret-123")
	c := CustomProvider{ID: "t", Kind: KindChat, BaseURL: "http://x", APIKeyEnv: "TREE_TEST_KEY",
		Model: "m", ModelProfiles: []ModelProfile{{ID: "m"}}}
	k, plain, err := c.ResolveKey()
	if err != nil || k != "secret-123" || plain {
		t.Fatalf("应从环境变量读 Key: %q %v %v", k, plain, err)
	}
	if got := c.Redacted(); strings.Contains(got, "secret-123") {
		t.Fatal("脱敏展示不得含明文")
	}
	p, err := c.Build(nil)
	if err != nil || p.Kind() != "chat" {
		t.Fatalf("build 失败: %v", err)
	}
	if err := (CustomProvider{ID: "t", Kind: "bad", BaseURL: "u", APIKeyEnv: "E",
		ModelProfiles: []ModelProfile{{ID: "m"}}}).Validate(); err == nil {
		t.Fatal("未知 Kind 应报错")
	}
	if err := (CustomProvider{ID: "t", Kind: KindChat, BaseURL: "u",
		Model: "m", ModelProfiles: []ModelProfile{{ID: "m"}}}).Validate(); err == nil {
		t.Fatal("无 Key 来源应报错")
	}
	if err := (CustomProvider{ID: "t", Kind: KindChat, BaseURL: "u", APIKeyEnv: "E",
		Model: "m"}).Validate(); err == nil {
		t.Fatal("无档案应报错")
	}
}

// 明文优先 + warn 标记，且脱敏展示不泄露。
func TestKeyPriorityPlainFirst(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "from-env")
	f := filepath.Join(t.TempDir(), "key.txt")
	if err := os.WriteFile(f, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := CustomProvider{ID: "t", Kind: KindChat, BaseURL: "http://x",
		Model: "m", ModelProfiles: []ModelProfile{{ID: "m"}},
		APIKey: "from-plain", APIKeyFile: f, APIKeyEnv: "TREE_TEST_KEY"}
	k, plain, err := c.ResolveKey()
	if err != nil || k != "from-plain" || !plain {
		t.Fatalf("明文应优先: %q %v %v", k, plain, err)
	}
	if got := c.Redacted(); strings.Contains(got, "from-plain") {
		t.Fatal("脱敏展示不得含明文")
	}
	// 去掉明文后文件优先于环境变量
	c.APIKey = ""
	k, plain, err = c.ResolveKey()
	if err != nil || k != "from-file" || plain {
		t.Fatalf("文件应次于明文、优先于环境变量: %q %v %v", k, plain, err)
	}
}

// api_key_file 不存在/空文件应报错。
func TestKeyFileErrors(t *testing.T) {
	// 可移植：缺失文件取全新 TempDir 下的不存在项，不写死 /no/such/key。
	c := CustomProvider{ID: "t", Kind: KindChat, BaseURL: "http://x",
		Model: "m", ModelProfiles: []ModelProfile{{ID: "m"}},
		APIKeyFile: filepath.Join(t.TempDir(), "no-such-key")}
	if _, _, err := c.ResolveKey(); err == nil {
		t.Fatal("缺失文件应报错")
	}
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.APIKeyFile = empty
	if _, _, err := c.ResolveKey(); err == nil {
		t.Fatal("空文件应报错")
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
	all, def, err := LoadConfigFile(p)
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
	if _, _, err := LoadConfigFile(p + ".missing"); err == nil {
		t.Fatal("缺失文件应报错")
	}
	// 旧配置（只有 model/models、无档案）不再合法：直接忽略旧键，Validate 报错提示重配。
	old := filepath.Join(t.TempDir(), "old.toml")
	oldBody := "[providers.a]\nkind=\"chat\"\nbase_url=\"http://x\"\nmodel=\"m\"\nmodels=[\"m\"]\napi_key_env=\"TREE_TEST_KEY\"\n\n[defaults]\nprovider=\"a\"\n"
	if err := os.WriteFile(old, []byte(oldBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadConfigFile(old); err == nil || !strings.Contains(err.Error(), "模型档案") {
		t.Fatalf("旧配置应因无档案被拒，实际 %v", err)
	}
}

// 真实默认路径有文件时应能认出 magpie（无文件则跳过；旧形状未重配也跳过）。
func TestLoadDefaultProvidersRealFile(t *testing.T) {
	p, err := DefaultConfigPath()
	if err != nil {
		t.Skip("无家目录")
	}
	if _, serr := os.Stat(p); os.IsNotExist(serr) {
		t.Skip("默认配置不存在")
	}
	all, def, err := LoadDefaultProviders()
	if err != nil {
		t.Skipf("默认配置为旧形状待重配，跳过: %v", err)
	}
	if _, err := Find(all, "magpie"); err != nil {
		t.Fatalf("默认配置应含 magpie: %v", err)
	}
	t.Logf("默认供应商: %s，共 %d 个", def, len(all))
}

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
model = "wm"

[defaults.kinds.scout]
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
	if cfg.KindDefaults["worker"] != (ProviderRef{Provider: "a", Model: "wm"}) {
		t.Fatalf("worker 默认不对: %+v", cfg.KindDefaults)
	}
	if cfg.KindDefaults["scout"] != (ProviderRef{Provider: "b"}) {
		t.Fatalf("scout 默认不对: %+v", cfg.KindDefaults)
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
		KindDefaults: map[string]ProviderRef{"worker": {Provider: "a", Model: "wm"}},
	}
	nested := filepath.Join(t.TempDir(), "sub", "dir", "config.toml")
	if err := SaveConfigFile(nested, cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	fi, err := os.Stat(nested)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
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
	if back.KindDefaults["worker"] != (ProviderRef{Provider: "a", Model: "wm"}) {
		t.Fatalf("kinds 往返不对: %+v", back.KindDefaults)
	}
	// 保存前校验：非法种类应拒绝。
	bad := cfg
	bad.Providers = append(append([]CustomProvider(nil), cfg.Providers...), CustomProvider{ID: "x", Kind: "bad", BaseURL: "http://z", APIKeyEnv: "TREE_TEST_KEY", ModelProfiles: []ModelProfile{{ID: "m"}}})
	if err := SaveConfigFile(filepath.Join(t.TempDir(), "bad.toml"), bad); err == nil {
		t.Fatal("非法种类保存应拒绝")
	}
}

// captureStreamBody 起 httptest 服务捕获请求体并跑一次 Stream（沿用本文件既有模式）。
func captureStreamBody(t *testing.T, makeProv func(base string, client *http.Client) Provider, req ChatReq) map[string]any {
	t.Helper()
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	if _, err := makeProv(srv.URL, srv.Client()).Stream(context.Background(), req, nil); err != nil {
		t.Fatalf("stream 失败: %v", err)
	}
	if got == nil {
		t.Fatal("未收到请求体")
	}
	return got
}

func TestChatThinkingEffort(t *testing.T) {
	withProfiles := func(base string, client *http.Client) Provider {
		p := NewChatProvider(base, "m", "k", client)
		p.ModelProfiles = []ModelProfile{
			{ID: "test-model", ThinkingOptions: []string{"low"}},
			{ID: "other-model", ThinkingOptions: []string{"medium"}},
		}
		return p
	}
	// req 优先且规范化（大小写/空格）。
	req := baseReq()
	req.ThinkingEffort = " High "
	if got := captureStreamBody(t, withProfiles, req); got["reasoning_effort"] != "high" {
		t.Fatalf("req effort 应规范化发送，实际 body=%v", got)
	}
	// req 空：回落该模型档案第一项。
	req = baseReq()
	if got := captureStreamBody(t, withProfiles, req); got["reasoning_effort"] != "low" {
		t.Fatalf("应回落档案第一项 low，实际 body=%v", got)
	}
	// req 空且换模型：回落对应档案。
	req = baseReq()
	req.Model = "other-model"
	if got := captureStreamBody(t, withProfiles, req); got["reasoning_effort"] != "medium" {
		t.Fatalf("应回落对应档案 medium，实际 body=%v", got)
	}
	// "on" 照常发送。
	req = baseReq()
	req.ThinkingEffort = "on"
	if got := captureStreamBody(t, withProfiles, req); got["reasoning_effort"] != "on" {
		t.Fatalf("on 应照常发送，实际 body=%v", got)
	}
	// off：省略字段（不发 reasoning_effort）。
	req = baseReq()
	req.ThinkingEffort = "off"
	if got := captureStreamBody(t, withProfiles, req); got["reasoning_effort"] != nil {
		t.Fatalf("off 时应省略 reasoning_effort，实际 body=%v", got)
	}
	// 空且无档案回落：省略字段。
	plain := func(base string, client *http.Client) Provider {
		return NewChatProvider(base, "m", "k", client)
	}
	if got := captureStreamBody(t, plain, baseReq()); got["reasoning_effort"] != nil {
		t.Fatalf("空 effort 应省略 reasoning_effort，实际 body=%v", got)
	}
}

func TestResponsesThinkingEffort(t *testing.T) {
	mk := func(base string, client *http.Client) Provider {
		p := NewResponsesProvider(base, "m", "k", client)
		p.ModelProfiles = []ModelProfile{{ID: "test-model", ThinkingOptions: []string{"low"}}}
		return p
	}
	effortOf := func(got map[string]any) any {
		r, ok := got["reasoning"].(map[string]any)
		if !ok {
			return nil
		}
		return r["effort"]
	}
	req := baseReq()
	req.ThinkingEffort = "high"
	if got := captureStreamBody(t, mk, req); effortOf(got) != "high" {
		t.Fatalf("responses 应发送 reasoning.effort=high，实际 body=%v", got)
	}
	// req 空回落档案。
	req = baseReq()
	if got := captureStreamBody(t, mk, req); effortOf(got) != "low" {
		t.Fatalf("responses 应回落档案 low，实际 body=%v", got)
	}
	// "on" 照常发送。
	req = baseReq()
	req.ThinkingEffort = "on"
	if got := captureStreamBody(t, mk, req); effortOf(got) != "on" {
		t.Fatalf("responses on 应照常发送，实际 body=%v", got)
	}
	// off 省略 reasoning。
	req = baseReq()
	req.ThinkingEffort = "off"
	if got := captureStreamBody(t, mk, req); got["reasoning"] != nil {
		t.Fatalf("off 时应省略 reasoning，实际 body=%v", got)
	}
}

func TestAnthropicThinkingEffort(t *testing.T) {
	mk := func(base string, client *http.Client) Provider {
		p := NewAnthropicProvider(base, "m", "k", client)
		p.ModelProfiles = []ModelProfile{{ID: "test-model", ThinkingOptions: []string{"medium"}}}
		return p
	}
	thinkingOf := func(got map[string]any) map[string]any {
		th, _ := got["thinking"].(map[string]any)
		return th
	}
	// enabled：budget 映射 + max_tokens 被抬升到 budget+1024（MaxTokens 很小）。
	req := baseReq()
	req.ThinkingEffort = "high"
	req.MaxTokens = 1000
	got := captureStreamBody(t, mk, req)
	th := thinkingOf(got)
	if th == nil || th["type"] != "enabled" || th["budget_tokens"] != float64(16384) {
		t.Fatalf("anthropic thinking 应 enabled/budget=16384，实际 body=%v", got)
	}
	if got["max_tokens"] != float64(16384+1024) {
		t.Fatalf("max_tokens 应抬升到 budget+1024，实际 body=%v", got)
	}
	// req 空回落档案 medium。
	got = captureStreamBody(t, mk, baseReq())
	if th := thinkingOf(got); th == nil || th["budget_tokens"] != float64(8192) {
		t.Fatalf("应回落档案 medium/budget=8192，实际 body=%v", got)
	}
	// "on" 走 enabled+8192。
	req = baseReq()
	req.ThinkingEffort = "on"
	got = captureStreamBody(t, mk, req)
	if th := thinkingOf(got); th == nil || th["type"] != "enabled" || th["budget_tokens"] != float64(8192) {
		t.Fatalf("on 应 enabled/budget=8192，实际 body=%v", got)
	}
	// off：disabled（且不是省略）。
	req = baseReq()
	req.ThinkingEffort = "off"
	got = captureStreamBody(t, mk, req)
	if th := thinkingOf(got); th == nil || th["type"] != "disabled" {
		t.Fatalf("off 时 thinking 应 disabled，实际 body=%v", got)
	}
	if _, hasBudget := thinkingOf(got)["budget_tokens"]; hasBudget {
		t.Fatalf("disabled 不应带 budget_tokens，实际 body=%v", got)
	}
	// 空且无回落：无 thinking 键。
	plain := func(base string, client *http.Client) Provider {
		return NewAnthropicProvider(base, "m", "k", client)
	}
	if got := captureStreamBody(t, plain, baseReq()); got["thinking"] != nil {
		t.Fatalf("空 effort 应省略 thinking，实际 body=%v", got)
	}
}

func TestFetchModelsFullReasoningLevels(t *testing.T) {
	body := `{"data":[
		{"id":"gpt-x","reasoning":true,"reasoning_levels":["low"," medium ","low",""],"context_length":200000,"max_output_tokens":32000},
		{"id":"claude-y","supported_reasoning_levels":[{"effort":"high"},{"effort":"max"},{"effort":"high"},{"effort":" "}],"context_window":100000},
		{"id":"plain-model","max_input_tokens":64000},
		{"id":"both","context_length":111,"context_window":222,"max_input_tokens":333,"max_output_tokens":44},
		"string-model"
	]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	cp := CustomProvider{ID: "gw", Kind: KindChat, BaseURL: srv.URL,
		Model: "gpt-x", APIKey: "k", ModelProfiles: []ModelProfile{{ID: "gpt-x"}}}
	infos, err := FetchModelsFull(cp)
	if err != nil {
		t.Fatalf("FetchModelsFull 失败: %v", err)
	}
	if len(infos) != 5 {
		t.Fatalf("应解析 5 个模型，实际 %+v", infos)
	}
	if infos[0].ID != "gpt-x" || !infos[0].Reasoning || strings.Join(infos[0].ReasoningLevels, ",") != "low,medium" {
		t.Fatalf("reasoning_levels（去重保序/TrimSpace）解析错误: %+v", infos[0])
	}
	if infos[0].ContextTokens != 200000 || infos[0].MaxOutputTokens != 32000 {
		t.Fatalf("context_length/max_output_tokens 解析错误: %+v", infos[0])
	}
	if infos[1].ID != "claude-y" || !infos[1].Reasoning || strings.Join(infos[1].ReasoningLevels, ",") != "high,max" {
		t.Fatalf("supported_reasoning_levels.effort 兜底解析错误: %+v", infos[1])
	}
	if infos[1].ContextTokens != 100000 {
		t.Fatalf("context_window 兜底错误: %+v", infos[1])
	}
	if infos[2].ID != "plain-model" || infos[2].Reasoning || len(infos[2].ReasoningLevels) != 0 {
		t.Fatalf("普通模型不应标记 reasoning: %+v", infos[2])
	}
	if infos[2].ContextTokens != 64000 {
		t.Fatalf("max_input_tokens 兜底错误: %+v", infos[2])
	}
	// 优先级：context_length > context_window > max_input_tokens。
	if infos[3].ContextTokens != 111 || infos[3].MaxOutputTokens != 44 {
		t.Fatalf("上下文上限优先级错误: %+v", infos[3])
	}
	if infos[4].ID != "string-model" {
		t.Fatalf("字符串元素应保留 ID: %+v", infos[4])
	}
	// FetchModels 旧签名只取 ID，行为不变。
	ids, err := FetchModels(cp)
	if err != nil || strings.Join(ids, ",") != "gpt-x,claude-y,plain-model,both,string-model" {
		t.Fatalf("FetchModels 应只返回 ID 列表，实际 %v %v", ids, err)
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
	raw2, err := os.ReadFile(p2)
	if err != nil {
		t.Fatal(err)
	}
	// nil 指针不写出：m2 段里不应出现 parallel/system 键（go-toml 用单引号）。
	m2seg := raw2
	if i := strings.Index(string(raw2), `id = 'm2'`); i >= 0 {
		m2seg = raw2[i:]
		if j := strings.Index(string(m2seg), "[defaults]"); j >= 0 {
			m2seg = m2seg[:j]
		}
	}
	if strings.Contains(string(m2seg), "parallel_tool_calls") || strings.Contains(string(m2seg), "system_prompt_updates") {
		t.Fatalf("nil 指针不应写出，m2 段=%s", m2seg)
	}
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
	if !ValidEffort(" HIGH ") || !ValidEffort("on") || ValidEffort("banana") {
		t.Fatal("ValidEffort 应规范化后判定（含 on 白名单）")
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

[defaults.kinds.scout]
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
	if got := cfg.KindDefaults["scout"].ThinkingEffort; got != "" {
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
	if err := ValidateKindDefaults(map[string]ProviderRef{"scout": {ThinkingEffort: "banana"}}, cfg.Providers); err == nil {
		t.Fatal("provider 为空的非法工种强度也应被拒")
	}
}
