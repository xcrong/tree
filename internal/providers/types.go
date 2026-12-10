package providers

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/version"
)

// Block 是内部统一内容块，三协议只做转换。
// Kind: text|reasoning|reasoning_summary|reasoning_encrypted|toolcall|toolresult|dispatch|done|image
// （dispatch=父 Thread 派发给 SubThread 的首条指令，按 user 文本透传；
// done=子会话终态回父的一行完成提示，按 user 文本透传；
// image=图片附件，buildReq 已预读拼成 data URL（Args=data:<mime>;base64,<b64>，Text 空），三转换器各按协议形态直发）。
// 思考三类：reasoning=原文（Text），reasoning_summary=摘要（Text，responses 专有），
// reasoning_encrypted=加密原文（Text 恒空，不可展示）：
//
//	Signature=anthropic thinking 签名（仅 reasoning）；
//	Encrypted=responses encrypted_content；Redacted=anthropic redacted_thinking 的 data。
//
// 后两者及 Signature 只在后端存透传续链，永不下发前端（transport 剥离）。
type Block struct {
	Kind      string // text|reasoning|reasoning_summary|reasoning_encrypted|toolcall|toolresult|dispatch
	Text      string
	ToolID    string
	Name      string
	Args      string
	IsErr     bool
	Signature string // anthropic thinking signature，透传（仅后端）
	Encrypted string // responses encrypted_content，透传（仅后端）
	Redacted  string // anthropic redacted_thinking data，透传（仅后端）
}

// Message 是内部统一消息。
type Message struct {
	Role   string // system|user|assistant|tool
	Blocks []Block
}

