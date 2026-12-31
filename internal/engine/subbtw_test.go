package engine

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// isBtwReq 判请求是否 /btw 侧问：侧问把问题包在 <btw> 里下发，主 turn 不带。
func isBtwReq(req providers.ChatReq) bool {
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, "<btw>") {
				return true
			}
		}
	}
	return false
}

// subBtwProv 把侧问请求与主 turn 分流分别闸住：btwGate/mainGate 为 nil 立刻放行，
// 非 nil 须 close 才放行 —— 测试借此把父/子的主 loop 钉在 running 上、单独控制侧问何时收尾，
// 不靠 sleep 猜时序（AGENTS.md §5）。
type subBtwProv struct {
	btwGate  chan struct{}
	mainGate chan struct{}
	answer   string
	// partial 非空时 btw 请求先吐这段增量再等闸（超时用例要断言「保留已收部分答案」）。
	partial string
	// failErr 非空时 btw 请求直接回错（失败投递用例）。
	failErr error
	// mainEntered 非空时在首次主 turn 请求进入 Stream 时 close：钉死「父 turn 真的卡在 provider 里」。
	mainEntered chan struct{}
	enteredOnce sync.Once
}

func (p *subBtwProv) Kind() string      { return "stub" }
func (p *subBtwProv) ModelName() string { return "stub" }

func subBtwWaitGate(ctx context.Context, ch chan struct{}) error {
	if ch == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ch:
		return nil
	}
}

func (p *subBtwProv) Stream(ctx context.Context, req providers.ChatReq, onEvent func(providers.StreamEvent)) (providers.Message, error) {
	if isBtwReq(req) {
		if p.partial != "" && onEvent != nil {
			onEvent(providers.StreamEvent{Type: "text_delta", Text: p.partial})
		}
		if err := subBtwWaitGate(ctx, p.btwGate); err != nil {
			return providers.Message{}, err
		}
		if p.failErr != nil {
			return providers.Message{}, p.failErr
		}
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: p.answer}}}, nil
	}
	if p.mainEntered != nil {
		p.enteredOnce.Do(func() { close(p.mainEntered) })
	}
	if err := subBtwWaitGate(ctx, p.mainGate); err != nil {
		return providers.Message{}, err
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "主 turn 完成"}}}, nil
}

// subBtwAskProv：btw 请求立刻回答案；主 turn 首个请求回 ask_user 把父挂起（钉住 running + PendingAsk）。
type subBtwAskProv struct {
	answer string
	asked  atomic.Bool
}

func (p *subBtwAskProv) Kind() string      { return "stub" }
func (p *subBtwAskProv) ModelName() string { return "stub" }
func (p *subBtwAskProv) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if isBtwReq(req) {
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: p.answer}}}, nil
	}
	if !p.asked.Swap(true) {
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{
			Kind: "toolcall", ToolID: "call_ask_btw", Name: "ask_user",
			Args: `{"description":"问老板","question":"走哪条路？","options":[{"label":"A","description":"快"},{"label":"B","description":"稳"}],"allowFreeText":true}`,
		}}}, nil
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "继续干活"}}}, nil
}

// releaseGate 幂等关闭信号通道（defer 收尾与用例中放行共用，避免重复 close panic）。
func releaseGate(ch chan struct{}) func() {
	var once sync.Once
	return func() { once.Do(func() { close(ch) }) }
}

// subBtwDoneBlocks 收集父 Thread 里来自 childID 的 sub_btw done 块（消息流 + PendingSteer 都看）。
func subBtwDoneBlocks(e *Engine, parentID, childID string) []domain.Block {
	th, ok := e.GetThread(parentID)
	if !ok {
		return nil
	}
	var out []domain.Block
	scan := func(msgs []domain.Message) {
		for _, m := range msgs {
			for _, b := range m.Blocks {
				if b.Kind == "done" && b.Name == childID && b.Args == "sub_btw" {
					out = append(out, b)
				}
			}
		}
	}
	scan(th.Messages)
	scan(th.PendingSteer)
	return out
}

func subBtwMustBlock(t *testing.T, parentID, childID string, blocks []domain.Block) domain.Block {
	t.Helper()
	if len(blocks) == 0 {
		t.Fatalf("父 Thread 未收到 sub_btw done 块")
	}
	return blocks[0]
}

