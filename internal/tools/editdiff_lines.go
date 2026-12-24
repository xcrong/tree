package tools

import (
	"fmt"
	"strings"
)

// diffLines 逐字移植 jsdiff 8.0.4 base.js 的 Myers 算法与 line.js 的分词，确保展示 diff 与 patch 对齐。
func diffLines(oldStr, newStr string) []diffPart {
	oldTokens := splitLinesWithEndings(oldStr)
	newTokens := splitLinesWithEndings(newStr)
	newLen, oldLen := len(newTokens), len(oldTokens)
	bestPath := map[int]*diffPath{0: {oldPos: -1}}
	newPos := extractCommon(bestPath[0], newTokens, oldTokens, 0)
	if bestPath[0].oldPos+1 >= oldLen && newPos+1 >= newLen {
		return buildDiffValues(bestPath[0].lastComponent, newTokens, oldTokens)
	}
	minDiagonal, maxDiagonal := -1<<30, 1<<30
	for editLength := 1; editLength <= newLen+oldLen; editLength++ {
		for diagonal := maxInt(minDiagonal, -editLength); diagonal <= minInt(maxDiagonal, editLength); diagonal += 2 {
			removePath := bestPath[diagonal-1]
			addPath := bestPath[diagonal+1]
			if removePath != nil {
				delete(bestPath, diagonal-1)
			}
			canAdd := false
			if addPath != nil {
				addPathNewPos := addPath.oldPos - diagonal
				canAdd = 0 <= addPathNewPos && addPathNewPos < newLen
			}
			canRemove := removePath != nil && removePath.oldPos+1 < oldLen
			if !canAdd && !canRemove {
				delete(bestPath, diagonal)
				continue
			}
			var basePath *diffPath
			if !canRemove || (canAdd && removePath.oldPos < addPath.oldPos) {
				basePath = addToPath(addPath, true, false, 0)
			} else {
				basePath = addToPath(removePath, false, true, 1)
			}
			newPos = extractCommon(basePath, newTokens, oldTokens, diagonal)
			if basePath.oldPos+1 >= oldLen && newPos+1 >= newLen {
				return buildDiffValues(basePath.lastComponent, newTokens, oldTokens)
			}
			bestPath[diagonal] = basePath
			if basePath.oldPos+1 >= oldLen {
				maxDiagonal = minInt(maxDiagonal, diagonal-1)
			}
			if newPos+1 >= newLen {
				minDiagonal = maxInt(minDiagonal, diagonal+1)
			}
		}
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

type diffComponent struct {
	count    int
	added    bool
	removed  bool
	previous *diffComponent
}

type diffPath struct {
	oldPos        int
	lastComponent *diffComponent
}

func addToPath(path *diffPath, added, removed bool, oldPosInc int) *diffPath {
	last := path.lastComponent
	if last != nil && last.added == added && last.removed == removed {
		return &diffPath{
			oldPos: path.oldPos + oldPosInc,
			lastComponent: &diffComponent{
				count: last.count + 1, added: added, removed: removed, previous: last.previous,
			},
		}
	}
	return &diffPath{
		oldPos:        path.oldPos + oldPosInc,
		lastComponent: &diffComponent{count: 1, added: added, removed: removed, previous: last},
	}
}

func extractCommon(basePath *diffPath, newTokens, oldTokens []string, diagonal int) int {
	newLen, oldLen := len(newTokens), len(oldTokens)
	oldPos := basePath.oldPos
	newPos := oldPos - diagonal
	commonCount := 0
	for newPos+1 < newLen && oldPos+1 < oldLen && oldTokens[oldPos+1] == newTokens[newPos+1] {
		newPos++
		oldPos++
		commonCount++
	}
	if commonCount > 0 {
		basePath.lastComponent = &diffComponent{
			count: commonCount, previous: basePath.lastComponent,
		}
	}
	basePath.oldPos = oldPos
	return newPos
}

func buildDiffValues(last *diffComponent, newTokens, oldTokens []string) []diffPart {
	var components []*diffComponent
	for c := last; c != nil; c = c.previous {
		components = append(components, c)
	}
	// 反转链表顺序
	for i, j := 0, len(components)-1; i < j; i, j = i+1, j-1 {
		components[i], components[j] = components[j], components[i]
	}
	var parts []diffPart
	newPos, oldPos := 0, 0
	for _, c := range components {
		if !c.removed {
			parts = append(parts, diffPart{
				value: strings.Join(newTokens[newPos:newPos+c.count], ""),
				added: c.added,
			})
			newPos += c.count
			if !c.added {
				oldPos += c.count
			}
		} else {
			parts = append(parts, diffPart{
				value:   strings.Join(oldTokens[oldPos:oldPos+c.count], ""),
				removed: true,
			})
			oldPos += c.count
		}
	}
	return parts
}

// splitLinesWithNewline 按 jsdiff patch/create.js 口径拆行，保留行尾 \n。
func splitLinesWithNewline(text string) []string {
	hasTrailing := strings.HasSuffix(text, "\n")
	lines := strings.Split(text, "\n")
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l + "\n"
	}
	if hasTrailing {
		out = out[:len(out)-1]
	} else {
		out[len(out)-1] = strings.TrimSuffix(out[len(out)-1], "\n")
	}
	return out
}

func structuredPatch(path, oldStr, newStr string, context int) structuredPatchResult {
	diff := append(diffLines(oldStr, newStr), diffPart{})
	var hunks []patchHunk
	oldRangeStart, newRangeStart, oldLine, newLine := 0, 0, 1, 1
	var curRange []string
	contextLines := func(lines []string) []string {
		out := make([]string, len(lines))
		for i, l := range lines {
			out[i] = " " + l
		}
		return out
	}
	for i, current := range diff {
		// 末尾哨兵在 jsdiff 中显式带空 lines，不能按空串拆出一个空行。
		var lines []string
		if i < len(diff)-1 {
			lines = splitLinesWithNewline(current.value)
		}
		if current.added || current.removed {
			if oldRangeStart == 0 {
				oldRangeStart = oldLine
				newRangeStart = newLine
				if i > 0 {
					prev := splitLinesWithNewline(diff[i-1].value)
					if context > 0 {
						tail := prev
						if len(prev) > context {
							tail = prev[len(prev)-context:]
						}
						curRange = contextLines(tail)
						oldRangeStart -= len(curRange)
						newRangeStart -= len(curRange)
					} else {
						curRange = nil
					}
				}
			}
			prefix := "-"
			if current.added {
				prefix = "+"
			}
			for _, l := range lines {
				curRange = append(curRange, prefix+l)
			}
			if current.added {
				newLine += len(lines)
			} else {
				oldLine += len(lines)
			}
			continue
		}
		if oldRangeStart != 0 {
			if len(lines) <= context*2 && i < len(diff)-2 {
				curRange = append(curRange, contextLines(lines)...)
			} else {
				contextSize := minInt(len(lines), context)
				curRange = append(curRange, contextLines(lines[:contextSize])...)
				hunks = append(hunks, patchHunk{
					oldStart: oldRangeStart,
					oldLines: oldLine - oldRangeStart + contextSize,
					newStart: newRangeStart,
					newLines: newLine - newRangeStart + contextSize,
					lines:    curRange,
				})
				oldRangeStart, newRangeStart, curRange = 0, 0, nil
			}
		}
		oldLine += len(lines)
		newLine += len(lines)
	}
	for hi := range hunks {
		for i := 0; i < len(hunks[hi].lines); i++ {
			if strings.HasSuffix(hunks[hi].lines[i], "\n") {
				hunks[hi].lines[i] = strings.TrimSuffix(hunks[hi].lines[i], "\n")
			} else {
				tail := append([]string{"\\ No newline at end of file"}, hunks[hi].lines[i+1:]...)
				hunks[hi].lines = append(hunks[hi].lines[:i+1], tail...)
				i++
			}
		}
	}
	return structuredPatchResult{oldFileName: path, newFileName: path, hunks: hunks}
}

// formatPatch 对齐 jsdiff formatPatch(..., FILE_HEADERS_ONLY)。
func formatPatch(p structuredPatchResult) string {
	var ret []string
	ret = append(ret, "--- "+p.oldFileName, "+++ "+p.newFileName)
	for _, h := range p.hunks {
		oldStart, newStart := h.oldStart, h.newStart
		if h.oldLines == 0 {
			oldStart--
		}
		if h.newLines == 0 {
			newStart--
		}
		ret = append(ret, fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, h.oldLines, newStart, h.newLines))
		ret = append(ret, h.lines...)
	}
	return strings.Join(ret, "\n") + "\n"
}

