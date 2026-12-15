package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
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
	// 用该切点真正落盘：窗口首条应为 compact 头块，其后一条不得为 tool。
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "T1事故复现", []domain.Workspace{{Path: t.TempDir()}})
	head := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact", Text: "summary"}}}
	e.mu.Lock()
	thr := e.threads[th.ID]
	thr.Messages = append([]domain.Message(nil), snap...)
	_, _, err := e.applyCompactLocked(th.ID, snap, split, head)
	got := append([]domain.Message(nil), thr.Messages...)
	e.mu.Unlock()
	if err != nil {
		t.Fatalf("T1 applyCompactLocked 应成功: %v", err)
	}
	win := contextWindowStart(got)
	if win >= len(got) || !isCompactOnly(got[win]) {
		t.Fatalf("T1 窗口首条应为 compact 头块，win=%d", win)
	}
	if win+1 >= len(got) || got[win+1].Role == "tool" {
		t.Fatalf("T1 窗口头块后一条不得为 tool，win=%d", win)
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

// T2 turn 首轮播种：持久化 LastInputTokens 已超阈时，首条主请求之前就应先压缩（总结请求在主请求之前）。
func TestT2FirstTurnSeededLastInputCompactsBeforeFirstRequest(t *testing.T) {
	rec := &stubCompactRecorder{}
	e := New(rec, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "T2播种", []domain.Workspace{{Path: t.TempDir()}})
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
	if len(reqs) == 0 || reqs[0].MaxTokens != compactSummaryBudget {
		t.Fatalf("首个 provider 请求应为压缩总结请求（MaxTokens=%d），实际 %+v", compactSummaryBudget, reqs)
	}
	// 第一条主请求 = 第一个非总结请求：其 messages 里必须已出现 compact 头块。
	firstMain := -1
	for i, r := range reqs {
		if r.MaxTokens != compactSummaryBudget {
			firstMain = i
			break
		}
	}
	if firstMain < 0 {
		t.Fatal("未记录到主请求")
	}
	hasCompact := false
	for _, m := range reqs[firstMain].Messages {
		for _, b := range m.Blocks {
			if b.Kind == "compact" {
				hasCompact = true
			}
		}
	}
	if !hasCompact {
		t.Fatalf("第一条主请求（下标 %d）未含 compact 头块，压缩未发生在首请求之前", firstMain)
	}
}

// T3 转录总量闸：200 条 10k toolresult 渲染后总长须有界，且保留轮廓（首条或 omitted 标记）。
func TestT3RenderCompactTranscriptBudget(t *testing.T) {
	msgs := []domain.Message{{Role: "user", Blocks: []domain.Block{{Kind: "text", Text: "first-goal-marker"}}}}
	for i := 0; i < 200; i++ {
		msgs = append(msgs, domain.Message{Role: "tool", Blocks: []domain.Block{{Kind: "toolresult", ToolID: fmt.Sprintf("c%d", i), Text: strings.Repeat("y", 10000)}}})
	}
	out := renderCompactTranscript(msgs)
	if n := estimateTextTokens(out); n > compactTranscriptBudget {
		t.Fatalf("T3 转录估算 token 数 %d 超过预算 %d", n, compactTranscriptBudget)
	}
	if !strings.Contains(out, "[...omitted") && !strings.Contains(out, "first-goal-marker") {
		t.Fatal("T3 转录应含 omitted 标记或首条消息文本（轮廓丢失）")
	}
}

// 切分算法失效时宁可不落盘：非批次边界切点被 applyCompactLocked 拒绝；合法切点正常插入头块。
func TestApplyCompactRejectsNonTurnInsert(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "切点校验", []domain.Workspace{{Path: t.TempDir()}})
	head := domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "compact", Text: "summary"}}}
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

	// 正向对照 1：insert=1（assistant toolcall，call/result 同在尾部）是合法批次边界，正常插入头块。
	e.mu.Lock()
	thr.Messages = append([]domain.Message(nil), snap...)
	_, _, err := e.applyCompactLocked(th.ID, snap, 1, head)
	got1 := append([]domain.Message(nil), thr.Messages...)
	e.mu.Unlock()
	if err != nil {
		t.Fatalf("合法切点 1 应成功: %v", err)
	}
	if len(got1) != len(snap)+1 || !isCompactOnly(got1[1]) || got1[2].Role != "assistant" {
		t.Fatalf("insert=1 头块应插在下标 1 且其后为 assistant toolcall，实际 %+v", got1)
	}

	// 正向对照 2：合法切点（最后一个 user，批次全在前缀）正常插入头块并收缩窗口。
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
	if len(got) != len(snap)+1 || !isCompactOnly(got[4]) {
		t.Fatalf("头块应插在切点前（下标 4），实际 %+v", got)
	}
}
