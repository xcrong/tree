package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/textutil"
	"github.com/xcrong/tree/internal/tools"
)

// 报告事故回归：预算落点落在 turn 中间时，切分必须回到工具批次边界，
// 否则压缩后的模型窗口以孤儿 toolresult 开头（UI 旧版显示为 `$ tool`，严格网关 400）。
func TestFindCompactSplitTurnAligned(t *testing.T) {
	msgs := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "c1", Name: "read", Args: "{}"}}},
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "c1", Text: "out"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "ok"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
	}
	// 旧口径从尾部累加到 m1 越界，切在 m2（toolresult）；新口径回退到第二轮 user（3）。
	if got := findCompactSplit(msgs, 0, 60); got != 3 {
		t.Fatalf("应切在第二轮 user（3），实际 %d", got)
	}
	if got := findCompactSplit(msgs, 0, 10000); got != 0 {
		t.Fatalf("全窗口在预算内应返回 0，实际 %d", got)
	}
	// 仅最后一个 turn 可留时，切在最后一条 user，绝不切进当前 turn。
	if got := findCompactSplit(msgs, 0, 10); got != 5 {
		t.Fatalf("仅末 turn 可留时应切在 5，实际 %d", got)
	}
	for budget := 1; budget <= 200; budget++ {
		if got := findCompactSplit(msgs, 0, budget); got > 0 && !legalCut(msgs, got) {
			t.Fatalf("budget=%d 切点 %d 不是合法批次边界（%s）", budget, got, msgs[got].Role)
		}
	}
}

// wakeParent 等路径会在工具批次执行中插入 user(done)：切点不得落在它上面，
// 否则尾部以 done + 孤儿 toolresult 开头。
func TestFindCompactSplitSkipsMidBatchUser(t *testing.T) {
	msgs := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "c1", Name: "spawn", Args: "{}"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "done", Name: "th_2", Text: "子任务完成"}}},
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "c1", Text: "out"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "ok"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q2"}}},
	}
	for budget := 1; budget <= 400; budget++ {
		got := findCompactSplit(msgs, 0, budget)
		if got == 2 {
			t.Fatalf("budget=%d 切在批次内的 done(user) 上", budget)
		}
		if got > 0 && !legalCut(msgs, got) {
			t.Fatalf("budget=%d 切点 %d 不合法", budget, got)
		}
	}
	// 新规则候选含批次边界的 assistant（文本收尾下标 4）：预算 30 时尾部只留「assistant ok + 末 user」两段（18 估算），
	// 再往前加 toolcall 段（78）超预算，故切在 4 而非旧口径的最后一个 user（5）。
	if got := findCompactSplit(msgs, 0, 30); got != 4 {
		t.Fatalf("预算 30 时应切在批次边界 4，实际 %d", got)
	}
}

// 已有压缩头块时切点必须越过它并总结至少一条真实消息，否则只总结头块自身（条数不减、反复压缩）。
func TestFindCompactSplitAfterCompactHead(t *testing.T) {
	head := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact", Text: "s"}}}
	msgs := []domain.Message{
		head,
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "ok"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "ok"}}},
	}
	// 新规则候选含 assistant 文本消息（下标 2/4）：切点须合法、越过头块且前缀含真实消息（不得为 1）；
	// 每段估算约 9：预算 <18 只留末段→4，18..26 留两段→3，>=27 再留一段→2（全窗 45，预算 <45 不早返回 0）。
	for budget := 1; budget <= 40; budget++ {
		got := findCompactSplit(msgs, 0, budget)
		if got <= 1 || !legalCut(msgs, got) {
			t.Fatalf("budget=%d 切点 %d 不合法（须越过头块并含真实前缀），实际 %d", budget, got, got)
		}
	}
	if got := findCompactSplit(msgs, 0, 10); got != 4 {
		t.Fatalf("budget=10 应切在 4，实际 %d", got)
	}
	if got := findCompactSplit(msgs, 0, 20); got != 3 {
		t.Fatalf("budget=20 应切在 3，实际 %d", got)
	}
	if got := findCompactSplit(msgs, 0, 30); got != 2 {
		t.Fatalf("budget=30 应切在 2，实际 %d", got)
	}
	// 头块后只有一个 turn：新规则在批次边界（assistant 文本，下标 2）切分，前缀含真实 user 消息，保证压缩有进展。
	oneTurn := msgs[:3]
	if got := findCompactSplit(oneTurn, 0, 10); got != 2 || !legalCut(oneTurn, got) {
		t.Fatalf("头块+单 turn 应返回合法切点 2，实际 %d", got)
	}
}

