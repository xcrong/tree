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

// AnthropicProvider 是 Anthropic Messages 真实现。
// 坑：thinking+signature 原样回传；tool_result 伪装成 user。
type AnthropicProvider struct {
	BaseURL       string
	Model         string
	APIKey        string
	HTTP          *http.Client
	ModelProfiles []ModelProfile
}

func NewAnthropicProvider(baseURL, model, apiKey string, client *http.Client) *AnthropicProvider {
	return &AnthropicProvider{BaseURL: strings.TrimRight(baseURL, "/"), Model: model, APIKey: apiKey, HTTP: client}
}

func (p *AnthropicProvider) Kind() string      { return "anthropic" }
func (p *AnthropicProvider) ModelName() string { return p.Model }

// profileFor 取该模型档案（精确匹配），找不到回 nil。
func (p *AnthropicProvider) profileFor(model string) *ModelProfile {
	return profileForModel(p.ModelProfiles, model)
}

func (p *AnthropicProvider) endpoint() string {
	if strings.HasSuffix(p.BaseURL, "/messages") {
		return p.BaseURL
	}
	return p.BaseURL + "/messages"
}

// splitDataURL 把 buildReq 拼好的 data URL（data:<mime>;base64,<b64>）拆回 mime+b64，
// 供 anthropic base64 source 用；格式非法回 ok=false，调用方跳过该块。
func splitDataURL(s string) (mime, b64 string, ok bool) {
	if !strings.HasPrefix(s, "data:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(s, "data:")
	i := strings.Index(rest, ";base64,")
	if i < 0 {
		return "", "", false
	}
	mime, b64 = rest[:i], rest[i+len(";base64,"):]
	if mime == "" || b64 == "" {
		return "", "", false
	}
	return mime, b64, true
}

// toAnthropicMessages 内部统一转 Anthropic 协议。
// toolresult 必须伪装成 user role 的 tool_result 块。
func toAnthropicMessages(req ChatReq) (system string, messages []any) {
	var sysParts []string
	for _, m := range req.Messages {
		if m.Role == "system" {
			for _, b := range m.Blocks {
				if b.Kind == "text" || b.Kind == "reasoning" || b.Kind == "reasoning_summary" {
					sysParts = append(sysParts, b.Text)
				} else if b.Kind == "compact" {
					sysParts = append(sysParts, CompactPromptText(b))
				}
			}
			continue
		}
		switch m.Role {
		case "assistant":
			var content []any
			for _, b := range m.Blocks {
				switch b.Kind {
				case "text":
					content = append(content, map[string]any{"type": "text", "text": b.Text})
				case "reasoning":
					th := map[string]any{"type": "thinking", "thinking": b.Text}
					if b.Signature != "" {
						th["signature"] = b.Signature
					}
					content = append(content, th)
				case "reasoning_encrypted":
					// anthropic redacted 原样回传续链（data 只来自 redacted_thinking）。
					// responses 的 Encrypted 对 anthropic 无意义，不发。
					if b.Redacted != "" {
						content = append(content, map[string]any{"type": "redacted_thinking", "data": b.Redacted})
					}
				case "reasoning_summary":
					// 摘要是 responses 专有展示类，anthropic 无此概念，不回传（防 unsigned thinking 被拒）。
					continue
				case "toolcall":
					input := map[string]any{}
					if b.Args != "" {
						var v any
						if err := json.Unmarshal([]byte(b.Args), &v); err == nil {
							if m, ok := v.(map[string]any); ok {
								input = m
							} else {
								input = map[string]any{"_raw": b.Args}
							}
						} else {
							input = map[string]any{"_raw": b.Args}
						}
					}
					content = append(content, map[string]any{
						"type": "tool_use", "id": b.ToolID, "name": b.Name, "input": input,
					})
				}
			}
			if len(content) > 0 {
				messages = append(messages, map[string]any{"role": "assistant", "content": content})
			}
		case "tool":
			// 伪装成 user
			var content []any
			for _, b := range m.Blocks {
				if b.Kind != "toolresult" {
					continue
				}
				item := map[string]any{"type": "tool_result", "tool_use_id": b.ToolID}
				if b.IsErr {
					item["is_error"] = true
				}
				item["content"] = b.Text
				content = append(content, item)
			}
			if len(content) > 0 {
				messages = append(messages, map[string]any{"role": "user", "content": content})
			}
		default: // user
			var content []any
			for _, b := range m.Blocks {
				if b.Kind == "text" || b.Kind == "reasoning" || b.Kind == "reasoning_summary" || b.Kind == "dispatch" || b.Kind == "done" {
					content = append(content, map[string]any{"type": "text", "text": b.Text})
				} else if b.Kind == "compact" {
					content = append(content, map[string]any{"type": "text", "text": CompactPromptText(b)})
				} else if b.Kind == "image" {
					// image 块 Args=data URL，需拆回 mime+b64 走 base64 source；拆失败跳过。
					if mime, b64, ok := splitDataURL(b.Args); ok {
						content = append(content, map[string]any{
							"type":   "image",
							"source": map[string]any{"type": "base64", "media_type": mime, "data": b64},
						})
					}
				}
			}
			if len(content) > 0 {
				messages = append(messages, map[string]any{"role": "user", "content": content})
			}
		}
	}
	return strings.Join(sysParts, "\n"), messages
}

type anthBlockAcc struct {
	kind      string // text|thinking|redacted_thinking|tool_use
	id        string
	name      string
	text      strings.Builder
	thinking  strings.Builder
	signature strings.Builder
	jsonInput strings.Builder
	data      string // redacted_thinking 的 data（加密不渲染，仅透传）
}

func (p *AnthropicProvider) Stream(ctx context.Context, req ChatReq, sink func(StreamEvent)) (Message, error) {
	start := time.Now()
	streamCtx, cancel := withStreamTimeout(ctx)
	defer cancel()
	model := effectiveModel(p.Model, req.Model)
	system, messages := toAnthropicMessages(req)
	if messages == nil {
		messages = []any{}
	}
	// max_tokens 口径：req.MaxTokens > 0 用 req；否则档案 MaxOutputTokens > 0 用它；否则 4096。
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		if prof := p.profileFor(model); prof != nil && prof.MaxOutputTokens > 0 {
			maxTokens = prof.MaxOutputTokens
		} else {
			maxTokens = 4096
		}
	}
	payload := map[string]any{
		"model": model, "max_tokens": maxTokens,
		"messages": messages, "stream": true,
	}
	// 思考强度：req 显式优先，否则档案 ThinkingOptions 第一项；空不加字段，
	// off/none 走 disabled，"on" 走 enabled+8192。
	switch effort := resolveEffort(req.ThinkingEffort, p.ModelProfiles, model); effort {
	case "":
		// 不指定：不加 thinking 字段（保持现状）。
	case "off", "none":
		payload["thinking"] = map[string]any{"type": "disabled"}
	default:
		budget := anthropicBudgetTokens(effort)
		payload["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
		if maxTokens < budget+1024 {
			raised := budget + 1024
			// 抬升封顶：档案 MaxOutputTokens > 0 时不超过它。
			if prof := p.profileFor(model); prof != nil && prof.MaxOutputTokens > 0 && raised > prof.MaxOutputTokens {
				raised = prof.MaxOutputTokens
			}
			payload["max_tokens"] = raised
		}
	}
	if system != "" {
		payload["system"] = system
	}
	var tools []any
	for _, t := range req.Tools {
		params := t.Parameters
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		tools = append(tools, map[string]any{
			"name": t.Name, "description": t.Description, "input_schema": params,
		})
	}
	if len(tools) > 0 {
		payload["tools"] = tools
	}
	body, err := json.Marshal(payload)
	if err != nil {
		slog.ErrorContext(ctx, "anthropic 编码请求失败", "endpoint", p.endpoint(), "model", model, "elapsed", time.Since(start), "err", logging.ErrText(err, 200))
		return Message{}, err
	}
	slog.DebugContext(ctx, "anthropic 请求", "endpoint", p.endpoint(), "model", model, "msgs", len(req.Messages), "tools", len(req.Tools), "payloadBytes", len(body))
	headers := map[string]string{
		"x-api-key":         p.APIKey,
		"anthropic-version": "2023-06-01",
	}
	setSessionHeader(headers, req)
	resp, err := postSSE(streamCtx, httpClientOrDefault(p.HTTP), p.endpoint(), headers, body)
	if err != nil {
		slog.ErrorContext(ctx, "anthropic 首字节失败", "endpoint", p.endpoint(), "model", model, "elapsed", time.Since(start), "err", logging.ErrText(err, 500))
		return Message{}, err
	}
	defer resp.Body.Close()

	accs := map[int]*anthBlockAcc{}
	order := []int{}
	// stopReason 是 message_delta 里 delta.stop_reason（end_turn/max_tokens/tool_use/stop_sequence 等），
	// 只记日志不改行为。
	var stopReason string
	usage, scanErr := scanCollectUsage(streamCtx, resp.Body, sink, func(se sseEvent, emit func(StreamEvent)) {
		data := strings.TrimSpace(se.Data)
		if data == "" {
			return
		}
		var raw map[string]any
		dec := json.NewDecoder(bytes.NewBufferString(data))
		dec.UseNumber()
		if err := dec.Decode(&raw); err != nil {
			return
		}
		evType := se.Name
		if t, ok := raw["type"].(string); ok && (evType == "" || evType == "message" || evType == "content_block") {
			// SSE frame 的 event 名即类型；data 内 type 兜底
			if evType == "" {
				evType = t
			}
		}
		switch evType {
		case "content_block_start":
			idx := int(toFloat(raw["index"]))
			a := &anthBlockAcc{}
			accs[idx] = a
			order = append(order, idx)
			if cb, ok := raw["content_block"].(map[string]any); ok {
				kind, _ := cb["type"].(string)
				a.kind = kind
				if id, ok := cb["id"].(string); ok {
					a.id = id
				}
				if name, ok := cb["name"].(string); ok {
					a.name = name
				}
				if d, ok := cb["data"].(string); ok {
					a.data = d
				}
			}
		case "content_block_delta":
			idx := int(toFloat(raw["index"]))
			a := accs[idx]
			if a == nil {
				a = &anthBlockAcc{}
				accs[idx] = a
				order = append(order, idx)
			}
			delta, _ := raw["delta"].(map[string]any)
			if delta == nil {
				return
			}
			dType, _ := delta["type"].(string)
			switch dType {
			case "text_delta":
				if s, ok := delta["text"].(string); ok {
					a.text.WriteString(s)
					emit(StreamEvent{Type: "text_delta", Text: s})
				}
			case "thinking_delta":
				if s, ok := delta["thinking"].(string); ok {
					a.thinking.WriteString(s)
					a.kind = "thinking"
					emit(StreamEvent{Type: "reasoning_delta", Text: s})
				}
			case "signature_delta":
				if s, ok := delta["signature"].(string); ok {
					a.signature.WriteString(s)
				}
			case "input_json_delta":
				if s, ok := delta["partial_json"].(string); ok {
					a.jsonInput.WriteString(s)
					emit(StreamEvent{Type: "tool_args_delta", ToolIndex: idx, ToolID: a.id, ToolName: a.name, ToolArgsDelta: s})
				}
			}
		case "message_delta":
			if delta, ok := raw["delta"].(map[string]any); ok {
				if sr, ok := delta["stop_reason"].(string); ok && sr != "" {
					stopReason = sr
				}
			}
			if u, ok := raw["usage"].(map[string]any); ok {
				// Anthropic 与 OpenAI 口径相反：input_tokens 只是未命中尾巴，
				// Hit 在 cache_read_input_tokens 外另计，总数需自加归一成 OpenAI 式。
				// creation 同属输入总数，一并计入（费率另算，展示 fresh 里含写入）。
				totalIn := int(toFloat(u["input_tokens"])) + int(toFloat(u["cache_read_input_tokens"])) + int(toFloat(u["cache_creation_input_tokens"]))
				emit(StreamEvent{Type: "usage", Usage: Usage{
					InputTokens:  totalIn,
					OutputTokens: int(toFloat(u["output_tokens"])),
					CachedTokens: cachedFromDetails(u),
				}})
			}
		}
	})
	if err := streamErr(ctx, "anthropic", p.endpoint(), model, start, scanErr); err != nil {
		return Message{}, err
	}
	msg := Message{Role: "assistant"}
	for _, idx := range order {
		a := accs[idx]
		switch a.kind {
		case "tool_use":
			msg.Blocks = append(msg.Blocks, Block{Kind: "toolcall", ToolID: a.id, Name: a.name, Args: a.jsonInput.String()})
		case "thinking":
			msg.Blocks = append(msg.Blocks, Block{Kind: "reasoning", Text: a.thinking.String(), Signature: a.signature.String()})
		case "redacted_thinking":
			if a.data != "" {
				msg.Blocks = append(msg.Blocks, Block{Kind: "reasoning_encrypted", Redacted: a.data})
			}
		default:
			if a.text.Len() > 0 {
				msg.Blocks = append(msg.Blocks, Block{Kind: "text", Text: a.text.String()})
			} else if a.jsonInput.Len() > 0 && a.name != "" {
				msg.Blocks = append(msg.Blocks, Block{Kind: "toolcall", ToolID: a.id, Name: a.name, Args: a.jsonInput.String()})
			}
		}
	}
	streamDone(sink)
	slog.InfoContext(ctx, "anthropic 成功", "endpoint", p.endpoint(), "model", model, "elapsed", time.Since(start), "blocks", len(msg.Blocks), "stopReason", stopReason, "inputTokens", usage.InputTokens, "outputTokens", usage.OutputTokens)
	return msg, nil
}
