// Package domain 的本地快照压缩归档：持久化「有版本的 canonical source + 本地渲染的 PNG 帧」。
// 完全本地、不调用 LLM：把被切掉的历史序列化成规范文本源，按单字体渲染成位图帧，
// 近期尾部仍原样留在消息流里。模型请求构造时按模型是否显式声明视觉能力展开：
// 未声明/文本模型只拿有界文本视图并附明确省略提示，显式视觉模型才可能拿图像帧。
package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// CompactArchiveVersion 是本地归档格式版本：不兼容版本一律拒绝读取，不静默降级。
const CompactArchiveVersion = 1

// 帧几何与全局预算（本地渲染与请求展开共用；图像帧只用于显式声明视觉能力的模型）。
const (
	compactFrameCols       = 96
	compactFrameRows       = 48
	compactCellW           = 16
	compactCellH           = 32
	compactFrameMinH       = 64 // 视觉处理器常拒小于 64px 高的图（与 OMP snapcompact 同口径）
	compactTextEdgeFrames  = 1  // 文本视图保留首尾各一帧容量的原文
	compactMaxFallbackRate = 0.05

	// 归档生成预算
	CompactMaxFrames           = 24
	CompactMaxFrameBase64Bytes = 1_500_000
	CompactMaxFrameTokens      = 40_000
	CompactMaxSourceRunes      = 120_000
	CompactTextViewMaxTokens   = 16_000
	// 单次模型请求展开预算（可跨多个归档块共享）
	CompactRequestMaxFrames           = 16
	CompactRequestMaxFrameBytes       = 1_200_000
	CompactRequestMaxFrameTokens      = 32_000
	CompactRequestMaxTextTokens       = 16_000
	compactNewlineGlyph          rune = '\u2588'
	compactFrameTokenOverhead         = 200
	compactFrameTokenCap              = 4000
)

// CompactFrame 是一页本地渲染的位图归档。Data 为纯 base64 PNG（无 data: 前缀）。
type CompactFrame struct {
	Data   string `json:"data"`
	MIME   string `json:"mimeType"`
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
	Chars  int    `json:"chars"`
	Tokens int    `json:"tokens"`
}

// DataURL 拼成三协议 image 块可直接消费的 data URL。
func (f CompactFrame) DataURL() string { return "data:" + f.MIME + ";base64," + f.Data }

// CompactArchive 是版本化持久化归档：Source 为唯一规范文本源（oldest→newest，
// 重复压缩时在其上累积），Frames 为其中间段按单字体本地渲染出的有序图像帧，
// 两端 HeadRunes/TailRunes 个字符保留原文不栅格化。
type CompactArchive struct {
	Version            int            `json:"version"`
	Mode               string         `json:"mode"`
	CreatedAt          string         `json:"createdAt"`
	Source             string         `json:"source"`
	SourceSHA256       string         `json:"sourceSha256"`
	HeadRunes          int            `json:"headRunes"`
	TailRunes          int            `json:"tailRunes"`
	TotalChars         int            `json:"totalChars"`
	TruncatedChars     int            `json:"truncatedChars"`
	OmittedMiddleChars int            `json:"omittedMiddleChars"`
	FrameTokenEstimate int            `json:"frameTokenEstimate"`
	RenderNote         string         `json:"renderNote,omitempty"`
	Frames             []CompactFrame `json:"frames,omitempty"`
}

// sourceChecksum 返回规范文本源的校验和（读取时核验防静默损坏）。
func sourceChecksum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// AppendArchiveSource 把新增序列化文本追加到规范源并按 maxRunes 有界收敛。
// 超限时保留最旧头部（用户目标）与最新尾部，中间明确插入省略标记，返回累计丢弃字符数。
func AppendArchiveSource(prev, added string, maxRunes int) (string, int) {
	combined := strings.TrimRight(prev, "\n")
	if added != "" {
		if combined != "" {
			combined += "\n"
		}
		combined += added
	}
	if maxRunes <= 0 {
		return combined, 0
	}
	runes := []rune(combined)
	if len(runes) <= maxRunes {
		return combined, 0
	}
	headLen := maxRunes / 3
	tailLen := maxRunes - headLen
	if tailLen > len(runes)/2 {
		tailLen = len(runes) / 2
		headLen = maxRunes - tailLen
	}
	head := string(runes[:headLen])
	tail := string(runes[len(runes)-tailLen:])
	marker := fmt.Sprintf("\n[...omitted %d chars of earlier archived history...]\n", len(runes)-headLen-tailLen)
	return head + marker + tail, len(runes) - headLen - tailLen
}