// 按轮重置的 ToolID（textcall-N）会跨轮重复：位置配对不得把后轮配对误判成跨侧（否则永不压缩）。
func TestFindCompactSplitRepeatedToolIDs(t *testing.T) {
	msgs := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "textcall-1", Name: "read", Args: "{}"}}},
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "textcall-1", Text: "out"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "textcall-1", Name: "read", Args: "{}"}}},
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "textcall-1", Text: "out"}}},
	}
	// 新规则候选含每对的 assistant toolcall（1/4）：预算 20 时末段（第二对，约 59 估算）独占超预算，
	// 只保留最后一个合法切点 4，不被同 ID 前缀误伤、也不切开同 ID 的后一对配对。
	if got := findCompactSplit(msgs, 0, 20); got != 4 {
		t.Fatalf("重复 ToolID 不应阻断切分，应切在 4，实际 %d", got)
	}
	// 切在第二轮 toolcall 与 result 之间（批次内 done）仍须拒绝。
	mid := []domain.Message{msgs[0], msgs[1], {Role: "user", Blocks: []domain.Block{{Kind: "done", Text: "x"}}}, msgs[2], msgs[3], msgs[4]}
	if callResultSplit(mid, 2) {
		t.Fatal("批次内的 user 消息应判为非法切点")
	}
}

// giantSingleTurnMsgs 造单 turn 巨窗口：1 条 user + pairs 对 assistant(toolcall)/tool(toolresult)。
func giantSingleTurnMsgs(pairs, resultChars int) []domain.Message {
	snap := []domain.Message{{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "goal"}}}}
	for i := 0; i < pairs; i++ {
		id := fmt.Sprintf("c%d", i)
		snap = append(snap,
			domain.Message{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: id, Name: "read", Args: "{}"}}},
			domain.Message{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: id, Text: strings.Repeat("x", resultChars)}}},
		)
	}
	return snap
}

// T1 事故复现：单 turn 巨窗口（只有一个 user 起点）旧口径无切点、新口径须在工具批次边界切开。
func TestT1SingleTurnGiantWindowSplit(t *testing.T) {
	snap := giantSingleTurnMsgs(40, 8000)
	split := findCompactSplit(snap, 0, 60000)
	if split <= 0 {
		t.Fatalf("T1 单 turn 巨窗口应返回合法切点 >0，实际 %d", split)
	}
	if snap[split].Role == "tool" {
		t.Fatalf("T1 切点 %d 不得为 tool", split)
	}
	if !callResultSplit(snap, split) {
		t.Fatalf("T1 切点 %d 切开了 toolcall/toolresult 配对", split)
	}
	if tail := estimateThreadMsgs(snap[split:]); tail > 60000 {
		t.Fatalf("T1 尾部估算 %d 超过预算 60000（切点 %d）", tail, split)
	}
	// 用该切点真正落盘：保留尾部首条不得为 tool，模型窗口首条为 compact 头块（块本体追加在流尾）。
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "T1事故复现", []domain.Workspace{{Path: t.TempDir()}})
	head := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact", Text: "summary",
		Compact: &domain.CompactInfo{Mode: "auto"}}}}
	e.mu.Lock()
	thr := e.threads[th.ID]
	thr.Messages = append([]domain.Message(nil), snap...)
	_, _, err := e.applyCompactLocked(th.ID, snap, split, head)
	got := append([]domain.Message(nil), thr.Messages...)
	e.mu.Unlock()
	if err != nil {
		t.Fatalf("T1 applyCompactLocked 应成功: %v", err)
	}
	if win := windowStart(got); win != split || got[win].Role == "tool" {
		t.Fatalf("T1 窗口起点应为切点 %d 且不得为 tool，win=%d", split, win)
	}
	model := modelMsgs(got)
	if len(model) < 2 || !isCompactOnly(model[0]) || model[1].Blocks[0].Kind == "toolresult" {
		t.Fatalf("T1 模型窗口首条应为 compact 头块、次条不得为 toolresult")
	}
}

