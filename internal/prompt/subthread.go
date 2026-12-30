package prompt

import (
	"fmt"

	"github.com/xcrong/tree/internal/textutil"
)

// TitlePrefix is the user-message prefix for title requests: test stubs recognize title
// requests by it, distinguishing them from normal turns (normal turns never carry it).
// The instruction stays in English (model-facing prompts are English), but the title
// itself must follow the user message's language — never translate to a fixed language.
const TitlePrefix = "Write a short title for the following user message, in the same language as the message (do not translate). Output only the title itself, at most 10 words or 10 CJK characters, no punctuation, no quotes:\n"

// TitleMaxInput is the title input cap (runes); longer input is truncated before sending.
const TitleMaxInput = 500

// TitleMaxLen is the title result cap (runes); longer results gain ….
// Safety net only, aligned with the 30-rune deriveTitle fallback cap: the prompt asks
// for ~10 words/characters, but 10 runes would slice a valid English title mid-word.
const TitleMaxLen = 30

// TruncRunes truncates by rune: overlong returns first n + …, short returns as-is.
// deriveTitle title truncation shares this with rewriteTitle (30 rune titles).
// 真源 internal/textutil.TruncRunes（带 n<=0 守卫）。
func TruncRunes(s string, n int) string {
	return textutil.TruncRunes(s, n)
}

// BuildWakeCompleted builds the parent wake message (child success): reposts the full Summary
// (no truncation, no Diff).
// First line stays "SubThread {id} ({title}) completed" for frontend parseDoneLabel and old
// assertions, followed by the <subThreadResult> data block and verification instructions
// (instructions outside the block, so they are not confused with child output).
func BuildWakeCompleted(childID, childTitle, summary string) string {
	return fmt.Sprintf("SubThread %s (%s) completed\n<subThreadResult id=%q status=\"completed\">\n%s\n</subThreadResult>\nThe SubThread has completed your dispatched task. Verify its artifacts with tools and continue the work. Do not reply with only an acknowledgement.",
		childID, childTitle, childID, summary)
}

// BuildWakeFailed builds the parent wake message (child failure): same shape as success,
// status=failed.
func BuildWakeFailed(childID, childTitle, errText string) string {
	return fmt.Sprintf("SubThread %s (%s) failed\n<subThreadResult id=%q status=\"failed\">\n%s\n</subThreadResult>\nThe SubThread task failed. Review the error and decide to retry or switch plans. Do not reply with only an acknowledgement.",
		childID, childTitle, childID, errText)
}

// BuildWakeInterrupted builds the parent wake message for a child the parent itself
// stopped via sub_interrupt: same shape, status=interrupted, so the parent can tell
// "I stopped it" apart from a crash. Body avoids the words completed/failed so the
// frontend done-label fallback never misreads the outcome.
func BuildWakeInterrupted(childID, childTitle string) string {
	return fmt.Sprintf("SubThread %s (%s) interrupted\n<subThreadResult id=%q status=\"interrupted\">\nStopped by the parent Thread via sub_interrupt before it finished; no summary was produced. Any partial file changes it already made remain on disk.\n</subThreadResult>\nThe SubThread was stopped at your request. Verify any partial artifacts with tools before continuing, then close the loop. Do not reply with only an acknowledgement.",
		childID, childTitle, childID)
}
