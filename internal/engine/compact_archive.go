package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xcrong/tree/internal/apicontract"
	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/textutil"
)

// errArchiveArtifact 标记压缩归档产物缺失/损坏/版本不兼容：这类失败必须显式上抛，
// 不得静默跳过后继续成功（丢失产物不可静默成功）。
var errArchiveArtifact = errors.New("压缩归档产物缺失或损坏")

// archiveReqBudget 是单次模型请求内多个归档块共享的展开预算（帧与文本按 token 计）。
type archiveReqBudget struct {
	frames      int
	bytes       int
	frameTokens int
	textTokens  int
}

func newArchiveReqBudget() *archiveReqBudget {
	return &archiveReqBudget{
		frames:      domain.CompactRequestMaxFrames,
		bytes:       domain.CompactRequestMaxFrameBytes,
		frameTokens: domain.CompactRequestMaxFrameTokens,
		textTokens:  domain.CompactRequestMaxTextTokens,
	}
}

// saveArchiveLocked 保存版本化归档；storeDir 为空时落内存（headless 单测），
// storeDir 非空一律落盘。调用方须持有 e.mu。
func (e *Engine) saveArchiveLocked(threadID string, a domain.CompactArchive) (string, error) {
	dir := e.storeDir
	if dir == "" {
		if e.memArchives == nil {
			e.memArchives = map[string]domain.CompactArchive{}
		}
		name := fmt.Sprintf("compact-mem-%d.json", len(e.memArchives)+1)
		e.memArchives[name] = a
		return name, nil
	}
	name, _, err := domain.SaveCompactArchive(dir, threadID, a)
	return name, err
}

// loadArchiveLocked 严格读取版本化归档；缺失/损坏/版本不符均包 errArchiveArtifact。
// storeDir 非空时绝不回落内存，调用方须持有 e.mu。
func (e *Engine) loadArchiveLocked(threadID, name string) (domain.CompactArchive, error) {
	if name == "" {
		return domain.CompactArchive{}, fmt.Errorf("%w: 空归档路径", errArchiveArtifact)
	}
	if e.storeDir != "" {
		a, err := domain.LoadCompactArchive(e.storeDir, threadID, name)
		if err != nil {
			return domain.CompactArchive{}, fmt.Errorf("%w: %v", errArchiveArtifact, err)
		}
		return a, nil
	}
	a, ok := e.memArchives[name]
	if !ok || a.Version != domain.CompactArchiveVersion || a.Source == "" {
		return domain.CompactArchive{}, fmt.Errorf("%w: 内存归档 %s 不存在或版本不符", errArchiveArtifact, name)
	}
	return a, nil
}

// removeArchiveLocked 在追加压缩块失败时清理刚生成的孤儿归档（best-effort，失败只 warn）；
// 调用方须持有 e.mu。
func (e *Engine) removeArchiveLocked(threadID, name string) {
	if name == "" {
		return
	}
	if e.storeDir == "" {
		delete(e.memArchives, name)
		return
	}
	sd, err := domain.ThreadSnapshotDir(e.storeDir, threadID)
	if err != nil {
		return
	}
	if err := os.Remove(filepath.Join(sd, name)); err != nil && !os.IsNotExist(err) {
		slog.Warn("孤儿归档清理失败", "thread", threadID, "archive", name, "err", logging.ErrText(err, 200))
	}
}