// stubCompactRecorder 记录每次 Stream 请求并回 DONE（总结/主回复/判官三路同一桩即可走通）。
type stubCompactRecorder struct {
	mu   sync.Mutex
	reqs []providers.ChatReq
}

func (s *stubCompactRecorder) Kind() string      { return "stub" }
func (s *stubCompactRecorder) ModelName() string { return "stub" }
func (s *stubCompactRecorder) Stream(_ context.Context, req providers.ChatReq, sink func(providers.StreamEvent)) (providers.Message, error) {
	if isRecapReq(req) {
		return providers.Message{Role: "assistant"}, nil
	}
	cp := req
	cp.Messages = append([]providers.Message(nil), req.Messages...)
	s.mu.Lock()
	s.reqs = append(s.reqs, cp)
	s.mu.Unlock()
	if sink != nil {
		sink(providers.StreamEvent{Type: "usage", Usage: providers.Usage{InputTokens: 1000, OutputTokens: 10}})
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "DONE"}}}, nil
}

// T2 turn 首轮播种：持久化 LastInputTokens 已超阈时，首条主请求之前就应先本地归档（不调用 LLM）。
func TestT2FirstTurnSeededLastInputCompactsBeforeFirstRequest(t *testing.T) {
	rec := &stubCompactRecorder{}
	e := New(rec, events.NewEventBus(), tools.NewRegistry())
	storeDir := t.TempDir()
	e.SetStoreDir(storeDir)
	th := e.CreateThread(context.Background(), "T2播种", []domain.Workspace{{Path: storeDir}})
	e.mu.Lock()
	thr := e.threads[th.ID]
	thr.Messages = giantSingleTurnMsgs(40, 8000)
	thr.LastInputTokens = 200000
	e.mu.Unlock()

	if _, err := e.Prompt(context.Background(), th.ID, "继续"); err != nil {
		t.Fatalf("Prompt 失败: %v", err)
	}
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)

	rec.mu.Lock()
	reqs := append([]providers.ChatReq(nil), rec.reqs...)
	rec.mu.Unlock()
	// 默认本地归档绝不额外调用 LLM：所有 provider 请求都是主请求（MaxTokens != compactSummaryBudget）。
	if len(reqs) == 0 {
		t.Fatal("未记录到主请求")
	}
	for i, r := range reqs {
		if r.MaxTokens == compactSummaryBudget {
			t.Fatalf("自动压缩不应调用 LLM 摘要（请求下标 %d）", i)
		}
	}
	hasArchiveView := false
	for _, m := range reqs[0].Messages {
		for _, b := range m.Blocks {
			if b.Kind == "text" && strings.Contains(b.Text, "[Local history archive v1:") {
				hasArchiveView = true
			}
		}
	}
	if !hasArchiveView {
		t.Fatal("第一条主请求未含本地归档展开视图")
	}
	e.mu.Lock()
	msgs := append([]domain.Message(nil), e.threads[th.ID].Messages...)
	e.mu.Unlock()
	var ci *domain.CompactInfo
	for i := len(msgs) - 1; i >= 0; i-- {
		for _, b := range msgs[i].Blocks {
			if b.Kind == "compact" {
				ci = b.Compact
			}
		}
		if ci != nil {
			break
		}
	}
	if ci == nil || ci.Mode != "local" || ci.Version != domain.CompactArchiveVersion || ci.ArchivePath == "" {
		t.Fatalf("自动压缩应写 local 版本化归档元数据，实际 %+v", ci)
	}
	if _, err := domain.LoadCompactArchive(storeDir, th.ID, ci.ArchivePath); err != nil {
		t.Fatalf("自动压缩归档应可读: %v", err)
	}
}

