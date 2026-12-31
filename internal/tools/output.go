package tools

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// 工具输出回主上下文的上限：单条结果最多 64KB / 2000 行，超出部分全文落盘，
// 只回预览 + 文件路径。上限与 Pi 的 50KB/2000 行同量级，保证单条工具输出
// 不会把上下文窗口一次打穿；落盘目录由引擎按 Thread 注入（ctx）。
// 单文件与单 Thread 目录仍设硬顶，避免超长命令把风险从内存平移到磁盘。
const (
	ToolOutputMaxBytes         = 64 << 10
	ToolOutputMaxLines         = 2000
	ToolOutputMaxSpillBytes    = 64 << 20
	ToolOutputThreadQuotaBytes = 256 << 20
	spillNoteTag               = "full output: "
)

type spillTargetKey struct{}

// spillMu 串行化目录体积检查与 spill 文件创建，避免并发调用同时通过配额检查后各自落盘。
var spillMu sync.Mutex

type spillTarget struct {
	dir  string
	name string
}

// WithSpillTarget 把本次工具调用的落盘目录与 callID 注入 ctx。
// 目录为空时 OpenSpillFile 退系统临时目录（无 Thread 落盘的测试/headless 场景）。
func WithSpillTarget(ctx context.Context, dir, callID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if dir == "" && callID == "" {
		return ctx
	}
	return context.WithValue(ctx, spillTargetKey{}, spillTarget{dir: dir, name: callID})
}

// SpillTargetFromCtx 取 WithSpillTarget 注入的目录与 callID（无则空串）。
func SpillTargetFromCtx(ctx context.Context) (string, string) {
	if ctx == nil {
		return "", ""
	}
	v, ok := ctx.Value(spillTargetKey{}).(spillTarget)
	if !ok {
		return "", ""
	}
	return v.dir, v.name
}

// OpenSpillFile 在 dir 下按 callID 建唯一 0600 文件；dir 为空落系统临时目录。
// 同名文件已存在时追加 -2/-3… 或随机后缀，绝不覆盖上一次调用的输出。
// dir 总量超过 Thread 配额时拒绝落盘（调用方回预览但无路径），防磁盘被写满。
func OpenSpillFile(dir, callID string) (*os.File, string, error) {
	if dir == "" {
		f, err := os.CreateTemp("", "tree-output-*.txt")
		if err != nil {
			return nil, "", err
		}
		return f, f.Name(), nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", err
	}
	spillMu.Lock()
	defer spillMu.Unlock()
	if toolOutputDirSize(dir) >= ToolOutputThreadQuotaBytes {
		return nil, "", fmt.Errorf("tool-outputs quota exceeded in %s", dir)
	}
	base := sanitizeSpillName(callID)
	for i := 1; i <= 100; i++ {
		name := base + ".txt"
		if i > 1 {
			name = fmt.Sprintf("%s-%d.txt", base, i)
		}
		p := filepath.Join(dir, name)
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return f, p, nil
		}
		if !os.IsExist(err) {
			return nil, "", err
		}
	}
	f, err := os.CreateTemp(dir, base+"-*.txt")
	if err != nil {
		return nil, "", err
	}
	return f, f.Name(), nil
}

// toolOutputDirSize 累加一个 Thread 的 tool-outputs 目录体积（配额口径）。
func toolOutputDirSize(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}

// sanitizeSpillName 把 callID 收敛成安全文件名：只留字母数字/._-，其余替换为 _。
func sanitizeSpillName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	s := strings.Trim(b.String(), "._-")
	if s == "" {
		s = "output"
	}
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}

// spillOutput 把已在内存中的全文写盘；超过单文件硬顶时只写前 64MB 并返回 capped=true。
func spillOutput(dir, callID, output string) (string, bool, error) {
	f, path, err := OpenSpillFile(dir, callID)
	if err != nil {
		return "", false, err
	}
	data := output
	capped := false
	if len(data) > ToolOutputMaxSpillBytes {
		data = data[:ToolOutputMaxSpillBytes]
		capped = true
	}
	_, werr := f.WriteString(data)
	if werr == nil {
		werr = f.Sync()
	}
	cerr := f.Close()
	if werr != nil {
		_ = os.Remove(path)
		return "", false, werr
	}
	if cerr != nil {
		_ = os.Remove(path)
		return "", false, cerr
	}
	return path, capped, nil
}

// CountOutputLines 行数口径：尾换行不另计一行（"a\n" 算 1 行）。导出为唯一实现，engine codemode 直接复用。
func CountOutputLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n") + 1
	if strings.HasSuffix(s, "\n") {
		n--
	}
	if n < 1 {
		n = 1
	}
	return n
}

