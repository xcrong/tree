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
	c := CustomProvider{ID: "t", Kind: KindChat, BaseURL: "http://x", APIKeyEnv: "TREE_TEST_KEY", Model: "m"}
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
	if err := (CustomProvider{ID: "t", Kind: "bad", BaseURL: "u", APIKeyEnv: "E", Model: "m"}).Validate(); err == nil {
		t.Fatal("未知 Kind 应报错")
	}
	if err := (CustomProvider{ID: "t", Kind: KindChat, BaseURL: "u", Model: "m"}).Validate(); err == nil {
		t.Fatal("无 Key 来源应报错")
	}
}

// 明文优先 + warn 标记，且脱敏展示不泄露。
func TestKeyPriorityPlainFirst(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "from-env")
	f := filepath.Join(t.TempDir(), "key.txt")
	if err := os.WriteFile(f, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := CustomProvider{ID: "t", Kind: KindChat, BaseURL: "http://x", Model: "m",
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
	c := CustomProvider{ID: "t", Kind: KindChat, BaseURL: "http://x", Model: "m", APIKeyFile: filepath.Join(t.TempDir(), "no-such-key")}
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

// TOML 解析：providers 表 + defaults，与用户真实 config 同形。
func TestLoadConfigFileTOML(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	body := `[providers.magpie]
kind = "responses"
base_url = "http://127.0.0.1:3425"
model = "group/great"
api_key_env = "MAGPIE_KEY"

[providers.local]
kind = "chat"
base_url = "http://127.0.0.1:9999"
model = "test"
api_key = "plain-local"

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
}

// 真实默认路径有文件时应能认出 magpie（无文件则跳过）。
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
		t.Fatalf("默认配置解析失败: %v", err)
	}
	if _, err := Find(all, "magpie"); err != nil {
		t.Fatalf("默认配置应含 magpie: %v", err)
	}
	t.Logf("默认供应商: %s，共 %d 个", def, len(all))
}

// TestLoadConfigFileFullModelsKinds 覆盖 Full 加载：Models 合并去重、Model 空取
// Models[0]、kind defaults、老格式兼容、非法 kind 报错、空列表跳过存在性校验。
func TestLoadConfigFileFullModelsKinds(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "k")
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	body := `[providers.a]
kind = "chat"
base_url = "http://x"
model = "m1"
models = ["m1", "m2", "m1", "", "m3"]
api_key_env = "TREE_TEST_KEY"

[providers.b]
kind = "responses"
base_url = "http://y"
models = ["bm1", "bm2"]
api_key_env = "TREE_TEST_KEY"

[defaults]
provider = "a"
model = "gm"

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
	if cfg.DefaultProvider != "a" || cfg.DefaultModel != "gm" {
		t.Fatalf("默认不对: %+v", cfg)
	}
	a, err := Find(cfg.Providers, "a")
	if err != nil {
		t.Fatal(err)
	}
	if got := a.EffectiveModels(); len(got) != 3 || got[0] != "m1" || got[1] != "m2" || got[2] != "m3" {
		t.Fatalf("EffectiveModels 合并去重错误: %v", got)
	}
	b, err := Find(cfg.Providers, "b")
	if err != nil {
		t.Fatal(err)
	}
	if b.Model != "bm1" {
		t.Fatalf("Model 空时应取 Models[0]，实际 %q", b.Model)
	}
	if cfg.KindDefaults["worker"] != (ProviderRef{Provider: "a", Model: "wm"}) {
		t.Fatalf("worker 默认不对: %+v", cfg.KindDefaults)
	}
	if cfg.KindDefaults["scout"] != (ProviderRef{Provider: "b"}) {
		t.Fatalf("scout 默认不对: %+v", cfg.KindDefaults)
	}
	// 老格式兼容：无 models/kinds。
	old := filepath.Join(dir, "old.toml")
	if err := os.WriteFile(old, []byte("[providers.a]\nkind=\"chat\"\nbase_url=\"http://x\"\nmodel=\"m\"\napi_key_env=\"TREE_TEST_KEY\"\n\n[defaults]\nprovider=\"a\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldCfg, err := LoadConfigFileFull(old)
	if err != nil {
		t.Fatalf("老格式应兼容: %v", err)
	}
	if len(oldCfg.KindDefaults) != 0 || oldCfg.DefaultModel != "" {
		t.Fatalf("老格式 kinds/model 应为空: %+v", oldCfg)
	}
	// 非法 kind 报错。
	bad := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(bad, []byte("[providers.a]\nkind=\"chat\"\nbase_url=\"http://x\"\nmodel=\"m\"\napi_key_env=\"TREE_TEST_KEY\"\n\n[defaults]\nprovider=\"a\"\n\n[defaults.kinds.boss]\nprovider=\"a\"\n"), 0o600); err != nil {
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
}

// TestSaveConfigFileRoundTrip 覆盖写回：往返一致、0600、目录自动建、ID 排序。
func TestSaveConfigFileRoundTrip(t *testing.T) {
	t.Setenv("TREE_TEST_KEY", "k")
	cfg := Config{
		Providers: []CustomProvider{
			{ID: "b", Kind: KindResponses, BaseURL: "http://y", Model: "bm", APIKeyEnv: "TREE_TEST_KEY"},
			{ID: "a", Kind: KindChat, BaseURL: "http://x", Model: "am", Models: []string{"am", "am2"}, APIKeyEnv: "TREE_TEST_KEY"},
		},
		DefaultProvider: "a", DefaultModel: "gm",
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
	if back.DefaultProvider != "a" || back.DefaultModel != "gm" {
		t.Fatalf("默认往返不对: %+v", back)
	}
	if back.KindDefaults["worker"] != (ProviderRef{Provider: "a", Model: "wm"}) {
		t.Fatalf("kinds 往返不对: %+v", back.KindDefaults)
	}
	// 保存前校验：非法种类应拒绝。
	bad := cfg
	bad.Providers = append(append([]CustomProvider(nil), cfg.Providers...), CustomProvider{ID: "x", Kind: "bad", BaseURL: "http://z", Model: "m", APIKeyEnv: "TREE_TEST_KEY"})
	if err := SaveConfigFile(filepath.Join(t.TempDir(), "bad.toml"), bad); err == nil {
		t.Fatal("非法种类保存应拒绝")
	}
}