// T3 转录总量闸：200 条 10k toolresult 经生产序列化（serializeArchiveMessage）后由
// boundArchiveTranscript 封顶，总长须有界，且保留轮廓（首条或 omitted 标记）。
func TestT3RenderCompactTranscriptBudget(t *testing.T) {
	msgs := []domain.Message{{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "first-goal-marker"}}}}
	for i := 0; i < 200; i++ {
		msgs = append(msgs, domain.Message{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: fmt.Sprintf("c%d", i), Text: strings.Repeat("y", 10000)}}})
	}
	var sb strings.Builder
	for _, m := range msgs {
		sb.WriteString(serializeArchiveMessage(m, 4000))
	}
	out := boundArchiveTranscript(sb.String(), compactTranscriptBudget)
	if n := textutil.EstimateTokens(out); n > compactTranscriptBudget {
		t.Fatalf("T3 转录估算 token 数 %d 超过预算 %d", n, compactTranscriptBudget)
	}
	if !strings.Contains(out, "[...omitted") && !strings.Contains(out, "first-goal-marker") {
		t.Fatal("T3 转录应含 omitted 标记或首条消息文本（轮廓丢失）")
	}
}

// 切分算法失效时宁可不落盘：非批次边界切点被 applyCompactLocked 拒绝；合法切点正常追加压缩块。
func TestApplyCompactRejectsNonTurnInsert(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "切点校验", []domain.Workspace{{Path: t.TempDir()}})
	head := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact", Text: "summary",
		Compact: &domain.CompactInfo{Mode: "auto"}}}}
	snap := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "toolcall", ToolID: "c1", Name: "read"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "done", Text: "x"}}},
		{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: "c1", Text: "out"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q2"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "ok"}}},
	}
	e.mu.Lock()
	thr := e.threads[th.ID]
	thr.Messages = append([]domain.Message(nil), snap...)
	e.mu.Unlock()

	// 按新规则实算：0=首条、2=批次内 done（call 在前缀、result 在尾部，跨侧）、3=tool、len=尾外，均须拒；
	// 1=assistant toolcall 处切分时 call 与 result 同在尾部、锚点可见（toolcall 有 Name），是合法批次边界，不在本拒绝集内（下方正向验）。
	for _, insert := range []int{0, 2, 3, len(snap)} {
		e.mu.Lock()
		_, _, err := e.applyCompactLocked(th.ID, snap, insert, head)
		e.mu.Unlock()
		if err == nil {
			t.Fatalf("insert=%d 应被拒", insert)
		}
		e.mu.Lock()
		if len(thr.Messages) != len(snap) {
			e.mu.Unlock()
			t.Fatalf("insert=%d 拒绝后不得改消息流", insert)
		}
		e.mu.Unlock()
	}

	// 正向对照 1：keptFrom=1（assistant toolcall，call/result 同在尾部）是合法批次边界，正常追加压缩块。
	e.mu.Lock()
	thr.Messages = append([]domain.Message(nil), snap...)
	_, _, err := e.applyCompactLocked(th.ID, snap, 1, head)
	got1 := append([]domain.Message(nil), thr.Messages...)
	e.mu.Unlock()
	if err != nil {
		t.Fatalf("合法保留起点 1 应成功: %v", err)
	}
	if len(got1) != len(snap)+1 || !isCompactOnly(got1[len(snap)]) || windowStart(got1) != 1 {
		t.Fatalf("keptFrom=1 压缩块应追加在流尾（下标 %d）且窗口起点为 1，实际 %+v", len(snap), got1)
	}

	// 正向对照 2：合法切点（最后一个 user，批次全在前缀）正常追加压缩块并收缩窗口。
	e.mu.Lock()
	thr.Messages = append([]domain.Message(nil), snap...)
	before, after, err := e.applyCompactLocked(th.ID, snap, 4, head)
	got := append([]domain.Message(nil), thr.Messages...)
	e.mu.Unlock()
	if err != nil {
		t.Fatalf("合法切点应成功: %v", err)
	}
	if before != len(snap) || after != 3 {
		t.Fatalf("窗口条数应为 %d→3，实际 %d→%d", len(snap), before, after)
	}
	if len(got) != len(snap)+1 || !isCompactOnly(got[len(snap)]) || windowStart(got) != 4 {
		t.Fatalf("压缩块应追加在流尾（下标 %d）且窗口起点为 4，实际 %+v", len(snap), got)
	}
}

