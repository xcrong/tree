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

// ChatProvider 是 OpenAI Chat Completion 真实现。
// 坑：tool_calls 按 index 拼 arguments。
type ChatProvider struct {
	BaseURL       string
	Model         string
	APIKey        string
	HTTP          *http.Client
	ModelProfiles []ModelProfile
}

func NewChatProvider(baseURL, model, apiKey string, client *http.Client) *ChatProvider {
	return &ChatProvider{BaseURL: strings.TrimRight(baseURL, "/"), Model: model, APIKey: apiKey, HTTP: client}
}

func (p *ChatProvider) Kind() string      { return "chat" }
func (p *ChatProvider) ModelName() string { return p.Model }

// profileFor 取该模型档案（精确匹配），找不到回 nil。
func (p *ChatProvider) profileFor(model string) *ModelProfile {
	return profileForModel(p.ModelProfiles, model)
}

func (p *ChatProvider) endpoint() string {
	if strings.HasSuffix(p.BaseURL, "/chat/completions") {
		return p.BaseURL
	}
	return p.BaseURL + "/chat/completions"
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
	Model             string        `json:"model"`
	Messages          []chatMessage `json:"messages"`
	Tools             []any         `json:"tools,omitempty"`
	Stream            bool          `json:"stream"`
	ReasoningEffort   string        `json:"reasoning_effort,omitempty"`
	ParallelToolCalls *bool         `json:"parallel_tool_calls,omitempty"`
}

// toProvider 内部统一转 Chat 协议。
func toChatRequest(model string, req ChatReq) chatRequest {
	out := chatRequest{Model: model, Stream: true}
	for _, m := range req.Messages {
		switch m.Role {
		case "tool":
			for _, b := range m.Blocks {
				if b.Kind != "toolresult" {
					continue
				}
				out.Messages = append(out.Messages, chatMessage{
					Role:       "tool",
					Content:    b.Text,
					ToolCallID: b.ToolID,
				})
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
				var texts []string
				for _, b := range m.Blocks {
					if b.Kind == "text" || b.Kind == "reasoning" || b.Kind == "reasoning_summary" || b.Kind == "dispatch" || b.Kind == "done" {
						texts = append(texts, b.Text)
					} else if b.Kind == "compact" {
						texts = append(texts, CompactPromptText(b))
					}
				}
				out.Messages = append(out.Messages, chatMessage{Role: role, Content: strings.Join(texts, "")})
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
	// 思考强度：req 显式优先，否则档案 ThinkingOptions 第一项；空/off/none 省略。
	// "on" 照常发送（reasoning_effort="on"）。
	if effort := resolveEffort(req.ThinkingEffort, p.ModelProfiles, model); effort != "" && effort != "off" && effort != "none" {
		cr.ReasoningEffort = effort
	}
	// 并行工具：仅档案显式 ParallelToolCalls=false 时发 false（否则省略，不主动发 true）。
	if prof := p.profileFor(model); prof != nil && prof.ParallelToolCalls != nil && !*prof.ParallelToolCalls {
		f := false
		cr.ParallelToolCalls = &f
	}
	body, err := json.Marshal(cr)
	if err != nil {
		slog.ErrorContext(ctx, "chat 编码请求失败", "endpoint", p.endpoint(), "model", model, "elapsed", time.Since(start), "err", logging.ErrText(err, 200))
		return Message{}, err
	}
	slog.DebugContext(ctx, "chat 请求", "endpoint", p.endpoint(), "model", model, "msgs", len(req.Messages), "tools", len(req.Tools), "payloadBytes", len(body))
	headers := map[string]string{}
	if p.APIKey != "" {
		headers["Authorization"] = "Bearer " + p.APIKey
	}
	setSessionHeader(headers, req)
	resp, err := postSSE(streamCtx, httpClientOrDefault(p.HTTP), p.endpoint(), headers, body)
	if err != nil {
		slog.ErrorContext(ctx, "chat 首字节失败", "endpoint", p.endpoint(), "model", model, "elapsed", time.Since(start), "err", logging.ErrText(err, 500))
		return Message{}, err
	}
	defer resp.Body.Close()

	var text strings.Builder
	var reasoning strings.Builder
	accs := map[int]*chatCallAcc{}
	order := []int{}
	// finishReason 是各 choice 的 finish_reason（stop/length/tool_calls/content_filter 等），
	// 取最后一个非空值，只记日志不改行为。
	var finishReason string
	usage, scanErr := scanCollectUsage(streamCtx, resp.Body, sink, func(se sseEvent, emit func(StreamEvent)) {
		data := strings.TrimSpace(se.Data)
		if data == "" || data == "[DONE]" {
			return
		}
		var ch chatChunk
		dec := json.NewDecoder(bytes.NewBufferString(data))
		dec.UseNumber()
		if err := dec.Decode(&ch); err != nil {
			return
		}
		if ch.Usage != nil {
			cached := 0
			if ch.Usage.PromptTokensDetails != nil {
				cached = ch.Usage.PromptTokensDetails.CachedTokens
			}
			emit(StreamEvent{Type: "usage", Usage: Usage{InputTokens: ch.Usage.PromptTokens, OutputTokens: ch.Usage.CompletionTokens, CachedTokens: cached}})
			return
		}
		for _, c := range ch.Choices {
			if c.FinishReason != nil && *c.FinishReason != "" {
				finishReason = *c.FinishReason
			}
			if c.Delta.Content != nil && *c.Delta.Content != "" {
				text.WriteString(*c.Delta.Content)
				emit(StreamEvent{Type: "text_delta", Text: *c.Delta.Content})
			}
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
						emit(StreamEvent{Type: "tool_args_delta", ToolIndex: tc.Index, ToolID: a.id, ToolName: a.name, ToolArgsDelta: *tc.Function.Arguments})
					}
				}
			}
		}
	})
	if err := streamErr(ctx, "chat", p.endpoint(), model, start, scanErr); err != nil {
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
	streamDone(sink)
	slog.InfoContext(ctx, "chat 成功", "endpoint", p.endpoint(), "model", model, "elapsed", time.Since(start), "textLen", text.Len(), "reasoningLen", reasoning.Len(), "toolcalls", len(order), "finishReason", finishReason, "inputTokens", usage.InputTokens, "outputTokens", usage.OutputTokens)
	return msg, nil
}
