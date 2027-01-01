package engine

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/providers"
	"github.com/xcrong/tree/internal/tools"
)

// askProvider 首轮发 ask_user 工具调用，后续轮回显请求里最后一条 toolresult，
// 证明答案真回到模型上下文。
type askProvider struct{ calls atomic.Int64 }

func (p *askProvider) Kind() string      { return "stub" }
func (p *askProvider) ModelName() string { return "stub" }
func (p *askProvider) Stream(_ context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
	if isRecapReq(req) {
		return providers.Message{Role: "assistant"}, nil
	}
	if p.calls.Add(1) == 1 {
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{
			Kind: "toolcall", ToolID: "call_ask_1", Name: "ask_user",
			Args: `{"description":"请用户拍板","question":"走哪条路？","options":[{"label":"A 路","description":"快"},{"label":"B 路","description":"稳"}],"allowFreeText":true}`,
		}}}, nil
	}
	last := ""
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "toolresult" {
				last = b.Text
			}
		}
	}
	return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "已按答案继续：" + last}}}, nil
}

func waitPendingAsk(t *testing.T, e *Engine, id string) *domain.PendingAsk {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if th, ok := e.GetThread(id); ok && th.PendingAsk != nil {
			return th.PendingAsk
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("超时未见 PendingAsk 挂起")
	return nil
}

func startAskThread(t *testing.T, e *Engine) domain.Thread {
	t.Helper()
	th := e.CreateThread(context.Background(), "等决策", []domain.Workspace{{Path: t.TempDir()}})
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 应受理: %v", err)
	}
	return th
}

