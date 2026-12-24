package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/version"
)

// Block/CompactInfo 真源在 internal/domain（落盘模型与 provider 模型共用一份，
// 不再各持同形结构做镜像转换）；这里用别名，providers 内外语义不变。
// image 块由 buildReq 预读拼成 data URL（Args=data:<mime>;base64,<b64>，Text 空），三转换器各按协议形态直发；
// compact_progress（进度块）只走 SSE 不落盘，永不进 Block。
type CompactInfo = domain.CompactInfo

type Block = domain.Block

// CompactPromptText 把压缩块转成喂给模型的正文：
// summary 系带计数前缀加摘要正文；snapshot 系为快照说明文（原文只在快照文件里）。
func CompactPromptText(b Block) string {
	if b.Kind != "compact" {
		return b.Text
	}
	if b.Compact == nil {
		return b.Text
	}
	switch b.Compact.Mode {
	case "snapshot":
		path := b.Compact.SnapshotPath
		if path == "" {
			path = "(snapshot)"
		}
		return fmt.Sprintf("[History snapshot] First %d messages saved to snapshot: %s; current context keeps only tail messages, you may continue.", b.Compact.Before, path)
	case "local":
		// local 块的正文在 buildReq 里按视觉能力展开为归档视图；独立取文本时只给定位说明，
		// 不把规范源整份塞进这里（避免重复与绕过预算）。
		if strings.TrimSpace(b.Text) != "" {
			return "[Local history archive] " + b.Text
		}
		return "[Local history archive]"
	default:
		prefix := "[History summary]"
		if b.Compact.Before > 0 || b.Compact.After > 0 {
			prefix = fmt.Sprintf("[History summary %s %d→%d]", b.Compact.Mode, b.Compact.Before, b.Compact.After)
		}
		if strings.TrimSpace(b.Text) == "" {
			return prefix
		}
		return prefix + "\n" + b.Text
	}
}

// CompactProgress / CompactProgressDone 是压缩进度的特殊块/增量类型。
// turn 内压缩暂停主 loop 期间，压缩器摘要的文本增量以
// StreamEvent{Type: CompactProgress, Text: <delta>} 经事件总线直发前端，
// 前端据此增量渲染独立的“压缩中”块；CompactProgressDone 通知前端清除该块。
// 这类增量只走 SSE 事件，不进 buildReq、不落盘（中间流不计入正式历史）：
// 压缩完成后正式历史只由“压缩块 user 消息 + 尾部保留 + append-only 新增”构成。
const (
	CompactProgress     = "compact_progress"
	CompactProgressDone = "compact_progress_done"
)

// Message 是内部统一消息。
type Message struct {
	Role   string // system|user|assistant|tool
	Blocks []Block
	// Truncated 标记本轮输出被长度截断（chat finish_reason=length /
	// anthropic stop_reason=max_tokens / responses status=incomplete 且非 content_filter），
	// runLoop 据此直通续跑不走语义二判；三协议各自只记日志之外的唯一上抛截断信号。
	Truncated bool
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
	Model    string
	Messages []Message
	Tools    []ToolDef
	// MaxTokens 是本次请求的输出上限：口径三协议统一为「>0 优先用它；否则用档案
	// MaxOutputTokens（>0 时）；都没有则 chat/responses 不发字段（走网关默认），
	// anthropic 因必填回落 4096」。压缩请求（engine/compact）靠它做有界输出。
	MaxTokens int
	// ThinkingEffort 是内部统一思考强度：空=不指定（走供应商/模型默认），其余为
	// minimal|low|medium|high|xhigh|max 或网关自定义档位（规范化见 NormalizeEffort）。
	// off/none 的落地方式按协议不同、不保证真关：anthropic 显式下发
	// thinking.type=disabled；chat 省略 reasoning_effort、responses 省略 reasoning 字段
	// =走网关默认（可能仍开）。协议能力不确定，故不猜、不强行发关闭字段。
	ThinkingEffort string
	// ThreadID 是Thread标识（Thread/SubThread 的 th_ ID）：非空时三协议各在请求头带
	// x-thread-id，同Thread各轮固定不变，SubThread 用自身 ID 与父隔离；空则不发
	// （如 LLM 起名等一次性调用）。只进请求头、不进请求体。
	ThreadID string
	// ToolImages 是 toolresult 附带图片的 data URL（data:<mime>;base64,<b64>），按 ToolID 索引；
	// 由 engine.buildReq 凭落盘 toolresult 块的 attID 回读附件拼出，仅 vision 模型填充，
	// 附件缺失/非 vision 模型留空，模型侧只见 toolresult 文本。
	ToolImages map[string][]string
}

