package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/logging"
)

// ChatProvider 是 OpenAI Chat Completion 真实现。
// 坑：tool_calls 按 index 拼 arguments。
type ChatProvider struct {
	baseProvider
}

func NewChatProvider(baseURL, model, apiKey string, client *http.Client) *ChatProvider {
	return &ChatProvider{baseProvider: newBaseProvider("chat", baseURL, model, apiKey, client)}
}

func (p *ChatProvider) endpoint() string {
	return p.endpointFor("/chat/completions")
}

type chatToolCall struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function,omitempty"`
}

type chatMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content,omitempty"`
	ToolCalls  []chatToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	// ReasoningContent: reasoning 原文（及摘要兜底）走独立字段，勿混入 Content
	//（DeepSeek 等网关要求多轮原样回传 reasoning_content）。
	ReasoningContent string `json:"reasoning_content,omitempty"`
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Tools    []any         `json:"tools,omitempty"`
	Stream   bool          `json:"stream"`
	// MaxTokens 为空不发（走网关默认）：口径见 ChatReq.MaxTokens / resolveMaxTokens。
	MaxTokens         int    `json:"max_tokens,omitempty"`
	ReasoningEffort   string `json:"reasoning_effort,omitempty"`
	ParallelToolCalls *bool  `json:"parallel_tool_calls,omitempty"`
}

// toProvider 内部统一转 Chat 协议。
func toChatRequest(model string, req ChatReq) chatRequest {
	out := chatRequest{Model: model, Stream: true}
	// 连续 tool 消息的图汇总到其后一条 user 消息（pi openai-completions.ts 口径），
	// tool 消息本体只带文本（纯图时用 "(see attached image)" 占位）。
	var pendingToolImages []any
	flushToolImages := func() {
		if len(pendingToolImages) == 0 {
			return
		}
		content := append([]any{map[string]any{"type": "text", "text": "Attached image(s) from tool result:"}}, pendingToolImages...)
		out.Messages = append(out.Messages, chatMessage{Role: "user", Content: content})
		pendingToolImages = nil
	}
	for _, m := range req.Messages {
		if m.Role != "tool" {
			flushToolImages()
		}
		switch m.Role {
		case "tool":
			for _, b := range m.Blocks {
				if b.Kind != "toolresult" {
					continue
				}
				urls := toolResultImageURLs(req, b.ToolID)
				out.Messages = append(out.Messages, chatMessage{
					Role:       "tool",
					Content:    toolResultText(b.Text, len(urls) > 0),
					ToolCallID: b.ToolID,
				})
				for _, u := range urls {
					pendingToolImages = append(pendingToolImages, map[string]any{
						"type": "image_url", "image_url": map[string]any{"url": u},
					})
				}
			}
		case "assistant":
			var texts []string
			var reasoning []string
			var calls []chatToolCall
			for _, b := range m.Blocks {
				switch b.Kind {
				case "text":
					texts = append(texts, b.Text)
				case "reasoning", "reasoning_summary":
					// 原文进 reasoning_content 独立字段；摘要块（responses 来源）
					// 跨协议兜底同走此字段。reasoning_encrypted 无原文，跳过。
					if b.Text != "" {
						reasoning = append(reasoning, b.Text)
					}
				case "toolcall":
					c := chatToolCall{ID: b.ToolID, Type: "function"}
					c.Function.Name = b.Name
					c.Function.Arguments = b.Args
					calls = append(calls, c)
				}
			}
			msg := chatMessage{Role: "assistant", ReasoningContent: strings.Join(reasoning, "")}
			if len(texts) > 0 {
				msg.Content = strings.Join(texts, "")
			}
			msg.ToolCalls = calls
			out.Messages = append(out.Messages, msg)
		default: // user|system
			role := m.Role
			if role == "" {
				role = "user"
			}
			if role == "system" {
				// system 不带图：whitelist 保持，image 直接跳过，恒走字符串。
				out.Messages = append(out.Messages, chatMessage{Role: role, Content: strings.Join(plainTextParts(m.Blocks, "text", "reasoning", "reasoning_summary", "dispatch", "done"), "")})
				continue
			}
			// user 按块原序发射：文本系非空成块，image 非空成块；无图时保持字符串老形态。
			var texts []string
			var ordered []any
			hasImage := false
			for _, b := range m.Blocks {
				switch b.Kind {
				case "text", "reasoning", "reasoning_summary", "dispatch", "done":
					texts = append(texts, b.Text)
					if b.Text != "" {
						ordered = append(ordered, map[string]any{"type": "text", "text": b.Text})
					}
				case "compact":
					// 压缩块按 user 文本透传：正文由 CompactPromptText 派生（含计数/快照说明）。
					if t := CompactPromptText(b); t != "" {
						texts = append(texts, t)
						ordered = append(ordered, map[string]any{"type": "text", "text": t})
					}
				case "image":
					// image 块 Args 即 buildReq 拼好的 data URL；空图跳过。
					if b.Args == "" {
						continue
					}
					hasImage = true
					ordered = append(ordered, map[string]any{"type": "image_url", "image_url": map[string]any{"url": b.Args}})
				}
			}
			if !hasImage {
				out.Messages = append(out.Messages, chatMessage{Role: role, Content: strings.Join(texts, "")})
				continue
			}
			out.Messages = append(out.Messages, chatMessage{Role: role, Content: ordered})
		}
	}
	flushToolImages()
	for _, t := range req.Tools {
		params := t.Parameters
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out.Tools = append(out.Tools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  params,
			},
		})
	}
	return out
}

