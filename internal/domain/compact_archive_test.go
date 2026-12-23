package domain

import (
	"fmt"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/textutil"
)

// makeLargeASCIISource 构造纯 ASCII 大段文本，并在中部放入可检出的 sentinel。
func makeLargeASCIISource(runes int, sentinel string) string {
	rs := make([]rune, runes)
	line := []rune(strings.Repeat("abcdefghij", 100) + "\n")
	for i := range rs {
		rs[i] = line[i%len(line)]
	}
	mid := (runes - len([]rune(sentinel))) / 2
	for i, r := range sentinel {
		rs[mid+i] = r
	}
	return string(rs)
}

// keptSourceRunes 从 TextView 输出反推实际引用的规范源首尾字符数。
func keptSourceRunes(source, view string) (int, int) {
	_, body, ok := strings.Cut(view, "\n")
	if !ok {
		return 0, 0
	}
	rs, vs := []rune(source), []rune(body)
	head := 0
	for head < len(rs) && head < len(vs) && rs[head] == vs[head] {
		head++
	}
	tail := 0
	vr := []rune(view)
	for tail < len(rs)-head && tail < len(vr)-head && rs[len(rs)-1-tail] == vr[len(vr)-1-tail] {
		tail++
	}
	return head, tail
}

// TestTextViewUsesFullSource 守文本/未知视觉视图静默丢历史 bug：
// 帧渲染成功时 OmittedMiddleChars 为 0，但帧阶段只是栅格化，规范源仍在；
// 文本视图预算足够时应尽量给出原文（含中部 sentinel），不得只留首尾各一帧。
func TestTextViewUsesFullSource(t *testing.T) {
	const sentinel = "SENTINEL_IN_THE_MIDDLE_OF_ARCHIVED_HISTORY"
	source := makeLargeASCIISource(20_000, sentinel)
	a := BuildCompactArchive(source, 0, "local")
	if len(a.Frames) == 0 || a.OmittedMiddleChars != 0 {
		t.Fatalf("前置条件不满足：应渲染出帧且帧阶段省略为 0，got frames=%d omittedMiddle=%d", len(a.Frames), a.OmittedMiddleChars)
	}
	if !strings.Contains(source, sentinel) {
		t.Fatal("sentinel 应位于规范源中部")
	}

	view, omitted := a.TextView(CompactTextViewMaxTokens)
	if omitted != 0 {
		t.Fatalf("预算足够时省略字符数应为 0，got=%d", omitted)
	}
	if !strings.Contains(view, sentinel) {
		t.Fatal("预算足够时文本视图应包含中部 sentinel 原文")
	}
	head, tail := keptSourceRunes(source, view)
	if head+tail != len([]rune(source)) {
		t.Fatalf("预算足够时应完整呈现规范源，got head=%d tail=%d total=%d", head, tail, len([]rune(source)))
	}
}

// TestTextViewBudgetOmissionIsExact 预算不足时应按 token 预算裁剪完整源，
// 返回的省略字符数与标记中的数字一致且如实，不得声称 0 chars。
func TestTextViewBudgetOmissionIsExact(t *testing.T) {
	const sentinel = "SENTINEL_IN_THE_MIDDLE_OF_ARCHIVED_HISTORY"
	source := makeLargeASCIISource(20_000, sentinel)
	a := BuildCompactArchive(source, 0, "local")

	view, omitted := a.TextView(600)
	head, tail := keptSourceRunes(source, view)
	want := len([]rune(source)) - head - tail
	if omitted != want || omitted <= 0 {
		t.Fatalf("省略字符数不实：got=%d want=%d（head=%d tail=%d）", omitted, want, head, tail)
	}
	marker := fmt.Sprintf("[...%d chars of archived history omitted", omitted)
	if !strings.Contains(view, marker) {
		t.Fatalf("文本视图应给出精确省略标记 %q，实际:\n%s", marker, view)
	}
	if !strings.Contains(view, "text-only/unknown vision view") {
		t.Fatalf("文本视图应保留可读原因说明供调用方替换，RenderNote=%q frames=%d", a.RenderNote, len(a.Frames))
	}
	if textutil.EstimateTokens(string([]rune(source)[:head])+string([]rune(source)[len([]rune(source))-tail:])) > 600 {
		t.Fatalf("引用原文超出 token 预算：head=%d tail=%d", head, tail)
	}
}

// TestTextViewUsesBudgetWhenTailShort 一端原文很短时应把剩余额度回补给另一端，
// 不浪费 token 预算（保持尽可能多的原文）。
func TestTextViewUsesBudgetWhenTailShort(t *testing.T) {
	source := makeLargeASCIISource(20_000, "MIDDLE_SENTINEL")
	source = source[:len(source)-100] + strings.Repeat("Z", 100) // 尾部短且易识别
	a := BuildCompactArchive(source, 0, "local")

	view, omitted := a.TextView(600)
	head, tail := keptSourceRunes(source, view)
	if head+tail != 2400 || omitted != len([]rune(source))-2400 {
		t.Fatalf("应把尾部未用额度回补给头部并最大化保留：head=%d tail=%d omitted=%d", head, tail, omitted)
	}
	if !strings.Contains(view, fmt.Sprintf("[...%d chars of archived history omitted", omitted)) {
		t.Fatal("精确省略标记缺失")
	}
}

// TestTextViewCountsTruncatedSourceNotFrameDrops 源截断须计入省略，
// 而帧阶段丢弃不得与文本视图重复计数（源文本仍在且已呈现）。
func TestTextViewCountsTruncatedSourceNotFrameDrops(t *testing.T) {
	source := makeLargeASCIISource(2_000, "MIDDLE_SENTINEL")
	a := BuildCompactArchive(source, 137, "local")
	a.OmittedMiddleChars = 4_321 // 模拟帧预算丢掉的旧字符：源仍在

	view, omitted := a.TextView(2_000)
	if !strings.Contains(view, "MIDDLE_SENTINEL") {
		t.Fatal("规范源小于预算时应完整呈现")
	}
	if omitted != 137 {
		t.Fatalf("应只计源截断 137 字符，不重复计帧阶段丢弃，got=%d", omitted)
	}
	if !strings.Contains(view, "[...137 chars of archived history omitted") {
		t.Fatalf("标记应精确显示源截断字符数，实际:\n%s", view)
	}
}
