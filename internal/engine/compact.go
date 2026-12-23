package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/textutil"
)

// auto-compact：只以服务端 usage 真值为准，不做本地估算触发。
//
// 阈值（按用户口径）：
//   - context < 300k：80% 压；
//   - context >= 300k：300k 左右压（控成本/延迟，大 context 不吃满）；
//   - context 未知/0：按 200k 的 80%（160k）兜底。
//
// 触发只认上一轮 usage 真值（无真值不压，靠溢出 force 兜底；首轮真值由持久化 LastInputTokens 播种）。
const (
	compactLargeContext  = 300000
	compactLargeTrigger  = 300000
	compactRatio         = 0.8
	compactDefaultCtx    = 200000
	compactSummaryBudget = 4000
	// compactTranscriptBudget 总结输入转录总量上限（token，口径同 textutil.EstimateTokens）：
	// 逐块封顶之外再设总量闸，防多条消息累加顶穿总结请求的 2 分钟超时。
	// 按 token 而非 rune 计数：中文 1 rune≈2 token，rune 口径在中文历史上会低估一倍。
	compactTranscriptBudget = 60_000
	// compactTruncSuffix 转录与归档序列化共同的块级截断标记。
	compactTruncSuffix = "\n[...truncated...]"
)

// compactThreshold 算触发阈值（token 数）。
func compactThreshold(contextTokens int) int {
	if contextTokens <= 0 {
		return int(float64(compactDefaultCtx) * compactRatio)
	}
	if contextTokens >= compactLargeContext {
		return compactLargeTrigger
	}
	return int(float64(contextTokens) * compactRatio)
}

// compactKeepBudget 算压缩后保留的尾部预算：小 context 留阈值/4，大 context 留 60k。
func compactKeepBudget(threshold int) int {
	if threshold >= compactLargeTrigger {
		return 60000
	}
	if keep := threshold / 4; keep >= 20000 {
		return keep
	}
	return 20000
}

// estimateThreadMsgs 压缩切分用：直接对落盘消息估算（image 引用按 1500 封顶，
// 未展开的 base64 不计入，避免切分时高估尾部）。
func estimateThreadMsgs(msgs []domain.Message) int {
	total := 0
	for _, m := range msgs {
		total += 8
		for _, b := range m.Blocks {
			if b.Kind == "image" {
				total += 1500
				continue
			}
			if b.Kind == "toolcall" {
				total += 20 + textutil.EstimateTokens(b.Name) + textutil.EstimateTokens(b.Args)
				continue
			}
			if b.Kind == "toolresult" {
				total += 20 + textutil.EstimateTokens(b.Text)
				continue
			}
			total += textutil.EstimateTokens(b.Text) + textutil.EstimateTokens(b.Args)
		}
	}
	return total
}

// isContextOverflow 判 provider 的 context 穿透错：429/413/400 里带 context/token/max 字样即算。
// 误判成本低（多压一次），漏判成本高（turn 直接 failed），口径从宽。
func isContextOverflow(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "context") {
		return true
	}
	if strings.Contains(s, "too long") || strings.Contains(s, "too large") || strings.Contains(s, "too many") {
		return true
	}
	if strings.Contains(s, "max_tokens") || strings.Contains(s, "token limit") || strings.Contains(s, "input too") {
		return true
	}
	if strings.Contains(s, "413") || strings.Contains(s, "context_length") || strings.Contains(s, "context window") {
		return true
	}
	return false
}

// contextTokensFor 取当前模型的上下文上限（档案缺失回 0，调用方走默认兜底）。
func (e *Engine) contextTokensFor(prov providers.Provider, model string) int {
	return providers.ContextLimit(prov, model)
}

// cutAnchorOK 判切点消息作为模型窗口首条之后的首块是否可见：assistant 若只剩 reasoning 类块，
// 三协议转换会整条丢弃，窗口退化成 user,user 相邻，严格网关会 400，故排除。
func cutAnchorOK(m domain.Message) bool {
	if m.Role != "assistant" {
		return true
	}
	for _, b := range m.Blocks {
		if b.Kind == "text" && strings.TrimSpace(b.Text) != "" {
			return true
		}
		if b.Kind == "toolcall" && b.Name != "" {
			return true
		}
	}
	return false
}