// 块的位置原则：流水是线性的、有隐含时间的。压缩块必须留在它发生的位置（当时流尾），
// 不得插进历史、不得被后来的压缩挤走；后续新消息接在它后面。
// 模型窗口仍按「摘要 → 保留尾部 → 后续消息」拼（摘要在它所总结的历史之前），展示流顺序不动。
func TestCompactBlockStaysAtOccurrencePosition(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "压缩块留原位", []domain.Workspace{{Path: t.TempDir()}})
	snap := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q1"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a1"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q2"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a2"}}},
	}
	head := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact", Text: "summary",
		Compact: &domain.CompactInfo{Mode: "auto", At: "2026-12-18T02:50:09Z"}}}}
	e.mu.Lock()
	thr := e.threads[th.ID]
	thr.Messages = append([]domain.Message(nil), snap...)
	// keptFrom=2 只决定模型窗口起点（保留尾部从 q2 起），压缩块本体追加到当时流尾。
	before, after, err := e.applyCompactLocked(th.ID, snap, 2, head)
	got := append([]domain.Message(nil), thr.Messages...)
	e.mu.Unlock()
	if err != nil {
		t.Fatalf("applyCompactLocked 应成功: %v", err)
	}
	// 1) 压缩块就在发生处：当时流尾（下标 len(snap)），前面的消息一条不动、顺序不变。
	if len(got) != len(snap)+1 {
		t.Fatalf("流应只多一条压缩块（%d），实际 %d", len(snap)+1, len(got))
	}
	for i := range snap {
		if got[i].Blocks[0].Text != snap[i].Blocks[0].Text {
			t.Fatalf("下标 %d 的历史消息被改动：%q → %q", i, snap[i].Blocks[0].Text, got[i].Blocks[0].Text)
		}
	}
	if !isCompactOnly(got[len(snap)]) || got[len(snap)].Blocks[0].Text != "summary" {
		t.Fatalf("压缩块应落在发生处（下标 %d），实际 %+v", len(snap), got[len(snap)])
	}
	// 2) 窗口口径与元数据：窗口从 keptFrom 起，before/after 按窗口算。
	if windowStart(got) != 2 {
		t.Fatalf("窗口起点应为 keptFrom=2，实际 %d", windowStart(got))
	}
	if before != len(snap) || after != 3 {
		t.Fatalf("窗口条数应为 %d→3，实际 %d→%d", len(snap), before, after)
	}
	if ci := got[len(snap)].Blocks[0].Compact; ci == nil || ci.KeptFrom != 2 {
		t.Fatalf("压缩块应记下 KeptFrom=2，实际 %+v", ci)
	}
	// 3) 模型请求顺序：摘要在保留尾部之前（展示流里块在尾部之后，拼请求时提前）。
	model := modelMsgs(got)
	want := []string{"compact", "text", "text"}
	if len(model) != len(want) {
		t.Fatalf("模型窗口应 %d 条（头块+保留尾部），实际 %d", len(want), len(model))
	}
	for i, w := range want {
		if model[i].Blocks[0].Kind != w {
			t.Fatalf("模型窗口第 %d 条应为 %s，实际 %s", i, w, model[i].Blocks[0].Kind)
		}
	}
	if model[1].Blocks[0].Text != "q2" || model[2].Blocks[0].Text != "a2" {
		t.Fatalf("模型窗口应接着 keptFrom 的保留尾部（q2/a2），实际 %q/%q", model[1].Blocks[0].Text, model[2].Blocks[0].Text)
	}

	// 4) 后续新消息接在压缩块之后；再压缩一次，旧压缩块仍在原处（不被挤走/不被覆盖）。
	e.mu.Lock()
	next := append(append([]domain.Message(nil), got...),
		domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q3"}}},
		domain.Message{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a3"}}},
	)
	thr.Messages = next
	e.mu.Unlock()
	if next[len(snap)].Blocks[0].Text != "summary" || next[len(snap)+1].Blocks[0].Text != "q3" {
		t.Fatalf("新消息应接在压缩块之后，实际 %+v", next[len(snap):])
	}

	head2 := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact", Text: "summary2",
		Compact: &domain.CompactInfo{Mode: "auto"}}}}
	e.mu.Lock()
	// next 共 7 条（q1,a1,q2,a2,summary,q3,a3），keptFrom=5 保留尾部 q3/a3。
	before2, after2, err := e.applyCompactLocked(th.ID, next, 5, head2)
	got2 := append([]domain.Message(nil), thr.Messages...)
	e.mu.Unlock()
	if err != nil {
		t.Fatalf("第二次 applyCompactLocked 应成功: %v", err)
	}
	if got2[len(snap)].Blocks[0].Text != "summary" {
		t.Fatalf("二次压缩不得动上一次的压缩块，实际 %+v", got2[len(snap)])
	}
	if !isCompactOnly(got2[len(next)]) || got2[len(next)].Blocks[0].Text != "summary2" {
		t.Fatalf("第二个压缩块应落在它发生的流尾（下标 %d），实际 %+v", len(next), got2[len(next)])
	}
	if before2 != 5 || after2 != 3 {
		t.Fatalf("二次压缩窗口条数应为 5→3（窗口从 keptFrom=2 起算），实际 %d→%d", before2, after2)
	}
	// 二次压缩后模型窗口 = 新摘要 + 保留尾部（q3/a3），旧摘要已在窗口外不进请求。
	model2 := modelMsgs(got2)
	if len(model2) != 3 || model2[0].Blocks[0].Text != "summary2" {
		t.Fatalf("模型窗口应 3 条且首条为新摘要，实际 %d 条", len(model2))
	}
	if model2[1].Blocks[0].Text != "q3" || model2[2].Blocks[0].Text != "a3" {
		t.Fatalf("模型窗口应接着保留尾部（q3/a3），实际 %q/%q", model2[1].Blocks[0].Text, model2[2].Blocks[0].Text)
	}
}