// TextBlocks 把纯文本抽成一段，便于取 Summary。
func (m Message) Text() string {
	var sb strings.Builder
	for _, b := range m.Blocks {
		if b.Kind == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

// ToolCalls 抽出所有 toolcall 块。
func (m Message) ToolCalls() []Block {
	var out []Block
	for _, b := range m.Blocks {
		if b.Kind == "toolcall" {
			out = append(out, b)
		}
	}
	return out
}

// ToolDef 是内部统一工具定义。
type ToolDef struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// ChatReq 是 loop 传给 Provider 的统一请求。
type ChatReq struct {
	Model     string
	Messages  []Message
	Tools     []ToolDef
	MaxTokens int
}

// Usage 计费：输入/输出/缓存命中（Hit）。
// 口径统一为 OpenAI 式总数：InputTokens 为输入总数（含 Hit 与写入），
// CachedTokens 为其中命中子集（responses 的 input_tokens_details.cached_tokens；
// anthropic 的 cache_read_input_tokens，creation 归入总数；
// chat 的 prompt_tokens_details.cached_tokens），无缓存数据时为 0。
// 展示层 ↑ 显示 fresh = 总数 - Hit（去重），Hit 另列，不双算。
type Usage struct {
	InputTokens  int
	OutputTokens int
	CachedTokens int
}

// StreamEvent 是流式增量，start→delta→stop 在各协议内拼完再投递。
// reasoning_delta=原文增量，reasoning_summary_delta=摘要增量；加密内容从不进 Text。
type StreamEvent struct {
	Type          string // text_delta|reasoning_delta|reasoning_summary_delta|tool_args_delta|done|usage
	Text          string
	ToolIndex     int
	ToolID        string
	ToolName      string
	ToolArgsDelta string
	Usage         Usage
}

// Provider 是三协议统一接口。Stream 走真 net/http+SSE，
// sink 收到增量，返回值为拼完整的 assistant 消息。
type Provider interface {
	Kind() string // chat|responses|anthropic
	ModelName() string
	Stream(ctx context.Context, req ChatReq, sink func(StreamEvent)) (Message, error)
}

// effectiveModel 请求模型优先：ChatReq.Model 非空时用它代替构造时钉死的 model。
func effectiveModel(builtIn, reqModel string) string {
	if reqModel != "" {
		return reqModel
	}
	return builtIn
}

// maxTokensOrDefault 统一默认上限。
func maxTokensOrDefault(n int) int {
	if n <= 0 {
		return 4096
	}
	return n
}

// httpClientOrDefault 统一超时客户端。
func httpClientOrDefault(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 120 * time.Second}
}

// postSSE 只在首字节前可重试：429/5xx 按 Retry-After 退避，最多 3 次。
// 一旦拿到 2xx 响应头即返回，后续流错误不再重试。
// 非 200/异常/重试/取消全记日志；错误里带截断 body（500 字），便于 UI 直接展示根因。
// 注意：headers 含 Authorization，禁止记 headers/body 全量，只记状态码+截断 body+耗时。
func postSSE(ctx context.Context, client *http.Client, url string, headers map[string]string, body []byte) (*http.Response, error) {
	client = httpClientOrDefault(client)
	start := time.Now()
	var lastErr error
	backoff := 500 * time.Millisecond
	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(body)))
		if err != nil {
			slog.Error("provider 建请求失败", "url", url, "elapsed", time.Since(start), "err", logging.ErrText(err, 500))
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("User-Agent", version.UserAgent())
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				slog.Warn("provider 请求取消", "url", url, "attempt", attempt+1, "elapsed", time.Since(start), "err", logging.ErrText(err, 500))
				return nil, err
			}
			slog.Warn("provider 请求异常退避", "url", url, "attempt", attempt+1, "elapsed", time.Since(start), "err", logging.ErrText(err, 500))
			select {
			case <-ctx.Done():
				slog.Warn("provider 退避中取消", "url", url, "elapsed", time.Since(start), "err", logging.ErrText(ctx.Err(), 200))
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
			backoff *= 2
			continue
		}
		if resp.StatusCode == 200 {
			slog.Debug("provider 首字节 200", "url", url, "attempt", attempt+1, "elapsed", time.Since(start))
			return resp, nil
		}
		wait := backoff
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			if secs, err := strconv.Atoi(strings.TrimSpace(ra)); err == nil {
				wait = time.Duration(secs) * time.Second
			}
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		snip := logging.Trunc(strings.TrimSpace(string(raw)), 500)
		resp.Body.Close()
		if resp.StatusCode == 429 || (resp.StatusCode >= 500 && resp.StatusCode < 600) {
			lastErr = fmt.Errorf("provider %s 返回 %d：%s", url, resp.StatusCode, snip)
			slog.Warn("provider 退避重试", "url", url, "status", resp.StatusCode, "attempt", attempt+1, "wait", wait.String(), "elapsed", time.Since(start), "body", snip)
			select {
			case <-ctx.Done():
				slog.Warn("provider 退避中取消", "url", url, "elapsed", time.Since(start), "err", logging.ErrText(ctx.Err(), 200))
				return nil, ctx.Err()
			case <-time.After(wait):
			}
			backoff *= 2
			continue
		}
		slog.Error("provider 非 200 不重试", "url", url, "status", resp.StatusCode, "attempt", attempt+1, "elapsed", time.Since(start), "body", snip)
		return nil, fmt.Errorf("provider %s 返回 %d：%s", url, resp.StatusCode, snip)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("provider %s 重试耗尽", url)
	}
	slog.Error("provider 重试耗尽", "url", url, "elapsed", time.Since(start), "err", logging.ErrText(lastErr, 500))
	return nil, lastErr
}

// sseEvent 是解析出的单帧。
type sseEvent struct {
	Name string
	Data string
}

// scanSSE 逐帧回调，遇到 [DONE] 也原样透出由调用方处理。
func scanSSE(r io.Reader, emit func(sseEvent)) error {
	br := bufio.NewReader(r)
	var name string
	var dataLines []string
	flush := func() {
		if len(dataLines) == 0 && name == "" {
			return
		}
		emit(sseEvent{Name: name, Data: strings.Join(dataLines, "\n")})
		name = ""
		dataLines = nil
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil && err != io.EOF {
			return err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			flush()
			if err == io.EOF {
				return nil
			}
			continue
		}
		if strings.HasPrefix(trimmed, ":") {
			if err == io.EOF {
				flush()
				return nil
			}
			continue
		}
		if v, ok := strings.CutPrefix(trimmed, "event:"); ok {
			name = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(trimmed, "data:"); ok {
			d := strings.TrimPrefix(v, " ")
			dataLines = append(dataLines, d)
		}
		if err == io.EOF {
			flush()
			return nil
		}
	}
}