// buildSpillResult 从预览切出窗口并拼路径尾注：非 exec 工具留头部
// （读文件/搜索命中从头看更有用）；exec 走 buildHeadTailResult 头+尾双窗。切字节时尽量对齐行边界，
// 并在追加尾注后把最终文本收敛回 64KB 以内。
func buildSpillResult(preview, path string, totalBytes int64, totalLines int, tail, capped bool) string {
	// 尾部窗口是从完整输出中间切出来的，起点可能是半行：跳到下一个换行后再展示。
	if tail && totalBytes > int64(len(preview)) {
		if i := strings.IndexByte(preview, '\n'); i >= 0 && i+1 < len(preview) {
			preview = preview[i+1:]
		}
	}
	lines := strings.Split(preview, "\n")
	if len(lines) > ToolOutputMaxLines {
		if tail {
			lines = lines[len(lines)-ToolOutputMaxLines:]
		} else {
			lines = lines[:ToolOutputMaxLines]
		}
		preview = strings.Join(lines, "\n")
	}
	if len(preview) > ToolOutputMaxBytes {
		if tail {
			start := len(preview) - ToolOutputMaxBytes
			if i := strings.IndexByte(preview[start:], '\n'); i >= 0 {
				start += i + 1
			}
			preview = preview[start:]
		} else {
			preview = preview[:ToolOutputMaxBytes]
			if i := strings.LastIndexByte(preview, '\n'); i > 0 {
				preview = preview[:i]
			}
		}
	}
	if preview == "" {
		preview = "..."
	}
	pos := "first"
	if tail {
		pos = "last"
	}
	noteFor := func(pv string) string {
		note := fmt.Sprintf("...[Output truncated: showing %s %d of %d lines (%d of %d bytes)]",
			pos, CountOutputLines(pv), totalLines, len(pv), totalBytes)
		if path != "" {
			if capped {
				note += fmt.Sprintf("\n...[spill file capped at %d bytes; later output omitted]", ToolOutputMaxSpillBytes)
			}
			note += "\n" + spillNoteTag + path + "\nUse read with offset/limit to continue."
		} else {
			note += "\n...[full output could not be saved]"
		}
		return note
	}
	note := noteFor(preview)
	for i := 0; i < 3 && len(preview)+1+len(note) > ToolOutputMaxBytes; i++ {
		budget := ToolOutputMaxBytes - 1 - len(note)
		if budget <= 0 {
			break
		}
		if len(preview) > budget {
			if tail {
				// 尾部预览从头部裁：保留结尾的 [exit N]/超时尾注，别把退出语义裁掉。
				start := len(preview) - budget
				if j := strings.IndexByte(preview[start:], '\n'); j >= 0 && start+j+1 < len(preview) {
					start += j + 1
				}
				preview = preview[start:]
			} else {
				preview = preview[:budget]
				if j := strings.LastIndexByte(preview, '\n'); j > 0 {
					preview = preview[:j]
				}
			}
			if preview == "" {
				preview = "..."
			}
		}
		note = noteFor(preview)
	}
	return preview + "\n" + note
}

// buildHeadTailResult 是 exec 长输出的头+尾双窗预览：头 1/3 保住第一处错误/命令回显，
// 尾 2/3 保住最后错误与退出尾注（Oppi 实测单端截断丢首错）。head/tail 为已保留的
// 头尾原文（可能重叠，调用方保证 total 更大才走这里）；中间以省略行分隔，
// 尾注说明头尾保留与全文路径。
func buildHeadTailResult(head, tail, path string, totalBytes int64, totalLines int, capped bool) string {
	headBudget := ToolOutputMaxBytes / 3
	tailBudget := ToolOutputMaxBytes - headBudget - 512 // 留尾注余量
	if len(head) > headBudget {
		head = head[:headBudget]
		if i := strings.LastIndexByte(head, '\n'); i > 0 {
			head = head[:i]
		}
	}
	// 尾窗起点可能是半行：跳到下一个换行。
	if i := strings.IndexByte(tail, '\n'); i >= 0 && i+1 < len(tail) && totalBytes > int64(len(tail)) {
		tail = tail[i+1:]
	}
	if len(tail) > tailBudget {
		start := len(tail) - tailBudget
		if i := strings.IndexByte(tail[start:], '\n'); i >= 0 {
			start += i + 1
		}
		tail = tail[start:]
	}
	headLines := strings.Split(head, "\n")
	if maxHead := ToolOutputMaxLines / 3; len(headLines) > maxHead {
		head = strings.Join(headLines[:maxHead], "\n")
	}
	tailLines := strings.Split(tail, "\n")
	if maxTail := ToolOutputMaxLines - ToolOutputMaxLines/3; len(tailLines) > maxTail {
		tail = strings.Join(tailLines[len(tailLines)-maxTail:], "\n")
	}
	shownHead, shownTail := CountOutputLines(head), CountOutputLines(tail)
	omitted := totalLines - shownHead - shownTail
	if omitted < 0 {
		omitted = 0
	}
	preview := head + fmt.Sprintf("\n...[%d lines omitted]...\n", omitted) + tail
	note := fmt.Sprintf("...[Output truncated: showing first %d and last %d of %d lines (%d of %d bytes)]",
		shownHead, shownTail, totalLines, len(head)+len(tail), totalBytes)
	if path != "" {
		if capped {
			note += fmt.Sprintf("\n...[spill file capped at %d bytes; later output omitted]", ToolOutputMaxSpillBytes)
		}
		note += "\n" + spillNoteTag + path + "\nUse read with offset/limit or grep on the full output file to continue."
	} else {
		note += "\n...[full output could not be saved]"
	}
	return preview + "\n" + note
}

