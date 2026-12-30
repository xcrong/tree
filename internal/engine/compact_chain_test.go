package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

const (
	chainRawImage     = "RAW_USER_IMAGE_PAYLOAD_MUST_NOT_LEAK"
	chainHiddenReason = "HIDDEN_REASONING_MUST_NOT_LEAK"
)

// chainTextMsg 造定长、带唯一标记的消息，便于精确构造切点并断言顺序/去重。
func chainTextMsg(role, tag string) domain.Message {
	return domain.Message{Role: role, Blocks: []domain.Block{
		{Kind: "text", Text: tag + "-" + strings.Repeat("x", 360)},
	}}
}

// chainInitialStream 造 24 条真实消息：20 条将被首轮归档（含工具配对、图片与隐藏思考），
// 4 条作为首轮保留尾部。
func chainInitialStream() []domain.Message {
	msgs := make([]domain.Message, 0, 24)
	for i := 0; i < 20; i++ {
		tag := "A" + strings.Repeat("0", 2-len(itoa(i))) + itoa(i)
		switch i {
		case 5:
			msgs = append(msgs, domain.Message{Role: "user", Blocks: []domain.Block{
				{Kind: "text", Text: tag + "-" + strings.Repeat("x", 360)},
				{Kind: "image", Name: "att-secret", Args: chainRawImage},
				{Kind: "reasoning", Text: chainHiddenReason},
			}})
		case 8:
			msgs = append(msgs, domain.Message{Role: "assistant", Blocks: []domain.Block{
				{Kind: "text", Text: tag + "-" + strings.Repeat("x", 360)},
				{Kind: "toolcall", ToolID: "chain-1", Name: "read", Args: "CHAIN_TOOL_ARGS"},
			}})
		case 9:
			msgs = append(msgs, domain.Message{Role: "tool", Blocks: []domain.Block{
				{Kind: "toolresult", ToolID: "chain-1", Text: tag + "-CHAIN_TOOL_RESULT-" + strings.Repeat("x", 360)},
			}})
		default:
			msgs = append(msgs, chainTextMsg("user", tag))
		}
	}
	for i := 20; i < 24; i++ {
		msgs = append(msgs, chainTextMsg("assistant", "B"+itoa(i)))
	}
	return msgs
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// budgetForRelSplit 选一个只让 findCompactSplit 落在 win+rel 的尾部预算。
func budgetForRelSplit(t *testing.T, snap []domain.Message, win, rel int) int {
	t.Helper()
	budget := estimateThreadMsgs(snap[win+rel:]) + 10
	if got := findCompactSplit(snap, win, budget); got != rel {
		t.Fatalf("构造切点失败：win=%d 期望相对切点 %d，实际 %d（budget=%d）", win, rel, got, budget)
	}
	return budget
}

func chainSetup(t *testing.T) (*Engine, string, string) {
	t.Helper()
	e := New(&stubCompactRecorder{}, events.NewEventBus(), tools.NewRegistry())
	storeDir := t.TempDir()
	e.SetStoreDir(storeDir)
	th := e.CreateThread(context.Background(), "连续压缩", []domain.Workspace{{Path: storeDir}})
	return e, th.ID, storeDir
}

func chainSetStream(t *testing.T, e *Engine, threadID string, msgs []domain.Message) {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	thr := e.threads[threadID]
	thr.Messages = append([]domain.Message(nil), msgs...)
	if err := e.persistThreadLocked(thr); err != nil {
		t.Fatalf("初始落盘失败: %v", err)
	}
}

func chainStream(t *testing.T, e *Engine, threadID string) []domain.Message {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]domain.Message(nil), e.threads[threadID].Messages...)
}

func chainCompactInfo(t *testing.T, m domain.Message) *domain.CompactInfo {
	t.Helper()
	if !isCompactOnly(m) || len(m.Blocks) == 0 || m.Blocks[0].Compact == nil {
		t.Fatalf("期望压缩块，实际 %+v", m)
	}
	return m.Blocks[0].Compact
}

