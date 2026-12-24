package tools

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/xcrong/tree/internal/domain"
)

type truncationResult struct {
	content               string
	truncated             bool
	truncatedBy           string // "lines" | "bytes" | ""
	outputLines           int
	firstLineExceedsLimit bool
}

type selectedLinesResult struct {
	totalFileLines int
	truncation     truncationResult
	firstLineBytes int
}

// formatSize 复刻 pi 的字节展示口径：<1KB 用 B，其余按 1024 进制保留一位小数（半数进位）。
func formatSize(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%dB", n)
	}
	if int64(n) < 1024*1024 {
		tenths := (int64(n)*10 + 512) / 1024
		return fmt.Sprintf("%d.%dKB", tenths/10, tenths%10)
	}
	tenths := (int64(n)*10 + 512*1024) / (1024 * 1024)
	return fmt.Sprintf("%d.%dMB", tenths/10, tenths%10)
}

func splitLinesForCounting(content string) []string {
	if content == "" {
		return nil
	}
	lines := strings.Split(content, "\n")
	if strings.HasSuffix(content, "\n") {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// truncateHead 保留前 maxLines 行 / maxBytes 字节，永远不返回半行；
// 首行就超字节上限时返回空正文并置 firstLineExceedsLimit。
func truncateHead(content string, maxLines, maxBytes int) truncationResult {
	lines := splitLinesForCounting(content)
	if len(lines) <= maxLines && len(content) <= maxBytes {
		return truncationResult{content: content, outputLines: len(lines)}
	}

	firstLineBytes := 0
	if len(lines) > 0 {
		firstLineBytes = len(lines[0])
	}
	if firstLineBytes > maxBytes {
		return truncationResult{truncated: true, truncatedBy: "bytes", firstLineExceedsLimit: true}
	}

	out := make([]string, 0, min(maxLines, len(lines)))
	outputBytesCount := 0
	truncatedBy := "lines"
	for i := 0; i < len(lines) && i < maxLines; i++ {
		lineBytes := len(lines[i])
		if i > 0 {
			lineBytes++
		}
		if outputBytesCount+lineBytes > maxBytes {
			truncatedBy = "bytes"
			break
		}
		out = append(out, lines[i])
		outputBytesCount += lineBytes
	}
	if len(out) >= maxLines && outputBytesCount <= maxBytes {
		truncatedBy = "lines"
	}
	content = strings.Join(out, "\n")
	return truncationResult{content: content, truncated: true, truncatedBy: truncatedBy, outputLines: len(out)}
}

func isJSInteger(f float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f
}

// isStreamableRange 决定能否走流式路径；非整数/负 limit 留整文件切片路径，
// 让 JS Array.slice 的取整语义（如 limit=-1 去掉末行）得以原样复刻。
func isStreamableRange(offset, limit float64, offsetPresent, limitPresent bool) bool {
	if offsetPresent && !isJSInteger(offset) {
		return false
	}
	if limitPresent && (!isJSInteger(limit) || limit < 0) {
		return false
	}
	return true
}

func toSliceStart(f float64, length int) int {
	if math.IsNaN(f) || f < 0 {
		return 0
	}
	if f >= float64(length) {
		return length
	}
	return int(math.Trunc(f))
}

// JS Array.slice 的 end 允许负值（从末尾回数），负 limit 的切片区间依赖这一口径。
func toSliceEnd(f float64, length int) int {
	if math.IsNaN(f) {
		return 0
	}
	n := int(math.Trunc(f))
	if n < 0 {
		n += length
	}
	if n < 0 {
		return 0
	}
	if n > length {
		return length
	}
	return n
}

func selectLinesFromBuffer(data []byte, startLine, limit float64, limitPresent bool) selectedLinesResult {
	allLines := strings.Split(string(data), "\n")
	start := toSliceStart(startLine, len(allLines))
	end := float64(len(allLines))
	if limitPresent {
		end = math.Min(startLine+limit, end)
	}
	endIdx := toSliceEnd(end, len(allLines))
	if endIdx < start {
		endIdx = start
	}
	selected := strings.Join(allLines[start:endIdx], "\n")
	trunc := truncateHead(selected, readDefaultMaxLines, readDefaultMaxBytes)
	firstLineBytes := 0
	if trunc.firstLineExceedsLimit && start < len(allLines) {
		firstLineBytes = len(allLines[start])
	}
	return selectedLinesResult{
		totalFileLines: len(allLines),
		truncation:     trunc,
		firstLineBytes: firstLineBytes,
	}
}

// selectLinesFromStream 只驻留截断层可能展示的行（多留一行用于判定截断），其余行仅计数。
func selectLinesFromStream(r io.Reader, startLine int, limit float64, limitPresent bool) (selectedLinesResult, error) {
	endLine := math.MaxInt
	if limitPresent && limit < float64(math.MaxInt-startLine) {
		endLine = startLine + int(limit)
	}

	var storedLines []string
	storedBytes := 0
	storedPastCaps := false
	line := 0
	firstLineBytes := 0
	firstLineSeen := false
	pieces := []byte{}
	lineBytes := 0

	appendToLine := func(seg []byte) {
		if pieces == nil {
			return
		}
		// 超长行只测量字节数，不把整行留在内存里。
		if lineBytes <= readDefaultMaxBytes {
			pieces = append(pieces, seg...)
		}
		lineBytes += len(seg)
	}
	finishLine := func() {
		if pieces != nil {
			if !firstLineSeen {
				firstLineBytes = lineBytes
				firstLineSeen = true
			}
			// 多存一行到上限之外，truncateHead 才能按整文件口径判定是否截断。
			if len(storedLines) > readDefaultMaxLines || storedBytes > readDefaultMaxBytes {
				storedPastCaps = true
			}
			sep := 0
			if len(storedLines) > 0 {
				sep = 1
			}
			storedBytes += len(pieces) + sep
			storedLines = append(storedLines, string(pieces))
		}
		if storedPastCaps {
			pieces = nil
		} else {
			pieces = []byte{}
		}
		lineBytes = 0
	}
	selectText := func(text []byte) {
		position := 0
		for {
			selected := line >= startLine && line < endLine
			idx := bytes.IndexByte(text[position:], '\n')
			newline := -1
			if idx >= 0 {
				newline = position + idx
			}
			end := len(text)
			if newline >= 0 {
				end = newline
			}
			if selected && end > position {
				appendToLine(text[position:end])
			}
			if newline == -1 {
				break
			}
			if selected {
				finishLine()
			}
			line++
			position = newline + 1
		}
	}

	br := bufio.NewReaderSize(r, 64*1024)
	chunk := make([]byte, 64*1024)
	for {
		n, err := br.Read(chunk)
		if n > 0 {
			selectText(chunk[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return selectedLinesResult{}, err
		}
	}
	if line >= startLine && line < endLine {
		finishLine()
	}
	trunc := truncateHead(strings.Join(storedLines, "\n"), readDefaultMaxLines, readDefaultMaxBytes)
	return selectedLinesResult{
		totalFileLines: line + 1,
		truncation:     trunc,
		firstLineBytes: firstLineBytes,
	}, nil
}

// formatJSNumber 按 JS Number 的字符串口径输出偏移/剩余行数（整数不带小数点，小数用十进制）。
func formatJSNumber(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 1) {
		return "Infinity"
	}
	if math.IsInf(f, -1) {
		return "-Infinity"
	}
	if f == 0 {
		return "0"
	}
	if math.Abs(f) >= 1e-6 && math.Abs(f) < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func runReadFor(ws []domain.Workspace, cwdFn func() (string, error), p string,
	offset, limit float64, offsetPresent, limitPresent bool) (Result, error) {
	candidate, err := findReadCandidate(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	f, err := os.Open(candidate.absolutePath)
	if err != nil {
		return Result{IsErr: true}, err
	}
	defer f.Close()

	// 图片按文件内容嗅探（不看扩展名），命中则走附件通道而非按行读文本（乱码 + 截断）。
	st, err := f.Stat()
	if err != nil {
		return Result{IsErr: true}, err
	}
	mime, needsConvert, err := detectImageMIMEOf(f, st.Size())
	if err != nil {
		return Result{IsErr: true}, err
	}
	if mime != "" {
		if needsConvert {
			return imageResultError(fmt.Sprintf("%s is an image (%s) that needs converting, and no image processor is configured", candidate.spelling, mime))
		}
		return runReadImage(f, st.Size(), candidate.spelling, mime)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return Result{IsErr: true}, err
	}

	startLine := 0.0
	if offsetPresent {
		startLine = math.Max(0, offset-1)
	}
	startLineDisplay := startLine + 1

	var sel selectedLinesResult
	if isStreamableRange(offset, limit, offsetPresent, limitPresent) {
		sel, err = selectLinesFromStream(f, int(startLine), limit, limitPresent)
	} else {
		var data []byte
		data, err = io.ReadAll(f)
		if err == nil {
			sel = selectLinesFromBuffer(data, startLine, limit, limitPresent)
		}
	}
	if err != nil {
		return Result{IsErr: true}, err
	}
	if startLine >= float64(sel.totalFileLines) {
		return Result{IsErr: true}, fmt.Errorf("Offset %s is beyond end of file (%d lines total)",
			formatJSNumber(offset), sel.totalFileLines)
	}

	var userLimitedLines *float64
	if limitPresent {
		v := math.Min(startLine+limit, float64(sel.totalFileLines)) - startLine
		userLimitedLines = &v
	}
	trunc := sel.truncation
	var outputText string
	switch {
	case trunc.firstLineExceedsLimit:
		outputText = fmt.Sprintf("[Line %s is %s, exceeds %s limit. Use exec: sed -n '%sp' %s | head -c %d]",
			formatJSNumber(startLineDisplay), formatSize(sel.firstLineBytes), formatSize(readDefaultMaxBytes),
			formatJSNumber(startLineDisplay), candidate.spelling, readDefaultMaxBytes)
	case trunc.truncated:
		endLineDisplay := startLineDisplay + float64(trunc.outputLines) - 1
		nextOffset := endLineDisplay + 1
		outputText = trunc.content
		if trunc.truncatedBy == "lines" {
			outputText += fmt.Sprintf("\n\n[Showing lines %s-%s of %d. Use offset=%s to continue.]",
				formatJSNumber(startLineDisplay), formatJSNumber(endLineDisplay), sel.totalFileLines, formatJSNumber(nextOffset))
		} else {
			outputText += fmt.Sprintf("\n\n[Showing lines %s-%s of %d (%s limit). Use offset=%s to continue.]",
				formatJSNumber(startLineDisplay), formatJSNumber(endLineDisplay), sel.totalFileLines,
				formatSize(readDefaultMaxBytes), formatJSNumber(nextOffset))
		}
	case userLimitedLines != nil && startLine+*userLimitedLines < float64(sel.totalFileLines):
		remaining := float64(sel.totalFileLines) - (startLine + *userLimitedLines)
		nextOffset := startLine + *userLimitedLines + 1
		outputText = trunc.content + fmt.Sprintf("\n\n[%s more lines in file. Use offset=%s to continue.]",
			formatJSNumber(remaining), formatJSNumber(nextOffset))
	default:
		outputText = trunc.content
	}
	return Result{Output: outputText}, nil
}
