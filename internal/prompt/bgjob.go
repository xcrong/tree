package prompt

import (
	"fmt"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/textutil"
)

// BuildWakeExec builds the parent wake message for a finished background exec job.
// First line keeps the machine-readable shape the frontend parses, followed by the
// <backgroundExecResult> block carrying the tail preview (caller reads at most a
// 64KB tail window and passes at most 8KB here) and the full log path.
func BuildWakeExec(jobID, cmd, status string, exitCode int, hasExit bool, duration, timeout time.Duration, logPath, preview, errText string) string {
	word := "failed"
	if status == "completed" {
		word = "completed"
	}
	head := fmt.Sprintf("Background exec %s (%s) %s", jobID, textutil.TruncRunes(strings.ReplaceAll(cmd, "\n", " "), 80), word)
	if status == "timeout" {
		to := timeout
		if to <= 0 {
			to = duration
		}
		head += fmt.Sprintf(" (timeout after %s)", bgDurationText(to))
	}
	if hasExit {
		head += fmt.Sprintf(" (exit %d, %s)", exitCode, bgDurationText(duration))
	} else {
		head += fmt.Sprintf(" (%s)", bgDurationText(duration))
	}
	exitAttr := ""
	if hasExit {
		exitAttr = fmt.Sprintf(" exitCode=\"%d\"", exitCode)
	}
	var sb strings.Builder
	sb.WriteString(head + "\n")
	sb.WriteString(fmt.Sprintf("<backgroundExecResult id=%q status=%q%s duration=%q>\n", jobID, status, exitAttr, bgDurationText(duration)))
	body := strings.TrimRight(preview, "\n")
	if body != "" {
		sb.WriteString(body + "\n")
	}
	if strings.TrimSpace(errText) != "" {
		sb.WriteString(strings.TrimSpace(errText) + "\n")
	}
	sb.WriteString("</backgroundExecResult>\n")
	sb.WriteString(fmt.Sprintf("Full output log: %s\n", logPath))
	sb.WriteString("Check the artifacts and output above, then continue the work. Do not reply with only an acknowledgement.")
	return sb.String()
}

func bgDurationText(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		ms := d.Round(10*time.Millisecond) / time.Millisecond
		return fmt.Sprintf("%dms", ms)
	}
	sec := d.Round(100 * time.Millisecond)
	if sec == sec.Truncate(time.Second) {
		return fmt.Sprintf("%ds", int64(sec/time.Second))
	}
	return fmt.Sprintf("%.1fs", sec.Seconds())
}