// legalCut 判全局下标 s 能否作为压缩切点（工具批次边界）：
// 非首非尾、非 tool 消息（否则尾部以孤儿 toolresult 开头）、非 compact 头块、配对不跨侧、锚点可见。
func legalCut(snap []domain.Message, s int) bool {
	if s <= 0 || s >= len(snap) {
		return false
	}
	if snap[s].Role == "tool" || isCompactOnly(snap[s]) {
		return false
	}
	return callResultSplit(snap, s) && cutAnchorOK(snap[s])
}

// findCompactSplit 找压缩切点（返回窗口内相对下标，0=不切）：切点必须落在工具批次边界
// （不切开 call/result、尾部首条不得为 tool/compact 头块、锚点可见），且前缀里至少有一条
// 非压缩头块的消息（否则只总结头块自身：条数不减、反复压缩）。切点检查基于完整 snap
// （含 win 前历史），与 applyCompactLocked 同口径（legalCut），避免两侧判断不一致。
// 末段超预算时只保留最后一个合法切点，保证每次压缩都有进展；全窗口在预算内时返回 0。
func findCompactSplit(snap []domain.Message, win, keepBudget int) int {
	msgs := snap[win:]
	if estimateThreadMsgs(msgs) <= keepBudget {
		return 0
	}
	starts := make([]int, 0, len(msgs))
	realBefore := false // 该点之前窗口内是否已有非压缩头块的真实消息
	for i := range msgs {
		if isCompactOnly(msgs[i]) {
			continue
		}
		if realBefore && legalCut(snap, win+i) {
			starts = append(starts, i)
		}
		realBefore = true
	}
	if len(starts) == 0 {
		return 0
	}
	// best 至少保留最后一个 turn：尾部独占超预算时也只压它前面的历史。
	best := len(starts) - 1
	acc := 0
	for k := len(starts) - 1; k >= 0; k-- {
		end := len(msgs)
		if k+1 < len(starts) {
			end = starts[k+1]
		}
		acc += estimateThreadMsgs(msgs[starts[k]:end])
		if acc > keepBudget {
			break
		}
		best = k
	}
	return starts[best]
}

// callResultSplit 判 s 处能否把消息分成两侧：配对的 toolcall 与 toolresult 必须同侧。
// 按出现顺序 FIFO 位置配对，不按 ID 集合全局匹配——textcall-N 等 ID 按轮重置会重复，
// 集合匹配会把后轮的配对误判成跨侧（永不压缩）；只有单侧的悬空 call / 孤儿 result 不算跨侧。
// 不复用 toolbatch.go 的 openToolBatchCalls：那问的是「流尾批次是否闭合」（只锚最后一条
// 带 toolcall 的 assistant、计数配对），这里问「整表能否在 s 处切开」，须按出现序逐对跨切点比对。
func callResultSplit(msgs []domain.Message, s int) bool {
	pending := map[string][]int{} // ToolID -> 未配对 call 所在消息下标（FIFO）
	for i, m := range msgs {
		for _, b := range m.Blocks {
			switch b.Kind {
			case "toolcall":
				pending[b.ToolID] = append(pending[b.ToolID], i)
			case "toolresult":
				q := pending[b.ToolID]
				if len(q) == 0 {
					continue
				}
				callIdx := q[0]
				pending[b.ToolID] = q[1:]
				if (callIdx < s) != (i < s) {
					return false
				}
			}
		}
	}
	return true
}

