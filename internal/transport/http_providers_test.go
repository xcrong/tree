package transport

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeProviders 是 providers 接口冒烟用的内存实现。
type fakeProviders struct {
	mu           sync.Mutex
	all          []ProviderInfo
	current      string
	failID       string // 该 id 切换时模拟构建失败
	failModelsID string // 该 id 拉模型时模拟上游失败（回 configured）
	defaults     DefaultsInfo
}

func (f *fakeProviders) ListProviders() []ProviderInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]ProviderInfo(nil), f.all...)
	for i := range out {
		out[i].Current = out[i].ID == f.current
	}
	return out
}

func (f *fakeProviders) SwitchProvider(id, model string) (ProviderInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.all {
		if p.ID == id {
			if id == f.failID {
				return ProviderInfo{}, fmt.Errorf("%w：供应商 %s 构建失败: 假错", ErrProviderBuild, id)
			}
			// 模型空=守该供应商当前值，再空则档案首项（与真实现同口径）。
			if model = strings.TrimSpace(model); model != "" {
				p.Model = model
			} else if p.Model == "" && len(p.ModelProfiles) > 0 {
				p.Model = strings.TrimSpace(p.ModelProfiles[0].ID)
			}
			f.current = id
			p.Current = true
			return p, nil
		}
	}
	return ProviderInfo{}, fmt.Errorf("%w %s", ErrUnknownProvider, id)
}

func (f *fakeProviders) CreateProvider(w ProviderWrite) (ProviderInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := strings.TrimSpace(w.ID)
	if id == "" {
		return ProviderInfo{}, fmt.Errorf("id 为空")
	}
	for _, p := range f.all {
		if p.ID == id {
			return ProviderInfo{}, fmt.Errorf("供应商 %s 已存在: %w", id, ErrConflict)
		}
	}
	kind := ""
	if w.Kind != nil {
		kind = strings.ToLower(strings.TrimSpace(*w.Kind))
	}
	if kind != "" && kind != "chat" && kind != "responses" && kind != "anthropic" {
		return ProviderInfo{}, fmt.Errorf("未知供应商种类 %q，应为 chat|responses|anthropic", kind)
	}
	if strings.TrimSpace(w.BaseURL) == "" {
		return ProviderInfo{}, fmt.Errorf("供应商 %s BaseURL 为空", id)
	}
	var profiles []ModelProfileDTO
	if w.ModelProfiles != nil {
		profiles = append([]ModelProfileDTO(nil), *w.ModelProfiles...)
	}
	if kind == "" {
		for _, pr := range profiles {
			if strings.TrimSpace(pr.Kind) == "" {
				return ProviderInfo{}, fmt.Errorf("供应商 %s 模型 %s 未指定端点格式 kind", id, pr.ID)
			}
		}
	}
	if len(profiles) == 0 {
		return ProviderInfo{}, fmt.Errorf("供应商 %s 未配置模型档案（model_profiles 为空）", id)
	}
	defModel := ""
	if len(profiles) > 0 {
		defModel = strings.TrimSpace(profiles[0].ID)
	}
	info := ProviderInfo{ID: id, Kind: kind, BaseURL: strings.TrimSpace(w.BaseURL), KeySource: "api_key_env:FAKE", Model: defModel, ModelProfiles: profiles}
	f.all = append(f.all, info)
	return info, nil
}