// TestSubBtwToolDef 注册表口径：只读 + 描述写明异步受理/不阻塞/别轮询。
func TestSubBtwToolDef(t *testing.T) {
	e := New(&subBtwProv{answer: "ok"}, events.NewEventBus(), tools.NewRegistry())
	def, ok := e.registry.Get("sub_btw")
	if !ok {
		t.Fatal("注册表缺 sub_btw")
	}
	if !def.ReadOnly {
		t.Fatal("sub_btw 应按只读处理（不写子 Messages/不 bump 子 Rev）")
	}
	for _, want := range []string{"does not block this turn", "Do not poll", "steer message", "read-only"} {
		if !strings.Contains(def.Description, want) {
			t.Fatalf("sub_btw 描述应含 %q，实际 %q", want, def.Description)
		}
	}
	params, _ := def.Parameters["properties"].(map[string]any)
	for _, k := range []string{"subthreadId", "question"} {
		if _, has := params[k]; !has {
			t.Fatalf("sub_btw schema 缺字段 %s", k)
		}
	}
}

// TestSubBtwOwnership 只自己的子、不存在的 id、缺参、子线程调用一律 IsErr 且不起侧问。
func TestSubBtwOwnership(t *testing.T) {
	e := New(&subBtwProv{answer: "不该被问"}, events.NewEventBus(), tools.NewRegistry())
	dir := t.TempDir()
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: dir}})
	other := e.CreateThread(context.Background(), "别人", []domain.Workspace{{Path: dir}})
	mine, _, err := e.SpawnSubThread(context.Background(), parent.ID, "我的子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	foreign, _, err := e.SpawnSubThread(context.Background(), other.ID, "别人的子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, args string }{
		{"sub_btw", `{"subthreadId":"` + foreign.ID + `","question":"在干什么"}`},
		{"sub_btw", `{"subthreadId":"th_99999","question":"在干什么"}`},
		{"sub_btw", `{"question":"缺 id"}`},
		{"sub_btw", `{"subthreadId":"` + mine.ID + `"}`},
		{"sub_btw", `{"subthreadId":"` + mine.ID + `","question":"   "}`},
	}
	for _, tc := range cases {
		res := e.runSubControlTool(context.Background(), parent.ID, tc.name, tc.args)
		if !res.IsErr {
			t.Fatalf("%s %s 应被拒，实际 %s", tc.name, tc.args, res.Output)
		}
	}
	// 子线程自己调 sub_btw 被拒（三层锁死：子不控制子）。
	res := e.runSubControlTool(context.Background(), mine.ID, "sub_btw",
		`{"subthreadId":"`+foreign.ID+`","question":"在干什么"}`)
	if !res.IsErr {
		t.Fatalf("SubThread 调 sub_btw 应被拒，实际 %s", res.Output)
	}
	// 被拒的调用不留 sidecar、不起侧问。
	if recs, _ := e.ListBtw(foreign.ID); len(recs) != 0 {
		t.Fatalf("别人的子不应被问，实际 %+v", recs)
	}
	if recs, _ := e.ListBtw(mine.ID); len(recs) != 0 {
		t.Fatalf("被拒的调用不应起侧问，实际 %+v", recs)
	}
}