// renderCompactTranscript 把待压缩前缀渲染成总结输入：逐块封顶防单条巨输出撑爆总结请求，
// 再以总量闸兜底（compactTranscriptBudget）：依次降低封顶取首个达标结果；最小封顶仍超预算时
// 保留第一条消息（用户目标）+ omitted 标记 + 从最新端取能装下的后缀（按消息边界切，不切断块）。
func renderCompactTranscript(msgs []domain.Message) string {
	for _, capRunes := range []int{4000, 2000, 1000, 500, 200} {
		if out := renderCompactTranscriptWithCap(msgs, capRunes); textutil.EstimateTokens(out) <= compactTranscriptBudget {
			return out
		}
	}
	if len(msgs) == 0 {
		return ""
	}
	first := renderCompactTranscriptWithCap(msgs[:1], 200)
	firstLen := textutil.EstimateTokens(first)
	suffixStart := len(msgs)
	suffixLen := 0
	var suffixRev []string
	for i := len(msgs) - 1; i >= 1; i-- {
		part := renderCompactTranscriptWithCap(msgs[i:i+1], 200)
		partLen := textutil.EstimateTokens(part)
		omitted := i - 1
		markerLen := textutil.EstimateTokens(fmt.Sprintf("[...omitted %d earlier messages...]\n", omitted))
		if firstLen+markerLen+suffixLen+partLen > compactTranscriptBudget {
			break
		}
		suffixRev = append(suffixRev, part)
		suffixLen += partLen
		suffixStart = i
	}
	var sb strings.Builder
	sb.WriteString(first)
	if omitted := suffixStart - 1; omitted > 0 {
		sb.WriteString(fmt.Sprintf("[...omitted %d earlier messages...]\n", omitted))
	}
	for i := len(suffixRev) - 1; i >= 0; i-- {
		sb.WriteString(suffixRev[i])
	}
	out := sb.String()
	if textutil.EstimateTokens(out) > compactTranscriptBudget {
		// 仅第一条消息渲染本身就超预算时走到这里：按 rune 二分截断，保总量闸硬上限。
		return textutil.TruncHeadByTokens(out, compactTranscriptBudget)
	}
	return out
}

// renderCompactTranscriptWithCap 以 per-block 封顶 capRunes 渲染（toolcall Args 取半额，与旧 4000/2000 配比一致）。
func renderCompactTranscriptWithCap(msgs []domain.Message, capRunes int) string {
	var sb strings.Builder
	for _, m := range msgs {
		sb.WriteString("[" + m.Role + "]\n")
		for _, b := range m.Blocks {
			switch b.Kind {
			case "compact":
				// 链式压缩：前序摘要是正文的一部分，原样带入总结输入，防信息逐轮丢失。
				if b.Compact != nil && b.Compact.Mode == "snapshot" {
					sb.WriteString(fmt.Sprintf("[Prior snapshot: first %d messages archived]\n", b.Compact.Before))
					continue
				}
				t := textutil.TruncRunesWithSuffix(b.Text, capRunes, compactTruncSuffix)
				sb.WriteString("[Prior summary]\n")
				sb.WriteString(t)
				sb.WriteString("\n")
			case "text", "dispatch", "done":
				t := textutil.TruncRunesWithSuffix(b.Text, capRunes, compactTruncSuffix)
				sb.WriteString(t)
				sb.WriteString("\n")
			case "toolcall":
				sb.WriteString(fmt.Sprintf("Called %s %s\n", b.Name, textutil.TruncRunes(b.Args, capRunes/2)))
			case "toolresult":
				t := textutil.TruncRunesWithSuffix(b.Text, capRunes, compactTruncSuffix)
				if b.IsErr {
					sb.WriteString("[Tool error] ")
				} else {
					sb.WriteString("[Tool result] ")
				}
				sb.WriteString(t)
				sb.WriteString("\n")
			case "image":
				sb.WriteString("[Image attachment omitted]\n")
			default:
				if strings.TrimSpace(b.Text) != "" {
					sb.WriteString(textutil.TruncRunesWithSuffix(b.Text, capRunes, compactTruncSuffix))
					sb.WriteString("\n")
				}
			}
		}
	}
	return sb.String()
}

// snapshotMsgsLocked 取Thread消息快照与归档态（调用方须持有 e.mu）；不存在回 exists=false。
func (e *Engine) snapshotMsgsLocked(threadID string) (snap []domain.Message, archived bool, exists bool) {
	h, ok := e.convLocked(threadID)
	if !ok {
		return nil, false, false
	}
	return append([]domain.Message(nil), (*h.msgs)...), *h.status == domain.StatusArchived, true
}

