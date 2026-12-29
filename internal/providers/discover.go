package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/version"
)

// modelsURL 拼模型列表端点：镜像三协议 endpoint 后缀口径——先剥掉可能已带在
// base 上的 /chat/completions|/responses|/messages|/v1/models|/models 后缀，
// 再拼 /models（base 以 /v1 结尾时）或 /v1/models，避免路径重复。
func modelsURL(base string) string {
	base = strings.TrimRight(base, "/")
	for _, suf := range []string{"/chat/completions", "/responses", "/messages", "/v1/models", "/models"} {
		if strings.HasSuffix(base, suf) {
			base = strings.TrimSuffix(base, suf)
			break
		}
	}
	if strings.HasSuffix(base, "/v1") {
		return base + "/models"
	}
	return base + "/v1/models"
}

// ModelInfo 是模型发现结果：ID 必填；Reasoning 为是否支持思考；
// ReasoningLevels 为思考档位（已去重保序，空=未知/不支持）；
// ContextTokens/MaxOutputTokens 为上下文与输出上限（未知时为 0）。
// DisplayName/模态/工具/免费/原生端点为网关扩展字段（有则透传展示用，缺失省略），不落盘配置。
// InputModalities 空（未知）=供应商未说明；有值时按是否含 image 推导视觉能力。
type ModelInfo struct {
	ID               string   `json:"id"`
	DisplayName      string   `json:"display_name,omitempty"`
	Reasoning        bool     `json:"reasoning"`
	ReasoningLevels  []string `json:"reasoning_levels,omitempty"`
	ContextTokens    int      `json:"context_tokens,omitempty"`
	MaxOutputTokens  int      `json:"max_output_tokens,omitempty"`
	InputModalities  []string `json:"input_modalities,omitempty"`
	OutputModalities []string `json:"output_modalities,omitempty"`
	ToolCall         *bool    `json:"tool_call,omitempty"`
	Free             bool     `json:"free,omitempty"`
	Endpoints        []string `json:"native_endpoints,omitempty"`
}

// FetchModelsFull 按模型档案生效 Kind（供应商默认 Kind 兜底）向供应商拉模型列表
// （含思考能力解析，10s 超时，带该供应商真 Key）。
// 解析兼容 {"data":[{"id":...}]} 与 {"models":[...]}（元素可为对象或纯字符串），去重保序。
// 非 200/解析失败返回带状态码与截断 body 的 error（不记 Key/完整头）。
func FetchModelsFull(cp CustomProvider) ([]ModelInfo, error) {
	key, plain, err := cp.ResolveKey()
	if err != nil {
		return nil, err
	}
	if plain {
		slog.Warn("供应商使用明文 api_key", "id", cp.ID, "hint", "建议改用 api_key_env 或 api_key_file")
	}
	base := strings.TrimRight(cp.BaseURL, "/")
	url := modelsURL(base)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("建模型请求失败: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", version.UserAgent())
	// 与请求路径同口径：按模型档案生效 kind 选鉴权头（当前模型或首个档案），
	// 供应商级 kind 由 EffectiveKindFor 兜底。
	model := cp.Model
	if model == "" {
		model = firstProfileID(cp.ModelProfiles)
	}
	switch cp.EffectiveKindFor(model) {
	case KindAnthropic:
		if key != "" {
			req.Header.Set("x-api-key", key)
		}
		req.Header.Set("anthropic-version", "2023-06-01")
	default: // chat|responses
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("拉模型列表失败（状态未知 %s）：%w", url, err)
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	bodyStr := strings.TrimSpace(string(raw))
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("provider %s 返回 %d：%s", url, resp.StatusCode, logging.Trunc(bodyStr, 500))
	}
	if readErr != nil {
		return nil, fmt.Errorf("拉模型列表读取失败（状态 %d %s）：%w", resp.StatusCode, url, readErr)
	}
	models, perr := parseModelsListFull(raw)
	if perr != nil {
		return nil, fmt.Errorf("解析模型列表失败（状态 %d %s）：%s", resp.StatusCode, logging.Trunc(bodyStr, 500), perr)
	}
	return models, nil
}