// 压缩总结期间有新消息落盘（steer）：压缩块落在它真正发生的那一刻（当时流尾，期间新增之后），
// 不前移；落盘只追加那条压缩块（不重写整份 thread.jsonl）；模型请求顺序仍是
// [摘要, 保留尾部..., 期间新增...]（窗口由头块 KeptFrom 决定，块拼请求时提到最前）。
func TestCompactAppendsAfterInFlightMessages(t *testing.T) {
	storeDir := t.TempDir()
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(storeDir)
	th := e.CreateThread(context.Background(), "压缩追加", []domain.Workspace{{Path: storeDir}})
	snap := []domain.Message{
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q1"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a1"}}},
		{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "q2"}}},
		{Role: "assistant", Blocks: []domain.Block{{Kind: "text", Text: "a2"}}},
	}
	head := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact", Text: "summary",
		Compact: &domain.CompactInfo{Mode: "auto"}}}}
	e.mu.Lock()
	thr := e.threads[th.ID]
	thr.Messages = append([]domain.Message(nil), snap...)
	if err := e.persistThreadLocked(thr); err != nil {
		e.mu.Unlock()
		t.Fatalf("初始落盘失败: %v", err)
	}
	// 总结期间的 steer 落盘：已落盘流 = snap + steer。
	thr.Messages = append(thr.Messages, domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "steer"}}})
	e.saveThreadLocked(thr)
	e.mu.Unlock()
	streamPath := filepath.Join(storeDir, th.ID, "thread.jsonl")
	beforeBytes, rerr := os.ReadFile(streamPath)
	if rerr != nil {
		t.Fatalf("读落盘流失败: %v", rerr)
	}

	e.mu.Lock()
	before, after, err := e.applyCompactLocked(th.ID, snap, 2, head)
	got := append([]domain.Message(nil), thr.Messages...)
	persisted := e.persisted[th.ID]
	e.mu.Unlock()
	if err != nil {
		t.Fatalf("applyCompactLocked 应成功: %v", err)
	}

	// 1) 流顺序：snap + 期间新增 + 压缩块（块在它发生的那一刻＝当时流尾）。
	if len(got) != len(snap)+2 {
		t.Fatalf("流应为 snap + steer + 压缩块（%d 条），实际 %d", len(snap)+2, len(got))
	}
	if got[len(snap)].Blocks[0].Text != "steer" {
		t.Fatalf("期间新增的消息应留在压缩块之前，下标 %d 实测 %q", len(snap), got[len(snap)].Blocks[0].Text)
	}
	if last := got[len(got)-1]; !isCompactOnly(last) || last.Blocks[0].Text != "summary" {
		t.Fatalf("压缩块应落在流尾（下标 %d），实际 %+v", len(got)-1, last)
	}
	for i := range snap {
		if got[i].Blocks[0].Text != snap[i].Blocks[0].Text {
			t.Fatalf("下标 %d 的历史消息被改动：%q → %q", i, snap[i].Blocks[0].Text, got[i].Blocks[0].Text)
		}
	}
	// 2) 落盘只追加：压缩块接在原落盘流之后，前一段字节原样不动（整份重写会让前缀变样）。
	afterBytes, rerr := os.ReadFile(streamPath)
	if rerr != nil {
		t.Fatalf("读落盘流失败: %v", rerr)
	}
	if !bytes.HasPrefix(afterBytes, beforeBytes) {
		t.Fatalf("压缩落盘不得重写既有消息流：原 %d 字节不再是前缀（现 %d 字节）", len(beforeBytes), len(afterBytes))
	}
	if persisted != len(got) {
		t.Fatalf("persisted 应推进到 %d，实际 %d", len(got), persisted)
	}
	// 3) 口径不变：before = len(cur) - windowStart(cur)，after = 1 + 保留尾部 + 期间新增。
	if before != len(snap)+1 || after != 4 {
		t.Fatalf("窗口条数应为 %d→4，实际 %d→%d", len(snap)+1, before, after)
	}
	// 4) 模型请求顺序：窗口仍由 KeptFrom 切，摘要在最前，期间新增接在保留尾部之后。
	if windowStart(got) != 2 {
		t.Fatalf("窗口起点应为 keptFrom=2，实际 %d", windowStart(got))
	}
	var order []string
	for _, m := range modelMsgs(got) {
		order = append(order, m.Blocks[0].Kind+":"+m.Blocks[0].Text)
	}
	want := []string{"compact:summary", "text:q2", "text:a2", "text:steer"}
	if strings.Join(order, "|") != strings.Join(want, "|") {
		t.Fatalf("模型窗口应为 %v，实际 %v", want, order)
	}
}

