package tools

import (
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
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

// applyReplacementsToOriginal 把在 LF 归一化文本上算出的替换套回原文，未触及的行保留原行尾。
func applyReplacementsToOriginal(original string, replacements []textReplacement) string {
	crlfBefore := 0
	nextCrlf := strings.Index(original, "\r\n")
	toOriginal := func(offset int) int {
		for nextCrlf != -1 && nextCrlf-crlfBefore < offset {
			crlfBefore++
			i := strings.Index(original[nextCrlf+2:], "\r\n")
			if i == -1 {
				nextCrlf = -1
			} else {
				nextCrlf += 2 + i
			}
		}
		return offset + crlfBefore
	}

	var parts []string
	endsWithCr := false
	push := func(part string) {
		if len(part) == 0 {
			return
		}
		// 接缝两侧的孤立 CR 与 LF 会合成 CRLF，补一个 LF 保持 diff 展示的行尾语义。
		if endsWithCr && part[0] == '\n' {
			parts = append(parts, "\n")
		}
		parts = append(parts, part)
		endsWithCr = part[len(part)-1] == '\r'
	}
	position := 0
	for _, r := range replacements {
		start := toOriginal(r.matchIndex)
		push(original[position:start])
		ending := getLineEndingAt(original, start)
		newText := r.newText
		if ending != "\n" {
			newText = strings.ReplaceAll(newText, "\n", ending)
		}
		push(newText)
		position = toOriginal(r.matchIndex + r.matchLength)
	}
	push(original[position:])
	return strings.Join(parts, "")
}

// getLineEndingAt 取 offset 所在行的行尾；末行无 LF 时沿用上一个 LF 的行尾风格，全文无 LF 时按是否含 CR 判断经典 Mac 行尾。
func getLineEndingAt(content string, offset int) string {
	if offset > len(content) {
		offset = len(content)
	}
	lineFeed := strings.IndexByte(content[offset:], '\n')
	absolute := false
	if lineFeed == -1 {
		// LastIndexByte 返回 content 中的绝对下标，不能再叠加 offset。
		lineFeed = strings.LastIndexByte(content[:offset], '\n')
		absolute = true
	}
	if lineFeed == -1 {
		if strings.ContainsRune(content, '\r') {
			return "\r"
		}
		return "\n"
	}
	idx := offset + lineFeed
	if absolute {
		idx = lineFeed
	}
	if idx > 0 && content[idx-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

func jsTrimEnd(s string) string {
	return strings.TrimRightFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\uFEFF'
	})
}

// normalizeForFuzzyMatch 对齐 pi 的渐进归一化：NFKC、去行尾空白、弯引号/破折号/特殊空格转 ASCII。
func normalizeForFuzzyMatch(text string) string {
	lines := strings.Split(norm.NFKC.String(text), "\n")
	for i, line := range lines {
		lines[i] = jsTrimEnd(line)
	}
	s := strings.Join(lines, "\n")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '\u2018' && r <= '\u201B':
			b.WriteByte('\'')
		case r >= '\u201C' && r <= '\u201F':
			b.WriteByte('"')
		case r == '\u2010' || r == '\u2011' || r == '\u2012' || r == '\u2013' || r == '\u2014' || r == '\u2015' || r == '\u2212':
			b.WriteByte('-')
		case r == '\u00A0' || (r >= '\u2002' && r <= '\u200A') || r == '\u202F' || r == '\u205F' || r == '\u3000':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func fuzzyFindText(content, oldText string) fuzzyMatchResult {
	if idx := strings.Index(content, oldText); idx != -1 {
		return fuzzyMatchResult{found: true, index: idx, matchLength: len(oldText), contentForReplacement: content}
	}
	fuzzyContent := normalizeForFuzzyMatch(content)
	fuzzyOld := normalizeForFuzzyMatch(oldText)
	if idx := strings.Index(fuzzyContent, fuzzyOld); idx != -1 {
		return fuzzyMatchResult{
			found: true, index: idx, matchLength: len(fuzzyOld),
			usedFuzzyMatch: true, contentForReplacement: fuzzyContent,
		}
	}
	return fuzzyMatchResult{found: false, index: -1, contentForReplacement: content}
}

// usedFuzzyMatch=false 时按原文精确计数，避免归一化伪命中误杀精确唯一匹配。
func countOccurrences(content, oldText string, usedFuzzyMatch bool) int {
	if oldText == "" {
		return 0
	}
	if !usedFuzzyMatch {
		return strings.Count(content, oldText)
	}
	fuzzyContent := normalizeForFuzzyMatch(content)
	fuzzyOld := normalizeForFuzzyMatch(oldText)
	if fuzzyOld == "" {
		return 0
	}
	count := 0
	pos := 0
	for {
		idx := strings.Index(fuzzyContent[pos:], fuzzyOld)
		if idx == -1 {
			return count
		}
		count++
		pos += idx + len(fuzzyOld)
	}
}

func getNotFoundError(path string, editIndex, totalEdits int) error {
	if totalEdits == 1 {
		return fmt.Errorf("Could not find the exact text in %s. The old text must match exactly including all whitespace and newlines.", path)
	}
	return fmt.Errorf("Could not find edits[%d] in %s. The oldText must match exactly including all whitespace and newlines.", editIndex, path)
}

func getDuplicateError(path string, editIndex, totalEdits, occurrences int) error {
	if totalEdits == 1 {
		return fmt.Errorf("Found %d occurrences of the text in %s. The text must be unique. Please provide more context to make it unique.", occurrences, path)
	}
	return fmt.Errorf("Found %d occurrences of edits[%d] in %s. Each oldText must be unique. Please provide more context to make it unique.", occurrences, editIndex, path)
}

func getEmptyOldTextError(path string, editIndex, totalEdits int) error {
	if totalEdits == 1 {
		return fmt.Errorf("oldText must not be empty in %s.", path)
	}
	return fmt.Errorf("edits[%d].oldText must not be empty in %s.", editIndex, path)
}

func getNoChangeError(path string, totalEdits int) error {
	if totalEdits == 1 {
		return fmt.Errorf("No changes made to %s. The replacement produced identical content. This might indicate an issue with special characters or the text not existing as expected.", path)
	}
	return fmt.Errorf("No changes made to %s. The replacements produced identical content.", path)
}

type appliedEditsResult struct {
	baseContent  string
	newContent   string
	replacements []textReplacement
}

// applyEditsToNormalizedContent 所有 oldText 都对同一份原始（归一化）内容匹配，按逆序套用以保持偏移稳定。
func applyEditsToNormalizedContent(normalizedContent string, edits []textEdit, path string) (appliedEditsResult, error) {
	normalizedEdits := make([]textEdit, len(edits))
	for i, e := range edits {
		normalizedEdits[i] = textEdit{oldText: normalizeToLF(e.oldText), newText: normalizeToLF(e.newText)}
	}
	for i, e := range normalizedEdits {
		if len(e.oldText) == 0 {
			return appliedEditsResult{}, getEmptyOldTextError(path, i, len(normalizedEdits))
		}
	}

	usedFuzzyMatch := false
	for _, e := range normalizedEdits {
		if fuzzyFindText(normalizedContent, e.oldText).usedFuzzyMatch {
			usedFuzzyMatch = true
			break
		}
	}
	replacementBase := normalizedContent
	if usedFuzzyMatch {
		replacementBase = normalizeForFuzzyMatch(normalizedContent)
	}

	matched := make([]textReplacement, 0, len(normalizedEdits))
	for i, e := range normalizedEdits {
		m := fuzzyFindText(replacementBase, e.oldText)
		if !m.found {
			return appliedEditsResult{}, getNotFoundError(path, i, len(normalizedEdits))
		}
		if occ := countOccurrences(replacementBase, e.oldText, m.usedFuzzyMatch); occ > 1 {
			return appliedEditsResult{}, getDuplicateError(path, i, len(normalizedEdits), occ)
		}
		matched = append(matched, textReplacement{
			matchIndex: m.index, matchLength: m.matchLength,
			newText: e.newText,
		})
	}

	sortReplacements(matched)
	for i := 1; i < len(matched); i++ {
		prev, cur := matched[i-1], matched[i]
		if prev.matchIndex+prev.matchLength > cur.matchIndex {
			return appliedEditsResult{}, fmt.Errorf(
				"edits[%d] and edits[%d] overlap in %s. Merge them into one edit or target disjoint regions.",
				i-1, i, path)
		}
	}

	replacements := matched
	if usedFuzzyMatch {
		var err error
		replacements, err = widenReplacementsToLines(normalizedContent, replacementBase, matched)
		if err != nil {
			return appliedEditsResult{}, err
		}
	}
	newContent := applyReplacements(normalizedContent, replacements, 0)
	if normalizedContent == newContent {
		return appliedEditsResult{}, getNoChangeError(path, len(normalizedEdits))
	}
	return appliedEditsResult{
		baseContent:  normalizedContent,
		newContent:   newContent,
		replacements: replacements,
	}, nil
}

func sortReplacements(replacements []textReplacement) {
	for i := 1; i < len(replacements); i++ {
		for j := i; j > 0 && replacements[j].matchIndex < replacements[j-1].matchIndex; j-- {
			replacements[j], replacements[j-1] = replacements[j-1], replacements[j]
		}
	}
}

func applyReplacements(content string, replacements []textReplacement, offset int) string {
	result := content
	for i := len(replacements) - 1; i >= 0; i-- {
		r := replacements[i]
		idx := r.matchIndex - offset
		result = result[:idx] + r.newText + result[idx+r.matchLength:]
	}
	return result
}

type lineSpan struct{ start, end int }

func splitLinesWithEndings(content string) []string {
	var out []string
	start := 0
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			out = append(out, content[start:i+1])
			start = i + 1
		}
	}
	if start < len(content) {
		out = append(out, content[start:])
	}
	return out
}