type chatDelta struct {
	Content *string `json:"content,omitempty"`
	Role    *string `json:"role,omitempty"`
	// ReasoningContent 是 DeepSeek 等的思考字段；Reasoning 是 OpenRouter 等的同义字段，兜底收。
	ReasoningContent *string `json:"reasoning_content,omitempty"`
	Reasoning        *string `json:"reasoning,omitempty"`
	ToolCalls        []struct {
		Index    int     `json:"index"`
		ID       *string `json:"id,omitempty"`
		Function *struct {
			Name      *string `json:"name,omitempty"`
			Arguments *string `json:"arguments,omitempty"`
		} `json:"function,omitempty"`
	} `json:"tool_calls,omitempty"`
}

type chatChunk struct {
	Choices []struct {
		Delta        chatDelta `json:"delta"`
		FinishReason *string   `json:"finish_reason,omitempty"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details,omitempty"`
	} `json:"usage,omitempty"`
}

type chatCallAcc struct {
	id   string
	name string
	args strings.Builder
}

// Stream 发真 HTTP+SSE，按 index 拼 arguments，拼完整 toolcall 再返回。
// 只记 endpoint/model/计数/耗时/usage，不记 Key 与 payload 全量。
func (p *ChatProvider) Stream(ctx context.Context, req ChatReq, sink func(StreamEvent)) (Message, error) {
	start := time.Now()
	streamCtx, cancel := withStreamTimeout(ctx)
	defer cancel()
	model := effectiveModel(p.Model, req.Model)
	cr := toChatRequest(model, req)
	// 输出上限：与 anthropic 同口径（req.MaxTokens 优先，否则档案 MaxOutputTokens），
	// 两者都没有就不发 max_tokens，走网关默认（算法见 resolveMaxTokens）。
	if mt := resolveMaxTokens(req.MaxTokens, p.profileFor(model)); mt > 0 {
		cr.MaxTokens = mt
	}
	// 思考强度：req 显式优先，否则档案 ThinkingOptions 第一项；空/off/none 一律省略字段
	// （=走网关默认，网关可能仍开着思考，本协议不主动发关闭值）。"on" 照常发送。
	if effort := resolveEffort(req.ThinkingEffort, p.ModelProfiles, model); effort != "" && effort != "off" && effort != "none" {
		cr.ReasoningEffort = effort
	}
	// 并行工具：仅档案显式 ParallelToolCalls=false 时发 false（否则省略，不主动发 true）。
	if prof := p.profileFor(model); prof != nil && prof.ParallelToolCalls != nil && !*prof.ParallelToolCalls {
		f := false
		cr.ParallelToolCalls = &f
	}
	body, err := marshalStreamBody(ctx, "chat", p.endpoint(), model, start, req, cr)
	if err != nil {
		return Message{}, err
	}
	headers := map[string]string{}
	if p.APIKey != "" {
		headers["Authorization"] = "Bearer " + p.APIKey
	}
	setThreadHeader(headers, req)

	var text strings.Builder
	var reasoning strings.Builder
	accs := map[int]*chatCallAcc{}
	order := []int{}
	// finishReason 是各 choice 的 finish_reason（stop/length/tool_calls/content_filter 等），
	// 取最后一个非空值，只记日志不改行为。
	var finishReason string
	// chat 协议没有独立的思考块结束事件：正文/工具增量第一次出现即视为思考结束，
	// 把全量思考单独下发一次，前端立刻切折叠块；流尾兜底覆盖只有思考的响应。
	reasoningDone := false
	finishReasoning := func() {
		if reasoningDone || reasoning.Len() == 0 {
			return
		}
		reasoningDone = true
		if sink != nil {
			sink(StreamEvent{Type: "reasoning_done", Text: reasoning.String()})
		}
	}
	usage, err := p.postAndScanErr(ctx, streamCtx, "chat", p.endpoint(), model, start, headers, body, sink, func(se sseEvent, emit func(StreamEvent)) error {
		data := strings.TrimSpace(se.Data)
		if data == "" || data == "[DONE]" {
			return nil
		}
		var ch chatChunk
		dec := json.NewDecoder(bytes.NewBufferString(data))
		dec.UseNumber()
		if err := dec.Decode(&ch); err != nil {
			snip := logging.Trunc(data, 200)
			slog.WarnContext(ctx, "chat SSE 帧解码失败", "endpoint", p.endpoint(), "model", model, "err", logging.ErrText(err, 200), "data", snip)
			return fmt.Errorf("chat SSE 帧 JSON 解码失败: %w (data=%s)", err, snip)
		}
		if ch.Usage != nil {
			cached := 0
			if ch.Usage.PromptTokensDetails != nil {
				cached = ch.Usage.PromptTokensDetails.CachedTokens
			}
			emit(StreamEvent{Type: "usage", Usage: Usage{InputTokens: ch.Usage.PromptTokens, OutputTokens: ch.Usage.CompletionTokens, CachedTokens: cached}})
			// 不 return：网关常把 usage 塞进带最后一段 delta/finish_reason 的同一 chunk，
			// 早退会丢内容/丢 finish_reason（length 截断就不再续跑）。
		}
		for _, c := range ch.Choices {
			if c.FinishReason != nil && *c.FinishReason != "" {
				finishReason = *c.FinishReason
			}
			// 先收思考增量：同一 chunk 若同时带 reasoning+content/tool，reasoning_done 仍排在后续增量前。
			rc := ""
			if c.Delta.ReasoningContent != nil {
				rc = *c.Delta.ReasoningContent
			} else if c.Delta.Reasoning != nil {
				rc = *c.Delta.Reasoning
			}
			if rc != "" {
				reasoning.WriteString(rc)
				emit(StreamEvent{Type: "reasoning_delta", Text: rc})
			}
			hasContent := c.Delta.Content != nil && *c.Delta.Content != ""
			hasToolDelta := len(c.Delta.ToolCalls) > 0
			if hasContent || hasToolDelta {
				finishReasoning()
			}
			if hasContent {
				text.WriteString(*c.Delta.Content)
				emit(StreamEvent{Type: "text_delta", Text: *c.Delta.Content})
			}
			for _, tc := range c.Delta.ToolCalls {
				a, ok := accs[tc.Index]
				if !ok {
					a = &chatCallAcc{}
					accs[tc.Index] = a
					order = append(order, tc.Index)
				}
				if tc.ID != nil && *tc.ID != "" {
					a.id = *tc.ID
				}
				if tc.Function != nil {
					if tc.Function.Name != nil && *tc.Function.Name != "" {
						a.name = *tc.Function.Name
					}
					if tc.Function.Arguments != nil && *tc.Function.Arguments != "" {
						a.args.WriteString(*tc.Function.Arguments)
						emit(StreamEvent{Type: "tool_args_delta", ToolID: a.id, ToolName: a.name, ToolArgsDelta: *tc.Function.Arguments})
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return Message{}, err
	}
	msg := Message{Role: "assistant"}
	if reasoning.Len() > 0 {
		msg.Blocks = append(msg.Blocks, Block{Kind: "reasoning", Text: reasoning.String()})
	}
	if text.Len() > 0 {
		msg.Blocks = append(msg.Blocks, Block{Kind: "text", Text: text.String()})
	}
	for _, idx := range order {
		a := accs[idx]
		msg.Blocks = append(msg.Blocks, Block{Kind: "toolcall", ToolID: a.id, Name: a.name, Args: a.args.String()})
	}
	// 只有思考、没有正文/工具时也要在流尾把思考块交出去。
	finishReasoning()
	// 长度截断直通 runLoop：finish_reason=length 即输出被砍半，续跑才有完整回复。
	msg.Truncated = finishReason == "length"
	streamDone(sink)
	// 成功日志字段三协议统一：protocol/stopReason/stopDetail/textLen/reasoningLen/toolcalls
	// （chat 的 finish_reason 是唯一停止原因明细，stopDetail 留空）。
	slog.InfoContext(ctx, "chat 成功", "endpoint", p.endpoint(), "protocol", "chat", "model", model, "effort", resolveEffort(req.ThinkingEffort, p.ModelProfiles, model), "elapsed", time.Since(start), "stopReason", finishReason, "stopDetail", "", "textLen", text.Len(), "reasoningLen", reasoning.Len(), "toolcalls", len(order), "inputTokens", usage.InputTokens, "outputTokens", usage.OutputTokens)
	return msg, nil
}
