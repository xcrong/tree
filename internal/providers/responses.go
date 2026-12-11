package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/logging"
)

// ResponsesProvider 是 OpenAI Responses 真实现。
// 坑：区分 id（item） vs call_id（调用），tool 输出必须用 call_id。
type ResponsesProvider struct {
	BaseURL       string
	Model         string
	APIKey        string
	HTTP          *http.Client
	ModelProfiles []ModelProfile
}

func NewResponsesProvider(baseURL, model, apiKey string, client *http.Client) *ResponsesProvider {
	return &ResponsesProvider{BaseURL: strings.TrimRight(baseURL, "/"), Model: model, APIKey: apiKey, HTTP: client}
}

func (p *ResponsesProvider) Kind() string      { return "responses" }
func (p *ResponsesProvider) ModelName() string { return p.Model }

// profileFor 取该模型档案（精确匹配），找不到回 nil。
func (p *ResponsesProvider) profileFor(model string) *ModelProfile {
	return profileForModel(p.ModelProfiles, model)
}

func (p *ResponsesProvider) endpoint() string {
	if strings.HasSuffix(p.BaseURL, "/responses") {
		return p.BaseURL
	}
	return p.BaseURL + "/responses"
}

func toResponsesInput(req ChatReq) []any {
	var input []any
	for _, m := range req.Messages {
		switch m.Role {
		case "assistant":
			var texts []string
			for _, b := range m.Blocks {
				switch b.Kind {
				case "text":
					texts = append(texts, b.Text)
				case "reasoning_summary":
					// 摘要回传为 reasoning item 的 summary（不拍平进 output_text）。
					if strings.TrimSpace(b.Text) != "" {
						input = append(input, map[string]any{
							"type":    "reasoning",
							"summary": []any{map[string]any{"type": "summary_text", "text": b.Text}},
						})
					}
				case "reasoning_encrypted":
					// responses 加密原文原样续链（不进任何 text）。
					if b.Encrypted != "" {
						input = append(input, map[string]any{
							"type":              "reasoning",
							"encrypted_content": b.Encrypted,
							"summary":           []any{},
						})
					}
				case "reasoning":
					// 原文 thinking 无 responses 对应回传形态（续链靠 encrypted），不拍平进 output_text。
					continue
				case "toolcall":
					item := map[string]any{
						"type":      "function_call",
						"call_id":   b.ToolID,
						"name":      b.Name,
						"arguments": b.Args,
					}
					input = append(input, item)
				}
			}
			if len(texts) > 0 {
				input = append(input, map[string]any{
					"type": "message", "role": "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": strings.Join(texts, "")}},
				})
			}
		case "tool":
			for _, b := range m.Blocks {
				if b.Kind != "toolresult" {
					continue
				}
				input = append(input, map[string]any{
					"type":    "function_call_output",
					"call_id": b.ToolID,
					"output":  b.Text,
				})
			}
		default:
			role := m.Role
			if role == "" {
				role = "user"
			}
			if role == "system" {
				// system 不带图：只收文本系，恒走单 input_text 数组。
				var texts []string
				for _, b := range m.Blocks {
					if b.Kind == "text" || b.Kind == "reasoning" || b.Kind == "reasoning_summary" || b.Kind == "dispatch" || b.Kind == "done" {
						texts = append(texts, b.Text)
					} else if b.Kind == "compact" {
						texts = append(texts, CompactPromptText(b))
					}
				}
				input = append(input, map[string]any{
					"type": "message", "role": role,
					"content": []any{map[string]any{"type": "input_text", "text": strings.Join(texts, "")}},
				})
				continue
			}
			// user 按块原序发射；无图时保持单 input_text 数组现状。
			var texts []string
			var content []any
			hasImage := false
			for _, b := range m.Blocks {
				switch b.Kind {
				case "text", "reasoning", "reasoning_summary", "dispatch", "done":
					texts = append(texts, b.Text)
					if b.Text != "" {
						content = append(content, map[string]any{"type": "input_text", "text": b.Text})
					}
				case "compact":
					// 压缩块按 user 文本透传：正文由 CompactPromptText 派生。
					if t := CompactPromptText(b); t != "" {
						texts = append(texts, t)
						content = append(content, map[string]any{"type": "input_text", "text": t})
					}
				case "image":
					// image 块 Args 即 buildReq 拼好的 data URL；空图跳过。
					if b.Args == "" {
						continue
					}
					hasImage = true
					content = append(content, map[string]any{"type": "input_image", "image_url": b.Args})
				}
			}
			if !hasImage {
				content = []any{map[string]any{"type": "input_text", "text": strings.Join(texts, "")}}
			}
			input = append(input, map[string]any{
				"type": "message", "role": role,
				"content": content,
			})
		}
	}
	return input
}