// dedupBy 归一（norm）后去空去重保序：dedupLevels/dedupStrings 的唯一骨架。
func dedupBy(in []string, norm func(string) string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = norm(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// dedupLevels 规范化（TrimSpace+小写，与 NormalizeEffort 同口径）后去重保序。
func dedupLevels(in []string) []string {
	return dedupBy(in, NormalizeEffort)
}

// dedupStrings TrimSpace 过滤空串后去重保序（端点等非档位字段）。
func dedupStrings(in []string) []string {
	return dedupBy(in, strings.TrimSpace)
}

// dedupModalities 模态归一（TrimSpace+小写）后去重保序，便于大小写/空白混用网关的识别与展示。
func dedupModalities(in []string) []string {
	return dedupBy(in, func(s string) string { return strings.ToLower(strings.TrimSpace(s)) })
}

// HasImageInput 判断模态列表是否明确含 image（归一后精确匹配）：
// 未知/无模态/纯文本/video 等非 image 模态一律回 false。
func HasImageInput(modalities []string) bool {
	for _, m := range modalities {
		if strings.ToLower(strings.TrimSpace(m)) == "image" {
			return true
		}
	}
	return false
}

// VisionFromModalities 由发现详情模态推导视觉三态：
// 空（供应商没说）→ nil（未声明，运行时默认支持）；含 image → &true；明确给了模态但不含 image → &false。
func VisionFromModalities(modalities []string) *bool {
	if len(modalities) == 0 {
		return nil
	}
	v := HasImageInput(modalities)
	return &v
}

// parseLevelsRaw 解析档位数组：优先 []string，其次 [{"effort":...}]。
func parseLevelsRaw(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var strs []string
	if err := json.Unmarshal(raw, &strs); err == nil {
		return dedupLevels(strs)
	}
	var objs []struct {
		Effort string `json:"effort"`
	}
	if err := json.Unmarshal(raw, &objs); err == nil {
		var vals []string
		for _, o := range objs {
			vals = append(vals, o.Effort)
		}
		return dedupLevels(vals)
	}
	return nil
}

// positiveNumber 从未知形态的上限字段里取首个正数：数字直接取，
// 字符串做整形解析；缺失/非法/非正回 0。
func positiveNumber(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		if f > 0 {
			return int(f)
		}
		return 0
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		var n int
		if _, serr := fmt.Sscanf(strings.TrimSpace(s), "%d", &n); serr == nil && n > 0 {
			return n
		}
	}
	return 0
}

// parseModelElem 解析单个模型元素（对象或纯字符串），ok=false 表示跳过。
func parseModelElem(el json.RawMessage) (ModelInfo, bool) {
	var id string
	if err := json.Unmarshal(el, &id); err == nil {
		if strings.TrimSpace(id) == "" {
			return ModelInfo{}, false
		}
		return ModelInfo{ID: id}, true
	}
	var obj struct {
		ID              string          `json:"id"`
		DisplayName     string          `json:"display_name"`
		Reasoning       json.RawMessage `json:"reasoning"`
		ReasoningLevels json.RawMessage `json:"reasoning_levels"`
		Supported       json.RawMessage `json:"supported_reasoning_levels"`
		ContextLength   json.RawMessage `json:"context_length"`
		ContextWindow   json.RawMessage `json:"context_window"`
		MaxInputTokens  json.RawMessage `json:"max_input_tokens"`
		MaxOutputTokens json.RawMessage `json:"max_output_tokens"`
		Modalities      *struct {
			Input  []string `json:"input"`
			Output []string `json:"output"`
		} `json:"modalities"`
		ToolCall  *bool    `json:"tool_call"`
		Free      bool     `json:"free"`
		Endpoints []string `json:"native_endpoints"`
	}
	if err := json.Unmarshal(el, &obj); err != nil || strings.TrimSpace(obj.ID) == "" {
		return ModelInfo{}, false
	}
	levels := parseLevelsRaw(obj.ReasoningLevels)
	if len(levels) == 0 {
		levels = parseLevelsRaw(obj.Supported)
	}
	reasoning := false
	if len(obj.Reasoning) > 0 {
		var b bool
		if err := json.Unmarshal(obj.Reasoning, &b); err == nil {
			reasoning = b
		} else if s := strings.TrimSpace(string(obj.Reasoning)); s != "" && s != "null" {
			// 非 bool 形态（如对象/字符串）：存在即视为支持，false/null 除外。
			reasoning = s != "false"
		}
	}
	if len(levels) > 0 {
		reasoning = true
	}
	// 上下文上限：context_length 优先，其次 context_window，再次 max_input_tokens，取首个正数。
	ctxTokens := positiveNumber(obj.ContextLength)
	if ctxTokens <= 0 {
		ctxTokens = positiveNumber(obj.ContextWindow)
	}
	if ctxTokens <= 0 {
		ctxTokens = positiveNumber(obj.MaxInputTokens)
	}
	info := ModelInfo{
		ID: obj.ID, DisplayName: strings.TrimSpace(obj.DisplayName), Reasoning: reasoning, ReasoningLevels: levels,
		ContextTokens: ctxTokens, MaxOutputTokens: positiveNumber(obj.MaxOutputTokens),
		ToolCall: obj.ToolCall, Free: obj.Free, Endpoints: dedupStrings(obj.Endpoints),
	}
	if obj.Modalities != nil {
		info.InputModalities = dedupModalities(obj.Modalities.Input)
		info.OutputModalities = dedupModalities(obj.Modalities.Output)
	}
	return info, true
}

func parseModelsListFull(raw []byte) ([]ModelInfo, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []ModelInfo
	found := false
	for _, key := range []string{"data", "models"} {
		rawList, ok := top[key]
		if !ok {
			continue
		}
		found = true
		var elems []json.RawMessage
		if err := json.Unmarshal(rawList, &elems); err != nil {
			return nil, fmt.Errorf("%s 非数组: %w", key, err)
		}
		for _, el := range elems {
			info, ok := parseModelElem(el)
			if !ok || seen[info.ID] {
				continue
			}
			seen[info.ID] = true
			out = append(out, info)
		}
	}
	if !found {
		return nil, fmt.Errorf("响应缺 data/models 列表")
	}
	if out == nil {
		out = []ModelInfo{}
	}
	return out, nil
}