// BuildCompactArchive 从规范源构造版本化归档：渲染中间段帧、记录文本边界与显式省略计数。
// prevTruncated 为前序归档累计丢弃的字符数（链式压缩不丢旧账）。
func BuildCompactArchive(source string, prevTruncated int, mode string) CompactArchive {
	runes := []rune(source)
	edgeCap := compactTextEdgeFrames * compactFrameCols * compactFrameRows
	a := CompactArchive{
		Version:        CompactArchiveVersion,
		Mode:           mode,
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
		Source:         source,
		SourceSHA256:   sourceChecksum(source),
		HeadRunes:      len(runes),
		TotalChars:     len(runes),
		TruncatedChars: prevTruncated,
	}
	if len(runes) <= 2*edgeCap {
		return a
	}
	a.HeadRunes = edgeCap
	a.TailRunes = edgeCap
	middle := string(runes[edgeCap : len(runes)-edgeCap])
	frames, omitted, note := renderArchiveFrames(middle)
	a.Frames = frames
	a.OmittedMiddleChars = omitted
	a.RenderNote = note
	for _, f := range frames {
		a.FrameTokenEstimate += f.Tokens
	}
	return a
}

// RenderedFrameView 返回一次模型请求可用的图像帧切片及被预算挤掉的帧统计（按最新优先保留）。
// 调用方须在判断是否附加图像前显式确认模型视觉能力；本函数只做预算裁剪。
func (a CompactArchive) RenderedFrameView(maxFrames, maxBytes, maxTokens int) ([]CompactFrame, int, int) {
	if maxFrames < 0 {
		maxFrames = CompactRequestMaxFrames
	}
	if maxBytes < 0 {
		maxBytes = CompactRequestMaxFrameBytes
	}
	if maxTokens < 0 {
		maxTokens = CompactRequestMaxFrameTokens
	}
	usedBytes, usedTokens := 0, 0
	newestFirst := make([]CompactFrame, 0, len(a.Frames))
	omittedFrames, omittedBytes := 0, 0
	for i := len(a.Frames) - 1; i >= 0; i-- {
		f := a.Frames[i]
		b := len(f.DataURL())
		t := f.Tokens
		if t <= 0 {
			t = compactFrameTokenCap
		}
		if len(newestFirst) >= maxFrames || usedBytes+b > maxBytes || usedTokens+t > maxTokens {
			omittedFrames++
			omittedBytes += b
			continue
		}
		usedBytes += b
		usedTokens += t
		newestFirst = append(newestFirst, f)
	}
	for i, j := 0, len(newestFirst)-1; i < j; i, j = i+1, j-1 {
		newestFirst[i], newestFirst[j] = newestFirst[j], newestFirst[i]
	}
	return newestFirst, omittedFrames, omittedBytes
}

// estimateArchiveTokens 与 engine.estimateTextTokens 同口径的保守估算：
// ASCII 4 字 1 token，CJK/emoji 等非 ASCII 1 字 2 token。
func estimateArchiveTokens(s string) int {
	if s == "" {
		return 0
	}
	ascii, nonASCII := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
		} else {
			nonASCII++
		}
	}
	return (ascii+3)/4 + nonASCII*2
}