// isCompactOnly 判压缩块独占的 user 消息（与前端 segSplit.isCompactOnly 同口径）。
func isCompactOnly(m domain.Message) bool {
	if m.Role != "user" || len(m.Blocks) == 0 {
		return false
	}
	for _, b := range m.Blocks {
		if b.Kind != "compact" {
			return false
		}
	}
	return true
}

// windowStart 返回模型可见窗口起点（全局下标）：最后一个带有效 KeptFrom 的压缩块记下的
// 保留尾部首条下标（流 append-only 故下标恒稳）。块缺 KeptFrom 或该下标越界即视为无窗口信息，
// 忽略该块继续往前找；一个有效块也没有就回 0（整个流都可见）。
// 压缩只追加压缩块、不删旧消息（旧消息留作展示历史），故模型窗口必须由这里切出来。
func windowStart(msgs []domain.Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if !isCompactOnly(msgs[i]) {
			continue
		}
		if ci := msgs[i].Blocks[0].Compact; ci != nil && ci.KeptFrom > 0 && ci.KeptFrom <= i {
			return ci.KeptFrom
		}
	}
	return 0
}

// modelMsgs 返回模型可见窗口的消息（拼请求用）：取流尾窗口 msgs[windowStart:]，
// 并把窗口内的压缩块按序提到最前——摘要要在它所总结的历史之前。
// 展示流顺序不动：压缩块就留在它发生的位置（当时流尾），之后的新消息接在它后面。
func modelMsgs(msgs []domain.Message) []domain.Message {
	win := msgs[windowStart(msgs):]
	heads := make([]domain.Message, 0, 1)
	out := make([]domain.Message, 0, len(win))
	for _, m := range win {
		if isCompactOnly(m) {
			heads = append(heads, m)
			continue
		}
		out = append(out, m)
	}
	return append(heads, out...)
}

