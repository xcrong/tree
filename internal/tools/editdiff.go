package tools

import (
	"fmt"
	"strings"
)

const (
	editDefaultContextLines   = 4
	editDiffWindowMarginLines = 32
)

type textEdit struct {
	oldText string
	newText string
}

type textReplacement struct {
	matchIndex  int
	matchLength int
	newText     string
}

type fuzzyMatchResult struct {
	found                 bool
	index                 int
	matchLength           int
	usedFuzzyMatch        bool
	contentForReplacement string
}

type diffPart struct {
	value   string
	added   bool
	removed bool
}

type diffWindow struct {
	oldStart int
	oldEnd   int
	oldLine  int
	newStart int
	newEnd   int
	newLine  int
}

type patchHunk struct {
	oldStart int
	oldLines int
	newStart int
	newLines int
	lines    []string
}

type structuredPatchResult struct {
	oldFileName string
	newFileName string
	hunks       []patchHunk
}

type editDiffResult struct {
	diff             string
	patch            string
	firstChangedLine int
}

func normalizeToLF(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

func splitBom(content string) (string, string) {
	const bom = "\uFEFF"
	if strings.HasPrefix(content, bom) {
		return bom, content[len(bom):]
	}
	return "", content
}

func countLineFeeds(text string, start, end int) int {
	if end > len(text) {
		end = len(text)
	}
	count := 0
	for i := start; i >= 0 && i < end; {
		idx := strings.IndexByte(text[i:], '\n')
		if idx == -1 || i+idx >= end {
			break
		}
		count++
		i += idx + 1
	}
	return count
}

func countLines(text string) int {
	return countLineFeeds(text, 0, len(text)) + 1
}

func lineStartBefore(text string, offset int) int {
	if offset == 0 {
		return 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	return strings.LastIndexByte(text[:offset-1], '\n') + 1
}

// getDiffWindows 只围绕替换点取窗口，使 diff 的时空开销随变更规模增长而非随整个文件增长。
func getDiffWindows(baseContent string, replacements []textReplacement) []diffWindow {
	var windows []diffWindow
	offsetDelta, lineDelta, cursorOffset, cursorLine := 0, 0, 0, 0
	for _, r := range replacements {
		matchEnd := r.matchIndex + r.matchLength
		start := lineStartBefore(baseContent, r.matchIndex)
		for i := 0; i < editDiffWindowMarginLines && start > 0; i++ {
			start = lineStartBefore(baseContent, start-1)
		}
		end := matchEnd
		for i := 0; i <= editDiffWindowMarginLines && end < len(baseContent); i++ {
			from := end
			if i == 0 {
				from = maxInt(matchEnd-1, r.matchIndex)
			}
			lf := strings.IndexByte(baseContent[from:], '\n')
			if lf == -1 {
				end = len(baseContent)
			} else {
				end = from + lf + 1
			}
		}
		replacementOffsetDelta := len(r.newText) - r.matchLength
		replacementLineDelta := countLineFeeds(r.newText, 0, len(r.newText)) - countLineFeeds(baseContent, r.matchIndex, matchEnd)
		if n := len(windows); n > 0 && start <= windows[n-1].oldEnd {
			prev := &windows[n-1]
			prev.oldEnd = maxInt(prev.oldEnd, end)
			prev.newEnd = prev.oldEnd + offsetDelta + replacementOffsetDelta
		} else {
			cursorLine += countLineFeeds(baseContent, cursorOffset, start)
			cursorOffset = start
			windows = append(windows, diffWindow{
				oldStart: start, oldEnd: end, oldLine: cursorLine,
				newStart: start + offsetDelta, newEnd: end + offsetDelta + replacementOffsetDelta,
				newLine: cursorLine + lineDelta,
			})
		}
		offsetDelta += replacementOffsetDelta
		lineDelta += replacementLineDelta
	}
	return windows
}

func generateEditDiff(path, baseContent, newContent string, replacements []textReplacement, contextLines int) editDiffResult {
	lineNumWidth := len(fmt.Sprint(maxInt(countLines(baseContent), countLines(newContent))))
	skipMarker := fmt.Sprintf(" %s ...", strings.Repeat(" ", lineNumWidth))
	var output []string
	var hunks []patchHunk
	firstChangedLine := 0
	for _, w := range getDiffWindows(baseContent, replacements) {
		oldText := baseContent[w.oldStart:w.oldEnd]
		newText := newContent[w.newStart:w.newEnd]
		shown, first := formatDisplayDiff(diffLines(oldText, newText), w.oldLine+1, w.newLine+1, lineNumWidth, contextLines)
		if firstChangedLine == 0 {
			firstChangedLine = first
		}
		if len(output) > 0 && output[len(output)-1] == skipMarker && len(shown) > 0 && shown[0] == skipMarker {
			shown = shown[1:]
		}
		output = append(output, shown...)
		patch := structuredPatch(path, oldText, newText, contextLines)
		for _, h := range patch.hunks {
			h.oldStart += w.oldLine
			h.newStart += w.newLine
			hunks = append(hunks, h)
		}
	}
	patch := formatPatch(structuredPatchResult{oldFileName: path, newFileName: path, hunks: hunks})
	return editDiffResult{diff: strings.Join(output, "\n"), patch: patch, firstChangedLine: firstChangedLine}
}