func (f *fakeProviders) UpdateProvider(id string, w ProviderWrite) (ProviderInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, p := range f.all {
		if p.ID != id {
			continue
		}
		if w.Kind != nil {
			kind := strings.ToLower(strings.TrimSpace(*w.Kind))
			if kind != "" && kind != "chat" && kind != "responses" && kind != "anthropic" {
				return ProviderInfo{}, fmt.Errorf("未知供应商种类 %q，应为 chat|responses|anthropic", kind)
			}
			p.Kind = kind
		}
		if strings.TrimSpace(w.BaseURL) != "" {
			p.BaseURL = strings.TrimSpace(w.BaseURL)
		}
		// 指针语义：nil=保持，非 nil=整体替换（空数组清空、模型按档案重算）；与真实 ctl 同口径校验 kind。
		if w.ModelProfiles != nil {
			p.ModelProfiles = append([]ModelProfileDTO(nil), *w.ModelProfiles...)
			p.Model = ""
		}
		if len(p.ModelProfiles) == 0 {
			return ProviderInfo{}, fmt.Errorf("供应商 %s 未配置模型档案（model_profiles 为空）", id)
		}
		for _, pr := range p.ModelProfiles {
			pk := strings.ToLower(strings.TrimSpace(pr.Kind))
			if pk != "" && pk != "chat" && pk != "responses" && pk != "anthropic" {
				return ProviderInfo{}, fmt.Errorf("未知模型端点格式 kind（模型 %s）", pr.ID)
			}
		}
		if p.Kind == "" {
			for _, pr := range p.ModelProfiles {
				if strings.TrimSpace(pr.Kind) == "" {
					return ProviderInfo{}, fmt.Errorf("供应商 %s 模型 %s 未指定端点格式 kind", id, pr.ID)
				}
			}
		}
		if p.Model == "" {
			p.Model = strings.TrimSpace(p.ModelProfiles[0].ID)
		}
		if strings.TrimSpace(w.APIKey) != "" || strings.TrimSpace(w.APIKeyEnv) != "" || strings.TrimSpace(w.APIKeyFile) != "" {
			p.KeySource = "api_key_env:FAKE"
		}
		f.all[i] = p
		p.Current = p.ID == f.current
		return p, nil
	}
	return ProviderInfo{}, fmt.Errorf("供应商 %s 不存在%w", id, ErrNotFound)
}

func (f *fakeProviders) DeleteProvider(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	idx := -1
	for i, p := range f.all {
		if p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("供应商 %s 不存在%w", id, ErrNotFound)
	}
	if id == f.current {
		return fmt.Errorf("当前供应商 %s 不可删: %w: %w", id, ErrProviderInUse, ErrConflict)
	}
	if len(f.all) <= 1 {
		return fmt.Errorf("至少保留一个供应商，删空拒绝: %w: %w", ErrProviderInUse, ErrConflict)
	}
	f.all = append(f.all[:idx], f.all[idx+1:]...)
	return nil
}

func (f *fakeProviders) FetchProviderModels(id string) (ProviderModelsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.all {
		if p.ID != id {
			continue
		}
		configured := make([]string, 0, len(p.ModelProfiles))
		for _, pr := range p.ModelProfiles {
			configured = append(configured, pr.ID)
		}
		if id == f.failModelsID || id == f.failID {
			return ProviderModelsResult{Models: configured, Source: "configured", Error: "上游假错"}, nil
		}
		if len(configured) == 0 {
			configured = []string{}
		}
		return ProviderModelsResult{Models: configured, Source: "upstream"}, nil
	}
	return ProviderModelsResult{}, fmt.Errorf("供应商 %s 不存在%w", id, ErrNotFound)
}

func (f *fakeProviders) PreviewProviderModels(w ProviderWrite) (ProviderModelsResult, error) {
	models := []string{"m-preview-1", "m-preview-2"}
	details := []ModelDetailDTO{{Model: "m-preview-1", Reasoning: true, ReasoningLevels: []string{"low", "high"}, ContextTokens: 128000}}
	return ProviderModelsResult{Models: models, Source: "upstream", Details: details}, nil
}

func (f *fakeProviders) GetDefaults() DefaultsInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.defaults
	if out.Kinds != nil {
		cp := make(map[string]KindDefaultDTO, len(out.Kinds))
		for k, v := range out.Kinds {
			cp[k] = v
		}
		out.Kinds = cp
	}
	return out
}