// applyCompactLocked 把压缩块追加到当时流尾并只追加落盘：原流（含展示历史与保留尾部）原样 +
// 总结期间新落盘的消息（appended）+ 压缩块（本次追加的最后一条，即它真正发生的那一刻）。
// 压缩块不插进历史、不前移后移：块永远留在它发生的那一刻（当时流尾），之后的新消息接在它后面。
// 模型窗口仍由头块 KeptFrom 切出（windowStart），窗口内的压缩块拼请求时提到最前（modelMsgs），
// 故 head 改落在 appended 之后不影响请求顺序：[摘要, 保留尾部..., 期间新增...]。
// 调用方须持有 e.mu；snap 为操作前快照、keptFrom 为保留尾部首条的全局下标（模型窗口起点）。
// 返回 (before, after)：模型窗口压缩前后条数（与头块 Compact.Before/After 同口径）；
// 失败按旧口径回值——归档 (len(snap), len(snap))、不存在 (len(snap), 0)、追加失败 (before, 0)，错误文案与旧两段逐字一致。
func (e *Engine) applyCompactLocked(threadID string, snap []domain.Message, keptFrom int, head domain.Message) (int, int, error) {
	// 压缩块元数据是模型窗口的真源（KeptFrom），缺了会把窗口错切到块自身：宁可报错也不落盘。
	if len(head.Blocks) == 0 || head.Blocks[0].Kind != "compact" || head.Blocks[0].Compact == nil {
		return len(snap), 0, fmt.Errorf("压缩块缺少 Compact 元数据")
	}
	// local/新 soft 必须指向已落盘的有效版本化归档，绝不落“指向丢失产物”的头块。
	if ci := head.Blocks[0].Compact; ci.ArchivePath != "" || ci.Mode == "local" {
		if ci.ArchivePath == "" || ci.Version != domain.CompactArchiveVersion {
			return len(snap), 0, fmt.Errorf("%w: 压缩块归档元数据缺失或版本不符", errArchiveArtifact)
		}
		if _, err := e.loadArchiveLocked(threadID, ci.ArchivePath); err != nil {
			return len(snap), 0, err
		}
	}
	// 保留尾部必须起于工具批次边界（legalCut，与 findCompactSplit 同一谓词）：模型窗口从它起，
	// 首条不得为 tool/compact 头块、配对不得跨侧、锚点可见。切分算法已保证，这里做最后一道硬校验，坏了宁可报错也不落盘。
	if keptFrom <= 0 || keptFrom >= len(snap) || !legalCut(snap, keptFrom) {
		return len(snap), 0, fmt.Errorf("压缩保留起点不在工具批次边界（keptFrom=%d）", keptFrom)
	}
	h, ok := e.convLocked(threadID)
	if !ok {
		return len(snap), 0, fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	if *h.status == domain.StatusArchived {
		if h.isSub {
			return len(snap), len(snap), fmt.Errorf("SubThread %s 已归档，跳过压缩%w", threadID, apicontract.ErrConflict)
		}
		return len(snap), len(snap), fmt.Errorf("Thread %s 已归档，跳过压缩%w", threadID, apicontract.ErrConflict)
	}
	cur := *h.msgs
	// 总结/快照窗口内新增的消息（steer/done）留在压缩块之前：块落在它真正发生的那一刻（当时流尾）。
	var appended []domain.Message
	if len(cur) > len(snap) {
		appended = append([]domain.Message(nil), cur[len(snap):]...)
	}
	// 窗口口径：压缩前 = 上一保留起点起（含）到流尾，压缩后 = 保留尾部 + 新头块 + 窗口内新增。
	// 展示前缀不计入，防“11→5 条”被历史总条数污染。
	before := len(cur) - windowStart(cur)
	after := 1 + (len(snap) - keptFrom) + len(appended)
	// 元数据写在头块副本上：追加失败时连入参头块都不被污染。
	ci := *head.Blocks[0].Compact
	ci.Before, ci.After, ci.KeptFrom = before, after, keptFrom
	blocks := append([]domain.Block(nil), head.Blocks...)
	blocks[0].Compact = &ci
	head.Blocks = blocks
	next := make([]domain.Message, 0, len(snap)+len(appended)+1)
	next = append(next, snap...)
	next = append(next, appended...)
	next = append(next, head)
	// 内存与落盘同一提交点：只追加 next 尚未落盘的尾部（正常就是这条压缩块，带尾部探针与失败回滚），
	// 追加成功（persisted 同处推进）后才提交 *h.msgs。先改内存再追加会让失败后
	// “内存已压缩、盘上还是旧流”错位：下一次 save 追加的尾部是相隔错位的下一段，
	// 压缩头块与窗口起点从此对不上。
	if err := e.persistTailLocked(threadID, next); err != nil {
		slog.Warn("压缩追加落盘失败", "thread", threadID, "err", logging.ErrText(err, 200))
		return before, 0, err
	}
	*h.msgs = next
	// 窗口已收缩：旧真值作废，清零等下轮 usage 真值，避免容量树显示压缩前旧高水位。
	if t, ok := e.threads[threadID]; ok {
		t.LastInputTokens = 0
	} else if s, ok := e.subThreads[threadID]; ok {
		s.LastInputTokens = 0
	}
	h.save()
	return before, after, nil
}

// compactPreflight 是两条压缩路径共用的前置：快照校验 → 切点计算 → 规范源继承/序列化。
// 调用方须持有 threadLock，e.mu 只短持快照与源构造；返回 (快照, 保留起点, 规范源, 累计省略字符数)。
func (e *Engine) compactPreflight(threadID string, keepBudget int) ([]domain.Message, int, string, int, error) {
	e.mu.Lock()
	snap, archived, exists := e.snapshotMsgsLocked(threadID)
	e.mu.Unlock()
	if !exists {
		return nil, 0, "", 0, fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	if archived {
		return nil, 0, "", 0, fmt.Errorf("Thread %s 已归档，跳过压缩%w", threadID, apicontract.ErrConflict)
	}
	win := windowStart(snap)
	split := findCompactSplit(snap, win, keepBudget)
	if split <= 0 {
		return nil, 0, "", 0, fmt.Errorf("消息过少或尾部过大，无需压缩")
	}
	keptFrom := win + split
	e.mu.Lock()
	source, truncated, err := e.buildArchiveSourceLocked(threadID, snap, win, keptFrom)
	e.mu.Unlock()
	if err != nil {
		return nil, 0, "", 0, err
	}
	return snap, keptFrom, source, truncated, nil
}

// finishCompactLocked 是两条压缩路径共用的收口：压缩头块构造（摘要来源差异由调用方给 text/mode）
// → 追加落盘（失败清孤儿归档）→ bump/落盘 meta → 发事件。
// 调用方须持有 threadLock 与 e.mu；archiveName 为本轮已落盘的归档名。
func (e *Engine) finishCompactLocked(threadID string, snap []domain.Message, keptFrom int,
	archive domain.CompactArchive, archiveName, mode, text string, notice func(before, after int) string) error {
	compactMsg := stampMsg(domain.Message{
		Role: "user",
		Blocks: []domain.Block{{Kind: "compact", Text: text,
			Compact: &domain.CompactInfo{
				Mode:         mode,
				At:           time.Now().UTC().Format(time.RFC3339),
				ArchivePath:  archiveName,
				Version:      domain.CompactArchiveVersion,
				Frames:       len(archive.Frames),
				OmittedChars: archive.TruncatedChars + archive.OmittedMiddleChars,
			}}},
	})
	before, after, err := e.applyCompactLocked(threadID, snap, keptFrom, compactMsg)
	if err != nil {
		// 流尾追加失败（归档/消失/落盘回滚）：清理刚落盘的孤儿归档，不留悬空产物。
		e.removeArchiveLocked(threadID, archiveName)
		return err
	}
	slog.Info("compact 已压缩", "thread", threadID, "mode", mode, "before", before,
		"keptFrom", keptFrom, "after", after, "frames", len(archive.Frames), "storeDir", e.storeDir != "")
	// 压缩是持久变更：先 bump 版本 → 落盘 meta（rev 随盘）→ 再发事件，
	// 确保客户端收到本轮任何事件时盘上 rev 已推进（EventTaskUpdated 与 EventThreadCompacted 同侧）。
	baseRev, rev := e.bumpRevSaveLocked(threadID)
	e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID, Payload: notice(before, after)})
	e.bus.Publish(events.Event{Type: events.EventThreadCompacted, ThreadID: threadID, Payload: after, Rev: rev, BaseRev: baseRev})
	return nil
}