// toolResultImageURLs 取某 toolcall 随 toolresult 附带的图片 data URL（滤空）。
func toolResultImageURLs(req ChatReq, toolID string) []string {
	var out []string
	for _, u := range req.ToolImages[toolID] {
		if u != "" {
			out = append(out, u)
		}
	}
	return out
}

// toolResultText 给出 toolresult 的展示文本：纯图（无正文）时按 pi 用占位文本，
// 无图无正文时用 "(no tool output)" 兜底，避免空消息被网关拒。
func toolResultText(text string, hasImages bool) string {
	if strings.TrimSpace(text) != "" {
		return text
	}
	if hasImages {
		return "(see attached image)"
	}
	return "(no tool output)"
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
// reasoning_done/reasoning_summary_done=思考块结束的全量文本（Text），供前端立即把走马灯
// 换成折叠块，不等 assistant 消息落盘；三协议在块边界/正文工具首增量/流尾择一保证发出。
// compact_progress/compact_progress_done 不是 provider 产出，而是压缩暂停期由 engine 注入
// 的同结构增量（见 providers.CompactProgress），前端据此渲染压缩块。
type StreamEvent struct {
	Type          string // text_delta|reasoning_delta|reasoning_done|reasoning_summary_delta|reasoning_summary_done|tool_args_delta|done|usage|compact_progress|compact_progress_done
	Text          string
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

// EffortOptionsProvider 是可选能力：真 provider 从模型档案暴露合法思考档位；
// stub/外部实现不实现时由调用方回落全局白名单。
type EffortOptionsProvider interface {
	EffortOptions(model string) []string
}

// EffortOptionsFor 取 provider 档案中 model 的思考档位；无档案回 nil。
func EffortOptionsFor(p Provider, model string) []string {
	if ep, ok := p.(EffortOptionsProvider); ok {
		return ep.EffortOptions(model)
	}
	return nil
}

// ResolveEffortFor 按 provider 档案解析无覆盖时的自然思考强度（与三协议 resolveEffort 同口径），
// 供自动判定日志 orig 字段用；无档案回规范化请求值。
func ResolveEffortFor(p Provider, model, reqEffort string) string {
	return resolveEffortOpts(NormalizeEffort(reqEffort), EffortOptionsFor(p, model))
}

// NormalizeEffort 规范化思考强度：TrimSpace + 小写（真源 domain.NormalizeEffort）。
func NormalizeEffort(s string) string {
	return domain.NormalizeEffort(s)
}

// profileForModel 精确匹配档案 ID（两边 TrimSpace 后比较），找不到回 nil。
func profileForModel(profiles []ModelProfile, model string) *ModelProfile {
	want := strings.TrimSpace(model)
	for i := range profiles {
		if strings.TrimSpace(profiles[i].ID) == want {
			return &profiles[i]
		}
	}
	return nil
}

// effortOptionsForModel 取档案声明的思考档位（规范化去重保序）；无档案/无档位回 nil。
func effortOptionsForModel(profiles []ModelProfile, model string) []string {
	p := profileForModel(profiles, model)
	if p == nil || len(p.ThinkingOptions) == 0 {
		return nil
	}
	return dedupLevels(p.ThinkingOptions)
}

// resolveEffort 解析生效思考强度（与前端下拉同一显式口径）：档案声明档位时只认档案内档位——
// 请求值缺省或不命中一律回档案第一项（默认档；存档值不会被静默透传成档案外档位）；
// 档案未声明档位时回规范化请求值（空=不指定，走网关默认）。
// 返回值已规范化；档位含 "on" 时原样透传（各协议自行翻译）。
func resolveEffort(reqEffort string, profiles []ModelProfile, model string) string {
	return resolveEffortOpts(NormalizeEffort(reqEffort), effortOptionsForModel(profiles, model))
}

// resolveEffortOpts 是 resolveEffort 与对外 ResolveEffortFor 共用的档位选择口径。
func resolveEffortOpts(e string, opts []string) string {
	if len(opts) == 0 {
		return e
	}
	if e != "" {
		for _, o := range opts {
			if o == e {
				return e
			}
		}
	}
	return opts[0]
}

// resolveMaxTokens 是三协议共用的输出上限口径：req.MaxTokens > 0 优先，
// 否则档案 MaxOutputTokens > 0 用它，都没有回 0（chat/responses 不发该字段，
// anthropic 因 max_tokens 必填自行回落 4096）。
func resolveMaxTokens(reqMax int, prof *ModelProfile) int {
	if reqMax > 0 {
		return reqMax
	}
	if prof != nil && prof.MaxOutputTokens > 0 {
		return prof.MaxOutputTokens
	}
	return 0
}

// msgBlockStats 统计拼好的 assistant 消息：正文/思考字节数 + 工具调用数。
// 三协议成功日志用同一组字段（textLen/reasoningLen/toolcalls），口径一致才可横向比。
func msgBlockStats(m Message) (textLen, reasoningLen, toolcalls int) {
	for _, b := range m.Blocks {
		switch b.Kind {
		case "text":
			textLen += len(b.Text)
		case "reasoning", "reasoning_summary":
			reasoningLen += len(b.Text)
		case "toolcall":
			toolcalls++
		}
	}
	return textLen, reasoningLen, toolcalls
}

// anthropicBudgetTokens 把思考强度映射为 Anthropic budget_tokens。
// 仅 enabled 时调用：off/none 不应调用（调用方走 disabled）；
// 未知非空档位回落 16384。
func anthropicBudgetTokens(effort string) int {
	switch NormalizeEffort(effort) {
	case "on":
		return 8192
	case "minimal":
		return 1024
	case "low":
		return 2048
	case "medium":
		return 8192
	case "high":
		return 16384
	case "xhigh":
		return 24576
	case "max":
		return 32768
	default:
		return 16384
	}
}

// setThreadHeader 把 req.ThreadID（去空白后非空）写入 headers 的 x-thread-id。
func setThreadHeader(headers map[string]string, req ChatReq) {
	if id := strings.TrimSpace(req.ThreadID); id != "" {
		headers["x-thread-id"] = id
	}
}

// baseProvider 是三协议外壳共用基座：公共字段与 Kind/ModelName/profileFor/endpoint 拼装。
// 协议内核（鉴权头形态、thinking 形状、usage 归一、call-id 处理）仍留在各协议文件。
type baseProvider struct {
	BaseURL       string
	Model         string
	APIKey        string
	HTTP          *http.Client
	ModelProfiles []ModelProfile
	kind          string
}

// newBaseProvider 组装基座（BaseURL 去尾斜杠，与旧三构造器同口径）。
func newBaseProvider(kind, baseURL, model, apiKey string, client *http.Client) baseProvider {
	return baseProvider{kind: kind, BaseURL: strings.TrimRight(baseURL, "/"), Model: model, APIKey: apiKey, HTTP: client}
}

// Kind 返回协议名（chat|anthropic|responses，构造时钉死）。
func (b *baseProvider) Kind() string { return b.kind }

// ModelName 返回构造时钉死的模型名。
func (b *baseProvider) ModelName() string { return b.Model }

// profileFor 取该模型档案（精确匹配），找不到回 nil。
func (b *baseProvider) profileFor(model string) *ModelProfile {
	return profileForModel(b.ModelProfiles, model)
}

// EffortOptions 暴露档案声明的思考档位（规范化去重保序），无档案回 nil。
func (b *baseProvider) EffortOptions(model string) []string {
	return effortOptionsForModel(b.ModelProfiles, model)
}

// endpointFor 拼协议端点：BaseURL 已带该后缀时原样用，否则追加。
func (b *baseProvider) endpointFor(suffix string) string {
	if strings.HasSuffix(b.BaseURL, suffix) {
		return b.BaseURL
	}
	return b.BaseURL + suffix
}

// plainTextParts 把块序列抽成纯文本片段：compact 块走 CompactPromptText 正文，
// 其余仅 kinds 命中的块取 Text（调用方按协议口径自选连接符）。
func plainTextParts(blocks []Block, kinds ...string) []string {
	want := make(map[string]bool, len(kinds))
	for _, k := range kinds {
		want[k] = true
	}
	var parts []string
	for _, b := range blocks {
		if b.Kind == "compact" {
			parts = append(parts, CompactPromptText(b))
		} else if want[b.Kind] {
			parts = append(parts, b.Text)
		}
	}
	return parts
}

// marshalStreamBody 编码流式请求体并打请求级日志（三协议共用口径：只记端点/模型/计数，不记 payload）。
func marshalStreamBody(ctx context.Context, label, endpoint, model string, start time.Time, req ChatReq, payload any) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		slog.ErrorContext(ctx, label+" 编码请求失败", "endpoint", endpoint, "model", model, "elapsed", time.Since(start), "err", logging.ErrText(err, 200))
		return nil, err
	}
	slog.DebugContext(ctx, label+" 请求", "endpoint", endpoint, "model", model, "msgs", len(req.Messages), "tools", len(req.Tools), "payloadBytes", len(body))
	return body, nil
}