// TestSubBtwAsyncAcceptAndConflict 受理立刻回 ack（含 recordId/status=running）、不阻塞父、
// 同子重复调用在跑期间冲突；放行后答案进父消息流（父空闲 → 当场起新 turn drain）。
func TestSubBtwAsyncAcceptAndConflict(t *testing.T) {
	btwGate := make(chan struct{})
	relBtw := releaseGate(btwGate)
	defer relBtw()
	mainGate := make(chan struct{})
	relMain := releaseGate(mainGate)
	defer relMain()
	prov := &subBtwProv{btwGate: btwGate, mainGate: mainGate, answer: "还在跑第二步"}
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}})
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	args := `{"subthreadId":"` + child.ID + `","question":"进度如何"}`
	res := e.runSubControlTool(context.Background(), parent.ID, "sub_btw", args)
	if res.IsErr {
		t.Fatalf("sub_btw 应受理，实际 %s", res.Output)
	}
	var ack struct {
		SubthreadID string `json:"subthreadId"`
		RecordID    string `json:"recordId"`
		Status      string `json:"status"`
		Note        string `json:"note"`
	}
	if err := json.Unmarshal([]byte(res.Output), &ack); err != nil {
		t.Fatalf("ack 非 JSON: %v %q", err, res.Output)
	}
	if ack.SubthreadID != child.ID || ack.Status != "running" || !strings.HasPrefix(ack.RecordID, "btw_") {
		t.Fatalf("ack 字段不对: %+v", ack)
	}
	if !strings.Contains(ack.Note, "sub_btw") || !strings.Contains(ack.Note, "Do not poll") {
		t.Fatalf("ack note 应说明答案稍后以 done 块回来、别轮询: %q", ack.Note)
	}
	// 父空闲：受理不阻塞也不启动父 turn（侧问是后台 goroutine）。
	th, _ := e.GetThread(parent.ID)
	if th.Status == domain.StatusRunning || len(th.Messages) != 0 || len(th.PendingSteer) != 0 {
		t.Fatalf("受理不应惊动父 Thread: status=%s msgs=%d pending=%d", th.Status, len(th.Messages), len(th.PendingSteer))
	}
	// 同子同时只允许一场侧问：在跑期间再问冲突。
	res2 := e.runSubControlTool(context.Background(), parent.ID, "sub_btw", args)
	if !res2.IsErr || !strings.Contains(res2.Output, "已有旁路提问在跑") {
		t.Fatalf("同子重复 sub_btw 应冲突，实际 %s", res2.Output)
	}
	// 放行侧问：答案经 PendingSteer 投回父，父空闲当场起新 turn → drain 成父消息流里的 done 块。
	relBtw()
	waitFor(t, "父消息流出现 sub_btw done 块", 10*time.Second, func() bool {
		th, ok := e.GetThread(parent.ID)
		if !ok {
			return false
		}
		for _, m := range th.Messages {
			for _, b := range m.Blocks {
				if b.Kind == "done" && b.Name == child.ID && b.Args == "sub_btw" {
					return true
				}
			}
		}
		return false
	})
}

// TestSubBtwDeliverySuccessParentIdle 父空闲时的成功投递：首行固定 + 答案正文 + 子转录不被写。
func TestSubBtwDeliverySuccessParentIdle(t *testing.T) {
	mainGate := make(chan struct{})
	relMain := releaseGate(mainGate)
	defer relMain()
	prov := &subBtwProv{mainGate: mainGate, answer: "SETUP 已完成，正在跑测试"}
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}})
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子任务", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	res := e.runSubControlTool(context.Background(), parent.ID, "sub_btw",
		`{"subthreadId":"`+child.ID+`","question":"进度如何"}`)
	if res.IsErr {
		t.Fatalf("sub_btw 应受理，实际 %s", res.Output)
	}
	waitFor(t, "父收到 sub_btw 答案", 10*time.Second, func() bool {
		return len(subBtwDoneBlocks(e, parent.ID, child.ID)) > 0
	})
	blk := subBtwMustBlock(t, parent.ID, child.ID, subBtwDoneBlocks(e, parent.ID, child.ID))
	first := strings.SplitN(blk.Text, "\n", 2)[0]
	if first != "SubThread "+child.ID+" (子任务) side answer" {
		t.Fatalf("首行应为固定 side answer 头，实际 %q", first)
	}
	if !strings.Contains(blk.Text, "SETUP 已完成，正在跑测试") {
		t.Fatalf("done 块应含答案正文，实际 %q", blk.Text)
	}
	if !strings.Contains(blk.Text, "<subThreadSideResult id=") || !strings.Contains(blk.Text, "not the SubThread's terminal report") {
		t.Fatalf("done 块应带 side result 包裹与数据声明: %q", blk.Text)
	}
	// 侧问不写子 Messages、不打扰子（子仍在跑，消息流没多出侧问内容）。
	got, _ := e.GetSubThread(child.ID)
	if got.Status != domain.StatusRunning {
		t.Fatalf("侧问不应打扰子：状态 %s", got.Status)
	}
	for _, m := range got.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, "<btw>") || strings.Contains(b.Text, "SETUP 已完成") {
				t.Fatalf("侧问不得写进子消息流: %q", b.Text)
			}
		}
	}
}