func (f *fakeProviders) SetDefaults(d DefaultsInfo) (DefaultsInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for kind := range d.Kinds {
		if kind != "worker" && kind != "explorer" && kind != "reviewer" {
			return DefaultsInfo{}, fmt.Errorf("defaults.kinds kind 非法 %q，应为 worker|explorer|reviewer", kind)
		}
	}
	for kind, ref := range d.Kinds {
		if ref.Provider == "" {
			continue
		}
		found := false
		for _, p := range f.all {
			if p.ID == ref.Provider {
				found = true
				break
			}
		}
		if !found {
			return DefaultsInfo{}, fmt.Errorf("defaults.kinds.%s 供应商 %s 不存在%w", kind, ref.Provider, ErrNotFound)
		}
	}
	f.defaults = d
	out := f.defaults
	if out.Kinds != nil {
		cp := make(map[string]KindDefaultDTO, len(out.Kinds))
		for k, v := range out.Kinds {
			cp[k] = v
		}
		out.Kinds = cp
	}
	return out, nil
}

// TestHTTPProviders 覆盖 providers 接口：未接通 501 → 列表 current 标记 →
// 切换生效 → 未知 id 404 → 构建失败 500。
func TestHTTPProviders(t *testing.T) {
	srv, _, _ := newTestServer()
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers", nil))
	if rec.Code != 501 {
		t.Fatalf("未接 providers 应 501，实际 %d", rec.Code)
	}

	fake := &fakeProviders{
		all:     []ProviderInfo{{ID: "magpie", Model: "m-1"}, {ID: "other", Model: "m-2"}},
		current: "magpie",
		failID:  "other",
	}
	srv.SetProviders(fake)

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers", nil))
	var list []ProviderInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || !list[0].Current || list[0].ID != "magpie" || list[0].Model != "m-1" {
		t.Fatalf("列表不对: %s", rec.Body.String())
	}

	rec = postJSON(t, srv, "/api/providers/current", `{"id":""}`)
	if rec.Code != 400 {
		t.Fatalf("空 id 应 400，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/providers/current", `{"id":"nope"}`)
	if rec.Code != 404 {
		t.Fatalf("未知 id 应 404，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/providers/current", `{"id":"other"}`)
	if rec.Code != 500 {
		t.Fatalf("构建失败应 500，实际 %d 体=%s", rec.Code, rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/providers/current", `{"id":"other","model":"m-9"}`)
	if rec.Code != 500 {
		t.Fatalf("构建失败与 model 无关，应 500，实际 %d", rec.Code)
	}

	fake.mu.Lock()
	fake.failID = ""
	fake.mu.Unlock()
	rec = postJSON(t, srv, "/api/providers/current", `{"id":"other","model":"m-9"}`)
	if rec.Code != 200 {
		t.Fatalf("切换应 200，实际 %d 体=%s", rec.Code, rec.Body.String())
	}
	var info ProviderInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.ID != "other" || info.Model != "m-9" || !info.Current {
		t.Fatalf("切换回包不对: %s", rec.Body.String())
	}
	if got := fake.ListProviders(); !got[1].Current || got[0].Current {
		t.Fatalf("切换后 current 未翻转: %+v", got)
	}
}

// TestHTTPProviderCRUD 覆盖创建/更新/删除：201/409/404/校验 400。
func TestHTTPProviderCRUD(t *testing.T) {
	srv, _, _ := newTestServer()
	fake := &fakeProviders{
		all:     []ProviderInfo{{ID: "a", Model: "m1", Kind: "chat", BaseURL: "http://x", ModelProfiles: []ModelProfileDTO{{ID: "m1"}}}},
		current: "a",
	}
	srv.SetProviders(fake)
	h := srv.Handler()

	rec := postJSON(t, srv, "/api/providers", `{"id":"b","kind":"chat","baseUrl":"http://y","modelProfiles":[{"id":"m2"}],"apiKeyEnv":"E"}`)
	if rec.Code != 201 {
		t.Fatalf("创建应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	var created ProviderInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Model != "m2" || len(created.ModelProfiles) != 1 || created.ModelProfiles[0].ID != "m2" {
		t.Fatalf("创建回包档案不对: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("回包不应含明文 Key: %s", rec.Body.String())
	}
	rec = postJSON(t, srv, "/api/providers", `{"id":"b","kind":"chat","baseUrl":"http://y","modelProfiles":[{"id":"m2"}]}`)
	if rec.Code != 409 {
		t.Fatalf("重复 ID 应 409，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/providers", `{"id":"","kind":"chat","baseUrl":"http://y","modelProfiles":[{"id":"m2"}]}`)
	if rec.Code != 400 {
		t.Fatalf("空 ID 应 400，实际 %d", rec.Code)
	}
	rec = postJSON(t, srv, "/api/providers", `{"id":"c","kind":"bad","baseUrl":"http://y","modelProfiles":[{"id":"m2"}]}`)
	if rec.Code != 400 {
		t.Fatalf("非法 kind 应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 无档案应 400。
	rec = postJSON(t, srv, "/api/providers", `{"id":"d","kind":"chat","baseUrl":"http://y"}`)
	if rec.Code != 400 {
		t.Fatalf("无档案应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 模型不可写：创建体带 defaultModel 也忽略，模型取档案首项。
	rec = postJSON(t, srv, "/api/providers", `{"id":"e","kind":"chat","baseUrl":"http://y","defaultModel":"ghost","modelProfiles":[{"id":"m2"}]}`)
	if rec.Code != 201 {
		t.Fatalf("模型不是写入项，应 201，实际 %d %s", rec.Code, rec.Body.String())
	}
	var ignored ProviderInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &ignored); err != nil {
		t.Fatal(err)
	}
	if ignored.Model != "m2" {
		t.Fatalf("模型应取档案首项，实际 %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "ghost") {
		t.Fatalf("写入体的 defaultModel 不应生效: %s", rec.Body.String())
	}

	req := httptest.NewRequest(http.MethodPut, "/api/providers/b", strings.NewReader(`{"baseUrl":"http://w"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("更新应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPut, "/api/providers/nope", strings.NewReader(`{"baseUrl":"http://w"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatalf("更新不存在应 404，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 指针语义：未传 modelProfiles 保持原样。
	req = httptest.NewRequest(http.MethodPut, "/api/providers/b", strings.NewReader(`{"baseUrl":"http://z"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("未传档案更新应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	var kept ProviderInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &kept); err != nil {
		t.Fatal(err)
	}
	if len(kept.ModelProfiles) != 1 || kept.ModelProfiles[0].ID != "m2" || kept.BaseURL != "http://z" {
		t.Fatalf("未传档案应保持，实际 %s", rec.Body.String())
	}
	// 空数组清空档案 → 无档案 400。
	req = httptest.NewRequest(http.MethodPut, "/api/providers/b", strings.NewReader(`{"modelProfiles":[]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("空数组清空档案应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 档案整体替换后模型按新档案重算。
	req = httptest.NewRequest(http.MethodPut, "/api/providers/b", strings.NewReader(`{"kind":null,"modelProfiles":[{"id":"m3"}]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("替换档案应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	var rederived ProviderInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &rederived); err != nil {
		t.Fatal(err)
	}
	if rederived.Model != "m3" {
		t.Fatalf("模型应按新档案重算，实际 %s", rec.Body.String())
	}
	// fake 与真实 ctl 同口径（本 diff 新增）：供应商默认空+档案无 kind 应 400。
	req = httptest.NewRequest(http.MethodPut, "/api/providers/b", strings.NewReader(`{"kind":"","modelProfiles":[{"id":"m4"}]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("默认空+档案无 kind 应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 档案 kind 非法应 400。
	req = httptest.NewRequest(http.MethodPut, "/api/providers/b", strings.NewReader(`{"modelProfiles":[{"id":"m4","kind":"bad"}]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("档案 kind 非法应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	// nil 保持原默认：上一步失败未落盘，默认仍为 chat，合法档案替换应 200。
	req = httptest.NewRequest(http.MethodPut, "/api/providers/b", strings.NewReader(`{"modelProfiles":[{"id":"m5","kind":"responses"}]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("nil 保持原默认替换应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 显式空串清除默认：档案自带 kind 时仍可 200。
	req = httptest.NewRequest(http.MethodPut, "/api/providers/b", strings.NewReader(`{"kind":"","modelProfiles":[{"id":"m6","kind":"chat"}]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("显式空清默认+档案自带 kind 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/providers/a", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 409 {
		t.Fatalf("删 current 应 409，实际 %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/providers/nope", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatalf("删不存在应 404，实际 %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/providers/b", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("删非 current 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
}

// TestHTTPProviderModels 覆盖模型列表：上游成功 upstream；失败回 configured+error 且 200；不存在 404。
func TestHTTPProviderModels(t *testing.T) {
	srv, _, _ := newTestServer()
	fake := &fakeProviders{
		all: []ProviderInfo{{ID: "a", Model: "m1",
			ModelProfiles: []ModelProfileDTO{{ID: "m1"}, {ID: "m2"}}}},
		current: "a",
	}
	srv.SetProviders(fake)
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers/a/models", nil))
	if rec.Code != 200 {
		t.Fatalf("模型列表应 200，实际 %d", rec.Code)
	}
	var okRes ProviderModelsResult
	if err := json.Unmarshal(rec.Body.Bytes(), &okRes); err != nil {
		t.Fatal(err)
	}
	if okRes.Source != "upstream" || len(okRes.Models) != 2 {
		t.Fatalf("上游成功不对: %s", rec.Body.String())
	}

	fake.mu.Lock()
	fake.failModelsID = "a"
	fake.mu.Unlock()
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers/a/models", nil))
	if rec.Code != 200 {
		t.Fatalf("失败回退仍应 200，实际 %d", rec.Code)
	}
	var fbRes ProviderModelsResult
	if err := json.Unmarshal(rec.Body.Bytes(), &fbRes); err != nil {
		t.Fatal(err)
	}
	if fbRes.Source != "configured" || fbRes.Error == "" || len(fbRes.Models) != 2 {
		t.Fatalf("失败回退不对: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers/nope/models", nil))
	if rec.Code != 404 {
		t.Fatalf("不存在应 404，实际 %d", rec.Code)
	}
}

// TestHTTPProviderModelsPreview 覆盖未落盘预览拉取：合法 body 回 upstream+details，空 baseUrl 400。
func TestHTTPProviderModelsPreview(t *testing.T) {
	srv, _, _ := newTestServer()
	srv.SetProviders(&fakeProviders{all: []ProviderInfo{{ID: "a"}}, current: "a"})
	h := srv.Handler()

	req := httptest.NewRequest(http.MethodPost, "/api/providers/models/preview", strings.NewReader(`{"kind":"chat","baseUrl":"https://example.com/v1"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("预览拉取应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	var res ProviderModelsResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Source != "upstream" || len(res.Models) != 2 || len(res.Details) != 1 || res.Details[0].Model != "m-preview-1" {
		t.Fatalf("预览结果不对: %s", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/providers/models/preview", strings.NewReader(`{"kind":"chat"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("空 baseUrl 应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
}

// TestHTTPDefaults 覆盖默认绑定读写：GET/PUT，非法 kind 400，不存在 provider 404。
func TestHTTPDefaults(t *testing.T) {
	srv, _, _ := newTestServer()
	fake := &fakeProviders{
		all:      []ProviderInfo{{ID: "a", Model: "m1"}},
		current:  "a",
		defaults: DefaultsInfo{Provider: "a", Kinds: map[string]KindDefaultDTO{"worker": {Provider: "a"}}},
	}
	srv.SetProviders(fake)
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/config/defaults", nil))
	if rec.Code != 200 {
		t.Fatalf("GET defaults 应 200，实际 %d", rec.Code)
	}
	var got DefaultsInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Provider != "a" {
		t.Fatalf("默认不对: %s", rec.Body.String())
	}

	// PUT 路由需显式构造（postJSON 发 POST，不适用）。
	req := httptest.NewRequest(http.MethodPut, "/api/config/defaults", strings.NewReader(`{"provider":"a","kinds":{"explorer":{"provider":"a"}}}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("PUT defaults 应 200，实际 %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPut, "/api/config/defaults", strings.NewReader(`{"provider":"a","kinds":{"boss":{"provider":"a"}}}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("非法 kind 应 400，实际 %d", rec.Code)
	}
}

// TestCreateThreadDefaultBinding 锁新建 Thread 缺省绑定：优先 master（含 effort），
// master 空回落全局当前选择；master effort 不在目标模型档位表内时丢弃不拒建。
func TestCreateThreadDefaultBinding(t *testing.T) {
	srv, _, _ := newTestServer()
	fake := &fakeProviders{
		all: []ProviderInfo{
			{ID: "a", Model: "am1", ModelProfiles: []ModelProfileDTO{{ID: "am1"}, {ID: "am2", ThinkingOptions: []string{"medium"}}}},
			{ID: "b", Model: "bm1", ModelProfiles: []ModelProfileDTO{{ID: "bm1", ThinkingOptions: []string{"low", "high"}}}},
		},
		current:  "a",
		defaults: DefaultsInfo{Provider: "a", Model: "am1", Master: &KindDefaultDTO{Provider: "b", Model: "bm1", ThinkingEffort: "high"}},
	}
	srv.SetProviders(fake)
	br := postJSON(t, srv, "/api/branches", `{"title":"demo"}`)
	if br.Code != http.StatusCreated {
		t.Fatalf("建 Branch 应 201，实际 %d %s", br.Code, br.Body.String())
	}
	var branch branchDTO
	if err := json.Unmarshal(br.Body.Bytes(), &branch); err != nil {
		t.Fatal(err)
	}
	create := func(body string) threadDTO {
		t.Helper()
		rec := postJSON(t, srv, "/api/branches/"+branch.ID+"/threads", body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("建 Thread 应 201，实际 %d %s", rec.Code, rec.Body.String())
		}
		var got threadDTO
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := create(`{}`)
	if got.ProviderID != "b" || got.Model != "bm1" || got.ThinkingEffort != "high" {
		t.Fatalf("缺省绑定应取 master，实际 %s/%s/%s", got.ProviderID, got.Model, got.ThinkingEffort)
	}
	explicit := create(`{"providerId":"a","model":"am2"}`)
	if explicit.ProviderID != "a" || explicit.Model != "am2" || explicit.ThinkingEffort != "medium" {
		t.Fatalf("显式绑定不应被 master 覆盖，实际 %s/%s/%s", explicit.ProviderID, explicit.Model, explicit.ThinkingEffort)
	}
	// master 强度不在模型档位表内：丢弃并落档案默认首档，不因此拒建。
	fake.defaults.Master.ThinkingEffort = "xhigh"
	dropped := create(`{}`)
	if dropped.ThinkingEffort != "low" {
		t.Fatalf("档位表外 master 强度应丢弃回落默认档，实际 %q", dropped.ThinkingEffort)
	}
	// master 未设：回落全局当前选择。
	fake.defaults.Master = nil
	fallback := create(`{}`)
	if fallback.ProviderID != "a" || fallback.Model != "am1" {
		t.Fatalf("master 未设应回落全局当前选择，实际 %s/%s", fallback.ProviderID, fallback.Model)
	}
}