type responsesFuncAcc struct {
	itemID string
	callID string
	name   string
	args   strings.Builder
}

// responsesReasonAcc 按 reasoning item 累积摘要与加密内容（item_id 为键）。
type responsesReasonAcc struct {
	itemID    string
	raw       strings.Builder // 网关若发 reasoning 原文 delta（非官方）
	summary   strings.Builder // reasoning_summary_text.delta 拼接
	encrypted string          // encrypted_content（output_item.added/done，加密不进 Text）
	streamed  bool            // 已逐片 emit 增量，收尾不再重发全量（防 double）
}

// summaryTextFromItem 取 reasoning item 的 summary[] 文本拼接（done 兜底用）。
func summaryTextFromItem(item map[string]any) string {
	arr, _ := item["summary"].([]any)
	var sb strings.Builder
	for _, e := range arr {
		if m, ok := e.(map[string]any); ok {
			if t, ok := m["text"].(string); ok {
				sb.WriteString(t)
			}
		}
	}
	return sb.String()
}

// Stream 发真 HTTP+SSE，拼接 function_call_arguments。
// 只记 endpoint/model/计数/耗时/usage，不记 Key 与 payload 全量。
func (p *ResponsesProvider) Stream(ctx context.Context, req ChatReq, sink func(StreamEvent)) (Message, error) {
	start := time.Now()
	streamCtx, cancel := withStreamTimeout(ctx)
	defer cancel()
	model := effectiveModel(p.Model, req.Model)
	payload := map[string]any{
		"model":  model,
		"input":  toResponsesInput(req),
		"stream": true,
	}
	// 思考强度：req 显式优先，否则档案 ThinkingOptions 第一项；空/off/none 省略。
	// "on" 照常发送（reasoning.effort="on"）。
	if effort := resolveEffort(req.ThinkingEffort, p.ModelProfiles, model); effort != "" && effort != "off" && effort != "none" {
		payload["reasoning"] = map[string]any{"effort": effort}
	}
	// 并行工具：仅档案显式 ParallelToolCalls=false 时发 false（否则省略，不主动发 true）。
	if prof := p.profileFor(model); prof != nil && prof.ParallelToolCalls != nil && !*prof.ParallelToolCalls {
		payload["parallel_tool_calls"] = false
	}
	var tools []any
	for _, t := range req.Tools {
		params := t.Parameters
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		tools = append(tools, map[string]any{
			"type": "function", "name": t.Name,
			"description": t.Description, "parameters": params,
		})
	}
	if len(tools) > 0 {
		payload["tools"] = tools
	}
	body, err := json.Marshal(payload)
	if err != nil {
		slog.ErrorContext(ctx, "responses 编码请求失败", "endpoint", p.endpoint(), "model", model, "elapsed", time.Since(start), "err", logging.ErrText(err, 200))
		return Message{}, err
	}
	slog.DebugContext(ctx, "responses 请求", "endpoint", p.endpoint(), "model", model, "msgs", len(req.Messages), "tools", len(req.Tools), "payloadBytes", len(body))
	headers := map[string]string{}
	if p.APIKey != "" {
		headers["Authorization"] = "Bearer " + p.APIKey
	}
	setSessionHeader(headers, req)
	resp, err := postSSE(streamCtx, httpClientOrDefault(p.HTTP), p.endpoint(), headers, body)
	if err != nil {
		slog.ErrorContext(ctx, "responses 首字节失败", "endpoint", p.endpoint(), "model", model, "elapsed", time.Since(start), "err", logging.ErrText(err, 500))
		return Message{}, err
	}
	defer resp.Body.Close()

	var text strings.Builder
	accByItem := map[string]*responsesFuncAcc{}
	order := []*responsesFuncAcc{}
	reasonByItem := map[string]*responsesReasonAcc{}
	reasonOrder := []*responsesReasonAcc{}
	// stopReason 是 response.completed/incomplete/failed 里 response.status，
	// incompleteReason 是 status=incomplete 时 incomplete_details.reason
	// （max_output_tokens/content_filter 等），只记日志不改行为。
	var stopReason, incompleteReason string
	reasonAcc := func(itemID string) *responsesReasonAcc {
		a := reasonByItem[itemID]
		if a == nil {
			a = &responsesReasonAcc{itemID: itemID}
			reasonByItem[itemID] = a
			reasonOrder = append(reasonOrder, a)
		}
		return a
	}
	// applyReasonItem 把 reasoning item 的 encrypted/summary 灌入 acc：
	// encrypted 直接覆盖（done 为准）；summary 仅 builder 空时兜底（防 delta 双拼）。
	applyReasonItem := func(item map[string]any) {
		id, _ := item["id"].(string)
		a := reasonAcc(id)
		if enc, ok := item["encrypted_content"].(string); ok && enc != "" {
			a.encrypted = enc
		}
		if a.summary.Len() == 0 {
			if s := summaryTextFromItem(item); s != "" {
				a.summary.WriteString(s)
			}
		}
	}
	usage, scanErr := scanCollectUsage(streamCtx, resp.Body, sink, func(se sseEvent, emit func(StreamEvent)) {
		evType := se.Name
		data := strings.TrimSpace(se.Data)
		if data == "" || data == "[DONE]" {
			return
		}
		var raw map[string]any
		dec := json.NewDecoder(bytes.NewBufferString(data))
		dec.UseNumber()
		if err := dec.Decode(&raw); err != nil {
			return
		}
		if t, ok := raw["type"].(string); ok && evType == "" {
			evType = t
		}
		switch evType {
		case "response.output_text.delta":
			if d, ok := raw["delta"].(string); ok {
				text.WriteString(d)
				emit(StreamEvent{Type: "text_delta", Text: d})
			}
		case "response.function_call_arguments.delta":
			itemID, _ := raw["item_id"].(string)
			delta, _ := raw["delta"].(string)
			acc := accByItem[itemID]
			if acc == nil {
				acc = &responsesFuncAcc{itemID: itemID}
				accByItem[itemID] = acc
				order = append(order, acc)
			}
			acc.args.WriteString(delta)
			toolID := acc.callID
			if toolID == "" {
				toolID = acc.itemID // call_id 未到先用 item_id 占位，added 到后再对齐
			}
			emit(StreamEvent{Type: "tool_args_delta", ToolID: toolID, ToolName: acc.name, ToolArgsDelta: delta})
		case "response.reasoning_summary_text.delta":
			itemID, _ := raw["item_id"].(string)
			delta, _ := raw["delta"].(string)
			if delta == "" {
				break
			}
			a := reasonAcc(itemID)
			a.summary.WriteString(delta)
			a.streamed = true
			emit(StreamEvent{Type: "reasoning_summary_delta", Text: delta})
		case "response.output_item.added":
			if item, ok := raw["item"].(map[string]any); ok {
				if kind, _ := item["type"].(string); kind == "function_call" {
					itemID, _ := item["id"].(string)
					callID, _ := item["call_id"].(string)
					name, _ := item["name"].(string)
					acc := accByItem[itemID]
					if acc == nil {
						acc = &responsesFuncAcc{itemID: itemID}
						accByItem[itemID] = acc
						order = append(order, acc)
					}
					acc.callID = callID
					acc.name = name
				} else if kind == "reasoning" {
					applyReasonItem(item)
				}
			}
		case "response.output_item.done":
			if item, ok := raw["item"].(map[string]any); ok {
				if kind, _ := item["type"].(string); kind == "reasoning" {
					applyReasonItem(item)
				}
			}
		case "response.completed", "response.incomplete", "response.failed":
			if respObj, ok := raw["response"].(map[string]any); ok {
				if st, ok := respObj["status"].(string); ok && st != "" {
					stopReason = st
				}
				if det, ok := respObj["incomplete_details"].(map[string]any); ok {
					if reason, ok := det["reason"].(string); ok {
						incompleteReason = reason
					}
				}
				if usage, ok := respObj["usage"].(map[string]any); ok {
					emit(StreamEvent{Type: "usage", Usage: Usage{
						InputTokens:  int(toFloat(usage["input_tokens"])),
						OutputTokens: int(toFloat(usage["output_tokens"])),
						CachedTokens: cachedFromDetails(usage),
					}})
				}
			}
		}
	})
	if err := streamErr(ctx, "responses", p.endpoint(), model, start, scanErr); err != nil {
		return Message{}, err
	}
	msg := Message{Role: "assistant"}
	// 收尾发射累积 reasoning（reasonOrder 顺序）：摘要成块并发 delta；加密仅成块透传
	// （Text 恒空、无 delta 字段承载且禁止下发）；原文 raw 不成块、不拍平进 output_text。
	// 增量已逐片 emit 的不再重发全量（防 double），没流过增量才补发一次全量。
	for _, a := range reasonOrder {
		if s := a.summary.String(); s != "" {
			msg.Blocks = append(msg.Blocks, Block{Kind: "reasoning_summary", Text: s})
			if sink != nil && !a.streamed {
				sink(StreamEvent{Type: "reasoning_summary_delta", Text: s})
			}
		}
		if a.encrypted != "" {
			msg.Blocks = append(msg.Blocks, Block{Kind: "reasoning_encrypted", Encrypted: a.encrypted})
		}
	}
	if text.Len() > 0 {
		msg.Blocks = append(msg.Blocks, Block{Kind: "text", Text: text.String()})
	}
	for _, a := range order {
		if strings.TrimSpace(a.callID) == "" {
			slog.WarnContext(ctx, "responses 缺 call_id 跳过", "endpoint", p.endpoint(), "itemID", a.itemID, "name", a.name)
			continue
		}
		msg.Blocks = append(msg.Blocks, Block{Kind: "toolcall", ToolID: a.callID, Name: a.name, Args: a.args.String()})
	}
	streamDone(sink)
	if len(msg.Blocks) == 0 {
		slog.WarnContext(ctx, "responses 空消息", "endpoint", p.endpoint(), "model", model, "elapsed", time.Since(start), "stop", stopReason, "incompleteReason", incompleteReason, "hint", "网关可能只回 reasoning，未含 output_text/toolcall")
	} else {
		slog.InfoContext(ctx, "responses 成功", "endpoint", p.endpoint(), "model", model, "elapsed", time.Since(start), "textLen", text.Len(), "toolcalls", len(order), "stop", stopReason, "incompleteReason", incompleteReason, "inputTokens", usage.InputTokens, "outputTokens", usage.OutputTokens)
	}
	return msg, nil
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case json.Number:
		f, _ := n.Float64()
		return f
	case float64:
		return n
	case int:
		return float64(n)
	}
	return 0
}

// cachedFromDetails 从 responses/anthropic 系 usage map 里抠缓存命中数：
// responses 的 input_tokens_details.cached_tokens；anthropic 的
// cache_read_input_tokens（creation 不算 Hit，只记 read）。
// 兼容直平 cached_tokens / CachedTokens，下游缺失一律回 0。
func cachedFromDetails(u map[string]any) int {
	if d, ok := u["input_tokens_details"].(map[string]any); ok {
		if c, ok := d["cached_tokens"]; ok {
			if n := int(toFloat(c)); n > 0 {
				return n
			}
		}
	}
	if c, ok := u["cache_read_input_tokens"]; ok {
		return int(toFloat(c))
	}
	if c, ok := u["cached_tokens"]; ok {
		return int(toFloat(c))
	}
	if c, ok := u["CachedTokens"]; ok {
		return int(toFloat(c))
	}
	return 0
}
