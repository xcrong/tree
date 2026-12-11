package prompt

import "fmt"

// TitlePrefix is the user-message prefix for title requests: test stubs recognize title
// requests by it, distinguishing them from normal turns (normal turns never carry it).
const TitlePrefix = "Write a short English title for the following user message. Output only the title itself, max 10 words, no punctuation, no quotes:\n"

// TitleMaxInput is the title input cap (runes); longer input is truncated before sending.
const TitleMaxInput = 500

// TitleMaxLen is the title result cap (runes); longer results gain ….
const TitleMaxLen = 10

// TruncRunes truncates by rune: overlong returns first n + …, short returns as-is.
// deriveTitle title truncation shares this with rewriteTitle (30 rune titles).
func TruncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// BuildWakeCompleted builds the parent wake message (child success): reposts the full Summary
// (no truncation, no Diff).
// First line stays "Sub-session {id} ({title}) completed" for frontend parseDoneLabel and old
// assertions, followed by the <subThreadResult> data block and verification instructions
// (instructions outside the block, so they are not confused with child output).
func BuildWakeCompleted(childID, childTitle, summary string) string {
	return fmt.Sprintf("Sub-session %s (%s) completed\n<subThreadResult id=%q status=\"completed\">\n%s\n</subThreadResult>\nThe sub-session has completed your dispatched task. Verify its artifacts with tools and continue the work. Do not reply with only an acknowledgement.",
		childID, childTitle, childID, summary)
}

// BuildWakeFailed builds the parent wake message (child failure): same shape as success,
// status=failed.
func BuildWakeFailed(childID, childTitle, errText string) string {
	return fmt.Sprintf("Sub-session %s (%s) failed\n<subThreadResult id=%q status=\"failed\">\n%s\n</subThreadResult>\nThe sub-session task failed. Review the error and decide to retry or switch plans. Do not reply with only an acknowledgement.",
		childID, childTitle, childID, errText)
}