// 挂起→点选回答→答案作 toolresult 回模型→turn 成功；needsUser 期间为真、答后清。
func TestAskUserAnswerFlow(t *testing.T) {
	e := New(&askProvider{}, events.NewEventBus(), tools.NewRegistry())
	th := startAskThread(t, e)
	pending := waitPendingAsk(t, e, th.ID)
	if pending.Question != "走哪条路？" || len(pending.Options) != 2 || !pending.AllowFreeText {
		t.Fatalf("待答问题不对: %+v", pending)
	}
	got, _ := e.GetThread(th.ID)
	if !got.NeedsUser() || got.Status != domain.StatusRunning {
		t.Fatalf("挂起期应 needsUser 且 running，实际 needs=%v status=%s", got.NeedsUser(), got.Status)
	}
	// 收件箱把等决策排在最前。
	if inbox := e.ListInbox(); len(inbox) == 0 || inbox[0].ID != th.ID {
		t.Fatalf("收件箱应把等决策排最前，实际 %+v", inbox)
	}
	if err := e.AnswerAsk(th.ID, "ask_wrong", 1, ""); err == nil {
		t.Fatal("askId 不匹配应拒绝")
	}
	if err := e.AnswerAsk(th.ID, pending.ID, 1, ""); err != nil {
		t.Fatalf("点选回答应受理: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	if done.PendingAsk != nil {
		t.Fatal("答后 PendingAsk 应清")
	}
	found := false
	for _, m := range done.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "text" && strings.Contains(b.Text, `"answer":"B 路"`) {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("答案应回到模型并体现在收尾，消息: %+v", done.Messages)
	}
}

// 自由输入回答；不允许自由输入的问题拒收自由文本。
func TestAskUserFreeText(t *testing.T) {
	e := New(&askProvider{}, events.NewEventBus(), tools.NewRegistry())
	th := startAskThread(t, e)
	pending := waitPendingAsk(t, e, th.ID)
	if err := e.AnswerAsk(th.ID, pending.ID, -1, "走 C 路"); err != nil {
		t.Fatalf("自由输入应受理: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	found := false
	for _, m := range done.Messages {
		for _, b := range m.Blocks {
			if strings.Contains(b.Text, "走 C 路") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("自由输入应回到模型")
	}
}

// 用户不点卡片直接发新消息：问题作废，steer 进流，模型按新消息收尾。
func TestAskUserVoidBySteer(t *testing.T) {
	e := New(&askProvider{}, events.NewEventBus(), tools.NewRegistry())
	th := startAskThread(t, e)
	waitPendingAsk(t, e, th.ID)
	if _, err := e.SteerBlocks(context.Background(), th.ID, []BlockInput{{Kind: "text", Text: "别问了，直接做"}}); err != nil {
		t.Fatalf("steer 应受理: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	if done.PendingAsk != nil {
		t.Fatal("作废后 PendingAsk 应清")
	}
	voidSeen, steerSeen := false, false
	for _, m := range done.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "toolresult" && strings.Contains(b.Text, `"void":true`) {
				voidSeen = true
			}
			if m.Role == "user" && strings.Contains(b.Text, "别问了") {
				steerSeen = true
			}
		}
	}
	if !voidSeen || !steerSeen {
		t.Fatalf("应有 void toolresult 与 steer 消息，void=%v steer=%v", voidSeen, steerSeen)
	}
}

// 中断挂起的问题：清 PendingAsk，落 cancelled，toolresult 标中断。
func TestAskUserInterrupt(t *testing.T) {
	e := New(&askProvider{}, events.NewEventBus(), tools.NewRegistry())
	th := startAskThread(t, e)
	waitPendingAsk(t, e, th.ID)
	if err := e.Interrupt(th.ID); err != nil {
		t.Fatalf("中断应受理: %v", err)
	}
	done := waitThread(t, e, th.ID, domain.StatusCancelled, 10*time.Second)
	if done.PendingAsk != nil {
		t.Fatal("中断后 PendingAsk 应清")
	}
}

// 暂停挂起的问题：落 paused 但问题保留（卡片仍可答）；暂停中回答直接续跑成功。
func TestAskUserPauseKeepsQuestion(t *testing.T) {
	e := New(&askProvider{}, events.NewEventBus(), tools.NewRegistry())
	th := startAskThread(t, e)
	pending := waitPendingAsk(t, e, th.ID)
	if err := e.PauseThread(th.ID); err != nil {
		t.Fatalf("暂停应受理: %v", err)
	}
	paused := waitThread(t, e, th.ID, domain.StatusPaused, 10*time.Second)
	if paused.PendingAsk == nil || paused.PendingAsk.ID != pending.ID {
		t.Fatalf("暂停后问题应保留，实际 %+v", paused.PendingAsk)
	}
	if err := e.AnswerAsk(th.ID, pending.ID, 0, ""); err != nil {
		t.Fatalf("暂停中回答应受理: %v", err)
	}
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
}

// 暂停后 ResumeThread：loop 重新进入等待（不作废问题），再回答续跑成功。
func TestAskUserResumeRewaits(t *testing.T) {
	e := New(&askProvider{}, events.NewEventBus(), tools.NewRegistry())
	th := startAskThread(t, e)
	pending := waitPendingAsk(t, e, th.ID)
	if err := e.PauseThread(th.ID); err != nil {
		t.Fatal(err)
	}
	waitThread(t, e, th.ID, domain.StatusPaused, 10*time.Second)
	if err := e.ResumeThread(th.ID); err != nil {
		t.Fatalf("恢复应受理: %v", err)
	}
	// 恢复后问题仍在且 loop 重新等待：轮询确认 running 且问题未被合成作废。
	waitFor(t, "恢复后重新等待", 10*time.Second, func() bool {
		got, _ := e.GetThread(th.ID)
		return got.Status == domain.StatusRunning && got.PendingAsk != nil
	})
	if err := e.AnswerAsk(th.ID, pending.ID, 0, ""); err != nil {
		t.Fatal(err)
	}
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
}

// 服务重启恢复：PendingAsk 落盘，LoadThreads 后原样恢复，ResumeInterrupted 重新等待、
// 回答后 turn 续上成功（刷新/重启卡片可答的后端保证）。
func TestAskUserSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	prov := &askProvider{}
	e := New(prov, events.NewEventBus(), tools.NewRegistry())
	e.SetStoreDir(dir)
	th := startAskThread(t, e)
	pending := waitPendingAsk(t, e, th.ID)
	// 模拟进程死亡：不答、不中断，直接新 Engine 读同一落盘目录。
	e2 := New(prov, events.NewEventBus(), tools.NewRegistry())
	e2.ensureTestSnapshotBinding()
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads: %v", err)
	}
	got, ok := e2.GetThread(th.ID)
	if !ok || got.PendingAsk == nil || got.PendingAsk.ID != pending.ID {
		t.Fatalf("重启后待答问题应原样恢复，实际 ok=%v pending=%+v", ok, got.PendingAsk)
	}
	if !got.NeedsUser() {
		t.Fatal("重启后 needsUser 应为真")
	}
	e2.ResumeInterrupted()
	// 立即回答：等待者路径与无等待者路径都应续上，不靠 sleep 猜 loop 进度。
	if err := e2.AnswerAsk(th.ID, pending.ID, 1, ""); err != nil {
		t.Fatalf("重启后回答应受理: %v", err)
	}
	waitThread(t, e2, th.ID, domain.StatusSucceeded, 10*time.Second)
	// 收尾旧引擎等待者，避免 goroutine 泄漏影响其它用例。
	_ = e.Interrupt(th.ID)
	// 再等两个引擎的 runLoop 真正退出（running 清空 + Thread 串行锁可抢）才返回：
	// waitThread 只看内存终态，终态后的收尾落盘仍由 runLoop 持锁在做；提前返回会让
	// t.TempDir 清理与写盘撞车（unlinkat ...: directory not empty），是 release 构建的偶发红。
	waitThreadIdle(t, e, th.ID)
	waitThreadIdle(t, e2, th.ID)
}

// 参数校验与 SubThread 拒绝。
func TestAskUserValidation(t *testing.T) {
	e := New(&askProvider{}, events.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "校验", []domain.Workspace{{Path: t.TempDir()}})
	for _, args := range []string{
		`{"question":"","options":[{"label":"A"},{"label":"B"}]}`,
		`{"question":"q","options":[{"label":"A"}]}`,
		`{"question":"q","options":[{"label":"A"},{"label":"A"}]}`,
		`{"question":"q","options":[{"label":"A"},{"label":"B"},{"label":"C"},{"label":"D"},{"label":"E"}]}`,
	} {
		if res, _ := e.runAskUserTool(context.Background(), th.ID, "call_x", args); !res.IsErr {
			t.Fatalf("非法参数应拒绝: %s → %s", args, res.Output)
		}
	}
	child, _, err := e.SpawnSubThread(context.Background(), th.ID, "子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	res, _ := e.runAskUserTool(context.Background(), child.ID, "call_y",
		`{"question":"q","options":[{"label":"A"},{"label":"B"}]}`)
	if !res.IsErr || !strings.Contains(res.Output, "parent Thread") {
		t.Fatalf("SubThread 应被拒并指路父 Thread，实际 %s", res.Output)
	}
	_ = e.Interrupt(child.ID)
}