func chainAllText(req *providers.ChatReq) string {
	var sb strings.Builder
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			sb.WriteString(b.Text)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

func assertChainChronologicalOnce(t *testing.T, s string, tags ...string) {
	t.Helper()
	idx := make([]int, len(tags))
	for i, tag := range tags {
		idx[i] = strings.Index(s, tag)
		if n := strings.Count(s, tag); n != 1 {
			t.Fatalf("期望标记 %q 仅出现 1 次，实际 %d 次；全文：\n%s", tag, n, s)
		}
	}
	for i := 1; i < len(idx); i++ {
		if idx[i-1] >= idx[i] {
			t.Fatalf("标记顺序错乱：%q 应在 %q 之前；全文：\n%s", tags[i-1], tags[i], s)
		}
	}
}

func assertChainSanitized(t *testing.T, s string) {
	t.Helper()
	if strings.Contains(s, chainRawImage) || strings.Contains(s, chainHiddenReason) {
		t.Fatalf("归档/请求泄露原始图片或隐藏思考：\n%s", s)
	}
	if !strings.Contains(s, "[Image attachment omitted]") {
		t.Fatalf("图片应被显式省略标记替代：\n%s", s)
	}
	if strings.Contains(s, "HIDDEN_REASONING") {
		t.Fatalf("隐藏思考不得进归档：\n%s", s)
	}
}

// 连续本地压缩：首轮 marker 追加在流尾（KeptFrom=20），二轮 split 落在其之前（21<24）。
// 新归档必须继承首轮归档且按时间序只含一次，不能重复已归档消息/保留尾部，
// 模型请求也只能展开一次累计归档。
func TestCompactChainLocalToLocal(t *testing.T) {
	e, id, storeDir := chainSetup(t)
	initial := chainInitialStream()
	chainSetStream(t, e, id, initial)

	budget1 := budgetForRelSplit(t, initial, 0, 20)
	if err := e.compactLocalNow(context.Background(), id, nil, "", budget1); err != nil {
		t.Fatalf("首轮本地归档失败: %v", err)
	}
	first := chainStream(t, e, id)
	if len(first) != len(initial)+1 {
		t.Fatalf("首轮应只在流尾追加压缩块：期望 %d 条，实际 %d", len(initial)+1, len(first))
	}
	ci1 := chainCompactInfo(t, first[len(initial)])
	if ci1.ArchivePath == "" || ci1.KeptFrom != 20 || ci1.Mode != "local" {
		t.Fatalf("首轮压缩块元数据不符：%+v", ci1)
	}
	a1, err := domain.LoadCompactArchive(storeDir, id, ci1.ArchivePath)
	if err != nil {
		t.Fatalf("首轮归档读取失败: %v", err)
	}
	assertChainChronologicalOnce(t, a1.Source, "A00-", "A05-", "CHAIN_TOOL_ARGS", "CHAIN_TOOL_RESULT", "A19-")
	assertChainSanitized(t, a1.Source)
	if strings.Contains(a1.Source, "B20-") {
		t.Fatalf("首轮归档不得含保留尾部：\n%s", a1.Source)
	}

	// 首轮压缩之后新增两条消息，落盘流只追加。
	streamPath := filepath.Join(storeDir, id, "thread.jsonl")
	beforeBytes, err := os.ReadFile(streamPath)
	if err != nil {
		t.Fatalf("读落盘流失败: %v", err)
	}
	afterFirst := append(first, chainTextMsg("user", "N25-"), chainTextMsg("assistant", "N26-"))
	chainSetStream(t, e, id, afterFirst)

	win := windowStart(afterFirst)
	if win != 20 {
		t.Fatalf("二轮窗口起点应为 20，实际 %d", win)
	}
	// split 落在旧 marker（下标 24）之前，这是连续压缩的常见形态。
	budget2 := budgetForRelSplit(t, afterFirst, win, 1)
	if win+1 >= len(initial) {
		t.Fatal("复现条件：二轮 split 必须在旧 marker 之前")
	}
	if err := e.compactLocalNow(context.Background(), id, nil, "", budget2); err != nil {
		t.Fatalf("二轮本地归档失败: %v", err)
	}
	final := chainStream(t, e, id)
	if len(final) != len(afterFirst)+1 {
		t.Fatalf("二轮应只追加压缩块：期望 %d 条，实际 %d", len(afterFirst)+1, len(final))
	}
	ci2 := chainCompactInfo(t, final[len(final)-1])
	if ci2.ArchivePath == "" || ci2.KeptFrom != 21 || ci2.ArchivePath == ci1.ArchivePath {
		t.Fatalf("二轮压缩块元数据不符：%+v", ci2)
	}
	// 追加不改旧消息位置与旧块内容。
	for i := range afterFirst {
		if final[i].Blocks[0].Text != afterFirst[i].Blocks[0].Text {
			t.Fatalf("下标 %d 的消息被改动", i)
		}
	}
	afterBytes, err := os.ReadFile(streamPath)
	if err != nil {
		t.Fatalf("读落盘流失败: %v", err)
	}
	if !strings.HasPrefix(string(afterBytes), string(beforeBytes)) {
		t.Fatal("磁盘消息流必须是 append-only")
	}

	a2, err := domain.LoadCompactArchive(storeDir, id, ci2.ArchivePath)
	if err != nil {
		t.Fatalf("二轮归档读取失败: %v", err)
	}
	// 二轮归档必须继承首轮归档（仅出现一次、chronological）并追加 B20，不含保留尾部与新增。
	assertChainChronologicalOnce(t, a2.Source, "A00-", "A05-", "CHAIN_TOOL_ARGS", "CHAIN_TOOL_RESULT", "A19-", "B20-")
	assertChainSanitized(t, a2.Source)
	for _, tag := range []string{"B21-", "B22-", "B23-", "N25-", "N26-"} {
		if strings.Contains(a2.Source, tag) {
			t.Fatalf("二轮归档不应含保留尾部/新增 %q", tag)
		}
	}

	req, err := e.buildReqErr(id)
	if err != nil || req == nil {
		t.Fatalf("重建请求失败: %v", err)
	}
	view := chainAllText(req)
	if n := strings.Count(view, "oldest→newest, recent tail follows verbatim"); n != 1 {
		t.Fatalf("模型请求应只展开一份累计归档，实际 %d 份：\n%s", n, view)
	}
	assertChainChronologicalOnce(t, view, "A00-", "A05-", "A19-", "B20-", "B21-", "B22-", "B23-", "N25-", "N26-")
	assertChainSanitized(t, view)

	// 第三轮本地压缩：旧 marker C1/C2 落在 [win, keptFrom) 内，须被累计基源覆盖而非逐块拼接；
	// 新归档继承第二轮累计源并仅追加其后的真实消息，保留尾部不重复。
	win = windowStart(final)
	if win != 21 {
		t.Fatalf("三轮窗口起点应为 21，实际 %d", win)
	}
	third := append(final, chainTextMsg("user", "M28-"), chainTextMsg("assistant", "M29-"))
	chainSetStream(t, e, id, third)
	budget3 := budgetForRelSplit(t, third, win, 8)
	if err := e.compactLocalNow(context.Background(), id, nil, "", budget3); err != nil {
		t.Fatalf("三轮本地归档失败: %v", err)
	}
	final3 := chainStream(t, e, id)
	ci3 := chainCompactInfo(t, final3[len(final3)-1])
	if ci3.ArchivePath == "" || ci3.KeptFrom != 29 {
		t.Fatalf("三轮压缩块元数据不符：%+v", ci3)
	}
	a3, err := domain.LoadCompactArchive(storeDir, id, ci3.ArchivePath)
	if err != nil {
		t.Fatalf("三轮归档读取失败: %v", err)
	}
	assertChainChronologicalOnce(t, a3.Source, "A00-", "A05-", "A09-CHAIN_TOOL_RESULT", "A19-", "B20-", "B21-", "N25-", "M28-")
	assertChainSanitized(t, a3.Source)
	if strings.Contains(a3.Source, "M29-") || strings.Count(a3.Source, "A00-") != 1 || strings.Count(a3.Source, "B20-") != 1 {
		t.Fatalf("三轮归档重复旧归档或吞入保留尾部：\n%s", a3.Source)
	}
	req3, err := e.buildReqErr(id)
	if err != nil || req3 == nil {
		t.Fatalf("三轮重建请求失败: %v", err)
	}
	view3 := chainAllText(req3)
	if n := strings.Count(view3, "oldest→newest, recent tail follows verbatim"); n != 1 {
		t.Fatalf("三轮模型请求应只展开一份累计归档，实际 %d 份：\n%s", n, view3)
	}
	assertChainChronologicalOnce(t, view3, "A00-", "A19-", "B20-", "B21-", "N25-", "M28-", "M29-")
	assertChainSanitized(t, view3)
}

// 本地归档 → soft 摘要：旧 marker 留在窗口内且二轮 split 在其之前；
// soft 总结输入与新归档都必须继承首轮归档且仅出现一次，模型请求不重复旧归档/保留尾部。
func TestCompactChainLocalToSoft(t *testing.T) {
	e, id, storeDir := chainSetup(t)
	initial := chainInitialStream()
	chainSetStream(t, e, id, initial)

	budget1 := budgetForRelSplit(t, initial, 0, 20)
	if err := e.compactLocalNow(context.Background(), id, nil, "", budget1); err != nil {
		t.Fatalf("首轮本地归档失败: %v", err)
	}
	first := chainStream(t, e, id)
	ci1 := chainCompactInfo(t, first[len(initial)])
	if ci1.ArchivePath == "" || ci1.KeptFrom != 20 || ci1.Mode != "local" {
		t.Fatalf("首轮压缩块元数据不符：%+v", ci1)
	}
	a1, err := domain.LoadCompactArchive(storeDir, id, ci1.ArchivePath)
	if err != nil {
		t.Fatalf("首轮归档读取失败: %v", err)
	}
	assertChainChronologicalOnce(t, a1.Source, "A00-", "A05-", "CHAIN_TOOL_ARGS", "CHAIN_TOOL_RESULT", "A19-")
	assertChainSanitized(t, a1.Source)

	afterFirst := append(first, chainTextMsg("user", "N25-"), chainTextMsg("assistant", "N26-"))
	chainSetStream(t, e, id, afterFirst)
	win := windowStart(afterFirst)
	budget2 := budgetForRelSplit(t, afterFirst, win, 1)
	if win+1 >= len(initial) {
		t.Fatal("复现条件：二轮 split 必须在旧 marker 之前")
	}
	if err := e.compactNow(context.Background(), id, "", e.provider, "", budget2, "soft"); err != nil {
		t.Fatalf("二轮 soft 压缩失败: %v", err)
	}
	final := chainStream(t, e, id)
	ci2 := chainCompactInfo(t, final[len(final)-1])
	if ci2.ArchivePath == "" || ci2.Mode != "soft" || ci2.KeptFrom != 21 {
		t.Fatalf("二轮 soft 压缩块元数据不符：%+v", ci2)
	}

	rec := e.provider.(*stubCompactRecorder)
	rec.mu.Lock()
	reqs := append([]providers.ChatReq(nil), rec.reqs...)
	rec.mu.Unlock()
	if len(reqs) != 1 {
		t.Fatalf("soft 应恰调一次 LLM 总结，实际 %d 次", len(reqs))
	}
	// 压缩总结是同 Thread 的旁路调用：两个标识必须与本 Thread 一致。
	if reqs[0].ThreadID != id {
		t.Fatalf("压缩总结应带本 Thread 的 ThreadID %q，实际 %q", id, reqs[0].ThreadID)
	}
	if want := e.sessionID(id); reqs[0].SessionID != want {
		t.Fatalf("压缩总结应带本 Thread 的会话标识 %q，实际 %q", want, reqs[0].SessionID)
	}
	transcript := chainAllText(&reqs[0])
	assertChainChronologicalOnce(t, transcript, "A00-", "A05-", "CHAIN_TOOL_ARGS", "CHAIN_TOOL_RESULT", "A19-", "B20-")
	assertChainSanitized(t, transcript)
	if strings.Contains(transcript, "B21-") {
		t.Fatalf("总结输入不得含保留尾部：\n%s", transcript)
	}

	a2, err := domain.LoadCompactArchive(storeDir, id, ci2.ArchivePath)
	if err != nil {
		t.Fatalf("二轮归档读取失败: %v", err)
	}
	assertChainChronologicalOnce(t, a2.Source, "A00-", "A05-", "CHAIN_TOOL_ARGS", "CHAIN_TOOL_RESULT", "A19-", "B20-", "[LLM compact summary]")
	assertChainSanitized(t, a2.Source)
	for _, tag := range []string{"B21-", "B22-", "B23-", "N25-", "N26-"} {
		if strings.Contains(a2.Source, tag) {
			t.Fatalf("二轮 soft 归档不应含保留尾部/新增 %q", tag)
		}
	}

	req, err := e.buildReqErr(id)
	if err != nil || req == nil {
		t.Fatalf("重建请求失败: %v", err)
	}
	view := chainAllText(req)
	if n := strings.Count(view, "oldest→newest, recent tail follows verbatim"); n != 1 {
		t.Fatalf("模型请求应只展开一份累计归档，实际 %d 份：\n%s", n, view)
	}
	assertChainChronologicalOnce(t, view, "A00-", "A05-", "A19-", "B20-", "B21-", "B22-", "B23-", "N25-", "N26-")
	assertChainSanitized(t, view)
}

// 旧格式兼容：无 ArchivePath 的 snapshot/auto 头块按 CompactPromptText 文本兜底继承，
// 不与后续版本化归档冲突或重复。
func TestCompactChainLegacyHeadCompat(t *testing.T) {
	e, id, storeDir := chainSetup(t)
	legacyHead := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact",
		Text: "legacy", Compact: &domain.CompactInfo{Mode: "snapshot", Before: 10, KeptFrom: 2}}}}
	stream := []domain.Message{
		chainTextMsg("user", "OLD0-"),
		chainTextMsg("assistant", "OLD1-"),
		legacyHead,
		chainTextMsg("user", "K02-"),
		chainTextMsg("assistant", "K03-"),
	}
	chainSetStream(t, e, id, stream)
	budget := budgetForRelSplit(t, stream, 2, 2)
	if err := e.compactLocalNow(context.Background(), id, nil, "", budget); err != nil {
		t.Fatalf("旧格式后续本地归档失败: %v", err)
	}
	got := chainStream(t, e, id)
	ci := chainCompactInfo(t, got[len(got)-1])
	a, err := domain.LoadCompactArchive(storeDir, id, ci.ArchivePath)
	if err != nil {
		t.Fatalf("归档读取失败: %v", err)
	}
	assertChainChronologicalOnce(t, a.Source, "[Prior compaction]", "[History snapshot]", "K02-")
	if strings.Contains(a.Source, "K03-") {
		t.Fatalf("保留尾部不应进归档：\n%s", a.Source)
	}
	req, err := e.buildReqErr(id)
	if err != nil || req == nil {
		t.Fatalf("重建请求失败: %v", err)
	}
	view := chainAllText(req)
	assertChainChronologicalOnce(t, view, "[History snapshot]", "K02-", "K03-")
	if n := strings.Count(view, "oldest→newest, recent tail follows verbatim"); n != 1 {
		t.Fatalf("模型请求应只展开一份归档，实际 %d 份：\n%s", n, view)
	}
}