// postAndScan 三协议发流共用尾段：postSSE 首字节 → scanCollectUsage → streamErr 口径。
// label 为协议名（日志前缀与 "SSE 解析失败" 文案与旧各文件逐字一致）。
func (b *baseProvider) postAndScan(ctx context.Context, streamCtx context.Context, label, endpoint, model string, start time.Time, headers map[string]string, body []byte, sink func(StreamEvent), parse func(se sseEvent, emit func(StreamEvent))) (Usage, error) {
	return b.postAndScanErr(ctx, streamCtx, label, endpoint, model, start, headers, body, sink, func(se sseEvent, emit func(StreamEvent)) error {
		parse(se, emit)
		return nil
	})
}

// postAndScanErr 与 postAndScan 同口径，但 parse 可上报单帧解码错误，
// 与 scanErr 一并交给 streamErr 统一判失败，避免坏帧被当成功结束。
func (b *baseProvider) postAndScanErr(ctx context.Context, streamCtx context.Context, label, endpoint, model string, start time.Time, headers map[string]string, body []byte, sink func(StreamEvent), parse func(se sseEvent, emit func(StreamEvent)) error) (Usage, error) {
	resp, err := postSSE(streamCtx, httpClientOrDefault(b.HTTP), endpoint, headers, body)
	if err != nil {
		slog.ErrorContext(ctx, label+" 首字节失败", "endpoint", endpoint, "model", model, "elapsed", time.Since(start), "err", logging.ErrText(err, 500))
		return Usage{}, err
	}
	defer resp.Body.Close()
	usage, scanErr := scanCollectUsageErr(streamCtx, resp.Body, sink, parse)
	if err := streamErr(ctx, label, endpoint, model, start, scanErr); err != nil {
		return Usage{}, err
	}
	return usage, nil
}

