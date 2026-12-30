package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/xcrong/tree/internal/logging"
)

// ResponsesProvider 是 OpenAI Responses 真实现。
// 坑：区分 id（item） vs call_id（调用），tool 输出必须用 call_id。
type ResponsesProvider struct {
	baseProvider
	// toolsNoReasoning 记住「该模型带 tools 时与思考冲突」的结论（模型→struct{}）：
	// 撞过一次失败后带工具的请求直接发 reasoning.effort=none，不再每轮先撞一次。
	toolsNoReasoning sync.Map
}

func NewResponsesProvider(baseURL, model, apiKey string, client *http.Client) *ResponsesProvider {
	return &ResponsesProvider{baseProvider: newBaseProvider("responses", baseURL, model, apiKey, client)}
}

func (p *ResponsesProvider) endpoint() string {
	return p.endpointFor("/responses")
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
				urls := toolResultImageURLs(req, b.ToolID)
				var output any = toolResultText(b.Text, false)
				// vision 模型：function_call_output.output 改数组（input_text + input_image，对齐 pi）。
				if len(urls) > 0 {
					text := b.Text
					if strings.TrimSpace(text) == "" {
						text = "(see attached image)"
					}
					parts := []any{map[string]any{"type": "input_text", "text": text}}
					for _, u := range urls {
						parts = append(parts, map[string]any{"type": "input_image", "detail": "auto", "image_url": u})
					}
					output = parts
				}
				input = append(input, map[string]any{
					"type":    "function_call_output",
					"call_id": b.ToolID,
					"output":  output,
				})
			}
		default:
			role := m.Role
			if role == "" {
				role = "user"
			}
			if role == "system" {
				// system 不带图：只收文本系，恒走单 input_text 数组。
				input = append(input, map[string]any{
					"type": "message", "role": role,
					"content": []any{map[string]any{"type": "input_text", "text": strings.Join(plainTextParts(m.Blocks, "text", "reasoning", "reasoning_summary", "dispatch", "done"), "")}},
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
	// doneEmitted：summary 结束只发一次 reasoning_summary_done；output_item.done 正常发，
	// 网关缺 done 时由正文/工具首增量或收尾兜底，三者不得重复。
	doneEmitted bool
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

// responsesAttempt 是单次 responses 请求的结果（冲突降级重试判成败/已下发/停止原因用）。
type responsesAttempt struct {
	msg        Message
	usage      Usage
	stopReason string
	detail     string
	emitted    bool
	err        error
}

// responsesPayload 组装 responses 请求体：重试只换思考档位，其余同源构造。
func (p *ResponsesProvider) responsesPayload(model string, req ChatReq, effort string) map[string]any {
	payload := map[string]any{
		"model":  model,
		"input":  toResponsesInput(req),
		"stream": true,
	}
	// 会话键：OpenAI 按它把同一会话的请求路由到同一 prompt 缓存分片（Codex 口径），
	// new-api 的默认渠道亲和规则也读它；同 Thread 各轮同值（派生会话标识，非 th_ ID 原样）。
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		payload["prompt_cache_key"] = sid
	}
	// 输出上限：三协议同口径（req.MaxTokens 优先，其次档案，默认 32000；算法见 resolveMaxTokens）。
	payload["max_output_tokens"] = resolveMaxTokens(req.MaxTokens, p.profileFor(model))
	// 思考强度：空=省略（走网关默认）；关闭档已由 explicitReasoningEffort 映成 none 或空。
	if effort != "" {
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
	return payload
}

// Stream 发真 HTTP+SSE，拼接 function_call_arguments。
// 只记 endpoint/model/计数/耗时/usage，不记 Key 与 payload 全量。
func (p *ResponsesProvider) Stream(ctx context.Context, req ChatReq, sink func(StreamEvent)) (Message, error) {
	start := time.Now()
	streamCtx, cancel := withStreamTimeout(ctx)
	defer cancel()
	model := effectiveModel(p.Model, req.Model)
	// 思考强度：req 显式优先，否则档案 ThinkingOptions 第一项；关闭档落地见 explicitReasoningEffort。
	effort := resolveEffort(req.ThinkingEffort, p.ModelProfiles, model)
	sent := explicitReasoningEffort(effort, p.profileFor(model))
	hasTools := len(req.Tools) > 0
	// 已记住该模型 tools 与思考冲突：带工具直接关思考，不再每轮先撞一次失败。
	if hasTools && sent != "none" {
		if _, known := p.toolsNoReasoning.Load(model); known {
			sent = "none"
		}
	}
	headers := map[string]string{}
	if p.APIKey != "" {
		headers["Authorization"] = "Bearer " + p.APIKey
	}
	setThreadHeader(headers, req)
	res := p.streamAttempt(ctx, streamCtx, start, model, req, sent, headers, sink)
	if res.err != nil && hasTools && !res.emitted && sent != "none" && isToolsReasoningConflictErr(res.err) {
		// OpenAI 系模型带工具时要求关思考，网关把 responses 回落到 chat upstream 时也报同一段
		// 错误：按提示降级 reasoning.effort=none 重试一次并记住结论；要保留思考需换用真正
		// 支持 responses 的上游模型。
		slog.WarnContext(ctx, "responses 工具与思考冲突，改用 reasoning.effort=none 重试", "endpoint", p.endpoint(), "model", model, "effort", effort, "sent", sent)
		sent = "none"
		res = p.streamAttempt(ctx, streamCtx, start, model, req, sent, headers, sink)
		if res.err == nil {
			p.toolsNoReasoning.Store(model, struct{}{})
		}
	}
	if res.err != nil {
		return Message{}, res.err
	}
	msg := res.msg
	// 成功/空消息日志字段三协议统一：protocol/stopReason/stopDetail/textLen/reasoningLen/toolcalls
	// （stopDetail=incomplete_details.reason，非 incomplete 时为空）。
	textLen, reasoningLen, toolcalls := msgBlockStats(msg)
	if len(msg.Blocks) == 0 {
		slog.WarnContext(ctx, "responses 空消息", "endpoint", p.endpoint(), "protocol", "responses", "model", model, "effort", sent, "elapsed", time.Since(start), "stopReason", res.stopReason, "stopDetail", res.detail, "textLen", textLen, "reasoningLen", reasoningLen, "toolcalls", toolcalls, "hint", "网关可能只回 reasoning，未含 output_text/toolcall")
	} else {
		slog.InfoContext(ctx, "responses 成功", "endpoint", p.endpoint(), "protocol", "responses", "model", model, "effort", sent, "elapsed", time.Since(start), "stopReason", res.stopReason, "stopDetail", res.detail, "textLen", textLen, "reasoningLen", reasoningLen, "toolcalls", toolcalls, "inputTokens", res.usage.InputTokens, "outputTokens", res.usage.OutputTokens)
	}
	return msg, nil
}

// streamAttempt 是单次 responses 请求 + SSE 扫描（冲突降级重试用，每次从零累积）。
func (p *ResponsesProvider) streamAttempt(ctx context.Context, streamCtx context.Context, start time.Time, model string, req ChatReq, effort string, headers map[string]string, sink func(StreamEvent)) responsesAttempt {
	payload := p.responsesPayload(model, req, effort)
	body, err := marshalStreamBody(ctx, "responses", p.endpoint(), model, start, req, payload)
	if err != nil {
		return responsesAttempt{err: err}
	}
	emitted := false
	if sink != nil {
		orig := sink
		sink = func(ev StreamEvent) { emitted = true; orig(ev) }
	}
	var text strings.Builder
	accByItem := map[string]*responsesFuncAcc{}
	order := []*responsesFuncAcc{}
	reasonByItem := map[string]*responsesReasonAcc{}
	reasonOrder := []*responsesReasonAcc{}
	// stopReason 是 response.completed/incomplete/failed 里 response.status，
	// incompleteReason 是 status=incomplete 时 incomplete_details.reason
	// （max_output_tokens/content_filter 等），只记日志不改行为。
	// 日志里这对字段统一叫 stopReason/stopDetail（stopDetail 可空），与另两协议同键。
	var stopReason, incompleteReason string
	var responseFailed bool
	var responseErr any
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
	// reasoning summary 结束时下发全量：前端立即把走马灯换成折叠块。
	// 没流过增量时先补一次全量 delta（沿用收尾兜底契约），再发 done；已发过不重复。
	// 没有摘要（仅加密）不发。
	finishReasoning := func(a *responsesReasonAcc) {
		if a == nil || a.doneEmitted || a.summary.Len() == 0 {
			return
		}
		if !a.streamed && sink != nil {
			sink(StreamEvent{Type: "reasoning_summary_delta", Text: a.summary.String()})
		}
		a.streamed = true
		a.doneEmitted = true
		if sink != nil {
			sink(StreamEvent{Type: "reasoning_summary_done", Text: a.summary.String()})
		}
	}
	finishAllReasoning := func() {
		for _, a := range reasonOrder {
			finishReasoning(a)
		}
	}
	usage, err := p.postAndScanErr(ctx, streamCtx, "responses", p.endpoint(), model, start, headers, body, sink, func(se sseEvent, emit func(StreamEvent)) error {
		evType := se.Name
		data := strings.TrimSpace(se.Data)
		if data == "" || data == "[DONE]" {
			return nil
		}
		var raw map[string]any
		dec := json.NewDecoder(bytes.NewBufferString(data))
		dec.UseNumber()
		if err := dec.Decode(&raw); err != nil {
			snip := logging.Trunc(data, 200)
			slog.WarnContext(ctx, "responses SSE 帧解码失败", "endpoint", p.endpoint(), "model", model, "err", logging.ErrText(err, 200), "data", snip)
			return fmt.Errorf("responses SSE 帧 JSON 解码失败: %w (data=%s)", err, snip)
		}
		if t, ok := raw["type"].(string); ok && evType == "" {
			evType = t
		}
		switch evType {
		case "response.output_text.delta":
			// 正文已开始：reasoning item 的 done 若缺失，在此兜底结束思考块。
			finishAllReasoning()
			if d, ok := raw["delta"].(string); ok {
				text.WriteString(d)
				emit(StreamEvent{Type: "text_delta", Text: d})
			}
		case "response.function_call_arguments.delta":
			// 工具参数已开始：同上兜底，保证 reasoning_summary_done 在工具增量之前。
			finishAllReasoning()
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
					id, _ := item["id"].(string)
					finishReasoning(reasonAcc(id))
				} else if kind == "function_call" {
					// 只发 added/done、不发 arguments 增量的网关：done 里的完整 arguments 兜底
					// （增量已拼到就不覆盖，防双拼）。
					itemID, _ := item["id"].(string)
					acc := accByItem[itemID]
					if acc == nil {
						acc = &responsesFuncAcc{itemID: itemID}
						accByItem[itemID] = acc
						order = append(order, acc)
					}
					if callID, _ := item["call_id"].(string); callID != "" && acc.callID == "" {
						acc.callID = callID
					}
					if name, _ := item["name"].(string); name != "" && acc.name == "" {
						acc.name = name
					}
					if args, _ := item["arguments"].(string); args != "" && acc.args.Len() == 0 {
						acc.args.WriteString(args)
					}
				}
			}
		case "response.completed", "response.incomplete", "response.failed":
			if evType == "response.failed" {
				responseFailed = true
				if e, ok := respObjError(raw); ok {
					responseErr = e
				}
			}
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
		return nil
	})
	if err != nil {
		return responsesAttempt{emitted: emitted, err: err}
	}
	msg := Message{Role: "assistant"}
	// 收尾发射累积 reasoning（reasonOrder 顺序）：摘要成块；加密仅成块透传
	// （Text 恒空、无 delta 字段承载且禁止下发）；原文 raw 不成块、不拍平进 output_text。
	// finishReasoning 内部按 streamed 决定是否补全量 delta，再发 done，防 double。
	for _, a := range reasonOrder {
		if s := a.summary.String(); s != "" {
			msg.Blocks = append(msg.Blocks, Block{Kind: "reasoning_summary", Text: s})
			// 网关缺 output_item.done 且无后续正文/工具时，流尾兜底结束思考块。
			finishReasoning(a)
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
	// 失败事件单独判错：保留 stopReason=failed 语义，把网关 error 对象记入 Warn 日志并上抛，
	// 不再走「responses 成功」口径（前端与日志都能看到失败原因）。
	if responseFailed {
		if stopReason == "" {
			stopReason = "failed"
		}
		errText := responseErrText(responseErr)
		slog.WarnContext(ctx, "responses 失败", "endpoint", p.endpoint(), "protocol", "responses", "model", model, "effort", effort, "elapsed", time.Since(start), "stopReason", stopReason, "stopDetail", incompleteReason, "error", errText)
		if errText == "" {
			return responsesAttempt{usage: usage, stopReason: stopReason, detail: incompleteReason, emitted: emitted, err: Transient(fmt.Errorf("responses 失败 (stopReason=%s)", stopReason))}
		}
		err := fmt.Errorf("responses 失败 (stopReason=%s): %s", stopReason, errText)
		// 网关错误分类：只有服务端瞬时类（server_error/overloaded/rate_limit 等）可重放重试；
		// 内容拦截/参数错误/配额等确定性失败直接终态，不白烧 20 次退避。
		if responseErrRetryable(responseErr) {
			return responsesAttempt{usage: usage, stopReason: stopReason, detail: incompleteReason, emitted: emitted, err: Transient(err)}
		}
		return responsesAttempt{usage: usage, stopReason: stopReason, detail: incompleteReason, emitted: emitted, err: err}
	}
	// 长度截断直通 runLoop：status=incomplete 即输出被砍半（content_filter 除外，
	// 被审查看续跑也无用，不直通），续跑才有完整回复。
	msg.Truncated = stopReason == "incomplete" && incompleteReason != "content_filter"
	streamDone(sink)
	return responsesAttempt{msg: msg, usage: usage, stopReason: stopReason, detail: incompleteReason, emitted: emitted}
}

// respObjError 取 response.failed 的 error 对象：优先 response.error，兼容顶层 error。
func respObjError(raw map[string]any) (any, bool) {
	if resp, ok := raw["response"].(map[string]any); ok {
		if e, ok := resp["error"]; ok && e != nil {
			return e, true
		}
	}
	if e, ok := raw["error"]; ok && e != nil {
		return e, true
	}
	return nil, false
}

// responseErrRetryable 判 response.failed 的 error 对象是否属于可重试的服务端瞬时类：
// allowlist 优先：type/code 任一包含 server_error/overloaded/rate_limit/timeout/service_unavailable/internal
// 即判可重试；两者均非空但都未命中瞬时词则终态（如 content_policy/insufficient_quota 等）；
// 没有 type/code 可分类（如纯 message 或非对象）时按 true 兜底（可重放，不丢可能瞬时故障）。
func responseErrRetryable(errObj any) bool {
	m, ok := errObj.(map[string]any)
	if !ok {
		return true
	}
	classified := false
	for _, k := range []string{"type", "code"} {
		s, _ := m[k].(string)
		if s == "" {
			continue
		}
		classified = true
		if retryableFailureKind(s) {
			return true
		}
	}
	return !classified
}

// retryableFailureKind 判错误 type/code 是否服务端瞬时类（小写包含匹配，不绑定某家网关枚举）。
func retryableFailureKind(s string) bool {
	s = strings.ToLower(s)
	for _, k := range []string{"server_error", "overloaded", "rate_limit", "timeout", "service_unavailable", "internal"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// responseErrText 把 error 对象压成有界文本，日志与返回错误共用同一口径。
func responseErrText(errObj any) string {
	if errObj == nil {
		return ""
	}
	switch v := errObj.(type) {
	case string:
		return logging.Trunc(v, 500)
	case map[string]any:
		parts := make([]string, 0, 4)
		for _, k := range []string{"type", "code", "message", "param"} {
			if s, ok := v[k].(string); ok && s != "" {
				parts = append(parts, k+"="+s)
			}
		}
		if len(parts) > 0 {
			return logging.Trunc(strings.Join(parts, " "), 500)
		}
	}
	if b, err := json.Marshal(errObj); err == nil {
		return logging.Trunc(string(b), 500)
	}
	return ""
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