func formatDisplayDiff(parts []diffPart, oldStartLine, newStartLine, lineNumWidth, contextLines int) ([]string, int) {
	var output []string
	oldLineNum, newLineNum := oldStartLine, newStartLine
	lastWasChange := false
	firstChangedLine := 0
	for i, part := range parts {
		raw := strings.Split(part.value, "\n")
		if len(raw) > 0 && raw[len(raw)-1] == "" {
			raw = raw[:len(raw)-1]
		}
		if part.added || part.removed {
			if firstChangedLine == 0 {
				firstChangedLine = newLineNum
			}
			for _, line := range raw {
				if part.added {
					output = append(output, fmt.Sprintf("+%*d %s", lineNumWidth, newLineNum, line))
					newLineNum++
				} else {
					output = append(output, fmt.Sprintf("-%*d %s", lineNumWidth, oldLineNum, line))
					oldLineNum++
				}
			}
			lastWasChange = true
			continue
		}
		nextPartIsChange := i < len(parts)-1 && (parts[i+1].added || parts[i+1].removed)
		hasLeadingChange := lastWasChange
		hasTrailingChange := nextPartIsChange
		skipLine := fmt.Sprintf(" %s ...", strings.Repeat(" ", lineNumWidth))
		switch {
		case hasLeadingChange && hasTrailingChange:
			if len(raw) <= contextLines*2 {
				for _, line := range raw {
					output = append(output, fmt.Sprintf(" %*d %s", lineNumWidth, oldLineNum, line))
					oldLineNum++
					newLineNum++
				}
			} else {
				leading := raw[:contextLines]
				trailing := raw[len(raw)-contextLines:]
				skipped := len(raw) - len(leading) - len(trailing)
				for _, line := range leading {
					output = append(output, fmt.Sprintf(" %*d %s", lineNumWidth, oldLineNum, line))
					oldLineNum++
					newLineNum++
				}
				output = append(output, skipLine)
				oldLineNum += skipped
				newLineNum += skipped
				for _, line := range trailing {
					output = append(output, fmt.Sprintf(" %*d %s", lineNumWidth, oldLineNum, line))
					oldLineNum++
					newLineNum++
				}
			}
		case hasLeadingChange:
			limit := minInt(contextLines, len(raw))
			for _, line := range raw[:limit] {
				output = append(output, fmt.Sprintf(" %*d %s", lineNumWidth, oldLineNum, line))
				oldLineNum++
				newLineNum++
			}
			if skipped := len(raw) - limit; skipped > 0 {
				output = append(output, skipLine)
				oldLineNum += skipped
				newLineNum += skipped
			}
		case hasTrailingChange:
			skipped := maxInt(0, len(raw)-contextLines)
			if skipped > 0 {
				output = append(output, skipLine)
				oldLineNum += skipped
				newLineNum += skipped
			}
			for _, line := range raw[skipped:] {
				output = append(output, fmt.Sprintf(" %*d %s", lineNumWidth, oldLineNum, line))
				oldLineNum++
				newLineNum++
			}
		default:
			oldLineNum += len(raw)
			newLineNum += len(raw)
		}
		lastWasChange = false
	}
	return output, firstChangedLine
}