// TrimToolOutput 是引擎统一收口：超 64KB/2000 行的工具结果先把全文写盘，
// 再回预览 + full output 路径。alreadySpilled 由工具结果的结构化标记传入
// （exec/codemode 自己已流式落盘），不再靠正文 Contains 猜，避免正文含
// "full output:" 时误跳过截断。
func TrimToolOutput(dir, callID, toolName, output string, alreadySpilled bool) string {
	if output == "" {
		return output
	}
	if alreadySpilled {
		return output
	}
	// 行数留 4 行尾注余量：read 的 Truncated/Use offset 提示本身会多占两行，
	// 不能因为提示行把刚好 2000 行的正常分页结果再落盘一次。
	if len(output) <= ToolOutputMaxBytes && CountOutputLines(output) <= ToolOutputMaxLines+4 {
		return output
	}
	path := ""
	capped := false
	if p, c, err := spillOutput(dir, callID, output); err == nil {
		path, capped = p, c
	}
	if toolName == "exec" {
		head := output
		if len(head) > ToolOutputMaxBytes/3 {
			head = head[:ToolOutputMaxBytes/3]
		}
		tail := output
		if len(tail) > ToolOutputMaxBytes {
			tail = tail[len(tail)-ToolOutputMaxBytes:]
		}
		return buildHeadTailResult(head, tail, path, int64(len(output)), CountOutputLines(output), capped)
	}
	return buildSpillResult(output, path, int64(len(output)), CountOutputLines(output), false, capped)
}