func getLineSpans(content string) []lineSpan {
	lines := splitLinesWithEndings(content)
	spans := make([]lineSpan, 0, len(lines))
	offset := 0
	for _, l := range lines {
		spans = append(spans, lineSpan{start: offset, end: offset + len(l)})
		offset += len(l)
	}
	return spans
}

func getReplacementLineRange(lines []lineSpan, r textReplacement) (int, int, error) {
	startLine := -1
	for i, line := range lines {
		if r.matchIndex >= line.start && r.matchIndex < line.end {
			startLine = i
			break
		}
	}
	if startLine == -1 {
		return 0, 0, fmt.Errorf("Replacement range is outside the base content.")
	}
	endLine := startLine
	for endLine < len(lines) && lines[endLine].end < r.matchIndex+r.matchLength {
		endLine++
	}
	if endLine >= len(lines) {
		return 0, 0, fmt.Errorf("Replacement range is outside the base content.")
	}
	return startLine, endLine + 1, nil
}

func widenReplacementsToLines(originalContent, baseContent string, replacements []textReplacement) ([]textReplacement, error) {
	originalLines := getLineSpans(originalContent)
	baseLines := getLineSpans(baseContent)
	if len(originalLines) != len(baseLines) {
		return nil, fmt.Errorf("Cannot preserve unchanged lines because the base content has a different line count.")
	}
	type group struct {
		startLine, endLine int
		replacements       []textReplacement
	}
	sorted := append([]textReplacement(nil), replacements...)
	sortReplacements(sorted)
	var groups []group
	for _, r := range sorted {
		startLine, endLine, err := getReplacementLineRange(baseLines, r)
		if err != nil {
			return nil, err
		}
		if n := len(groups); n > 0 && startLine < groups[n-1].endLine {
			groups[n-1].endLine = maxInt(groups[n-1].endLine, endLine)
			groups[n-1].replacements = append(groups[n-1].replacements, r)
			continue
		}
		groups = append(groups, group{startLine: startLine, endLine: endLine, replacements: []textReplacement{r}})
	}
	out := make([]textReplacement, 0, len(groups))
	for _, g := range groups {
		baseStart := baseLines[g.startLine].start
		baseEnd := baseLines[g.endLine-1].end
		origStart := originalLines[g.startLine].start
		out = append(out, textReplacement{
			matchIndex:  origStart,
			matchLength: originalLines[g.endLine-1].end - origStart,
			newText:     applyReplacements(baseContent[baseStart:baseEnd], g.replacements, baseStart),
		})
	}
	return out, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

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