// compactNow 执行显式 /compact soft 的 LLM 摘要压缩（自动阈值/溢出默认走 compactLocalNow，不调用 LLM）。
// 总结输入先继承已有有效归档的 canonical source（重复压缩/soft 不丢之前上下文），
// 摘要完成后同样写版本化归档（Mode=soft）再追加压缩块：后续本地压缩可继续继承此源。
// 切分点只决定保留尾部（模型窗口起点），总结输入与保留尾部都只看模型窗口（windowStart 之后）；
// 窗口外的旧消息留作展示历史不动，压缩块追加在流尾（压缩发生的那一刻）。
// 调用方须持有 threadLock（runLoop 全程持有），e.mu 只短持快照/落盘，LLM 总结在锁外。
// steer 在总结窗口追加的消息按 append-only 合并，不丢；wakeParent 的 done 只入 WakeQueue 不进消息流，无须合并。
// taskID 只用于压缩进度事件的归属；摘要增量以 compact_progress 直发前端做可视化，结束时以 compact_progress_done 清除。
func (e *Engine) compactNow(ctx context.Context, threadID, taskID string, prov providers.Provider, model string, keepBudget int, mode string) error {
	ctx = logging.WithThread(ctx, threadID, taskID)
	if mode != "soft" {
		mode = "auto"
	}
	snap, keptFrom, source, truncated, err := e.compactPreflight(threadID, keepBudget)
	if err != nil {
		return err
	}
	transcript := boundArchiveTranscript(source, compactTranscriptBudget)
	if strings.TrimSpace(transcript) == "" {
		return fmt.Errorf("待压缩内容为空")
	}
	if prov == nil {
		return fmt.Errorf("无 provider，跳过压缩")
	}
	// 至此确认要真跑总结：开一段可中断的压缩进度流。仅走事件总线，不进正式历史/落盘。
	emitProgress := func(text string) {
		e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID, TaskID: taskID,
			Payload: providers.StreamEvent{Type: providers.CompactProgress, Text: text}})
	}
	emitProgress("正在压缩历史上下文…\n")
	defer func() {
		// 总结成功/失败都清进度块：失败只 warn 不崩主流程，前端不留悬挂“压缩中”。
		e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID, TaskID: taskID,
			Payload: providers.StreamEvent{Type: providers.CompactProgressDone}})
	}()
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	sumMsg, err := prov.Stream(sctx, providers.ChatReq{
		Model: model,
		Messages: []providers.Message{
			{Role: "system", Blocks: []providers.Block{{Kind: "text", Text: "You are a Thread compressor. Summarize the following history in English, preserving: user goals, key decisions, completed work, todos, important file paths, errors and fixes. Output only the summary body, no small talk, max 2000 words."}}},
			{Role: "user", Blocks: []providers.Block{{Kind: "text", Text: transcript}}},
		},
		MaxTokens: compactSummaryBudget,
		// 压缩总结不需要思考：显式 off，避免空强度回落档案首档（判官同理）。
		ThinkingEffort: "off",
	}, func(ev providers.StreamEvent) {
		// 压缩器只出正文：把 text_delta 原样转成进度增量；usage/工具等无关增量忽略。
		if ev.Type == "text_delta" && ev.Text != "" {
			emitProgress(ev.Text)
		}
	})
	if err != nil {
		return fmt.Errorf("压缩总结失败: %w", err)
	}
	summary := strings.TrimSpace(sumMsg.Text())
	if summary == "" {
		return fmt.Errorf("压缩总结为空")
	}
	fullSource, dropped := domain.AppendArchiveSource(source, "[LLM compact summary]\n"+summary, domain.CompactMaxSourceRunes)
	truncated += dropped
	archive := domain.BuildCompactArchive(fullSource, truncated, mode)
	e.mu.Lock()
	name, err := e.saveArchiveLocked(threadID, archive)
	e.mu.Unlock()
	if err != nil {
		return fmt.Errorf("soft 归档落盘失败: %w", err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	notice := func(before, after int) string {
		if mode == "soft" {
			return fmt.Sprintf("已手动压缩（%d→%d 条），摘要已保留，可继续对话", before, after)
		}
		return fmt.Sprintf("历史过长已自动压缩（%d→%d 条），摘要已保留，可继续对话", before, after)
	}
	return e.finishCompactLocked(threadID, snap, keptFrom, archive, name, mode, summary, notice)
}

// ensureCompacted turn 内自触发：只认上一轮 usage 真值（无真值不压，靠溢出 force 兜底；首轮真值由持久化 LastInputTokens 播种），
// 压完重建请求。默认一律走本地归档（compactLocalNow），自动失败绝不调用 soft；
// force=true 跳过阈值门槛（provider 已报 context 溢出时用），与阈值路径共用同一 keep 预算来源。
// 返回 (新请求, 是否压缩, 错误)：普通无进展只 warn 返回原请求；归档产物缺失/损坏或重建失败
// 必须回 error 让 turn 显式失败，不静默带着缺失上下文继续。
func (e *Engine) ensureCompacted(ctx context.Context, threadID, taskID string, prov providers.Provider, model string, req *providers.ChatReq, lastInput int, force bool) (*providers.ChatReq, bool, error) {
	threshold := compactThreshold(e.contextTokensFor(prov, model))
	if !force && lastInput < threshold {
		return req, false, nil
	}
	slog.Info("auto-compact 触发", "thread", threadID, "threshold", threshold, "lastInput", lastInput, "force", force)
	if err := e.compactLocalNow(ctx, threadID, prov, model, compactKeepBudget(threshold)); err != nil {
		slog.Warn("auto-compact 跳过", "thread", threadID, "err", logging.ErrText(err, 200))
		if errors.Is(err, errArchiveArtifact) {
			return nil, false, err
		}
		return req, false, nil
	}
	rebuilt, err := e.buildReqErr(threadID)
	if err != nil {
		return nil, false, err
	}
	if rebuilt != nil {
		return rebuilt, true, nil
	}
	return req, true, nil
}