// spillWriter 是 spill 文件的最小接口，便于测试注入 Sync/Close 失败。
type spillWriter interface {
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

// openSpillFn 由测试覆写以注入落盘故障；默认走 OpenSpillFile。
var openSpillFn = func(dir, callID string) (spillWriter, string, error) {
	f, path, err := OpenSpillFile(dir, callID)
	if err != nil {
		return nil, "", err
	}
	return f, path, nil
}

// execOutputWriter 流式收 exec 输出：内存只留最后 64KB，超过字节/行数上限即把
// 前缀与后续写入 spill 文件，避免 CombinedOutput 把超大输出全量驻留内存。
type execOutputWriter struct {
	mu   sync.Mutex
	dir  string
	name string
	head []byte
	tail []byte
	// 进度条折叠状态：cur 是当前视觉行（\r 覆盖只留最后一帧），pendCR 表示上一字节是 \r
	// 待下一字节判 CRLF 还是覆盖。折叠在计数/落盘之前，进度帧不占行数预算。
	cur         []byte
	pendCR      bool
	total       int64
	newlines    int64
	spill       spillWriter
	spillPath   string
	spillBytes  int64
	spillOff    bool
	spillCapped bool
	finished    bool
	result      string
}

func newExecOutputWriter(ctx context.Context) *execOutputWriter {
	dir, name := SpillTargetFromCtx(ctx)
	return &execOutputWriter{dir: dir, name: name}
}

func (w *execOutputWriter) lineCountLocked() int {
	if w.total == 0 {
		return 0
	}
	n := int(w.newlines) + 1
	if len(w.tail) > 0 && w.tail[len(w.tail)-1] == '\n' {
		n--
	}
	if n < 1 {
		n = 1
	}
	return n
}

// lineCountAfterLocked 用于 Write 中尚未把 p 并入 tail 时判断行数是否超限。
func (w *execOutputWriter) lineCountAfterLocked(p []byte) int {
	if w.total == 0 {
		return 0
	}
	n := int(w.newlines) + 1
	lastNL := false
	if len(p) > 0 {
		lastNL = p[len(p)-1] == '\n'
	} else if len(w.tail) > 0 {
		lastNL = w.tail[len(w.tail)-1] == '\n'
	}
	if lastNL {
		n--
	}
	if n < 1 {
		n = 1
	}
	return n
}

func (w *execOutputWriter) writeSpillLocked(p []byte) {
	if w.spill == nil || len(p) == 0 {
		return
	}
	remain := int64(ToolOutputMaxSpillBytes) - w.spillBytes
	if remain <= 0 {
		w.spillCapped = true
		return
	}
	chunk := p
	if int64(len(chunk)) > remain {
		chunk = chunk[:remain]
		w.spillCapped = true
	}
	n, err := w.spill.Write(chunk)
	w.spillBytes += int64(n)
	if err != nil || n < len(chunk) {
		path := w.spillPath
		w.spillOff = true
		_ = w.spill.Close()
		w.spill = nil
		w.spillPath = ""
		w.spillBytes = 0
		if path != "" {
			_ = os.Remove(path)
		}
	}
}

// Write 先过进度条折叠（\r 覆盖行只留最后一帧，CRLF 正常换行），再进计数/落盘。
func (w *execOutputWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.finished {
		return len(p), nil
	}
	for _, b := range p {
		if w.pendCR {
			w.pendCR = false
			if b == '\n' {
				w.emitLineLocked(true)
				continue
			}
			w.cur = w.cur[:0] // \r 覆盖：丢弃当前视觉行，只留最后一帧
		}
		switch b {
		case '\r':
			w.pendCR = true
		case '\n':
			w.emitLineLocked(true)
		default:
			w.cur = append(w.cur, b)
			if len(w.cur) > ToolOutputMaxBytes {
				// 超长单行（minified 等）不再等覆盖语义，先刷出防内存膨胀。
				w.writeCollapsedLocked(w.cur)
				w.cur = w.cur[:0]
			}
		}
	}
	return len(p), nil
}

// emitLineLocked 把当前视觉行刷入下游（withNL 时带换行）。
func (w *execOutputWriter) emitLineLocked(withNL bool) {
	if withNL {
		w.writeCollapsedLocked(append(w.cur, '\n'))
	} else if len(w.cur) > 0 {
		w.writeCollapsedLocked(w.cur)
	}
	w.cur = w.cur[:0]
}

// writeCollapsedLocked 收折叠后的输出：计数、溢出落盘、头尾保留。
func (w *execOutputWriter) writeCollapsedLocked(p []byte) {
	w.total += int64(len(p))
	w.newlines += int64(bytes.Count(p, []byte{'\n'}))
	overflow := w.total > ToolOutputMaxBytes || w.lineCountAfterLocked(p) > ToolOutputMaxLines
	if overflow && w.spill == nil && !w.spillOff && !w.spillCapped {
		f, path, err := openSpillFn(w.dir, w.name)
		if err != nil {
			w.spillOff = true
		} else {
			w.spill, w.spillPath = f, path
			// 首次溢出：tail 里仍是此前全部输出，先补写前缀再写本块。
			w.writeSpillLocked(w.tail)
		}
	}
	if w.spill != nil {
		w.writeSpillLocked(p)
	}
	if len(w.head) < ToolOutputMaxBytes/3 {
		need := ToolOutputMaxBytes/3 - len(w.head)
		if need > len(p) {
			need = len(p)
		}
		w.head = append(w.head, p[:need]...)
	}
	w.tail = append(w.tail, p...)
	if len(w.tail) > ToolOutputMaxBytes {
		w.tail = w.tail[len(w.tail)-ToolOutputMaxBytes:]
	}
}

func (w *execOutputWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *execOutputWriter) written() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.total + int64(len(w.cur))
}

func (w *execOutputWriter) endsWithNewline() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.cur) > 0 || w.pendCR {
		return false
	}
	return len(w.tail) == 0 || w.tail[len(w.tail)-1] == '\n'
}

// spilled 表示本结果已经是落盘预览（含触发尾注的文件路径）。
func (w *execOutputWriter) spilled() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.spillPath != "" && !w.spillOff
}

// finish 关 spill 并生成回主上下文的预览；只调用一次。
func (w *execOutputWriter) finish() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.finished {
		return w.result
	}
	w.finished = true
	w.pendCR = false
	w.emitLineLocked(false)
	path := w.spillPath
	if w.spill != nil {
		serr := w.spill.Sync()
		cerr := w.spill.Close()
		w.spill = nil
		if serr != nil || cerr != nil {
			// Sync/Close 报错说明落盘结果可能不完整，清掉路径并回预览 + 失败标记，
			// 避免下游仍把 spill 文件当完整输出读取。
			slog.Warn("exec 截断落盘收尾失败", "path", path, "syncErr", serr, "closeErr", cerr)
			w.spillOff = true
			w.spillCapped = false
			w.spillPath = ""
			_ = os.Remove(path)
			path = ""
		}
	}
	lines := w.lineCountLocked()
	if path == "" && w.total <= int64(len(w.tail)) && lines <= ToolOutputMaxLines {
		w.result = string(w.tail)
		return w.result
	}
	w.result = buildHeadTailResult(string(w.head), string(w.tail), path, w.total, lines, w.spillCapped)
	return w.result
}