// effectiveModel 请求模型优先：ChatReq.Model 非空时用它代替构造时钉死的 model。
func effectiveModel(builtIn, reqModel string) string {
	if reqModel != "" {
		return reqModel
	}
	return builtIn
}

// 流式超时口径（三协议通用）：
//   - 全局 Client.Timeout 必须为 0（Go 的 Timeout 含 body 流，多轮长生成必被掐）；
//   - 首字节靠 Transport.ResponseHeaderTimeout 兜底；
//   - 流中靠 scanSSECtx 空闲超时兜底（有 token 就重置，只杀真 stall）；
//   - 单次 Stream 靠 withStreamTimeout 总上限兜底（防永挂）。
const (
	streamTotalTimeout  = 10 * time.Minute
	streamIdleTimeout   = 3 * time.Minute
	streamHeaderTimeout = 60 * time.Second
	// maxRetryAfterWait 限制 Retry-After 单次退避上限，防超大值把单次 Stream 拖到总超时。
	maxRetryAfterWait = 60 * time.Second
)

var (
	defaultClientOnce sync.Once
	defaultClient     *http.Client
)

// httpClientOrDefault 统一流式客户端：无全局 Timeout，首字节超时走 Transport。
// 传入非 nil 直接沿用（测试 httptest 客户端）；nil 用进程级共享实例：只 clone 一次
// DefaultTransport，跨 Stream 复用连接池，不再每轮新建 Transport（新建既丢连接复用，
// 又让旧池的空闲连接拖到 IdleConnTimeout 才释放）。
func httpClientOrDefault(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	defaultClientOnce.Do(func() {
		transport := http.DefaultTransport
		if dt, ok := http.DefaultTransport.(*http.Transport); ok {
			cloned := dt.Clone()
			cloned.ResponseHeaderTimeout = streamHeaderTimeout
			transport = cloned
		}
		defaultClient = &http.Client{Transport: transport}
	})
	return defaultClient
}

