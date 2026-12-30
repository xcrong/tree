package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/logging"
)

// AnthropicProvider 是 Anthropic Messages 真实现。
// 坑：thinking+signature 原样回传；tool_result 伪装成 user。
type AnthropicProvider struct {
	baseProvider
}

func NewAnthropicProvider(baseURL, model, apiKey string, client *http.Client) *AnthropicProvider {
	return &AnthropicProvider{baseProvider: newBaseProvider("anthropic", baseURL, model, apiKey, client)}
}

func (p *AnthropicProvider) endpoint() string {
	return p.endpointFor("/messages")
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
			sysParts = append(sysParts, plainTextParts(m.Blocks, "text", "reasoning", "reasoning_summary")...)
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
				// vision 模型：tool_result.content 改数组（text + image base64 source，对齐 pi）。
				var images []any
				for _, u := range toolResultImageURLs(req, b.ToolID) {
					if mime, b64, ok := splitDataURL(u); ok {
						images = append(images, map[string]any{
							"type":   "image",
							"source": map[string]any{"type": "base64", "media_type": mime, "data": b64},
						})
					}
				}
				if len(images) > 0 {
					text := b.Text
					if strings.TrimSpace(text) == "" {
						text = "(see attached image)"
					}
					item["content"] = append([]any{map[string]any{"type": "text", "text": text}}, images...)
				}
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
	// doneEmitted：thinking 块结束只发一次 reasoning_done；content_block_stop 正常发，
	// 网关缺 stop 时由收尾兜底补发，二者不得重复。
	doneEmitted bool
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
	// max_tokens 口径与 chat/responses 统一（resolveMaxTokens）：req.MaxTokens > 0 用 req；
	// 否则档案 MaxOutputTokens > 0 用它；都没有回落 32000（本协议字段必填）。
	maxTokens := resolveMaxTokens(req.MaxTokens, p.profileFor(model))
	payload := map[string]any{
		"model": model, "max_tokens": maxTokens,
		"messages": messages, "stream": true,
	}
	// 会话标识进 metadata.user_id（Claude Code 口径）：new-api 的 claude 默认渠道亲和规则
	// 读这个字段；Anthropic 只当调用方侧的会话标识，不改模型行为（派生会话标识，非 th_ ID 原样）。
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		payload["metadata"] = map[string]any{"user_id": sid}
	}
	// 思考强度：req 显式优先，否则档案 ThinkingOptions 第一项；空不加字段（走网关默认），
	// off/none 显式 disabled（三协议里只有本协议真发关闭），"on" 走 enabled+8192。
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
			// 档案 MaxOutputTokens 作封顶，但 enabled 时 Anthropic 强制 max_tokens > budget_tokens；
			// 封顶仍 ≤ budget 则宁可超档案上限，保证请求合法而非被 API 拒。
			prof := p.profileFor(model)
			if prof != nil && prof.MaxOutputTokens > budget && prof.MaxOutputTokens < raised {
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
	body, err := marshalStreamBody(ctx, "anthropic", p.endpoint(), model, start, req, payload)
	if err != nil {
		return Message{}, err
	}
	headers := map[string]string{
		"x-api-key":         p.APIKey,
		"anthropic-version": "2023-06-01",
	}
	setThreadHeader(headers, req)

	accs := map[int]*anthBlockAcc{}
	order := []int{}
	// thinking 块结束时把全量思考单独下发一次：前端据此立刻把走马灯换成折叠块，
	// 不必等 assistant 消息在 runLoop 落盘（落盘即发 thread.assistant_appended，
	// 而有工具时 tool_started 之后还要等工具跑完）。
	emitReasoningDone := func(a *anthBlockAcc) {
		if a == nil || a.doneEmitted || a.kind != "thinking" || a.thinking.Len() == 0 {
			return
		}
		a.doneEmitted = true
		if sink != nil {
			sink(StreamEvent{Type: "reasoning_done", Text: a.thinking.String()})
		}
	}
	// stopReason 是 message_delta 里 delta.stop_reason（end_turn/max_tokens/tool_use/stop_sequence 等），
	// 只记日志不改行为。
	var stopReason string
	// token 口径：官方 Anthropic 把 input/cache 计数放在 message_start.message.usage，
	// message_delta.usage 是累计整轮值但常只带 output_tokens。两者合并才是真值：
	// delta 里出现且非 null 的字段覆盖 start，缺失字段保留 start（缺 start 时退化为原行为）。
	var startUsage map[string]any
	mergedUsage := func(delta map[string]any) Usage {
		num := func(key string) int {
			if delta != nil {
				if v, ok := delta[key]; ok && v != nil {
					return int(toFloat(v))
				}
			}
			if startUsage != nil {
				if v, ok := startUsage[key]; ok && v != nil {
					return int(toFloat(v))
				}
			}
			return 0
		}
		return Usage{
			// Anthropic 与 OpenAI 口径相反：input_tokens 只是未命中尾巴，Hit 在
			// cache_read_input_tokens 另计，creation 同属输入总数，一并归一成 OpenAI 式。
			InputTokens:  num("input_tokens") + num("cache_read_input_tokens") + num("cache_creation_input_tokens"),
			OutputTokens: num("output_tokens"),
			CachedTokens: num("cache_read_input_tokens"),
		}
	}
	usageEmitted := false
	usage, err := p.postAndScanErr(ctx, streamCtx, "anthropic", p.endpoint(), model, start, headers, body, sink, func(se sseEvent, emit func(StreamEvent)) error {
		data := strings.TrimSpace(se.Data)
		if data == "" || data == "[DONE]" {
			return nil
		}
		var raw map[string]any
		dec := json.NewDecoder(bytes.NewBufferString(data))
		dec.UseNumber()
		if err := dec.Decode(&raw); err != nil {
			// 空帧、[DONE] 与 EOF 已在上面过滤，这里只可能是真解码错误。
			if errors.Is(err, io.EOF) {
				return nil
			}
			slog.WarnContext(ctx, "anthropic SSE 帧解码失败", "endpoint", p.endpoint(), "model", model, "err", logging.ErrText(err, 200))
			return fmt.Errorf("单帧 JSON 解码失败: %w", err)
		}
		evType := se.Name
		if t, ok := raw["type"].(string); ok && evType == "" {
			// SSE frame 的 event 名即类型；缺 event 行时用 data 内 type 兜底
			evType = t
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
				return nil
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
					emit(StreamEvent{Type: "tool_args_delta", ToolID: a.id, ToolName: a.name, ToolArgsDelta: s})
				}
			}
		case "content_block_stop":
			emitReasoningDone(accs[int(toFloat(raw["index"]))])
		case "message_start":
			if msg, ok := raw["message"].(map[string]any); ok {
				if u, ok := msg["usage"].(map[string]any); ok {
					startUsage = u
				}
			}
		case "message_delta":
			if delta, ok := raw["delta"].(map[string]any); ok {
				if sr, ok := delta["stop_reason"].(string); ok && sr != "" {
					stopReason = sr
				}
			}
			if u, ok := raw["usage"].(map[string]any); ok {
				usageEmitted = true
				emit(StreamEvent{Type: "usage", Usage: mergedUsage(u)})
			}
		}
		return nil
	})
	if err != nil {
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
	// 网关未发 content_block_stop 时收尾兜底；正常流已在 stop 处即时发过，doneEmitted 防重。
	for _, idx := range order {
		emitReasoningDone(accs[idx])
	}
	// 网关整条流只在 message_start 给过 usage（message_delta 无 usage）时收尾补一发，
	// 否则输入 token 会记为 0，容量树与阈值压缩（只认 usage 真值）跟着失效。
	if !usageEmitted && startUsage != nil {
		usage = mergedUsage(nil)
		if sink != nil {
			sink(StreamEvent{Type: "usage", Usage: usage})
		}
	}
	// 长度截断直通 runLoop：stop_reason=max_tokens 即输出被砍半，续跑才有完整回复。
	msg.Truncated = stopReason == "max_tokens"
	streamDone(sink)
	// 成功日志字段三协议统一：protocol/stopReason/stopDetail/textLen/reasoningLen/toolcalls
	// （anthropic 的 stop_reason 已含全部原因，stopDetail 留空）。
	textLen, reasoningLen, toolcalls := msgBlockStats(msg)
	slog.InfoContext(ctx, "anthropic 成功", "endpoint", p.endpoint(), "protocol", "anthropic", "model", model, "effort", resolveEffort(req.ThinkingEffort, p.ModelProfiles, model), "elapsed", time.Since(start), "stopReason", stopReason, "stopDetail", "", "textLen", textLen, "reasoningLen", reasoningLen, "toolcalls", toolcalls, "inputTokens", usage.InputTokens, "outputTokens", usage.OutputTokens)
	return msg, nil
}
