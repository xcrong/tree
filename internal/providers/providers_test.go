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
			{ID: "test-model", ThinkingOptions: []string{"low", "high", "off"}},
			{ID: "other-model", ThinkingOptions: []string{"medium"}},
			{ID: "on-model", ThinkingOptions: []string{"on"}},
		}
		return p
	}
	// req 命中档案档位：优先且规范化（大小写/空格）。
	req := baseReq()
	req.ThinkingEffort = " High "
	if got := captureStreamBody(t, withProfiles, req); got["reasoning_effort"] != "high" {
		t.Fatalf("req effort 应规范化发送，实际 body=%v", got)
	}
	// 档案外档位：不静默透传，回档案首项（默认档）。
	req = baseReq()
	req.ThinkingEffort = "xhigh"
	if got := captureStreamBody(t, withProfiles, req); got["reasoning_effort"] != "low" {
		t.Fatalf("档案外 effort 应回档案首项 low，实际 body=%v", got)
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
	// "on"：档案含二进制档时照常发送。
	req = baseReq()
	req.Model = "on-model"
	req.ThinkingEffort = "on"
	if got := captureStreamBody(t, withProfiles, req); got["reasoning_effort"] != "on" {
		t.Fatalf("on 应照常发送，实际 body=%v", got)
	}
	// off：命中档案档位，省略字段（不发 reasoning_effort）。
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
		p.ModelProfiles = []ModelProfile{{ID: "test-model", ThinkingOptions: []string{"low", "high", "off", "on"}}}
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
	// 档案外档位：回档案首项。
	req = baseReq()
	req.ThinkingEffort = "xhigh"
	if got := captureStreamBody(t, mk, req); effortOf(got) != "low" {
		t.Fatalf("responses 档案外 effort 应回 low，实际 body=%v", got)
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
		p.ModelProfiles = []ModelProfile{{ID: "test-model", ThinkingOptions: []string{"medium", "high", "off", "on"}}}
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
	// 档案外档位：回档案首项 medium。
	req = baseReq()
	req.ThinkingEffort = "max"
	got = captureStreamBody(t, mk, req)
	if th := thinkingOf(got); th == nil || th["budget_tokens"] != float64(8192) {
		t.Fatalf("档案外 effort 应回 medium/budget=8192，实际 body=%v", got)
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
		{"id":"gpt-x","display_name":"GPT X","reasoning":true,"reasoning_levels":["Low"," medium ","low",""],"context_length":200000,"max_output_tokens":32000,"modalities":{"input":["text","image","text"],"output":["text"]},"tool_call":true,"free":true,"native_endpoints":["/v1/chat/completions","/v1/responses"]},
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
	// 网关扩展字段：display_name 透传；模态去重保序；tool_call/free/endpoints 透传；缺失为零值。
	if infos[0].DisplayName != "GPT X" || strings.Join(infos[0].InputModalities, ",") != "text,image" || len(infos[0].OutputModalities) != 1 ||
		infos[0].ToolCall == nil || !*infos[0].ToolCall || !infos[0].Free || strings.Join(infos[0].Endpoints, ",") != "/v1/chat/completions,/v1/responses" {
		t.Fatalf("网关扩展字段解析错误: %+v", infos[0])
	}
	if infos[1].DisplayName != "" || infos[1].ToolCall != nil || infos[1].Free || len(infos[1].InputModalities) != 0 {
		t.Fatalf("缺失扩展字段应为零值: %+v", infos[1])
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
	// FetchModelsFull 只取 ID 比对，行为不变。
	full, err := FetchModelsFull(cp)
	ids := make([]string, 0, len(full))
	for _, m := range full {
		ids = append(ids, m.ID)
	}
	if err != nil || strings.Join(ids, ",") != "gpt-x,claude-y,plain-model,both,string-model" {
		t.Fatalf("FetchModelsFull 应只返回 ID 列表，实际 %v %v", ids, err)
	}
}