// withStreamTimeout 给单次 Stream 加总上限：父 deadline 更紧时尊重父，否则 10min。
func withStreamTimeout(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	if deadline, ok := parent.Deadline(); ok {
		if time.Until(deadline) <= streamTotalTimeout {
			return parent, func() {}
		}
	}
	return context.WithTimeout(parent, streamTotalTimeout)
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
			slog.ErrorContext(ctx, "provider 建请求失败", "url", url, "elapsed", time.Since(start), "err", logging.ErrText(err, 500))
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
				slog.WarnContext(ctx, "provider 请求取消", "url", url, "attempt", attempt+1, "elapsed", time.Since(start), "err", logging.ErrText(err, 500))
				return nil, err
			}
			slog.WarnContext(ctx, "provider 请求异常退避", "url", url, "attempt", attempt+1, "elapsed", time.Since(start), "err", logging.ErrText(err, 500))
			select {
			case <-ctx.Done():
				slog.WarnContext(ctx, "provider 退避中取消", "url", url, "elapsed", time.Since(start), "err", logging.ErrText(ctx.Err(), 200))
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
			backoff *= 2
			continue
		}
		if resp.StatusCode == 200 {
			slog.DebugContext(ctx, "provider 首字节 200", "url", url, "attempt", attempt+1, "elapsed", time.Since(start))
			return resp, nil
		}
		wait := backoff
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			if w, ok := parseRetryAfter(ra, time.Now()); ok {
				wait = w
			}
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		snip := logging.Trunc(strings.TrimSpace(string(raw)), 500)
		resp.Body.Close()
		if resp.StatusCode == 429 || (resp.StatusCode >= 500 && resp.StatusCode < 600) {
			lastErr = fmt.Errorf("provider %s 返回 %d：%s", url, resp.StatusCode, snip)
			slog.WarnContext(ctx, "provider 退避重试", "url", url, "status", resp.StatusCode, "attempt", attempt+1, "wait", wait.String(), "elapsed", time.Since(start), "body", snip)
			select {
			case <-ctx.Done():
				slog.WarnContext(ctx, "provider 退避中取消", "url", url, "elapsed", time.Since(start), "err", logging.ErrText(ctx.Err(), 200))
				return nil, ctx.Err()
			case <-time.After(wait):
			}
			backoff *= 2
			continue
		}
		slog.ErrorContext(ctx, "provider 非 200 不重试", "url", url, "status", resp.StatusCode, "attempt", attempt+1, "elapsed", time.Since(start), "body", snip)
		return nil, fmt.Errorf("provider %s 返回 %d：%s", url, resp.StatusCode, snip)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("provider %s 重试耗尽", url)
	}
	slog.ErrorContext(ctx, "provider 重试耗尽", "url", url, "elapsed", time.Since(start), "err", logging.ErrText(lastErr, 500))
	return nil, lastErr
}

// parseRetryAfter 按 RFC 9110 解析整数秒或 HTTP-date：负数/过去时间钳 0，
// 超大值钳 maxRetryAfterWait，无法解析返回 false 让调用方回退 backoff。
func parseRetryAfter(ra string, now time.Time) (time.Duration, bool) {
	ra = strings.TrimSpace(ra)
	if ra == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(ra, 10, 64); err == nil {
		if secs <= 0 {
			return 0, true
		}
		if secs > int64(maxRetryAfterWait/time.Second) {
			return maxRetryAfterWait, true
		}
		return time.Duration(secs) * time.Second, true
	} else if errors.Is(err, strconv.ErrRange) {
		return maxRetryAfterWait, true
	}
	if t, err := http.ParseTime(ra); err == nil {
		wait := t.Sub(now)
		if wait <= 0 {
			return 0, true
		}
		if wait > maxRetryAfterWait {
			return maxRetryAfterWait, true
		}
		return wait, true
	}
	return 0, false
}

// sseEvent 是解析出的单帧。
type sseEvent struct {
	Name string
	Data string
}