// TestSubBtwDeliveryWhileParentRunning 父跑中投递：只入 PendingSteer（不直写 Messages、不打断当前 turn）。
func TestSubBtwDeliveryWhileParentRunning(t *testing.T) {
	mainGate := make(chan struct{})
	relMain := releaseGate(mainGate)
	defer relMain()
	prov := &subBtwProv{mainGate: mainGate, mainEntered: make(chan struct{}), answer: "侧问答案"}
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), parent.ID, "干活"); err != nil {
		t.Fatalf("prompt 应受理: %v", err)
	}
	// 等父 turn 真卡进 provider：否则它还没到 drain 点，投递可能被当场消费掉（时序竞态）。
	select {
	case <-prov.mainEntered:
	case <-time.After(10 * time.Second):
		t.Fatal("父 turn 未进入 provider")
	}
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	res := e.runSubControlTool(context.Background(), parent.ID, "sub_btw",
		`{"subthreadId":"`+child.ID+`","question":"进度如何"}`)
	if res.IsErr {
		t.Fatalf("sub_btw 应受理，实际 %s", res.Output)
	}
	waitFor(t, "sub_btw 答案入父 PendingSteer", 10*time.Second, func() bool {
		return len(subBtwDoneBlocks(e, parent.ID, child.ID)) > 0
	})
	th, _ := e.GetThread(parent.ID)
	if len(th.PendingSteer) != 1 || th.PendingSteer[0].Blocks[0].Args != "sub_btw" {
		t.Fatalf("跑中应留在 PendingSteer，实际 %+v", th.PendingSteer)
	}
	for _, m := range th.Messages {
		for _, b := range m.Blocks {
			if b.Args == "sub_btw" {
				t.Fatalf("跑中投递不得直写 Messages（会插在正在流式的回合上方）: %q", b.Text)
			}
		}
	}
	if th.Status != domain.StatusRunning {
		t.Fatalf("投递不应打断父的当前 turn，实际 %s", th.Status)
	}
}

// TestSubBtwDeliveryKeepsPendingAskAndDraft 投递绝不走用户面 SteerBlocks：
// 父挂着 PendingAsk 且有草稿时，done 块入队不得清掉挂起问题与草稿。
func TestSubBtwDeliveryKeepsPendingAskAndDraft(t *testing.T) {
	e := New(&subBtwAskProv{answer: "侧问答案"}, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), parent.ID, "开始"); err != nil {
		t.Fatalf("prompt 应受理: %v", err)
	}
	pending := waitPendingAsk(t, e, parent.ID)
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	const draft = `{"type":"doc"}`
	if err := e.SetDraft(parent.ID, draft); err != nil {
		t.Fatalf("写草稿失败: %v", err)
	}
	res := e.runSubControlTool(context.Background(), parent.ID, "sub_btw",
		`{"subthreadId":"`+child.ID+`","question":"进度如何"}`)
	if res.IsErr {
		t.Fatalf("sub_btw 应受理，实际 %s", res.Output)
	}
	waitFor(t, "sub_btw 答案入父 PendingSteer", 10*time.Second, func() bool {
		return len(subBtwDoneBlocks(e, parent.ID, child.ID)) > 0
	})
	th, _ := e.GetThread(parent.ID)
	if th.PendingAsk == nil || th.PendingAsk.ID != pending.ID {
		t.Fatalf("投递不得作废父挂着的 ask_user 问题: %+v", th.PendingAsk)
	}
	if th.Draft != draft {
		t.Fatalf("投递不得清父的草稿: %q", th.Draft)
	}
	if len(th.PendingSteer) != 1 {
		t.Fatalf("跑中应只入队一条，实际 %d 条", len(th.PendingSteer))
	}
	// 收尾：答掉挂起问题让父 turn 跑完（入队的 done 块由 loop 在迭代边界 drain）。
	if err := e.AnswerAsk(parent.ID, pending.ID, 1, ""); err != nil {
		t.Fatalf("回答挂起问题失败: %v", err)
	}
	waitThread(t, e, parent.ID, domain.StatusSucceeded, 10*time.Second)
}