// trimHeadTokens / trimTailTokens 取不超过 budget token 的最长前/后缀。
func trimHeadTokens(rs []rune, budget int) []rune {
	if estimateArchiveTokens(string(rs)) <= budget {
		return rs
	}
	lo, hi := 0, len(rs)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if estimateArchiveTokens(string(rs[:mid])) <= budget {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return rs[:lo]
}

func trimTailTokens(rs []rune, budget int) []rune {
	if estimateArchiveTokens(string(rs)) <= budget {
		return rs
	}
	lo, hi := 0, len(rs)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if estimateArchiveTokens(string(rs[len(rs)-mid:])) <= budget {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return rs[len(rs)-lo:]
}

// ArchiveTextEdges 按 token 预算取归档首尾原文（最新尾优先），返回省略字符数。
func ArchiveTextEdges(a CompactArchive, maxTokens int) (string, string, int) {
	runes := []rune(a.Source)
	headEnd := a.HeadRunes
	if headEnd < 0 || headEnd > len(runes) {
		headEnd = len(runes)
	}
	tailStart := len(runes) - a.TailRunes
	if tailStart < headEnd {
		tailStart = headEnd
	}
	head := runes[:headEnd]
	tailSlice := runes[tailStart:]
	if estimateArchiveTokens(string(head))+estimateArchiveTokens(string(tailSlice)) <= maxTokens {
		return string(head), string(tailSlice), 0
	}
	head = trimHeadTokens(head, maxTokens/3)
	// 先把尾按最宽字符数粗裁（ASCII 4 字 1 token），再按 token 精确从尾部收缩。
	tail := trimTailTokens(tailSlice[len(tailSlice)-min(len(tailSlice), maxTokens*4):], maxTokens-maxTokens/3)
	omitted := headEnd - len(head) + len(tailSlice) - len(tail)
	return string(head), string(tail), omitted
}

// sourceTextViewEdges 在 maxTokens 预算内从完整规范源取尽可能多的首尾原文（最新尾优先）。
// 全源可容纳时不截断；否则先给尾约 2/3 额度，再把尾未用完的额度回补给头，
// 使首尾合计尽可能多，且两者不重叠。
func sourceTextViewEdges(rs []rune, maxTokens int) ([]rune, []rune) {
	if maxTokens <= 0 || estimateArchiveTokens(string(rs)) <= maxTokens {
		return rs, nil
	}
	head := trimHeadTokens(rs, maxTokens/3)
	tail := trimTailTokens(rs, maxTokens-estimateArchiveTokens(string(head)))
	head = trimHeadTokens(rs[:len(rs)-len(tail)], maxTokens-estimateArchiveTokens(string(tail)))
	return head, tail
}

// TextView 返回基于完整规范源的有界文本视图（首尾原文 + 明确省略提示）；永不附带图像帧。
// 在 maxTokens 预算内尽量保留规范源原文，纯文本小于预算时完整呈现。
// 返回值为视图之外仍缺失的字符数（含源生成前累计截断 TruncatedChars）；
// 帧阶段丢弃（OmittedMiddleChars）不重复计入——那些字符仍在 Source 中。
func (a CompactArchive) TextView(maxTokens int) (string, int) {
	if maxTokens <= 0 {
		maxTokens = CompactTextViewMaxTokens
	}
	rs := []rune(a.Source)
	head, tail := sourceTextViewEdges(rs, maxTokens)
	omitted := a.TruncatedChars + len(rs) - len(head) - len(tail)
	unattached := len(a.Frames)
	var sb strings.Builder
	fmt.Fprintf(&sb, "[Local history archive v%d: %d source chars, %d frames, %d omitted chars]\n", a.Version, len(rs), unattached, omitted)
	sb.WriteString(string(head))
	if omitted > 0 || unattached > 0 {
		detail := ""
		if unattached > 0 {
			reason := "text-only/unknown vision view"
			if a.RenderNote != "" {
				reason = a.RenderNote
			}
			detail = fmt.Sprintf(" (%d image frames not attached; %s)", unattached, reason)
		} else if a.RenderNote != "" {
			detail = " (" + a.RenderNote + ")"
		}
		if omitted > 0 {
			fmt.Fprintf(&sb, "\n[...%d chars of archived history omitted%s; re-read workspace for exact details...]\n", omitted, detail)
		} else {
			fmt.Fprintf(&sb, "\n[...full archived source included in text view%s...]\n", detail)
		}
	}
	sb.WriteString(string(tail))
	return sb.String(), omitted
}

// SaveCompactArchive 原子写版本化归档到 <storeDir>/<th_ID>/snapshots/compact-<ts>.json。
// 返回相对文件名（写进 CompactInfo.ArchivePath）与完整路径（日志/展示）。
func SaveCompactArchive(dir, id string, a CompactArchive) (string, string, error) {
	if dir == "" {
		return "", "", fmt.Errorf("存储目录为空")
	}
	if err := validThreadID(id); err != nil {
		return "", "", err
	}
	if a.Version != CompactArchiveVersion {
		return "", "", fmt.Errorf("归档版本 %d 不受支持（当前 %d）", a.Version, CompactArchiveVersion)
	}
	if a.Source == "" {
		return "", "", fmt.Errorf("归档规范源为空")
	}
	if a.SourceSHA256 != sourceChecksum(a.Source) {
		return "", "", fmt.Errorf("归档校验和不匹配")
	}
	sd, err := ThreadSnapshotDir(dir, id)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(sd, 0o700); err != nil {
		return "", "", fmt.Errorf("建归档目录失败: %w", err)
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return "", "", fmt.Errorf("归档编码失败: %w", err)
	}
	raw = append(raw, '\n')
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	name := "compact-" + stamp + ".json"
	for seq := 1; ; seq++ {
		if _, serr := os.Stat(filepath.Join(sd, name)); os.IsNotExist(serr) {
			break
		}
		name = fmt.Sprintf("compact-%s-%d.json", stamp, seq)
	}
	if err := atomicWriteFile(sd, name, raw, id); err != nil {
		return "", "", err
	}
	return name, filepath.Join(sd, name), nil
}

// validArchiveName 只接受快照目录下 compact-*.json 纯文件名（防路径逃逸）。
func validArchiveName(name string) error {
	if name == "" || filepath.Base(name) != name || !strings.HasPrefix(name, "compact-") || !strings.HasSuffix(name, ".json") {
		return fmt.Errorf("归档名非法 %q", name)
	}
	if strings.Contains(name, "..") || strings.ContainsAny(name, "/\\\x00") {
		return fmt.Errorf("归档名非法 %q", name)
	}
	return nil
}

// LoadCompactArchive 读取并严格校验版本化归档：版本/校验和/帧载荷任一损坏即报错，
// 调用方不得静默吞掉（丢失产物不可静默成功）。
func LoadCompactArchive(dir, id, name string) (CompactArchive, error) {
	var a CompactArchive
	if err := validArchiveName(name); err != nil {
		return a, err
	}
	if dir == "" {
		return a, fmt.Errorf("存储目录为空，无法读取归档 %s", name)
	}
	if err := validThreadID(id); err != nil {
		return a, err
	}
	sd, err := ThreadSnapshotDir(dir, id)
	if err != nil {
		return a, err
	}
	raw, err := os.ReadFile(filepath.Join(sd, name))
	if err != nil {
		return a, fmt.Errorf("归档 %s 读取失败: %w", name, err)
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, fmt.Errorf("归档 %s 解析失败: %w", name, err)
	}
	if a.Version != CompactArchiveVersion {
		return a, fmt.Errorf("归档 %s 版本 %d 不受支持（当前 %d）", name, a.Version, CompactArchiveVersion)
	}
	if a.Source == "" {
		return a, fmt.Errorf("归档 %s 规范源为空", name)
	}
	if a.SourceSHA256 != sourceChecksum(a.Source) {
		return a, fmt.Errorf("归档 %s 校验和不匹配（产物损坏）", name)
	}
	total := len([]rune(a.Source))
	if a.HeadRunes < 0 || a.HeadRunes > total || a.TailRunes < 0 || a.TailRunes > total {
		return a, fmt.Errorf("归档 %s 文本边界越界", name)
	}
	for i, f := range a.Frames {
		if f.MIME != "image/png" || f.Data == "" {
			return a, fmt.Errorf("归档 %s 图像帧 %d 载荷缺失", name, i)
		}
		dec, derr := base64.StdEncoding.DecodeString(f.Data)
		if derr != nil || !bytes.HasPrefix(dec, pngSignature) {
			return a, fmt.Errorf("归档 %s 图像帧 %d 数据损坏", name, i)
		}
	}
	return a, nil
}

var pngSignature = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

// normalizeForFrames 把文本折成单一内置 ASCII 字体可绘制的 cells：
// 去 ANSI/控制/私用符、空白折叠、换行映射成实心黑格；非 ASCII 按兼容折叠，
// 折叠失败的非图形字符（表情等）按 OMP snapcompact 同口径限制在 5% 以内，
// 否则整份帧渲染放弃、明确降级为文本视图（不留问号噪声）。
func normalizeForFrames(s string) (string, bool) {
	clean := stripANSI(s)
	var sb strings.Builder
	graphic, dropped := 0, 0
	space := false
	for _, r := range clean {
		switch {
		case r == '\n' || r == '\r' || r == '\u2028' || r == '\u2029':
			space = false
			sb.WriteRune(compactNewlineGlyph)
			continue
		case r == '\t' || r == ' ' || unicode.Is(unicode.Cf, r):
			space = true
			continue
		case unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Co, r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r):
			continue
		}
		if r >= 0x20 && r <= 0x7e {
			if space && sb.Len() > 0 {
				sb.WriteByte(' ')
			}
			space = false
			sb.WriteRune(r)
			graphic++
			continue
		}
		if folded, ok := foldASCII(r); ok && folded != "" {
			if space && sb.Len() > 0 {
				sb.WriteByte(' ')
			}
			space = false
			sb.WriteString(folded)
			graphic++
			continue
		}
		if !unicode.IsGraphic(r) {
			continue
		}
		dropped++
	}
	if graphic == 0 {
		return "", false
	}
	if float64(dropped)/float64(graphic) > compactMaxFallbackRate {
		return "", false
	}
	return strings.TrimSpace(sb.String()), true
}

// stripANSI 去终端 CSI/OSC 转义序列（工具输出常带颜色码）。
func stripANSI(s string) string {
	if !strings.ContainsRune(s, '\x1b') {
		return s
	}
	var sb strings.Builder
	inESC := false
	for _, r := range s {
		if inESC {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				inESC = false
			}
			continue
		}
		if r == '\x1b' {
			inESC = true
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// charFold 折叠常见标点/符号/状态图标（与 OMP snapcompact 同思路，仅 ASCII 输出）。
var charFold = map[rune]string{
	'\u2018': "'", '\u2019': "'", '\u201a': "'", '\u201b': "'",
	'\u201c': `"`, '\u201d': `"`, '\u201e': `"`, '\u2032': "'", '\u2033': `"`,
	'\u2039': "<", '\u203a': ">",
	'\u2010': "-", '\u2011': "-", '\u2012': "-", '\u2013': "-", '\u2014': "-", '\u2015': "-", '\u2212': "-",
	'\u2024': ".", '\u2025': "..", '\u2026': "...", '\u22ef': "...",
	'\u2022': "*", '\u2023': "*", '\u2043': "-", '\u2219': "*", '\u25cf': "*",
	'\u2190': "<-", '\u2191': "^", '\u2192': "->", '\u2193': "v", '\u2194': "<->", '\u21d0': "<=", '\u21d2': "=>",
	'\u2713': "[OK]", '\u2714': "[OK]", '\u2717': "[FAIL]", '\u2718': "[FAIL]",
	'\u2705': "[OK]", '\u274c': "[FAIL]", '\u26a0': "[WARN]", '\u2139': "[INFO]",
}

func foldASCII(r rune) (string, bool) {
	if fold, ok := charFold[r]; ok {
		return fold, true
	}
	// NFKD 兼容分解：拉丁重音字母折成 ASCII，组合记号去掉。
	var out strings.Builder
	iter := norm.NFKD.String(string(r))
	for _, c := range iter {
		if c >= 0x20 && c <= 0x7e {
			out.WriteRune(c)
			continue
		}
		if unicode.Is(unicode.M, c) {
			continue
		}
		return "", false
	}
	if out.Len() == 0 {
		return "", false
	}
	return out.String(), true
}

// renderArchiveFrames 按单字体分页栅格化 middle，受帧数/字节/token 预算约束。
// 预算不够时保留最新帧与最旧文本边界，返回被省略字符数与降级原因（不静默丢产物）。
func renderArchiveFrames(middle string) ([]CompactFrame, int, string) {
	normalized, ok := normalizeForFrames(middle)
	if !ok {
		return nil, len([]rune(middle)), "glyph coverage below threshold; text view only"
	}
	capacity := compactFrameCols * compactFrameRows
	chars := []rune(normalized)
	var pages [][]rune
	for len(chars) > 0 {
		n := capacity
		if n > len(chars) {
			n = len(chars)
		}
		pages = append(pages, chars[:n])
		chars = chars[n:]
	}
	usedBytes, usedTokens := 0, 0
	newestFirst := make([]CompactFrame, 0, len(pages))
	omittedChars := 0
	for i := len(pages) - 1; i >= 0; i-- {
		page := pages[i]
		f, err := renderFrame(page)
		if err != nil {
			return nil, len([]rune(middle)) - omittedChars, "frame rendering failed; text view only"
		}
		b := len(f.DataURL())
		if len(newestFirst) >= CompactMaxFrames || usedBytes+b > CompactMaxFrameBase64Bytes ||
			usedTokens+f.Tokens > CompactMaxFrameTokens {
			omittedChars += len(page)
			continue
		}
		usedBytes += b
		usedTokens += f.Tokens
		newestFirst = append(newestFirst, f)
	}
	for i, j := 0, len(newestFirst)-1; i < j; i, j = i+1, j-1 {
		newestFirst[i], newestFirst[j] = newestFirst[j], newestFirst[i]
	}
	note := ""
	if omittedChars > 0 {
		note = fmt.Sprintf("image frame budget dropped %d older chars", omittedChars)
	}
	return newestFirst, omittedChars, note
}

// renderFrame 用内置的 16x32 ASCII 点阵字体渲染一页 PNG。
func renderFrame(page []rune) (CompactFrame, error) {
	usedRows := (len(page) + compactFrameCols - 1) / compactFrameCols
	if usedRows < 1 {
		usedRows = 1
	}
	h := usedRows * compactCellH
	if h < compactFrameMinH {
		h = compactFrameMinH
	}
	w := compactFrameCols * compactCellW
	img := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.White, color.Black})
	for i, r := range page {
		col, row := i%compactFrameCols, i/compactFrameCols
		x0, y0 := col*compactCellW, row*compactCellH
		if r == compactNewlineGlyph {
			for y := y0; y < y0+compactCellH && y < h; y++ {
				for x := x0; x < x0+compactCellW; x++ {
					img.SetColorIndex(x, y, 1)
				}
			}
			continue
		}
		g := asciiGlyphs[r-0x20]
		for gy, bits := range g {
			y := y0 + gy
			if y >= h {
				break
			}
			for gx := 0; gx < compactCellW; gx++ {
				if bits&(1<<(15-gx)) != 0 {
					img.SetColorIndex(x0+gx, y, 1)
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return CompactFrame{}, err
	}
	tokens := len(page)/4 + compactFrameTokenOverhead
	if tokens > compactFrameTokenCap {
		tokens = compactFrameTokenCap
	}
	return CompactFrame{
		Data:   base64.StdEncoding.EncodeToString(buf.Bytes()),
		MIME:   "image/png",
		Cols:   compactFrameCols,
		Rows:   usedRows,
		Chars:  len(page),
		Tokens: tokens,
	}, nil
}