// scanSSECtx 是流式唯一读取口：ctx 取消/超时即退；idleTimeout>0 时
// 只有收到非空 data 载荷才重置空闲计时，心跳 ":" 与空行 flush 不续命，
// 只杀真 stall（网关靠心跳保活也撑不住，防拖到 total 上限）。
// EOF 按原语义 flush 后返回 nil；调用方仍按 io.EOF 兼容判断。
func scanSSECtx(ctx context.Context, r io.Reader, idleTimeout time.Duration, emit func(sseEvent)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	br := bufio.NewReader(r)
	type lineRes struct {
		line string
		err  error
	}
	lineCh := make(chan lineRes)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			line, err := br.ReadString('\n')
			select {
			case lineCh <- lineRes{line: line, err: err}:
			case <-done:
				return
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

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
	var idleTimer *time.Timer
	var idleCh <-chan time.Time
	if idleTimeout > 0 {
		idleTimer = time.NewTimer(idleTimeout)
		idleCh = idleTimer.C
		defer idleTimer.Stop()
	}
	resetIdle := func() {
		if idleTimer == nil {
			return
		}
		if !idleTimer.Stop() {
			select {
			case <-idleTimer.C:
			default:
			}
		}
		idleTimer.Reset(idleTimeout)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-idleCh:
			return fmt.Errorf("SSE 空闲超时 %s 未收到数据", idleTimeout)
		case res := <-lineCh:
			line, err := res.line, res.err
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
				// 只有真实载荷才续命：心跳与空行在前面已 continue，走到这里的
				// 空 data 行（如多行事件的空行）同样不续，只收非空载荷。
				if strings.TrimSpace(d) != "" {
					resetIdle()
				}
				dataLines = append(dataLines, d)
			}
			if err == io.EOF {
				flush()
				return nil
			}
		}
	}
}

// scanCollectUsage 收敛三协议共用骨架：usage 事件汇入返回值，全事件透传 sink。
// parse 只做协议解析，经 emit 上报；空闲超时/取消/EOF 语义与 scanSSECtx 一致，
// 调用方原有 `scanErr != nil && scanErr != io.EOF` 判断保持不变。
func scanCollectUsage(ctx context.Context, r io.Reader, sink func(StreamEvent), parse func(se sseEvent, emit func(StreamEvent))) (Usage, error) {
	return scanCollectUsageErr(ctx, r, sink, func(se sseEvent, emit func(StreamEvent)) error {
		parse(se, emit)
		return nil
	})
}

// scanCollectUsageErr 与 scanCollectUsage 同骨架，parse 返回的首个错误即刻停读并作为
// SSE 解析失败上抛；空闲超时/取消/EOF 语义不变。
func scanCollectUsageErr(ctx context.Context, r io.Reader, sink func(StreamEvent), parse func(se sseEvent, emit func(StreamEvent)) error) (Usage, error) {
	var usage Usage
	var parseErr error
	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	emit := func(e StreamEvent) {
		if e.Type == "usage" {
			usage = e.Usage
		}
		if sink != nil {
			sink(e)
		}
	}
	err := scanSSECtx(scanCtx, r, streamIdleTimeout, func(se sseEvent) {
		if parseErr != nil {
			return
		}
		if pe := parse(se, emit); pe != nil {
			parseErr = pe
			cancel() // 坏帧即停读，不等后续心跳耗尽 idle 超时
		}
	})
	if parseErr != nil {
		return usage, parseErr
	}
	if err != nil && err != io.EOF {
		return usage, err
	}
	return usage, nil
}

// streamDone 收尾三协议共用：done 事件 + scanErr 判错口径一致（调用方保留各自文案）。
func streamDone(sink func(StreamEvent)) {
	if sink != nil {
		sink(StreamEvent{Type: "done"})
	}
}

// streamErr 收尾错误三协议共用：scanErr 非空且非 EOF 即判 SSE 解析失败。
func streamErr(ctx context.Context, kind, endpoint, model string, start time.Time, scanErr error) error {
	if scanErr == nil || scanErr == io.EOF {
		return nil
	}
	slog.ErrorContext(ctx, kind+" SSE 解析失败", "endpoint", endpoint, "model", model, "elapsed", time.Since(start), "err", logging.ErrText(scanErr, 200))
	return fmt.Errorf("%s SSE 解析失败: %w", kind, scanErr)
}