// serializeArchiveMessage 把一条消息序列化为规范源的带作用域行文本（oldest→newest）。
// 思考原文不进归档（避免回传触发推理分类器），摘要按助手正文归档；每块单列封顶防单条巨输出。
func serializeArchiveMessage(m domain.Message, capRunes int) string {
	var sb strings.Builder
	role := m.Role
	if role == "" {
		role = "user"
	}
	for _, b := range m.Blocks {
		switch b.Kind {
		case "compact":
			// 有归档的压缩块由调用方先继承其 Source；此处只兜底旧摘要/快照。
			if b.Compact != nil && b.Compact.ArchivePath == "" {
				sb.WriteString("[Prior compaction] ")
				sb.WriteString(truncArchiveRunes(providers.CompactPromptText(b), capRunes))
				sb.WriteByte('\n')
			}
		case "toolcall":
			sb.WriteString("¶call:")
			sb.WriteString(b.Name)
			sb.WriteByte('(')
			sb.WriteString(truncArchiveRunes(b.Args, capRunes/2))
			sb.WriteString(")\n")
		case "toolresult":
			sb.WriteString("<out>")
			if b.IsErr {
				sb.WriteString("[error] ")
			}
			sb.WriteString(truncArchiveRunes(b.Text, capRunes))
			sb.WriteString("</out>\n")
		case "reasoning", "reasoning_encrypted":
			// 不回传原文思考。
		case "image":
			sb.WriteString("[Image attachment omitted]\n")
		default:
			t := truncArchiveRunes(b.Text, capRunes)
			if strings.TrimSpace(t) == "" {
				continue
			}
			label := "¶ai:"
			if role == "user" {
				label = "¶user:"
			} else if role == "tool" {
				label = "[tool] "
			}
			sb.WriteString(label)
			sb.WriteString(t)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

func truncArchiveRunes(s string, capRunes int) string {
	if capRunes <= 0 || utf8.RuneCountInString(s) <= capRunes {
		return s
	}
	return textutil.HeadRunes(s, capRunes) + "\n[...truncated...]"
}

// buildArchiveSourceLocked 按时间序构造本轮规范源：从窗口内最后一个版本化归档继承累计
// Source（它已包含更早归档，只继承一次以免重复），再序列化从窗口起点到切点之间的真实消息；
// 窗口内更早的归档头块不再逐块拼接，旧 auto/soft/snapshot 无归档数据仍按 CompactPromptText 兜底。
// 调用方须持有 e.mu；snap 为操作前快照，win/keptFrom 为全局下标；返回 (规范源, 累计省略字符数, 错误)。
func (e *Engine) buildArchiveSourceLocked(threadID string, snap []domain.Message, win, keptFrom int) (string, int, error) {
	if win < 0 || keptFrom < win || keptFrom > len(snap) {
		return "", 0, fmt.Errorf("归档切点越界：win=%d keptFrom=%d len=%d", win, keptFrom, len(snap))
	}
	var base string
	truncated := 0
	// 连续压缩时旧 marker 留在模型窗口内（新切点常落在它之前）：只扫 [win:keptFrom]
	// 会漏掉旧归档；取窗口内最后一个带归档的压缩块作累计基源。
	for i := len(snap) - 1; i >= win; i-- {
		if !isCompactOnly(snap[i]) || snap[i].Blocks[0].Compact == nil || snap[i].Blocks[0].Compact.ArchivePath == "" {
			continue
		}
		a, err := e.loadArchiveLocked(threadID, snap[i].Blocks[0].Compact.ArchivePath)
		if err != nil {
			return "", 0, err
		}
		base = a.Source
		truncated = a.TruncatedChars + a.OmittedMiddleChars
		break
	}
	var buf strings.Builder
	for _, m := range snap[win:keptFrom] {
		// 有归档的历史压缩块已被累计基源覆盖，重复拼接会让前次归档出现多次且乱序。
		if isCompactOnly(m) && m.Blocks[0].Compact != nil && m.Blocks[0].Compact.ArchivePath != "" {
			continue
		}
		buf.WriteString(serializeArchiveMessage(m, 4000))
	}
	source, dropped := domain.AppendArchiveSource(base, buf.String(), domain.CompactMaxSourceRunes)
	return source, truncated + dropped, nil
}

// expandArchiveBlocks 在构造模型请求时把 local/新 soft 归档按视觉能力展开成 providers.Block：
// 未显式声明 vision 的模型只拿有界文本视图并附明确省略提示；显式 vision 模型才可能附加
// 受帧数/字节/token 预算约束的本地渲染 PNG 帧，尾部仍原样由 buildReq 追加。
func (e *Engine) expandArchiveBlocks(threadID string, b domain.Block, vision bool, budget *archiveReqBudget) ([]providers.Block, error) {
	ci := b.Compact
	if ci == nil || ci.ArchivePath == "" {
		return []providers.Block{{Kind: "text", Text: providers.CompactPromptText(b)}}, nil
	}
	e.mu.Lock()
	a, err := e.loadArchiveLocked(threadID, ci.ArchivePath)
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := []providers.Block{}
	if ci.Mode == "soft" && strings.TrimSpace(b.Text) != "" {
		out = append(out, providers.Block{Kind: "text", Text: "[LLM compact summary]\n" + b.Text + "\n"})
	}
	// 同一请求内多个归档块共享预算：文本额度耗尽时明确提示省略，避免请求体失控。
	if budget.textTokens <= 0 {
		out = append(out, providers.Block{Kind: "text", Text: "[Local history archive omitted: per-request archive budget exhausted; earlier content remains in the persisted archive]"})
		return out, nil
	}
	headline := fmt.Sprintf("[Local history archive v%d: %d kept chars, %d frames, %d omitted chars; oldest→newest, recent tail follows verbatim]",
		a.Version, a.TotalChars, len(a.Frames), a.TruncatedChars+a.OmittedMiddleChars)

	// 视觉模型且确有可用帧：文本头 + 图像帧 + 文本尾，省略均由明确提示交代。
	frames, omittedFrames, omittedBytes := a.RenderedFrameView(budget.frames, budget.bytes, budget.frameTokens)
	if vision && len(frames) > 0 {
		budget.frames -= len(frames)
		// 图像帧的 data URL 字节与保守 token 计入请求预算。
		for _, f := range frames {
			budget.bytes -= len(f.DataURL())
			budget.frameTokens -= f.Tokens
		}
		textBudget := budget.textTokens
		head, tail, textOmitted := domain.ArchiveTextEdges(a, textBudget)
		budget.textTokens = 0 // 文本额度已用于本归档首尖锐
		var sb strings.Builder
		sb.WriteString(headline)
		sb.WriteByte('\n')
		sb.WriteString(head)
		if a.TruncatedChars+a.OmittedMiddleChars > 0 || omittedFrames > 0 || textOmitted > 0 {
			fmt.Fprintf(&sb, "\n[...%d archived chars omitted (%d image frames unavailable or dropped by request budget; %d bytes of frame data omitted); re-read workspace for exact details...]\n",
				a.TruncatedChars+a.OmittedMiddleChars+textOmitted, omittedFrames, omittedBytes)
		}
		if a.RenderNote != "" {
			sb.WriteString("[Archive render note: " + a.RenderNote + "]\n")
		}
		out = append(out, providers.Block{Kind: "text", Text: sb.String()})
		for _, f := range frames {
			out = append(out, providers.Block{Kind: "image", Name: "compact-frame", Args: f.DataURL()})
		}
		if strings.TrimSpace(tail) != "" {
			out = append(out, providers.Block{Kind: "text", Text: tail})
		}
		return out, nil
	}
	// 未知/文本模型（或帧不可用）：有界文本视图 + 明确省略提示，绝不附带图像块。
	view, _ := a.TextView(budget.textTokens)
	budget.textTokens = 0 // 本请求后续归档块不再重复给文本额度（保留最新尾部由 buildReq 原样追加）
	if !vision {
		view = strings.Replace(view, "(text-only/unknown vision view)", "(text-only/unknown vision model; image frames not attached)", 1)
	} else if len(a.Frames) == 0 {
		view = strings.Replace(view, "(text-only/unknown vision view)", "(image frames unavailable: "+a.RenderNote+")", 1)
	} else if vision {
		view = strings.Replace(view, "(text-only/unknown vision view)", "(image frames exceeded per-request frame budget; bounded text view used)", 1)
	}
	out = append(out, providers.Block{Kind: "text", Text: headline + "\n" + view})
	return out, nil
}

// boundArchiveTranscript 把规范源按 token 预算封顶（保首条目标 + 最新段 + 明确省略标记），
// 供 /compact soft 的 LLM 摘要输入使用。
func boundArchiveTranscript(source string, budgetTokens int) string {
	if estimateTextTokens(source) <= budgetTokens {
		return source
	}
	runes := []rune(source)
	head := string(runes[:min(len(runes)/6, 2000)])
	tailStart := len(runes) - min(len(runes)*2/3, len(runes)-len([]rune(head)))
	tail := string(runes[tailStart:])
	marker := fmt.Sprintf("[...omitted %d chars of earlier archived history...]\n", len(runes)-len([]rune(head))-len([]rune(tail)))
	out := head + marker + tail
	// 仍超预算时按 rune 二分硬截断，保总量闸。
	if estimateTextTokens(out) > budgetTokens {
		lo, hi := 0, utf8.RuneCountInString(out)
		for lo < hi {
			mid := (lo + hi + 1) / 2
			if estimateTextTokens(textutil.HeadRunes(out, mid)) <= budgetTokens {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		out = textutil.HeadRunes(out, lo)
	}
	return out
}

// compactLocalNow 默认本地压缩：快照→规范源继承/序列化→版本化归档落盘→流尾追加压缩块。
// 全程不调用 LLM；前序归档缺失即显式报错，不静默丢弃上下文。
// 调用方须持有 Thread 锁，e.mu 只短持快照/落盘。
func (e *Engine) compactLocalNow(ctx context.Context, threadID string, prov providers.Provider, model string, keepBudget int) error {
	_ = prov
	_ = model
	ctx = logging.WithThread(ctx, threadID, "")
	e.mu.Lock()
	snap, archived, exists := e.snapshotMsgsLocked(threadID)
	storeDir := e.storeDir
	e.mu.Unlock()
	if !exists {
		return fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
	}
	if archived {
		return fmt.Errorf("Thread %s 已归档，跳过压缩%w", threadID, apicontract.ErrConflict)
	}
	win := windowStart(snap)
	split := findCompactSplit(snap, win, keepBudget)
	if split <= 0 {
		return fmt.Errorf("消息过少或尾部过大，无需压缩")
	}
	e.mu.Lock()
	source, truncated, err := e.buildArchiveSourceLocked(threadID, snap, win, win+split)
	if err != nil {
		e.mu.Unlock()
		return err
	}
	if strings.TrimSpace(source) == "" {
		e.mu.Unlock()
		return fmt.Errorf("待压缩内容为空")
	}
	archive := domain.BuildCompactArchive(source, truncated, "local")
	name, err := e.saveArchiveLocked(threadID, archive)
	e.mu.Unlock()
	if err != nil {
		return fmt.Errorf("本地归档落盘失败: %w", err)
	}
	compactMsg := stampMsg(domain.Message{
		Role: "user",
		Blocks: []domain.Block{{Kind: "compact",
			Text: fmt.Sprintf("本地归档：%d 字符历史，%d 个图像帧，%d 字符显式省略", archive.TotalChars, len(archive.Frames), archive.TruncatedChars+archive.OmittedMiddleChars),
			Compact: &domain.CompactInfo{
				Mode:         "local",
				At:           time.Now().UTC().Format(time.RFC3339),
				ArchivePath:  name,
				Version:      domain.CompactArchiveVersion,
				Frames:       len(archive.Frames),
				OmittedChars: archive.TruncatedChars + archive.OmittedMiddleChars,
			}}},
	})
	e.mu.Lock()
	defer e.mu.Unlock()
	before, after, err := e.applyCompactLocked(threadID, snap, win+split, compactMsg)
	if err != nil {
		// 流尾追加失败（归档/消失/落盘回滚）：清理刚落盘的孤儿归档，不留悬空产物。
		e.removeArchiveLocked(threadID, name)
		return err
	}
	slog.Info("本地 compact 已归档", "thread", threadID, "mode", "local", "before", before, "keptFrom", win+split,
		"after", after, "frames", len(archive.Frames), "storeDir", storeDir != "")
	baseRev, rev := e.bumpRevSaveLocked(threadID)
	e.bus.Publish(events.Event{Type: events.EventTaskUpdated, ThreadID: threadID,
		Payload: fmt.Sprintf("本地归档完成（%d→%d 条，无 LLM），近期尾部原样保留", before, after)})
	e.bus.Publish(events.Event{Type: events.EventThreadCompacted, ThreadID: threadID, Payload: after, Rev: rev, BaseRev: baseRev})
	return nil
}
