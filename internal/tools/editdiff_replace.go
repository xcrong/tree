package tools

import (
	"fmt"
	"strings"
)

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

// editNotFoundHint 是匹配失败时的补句：模型常见反应是原样重试同一个 oldText，
// 提醒它回读文件（内容可能在上次读之后被改过/空白不一致）比反复猜更省调用。
const editNotFoundHint = " Re-read the file and copy the exact current text (it may have changed since your last read)."

func getNotFoundError(path string, editIndex, totalEdits int) error {
	if totalEdits == 1 {
		return fmt.Errorf("Could not find the exact text in %s. The old text must match exactly including all whitespace and newlines.%s", path, editNotFoundHint)
	}
	return fmt.Errorf("Could not find edits[%d] in %s. The oldText must match exactly including all whitespace and newlines.%s", editIndex, path, editNotFoundHint)
}

func getDuplicateError(path string, editIndex, totalEdits, occurrences int) error {
	if totalEdits == 1 {
		return fmt.Errorf("Found %d occurrences of the text in %s. The text must be unique. Please provide more context to make it unique.", occurrences, path)
	}
	return fmt.Errorf("Found %d occurrences of edits[%d] in %s. Each oldText must be unique. Please provide more context to make it unique.", occurrences, editIndex, path)
}

// editEmptyOldTextHint 点明 oldText 是待替换的原文（模型常把新内容填进 oldText 而留空它）。
const editEmptyOldTextHint = " oldText must be the exact existing text to replace (copy it from the file); put the new content in newText."

func getEmptyOldTextError(path string, editIndex, totalEdits int) error {
	if totalEdits == 1 {
		return fmt.Errorf("oldText must not be empty in %s.%s", path, editEmptyOldTextHint)
	}
	return fmt.Errorf("edits[%d].oldText must not be empty in %s.%s", editIndex, path, editEmptyOldTextHint)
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