// 两条压缩路径的收口事件都必须在 bumpRevSaveLocked 之后发出：
// 旧 compactNow 把完成通知 EventTaskUpdated 发在 bump 之前，客户端收到通知时盘上 Rev 尚未推进。
// 此处在订阅者收到通知的瞬间读 meta.json 对账，锁死「bump → 落盘 → 发事件」顺序。
func TestCompactNotifiesAfterRevSaved(t *testing.T) {
	for _, tc := range []struct {
		name string
		soft bool
	}{
		{name: "local", soft: false},
		{name: "soft", soft: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, id, storeDir := chainSetup(t)
			sub := subscribeEvents(t, e.bus)
			initial := chainInitialStream()
			chainSetStream(t, e, id, initial)
			budget := budgetForRelSplit(t, initial, 0, 20)

			diskRev := func() uint64 {
				raw, err := os.ReadFile(filepath.Join(storeDir, id, "meta.json"))
				if err != nil {
					t.Errorf("读 meta.json 失败: %v", err)
					return 0
				}
				var th domain.Thread
				if err := json.Unmarshal(raw, &th); err != nil {
					t.Errorf("解析 meta.json 失败: %v", err)
					return 0
				}
				return th.Rev
			}
			beforeRev := diskRev()
			var compErr error
			done := make(chan struct{})
			go func() {
				defer close(done)
				if tc.soft {
					compErr = e.compactNow(context.Background(), id, "", e.provider, "", budget, "soft")
				} else {
					compErr = e.compactLocalNow(context.Background(), id, nil, "", budget)
				}
			}()

			checkedNotice := false
			var compacted events.Event
			timeout := time.After(10 * time.Second)
			for !checkedNotice || compacted.Type == "" {
				select {
				case ev := <-sub:
					if ev.ThreadID != id {
						continue
					}
					if _, isNotice := ev.Payload.(string); isNotice && ev.Type == events.EventTaskUpdated {
						if rev := diskRev(); rev <= beforeRev {
							t.Fatalf("压缩完成通知发出时盘上 Rev 未推进：%d（之前 %d）", rev, beforeRev)
						}
						checkedNotice = true
					}
					if ev.Type == events.EventThreadCompacted {
						compacted = ev
					}
				case <-timeout:
					t.Fatal("等压缩收口事件超时")
				}
			}
			<-done
			if compErr != nil {
				t.Fatalf("压缩失败: %v", compErr)
			}
			if got := diskRev(); got != compacted.Rev {
				t.Fatalf("盘上 Rev 应等于 thread.compacted 事件 Rev：盘 %d，事件 %d", got, compacted.Rev)
			}
		})
	}
}