// TestSubBtwTimeoutDeliversFailed 后台 180s 超时（测试注入小值）：以 cancelled 收尾，
// 仍要投递 side answer failed 块，并保留已收的部分答案与超时说明。
func TestSubBtwTimeoutDeliversFailed(t *testing.T) {
	old := subBtwTimeout
	subBtwTimeout = 150 * time.Millisecond
	defer func() { subBtwTimeout = old }()
	// btwGate 永不放行：侧问吐一段增量后卡住，只等 deadline 把它掐掉。
	prov := &subBtwProv{btwGate: make(chan struct{}), partial: "已查到的部分答案", answer: "不该到这"}
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}})
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子任务", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	res := e.runSubControlTool(context.Background(), parent.ID, "sub_btw",
		`{"subthreadId":"`+child.ID+`","question":"进度如何"}`)
	if res.IsErr {
		t.Fatalf("sub_btw 应受理，实际 %s", res.Output)
	}
	waitFor(t, "超时后仍投递", 10*time.Second, func() bool {
		return len(subBtwDoneBlocks(e, parent.ID, child.ID)) > 0
	})
	blk := subBtwMustBlock(t, parent.ID, child.ID, subBtwDoneBlocks(e, parent.ID, child.ID))
	first := strings.SplitN(blk.Text, "\n", 2)[0]
	if first != "SubThread "+child.ID+" (子任务) side answer failed" {
		t.Fatalf("超时首行应为 side answer failed，实际 %q", first)
	}
	if !strings.Contains(blk.Text, "已查到的部分答案") {
		t.Fatalf("超时应保留已收部分答案: %q", blk.Text)
	}
	if !strings.Contains(blk.Text, "timed out after") {
		t.Fatalf("超时应带超时说明: %q", blk.Text)
	}
	recs, _ := e.ListBtw(child.ID)
	if len(recs) != 1 || recs[0].Turns[0].Status != domain.BtwStatusCancelled {
		t.Fatalf("超时侧问应落 cancelled，实际 %+v", recs)
	}
}

// TestSubBtwErrorDeliversFailed 侧问 provider 失败同样投递 failed 块（带原因），不掉答案。
func TestSubBtwErrorDeliversFailed(t *testing.T) {
	prov := &subBtwProv{failErr: errTest("网关 502")}
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}})
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子任务", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	res := e.runSubControlTool(context.Background(), parent.ID, "sub_btw",
		`{"subthreadId":"`+child.ID+`","question":"进度如何"}`)
	if res.IsErr {
		t.Fatalf("sub_btw 应受理，实际 %s", res.Output)
	}
	waitFor(t, "失败后仍投递", 10*time.Second, func() bool {
		return len(subBtwDoneBlocks(e, parent.ID, child.ID)) > 0
	})
	blk := subBtwMustBlock(t, parent.ID, child.ID, subBtwDoneBlocks(e, parent.ID, child.ID))
	first := strings.SplitN(blk.Text, "\n", 2)[0]
	if first != "SubThread "+child.ID+" (子任务) side answer failed" {
		t.Fatalf("失败首行应为 side answer failed，实际 %q", first)
	}
	if !strings.Contains(blk.Text, "Side question failed: 网关 502") {
		t.Fatalf("失败块应带原因: %q", blk.Text)
	}
	recs, _ := e.ListBtw(child.ID)
	if len(recs) != 1 || recs[0].Turns[0].Status != domain.BtwStatusError {
		t.Fatalf("失败侧问应落 error，实际 %+v", recs)
	}
}

// TestSubBtwTerminalChildStillAskable 已终态的子仍可被问（transcript 还在）：受理成功并投递。
func TestSubBtwTerminalChildStillAskable(t *testing.T) {
	prov := &subBtwProv{answer: "收尾了，改动在 a.go"}
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}})
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	waitSub(t, e, child.ID, domain.StatusSucceeded, 10*time.Second)
	res := e.runSubControlTool(context.Background(), parent.ID, "sub_btw",
		`{"subthreadId":"`+child.ID+`","question":"改了哪些文件"}`)
	if res.IsErr {
		t.Fatalf("终态子应可被问，实际 %s", res.Output)
	}
	waitFor(t, "终态子的侧问答案投递", 10*time.Second, func() bool {
		for _, blk := range subBtwDoneBlocks(e, parent.ID, child.ID) {
			if strings.Contains(blk.Text, "side answer") && !strings.Contains(blk.Text, "side answer failed") {
				return true
			}
		}
		return false
	})
}
