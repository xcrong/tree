package tools

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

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
