package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/tools"
)

// TestSubListOnlyOwnChildren sub_list 只列自己的子（含状态/工种/running），别人的不出现。
func TestSubListOnlyOwnChildren(t *testing.T) {
	gate := &gateProvider{ch: make(chan struct{}), text: "ok"}
	defer close(gate.ch)
	e := New(gate, events.NewEventBus(), tools.NewRegistry())
	dir := t.TempDir()
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: dir}})
	other := e.CreateThread(context.Background(), "别人", []domain.Workspace{{Path: dir}})
	mine, _, err := e.SpawnSubThread(context.Background(), parent.ID, "我的子", "做事", domain.KindExplorer)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.SpawnSubThread(context.Background(), other.ID, "别人的子", "做事", domain.KindWorker); err != nil {
		t.Fatal(err)
	}
	res := e.runSubControlTool(context.Background(), parent.ID, "sub_list", `{}`)
	if res.IsErr {
		t.Fatalf("sub_list 失败: %s", res.Output)
	}
	var got struct {
		Subthreads []map[string]any `json:"subthreads"`
		Total      int              `json:"total"`
	}
	if err := json.Unmarshal([]byte(res.Output), &got); err != nil {
		t.Fatalf("sub_list 非 JSON: %v %q", err, res.Output)
	}
	if got.Total != 1 || len(got.Subthreads) != 1 {
		t.Fatalf("sub_list 应只列自己的 1 个子，实际 %s", res.Output)
	}
	item := got.Subthreads[0]
	if item["subthreadId"] != mine.ID || item["title"] != "我的子" || item["kind"] != "explorer" || item["running"] != true {
		t.Fatalf("sub_list 条目字段不对: %v", item)
	}
	// 子线程自己调 sub_list 被拒。
	if res := e.runSubControlTool(context.Background(), mine.ID, "sub_list", `{}`); !res.IsErr {
		t.Fatalf("SubThread 调 sub_list 应被拒，实际 %s", res.Output)
	}
}

// TestSubControlOwnership 非自己的/不存在的 id，steer 与 interrupt 都回清晰错误且不生效。
func TestSubControlOwnership(t *testing.T) {
	gate := &gateProvider{ch: make(chan struct{}), text: "ok"}
	defer close(gate.ch)
	e := New(gate, events.NewEventBus(), tools.NewRegistry())
	dir := t.TempDir()
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: dir}})
	other := e.CreateThread(context.Background(), "别人", []domain.Workspace{{Path: dir}})
	foreign, _, err := e.SpawnSubThread(context.Background(), other.ID, "别人的子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, args string }{
		{"sub_steer", `{"subthreadId":"` + foreign.ID + `","message":"转向"}`},
		{"sub_interrupt", `{"subthreadId":"` + foreign.ID + `"}`},
		{"sub_steer", `{"subthreadId":"th_99999","message":"转向"}`},
		{"sub_interrupt", `{"subthreadId":"th_99999"}`},
		{"sub_steer", `{"message":"缺 id"}`},
		{"sub_interrupt", `{}`},
	}
	for _, tc := range cases {
		res := e.runSubControlTool(context.Background(), parent.ID, tc.name, tc.args)
		if !res.IsErr {
			t.Fatalf("%s %s 应被拒，实际 %s", tc.name, tc.args, res.Output)
		}
	}
	// 别人的子不受影响：仍在 running、PendingSteer 为空。
	child, _ := e.GetSubThread(foreign.ID)
	if child.Status != domain.StatusRunning || len(child.PendingSteer) != 0 {
		t.Fatalf("别人的子不应被动过: status=%s pending=%d", child.Status, len(child.PendingSteer))
	}
}

// TestSubSteerQueuesIntoPendingSteer sub_steer 入队 PendingSteer（带来源标记），
// 子在下一迭代边界消费；终态子拒绝转向。
func TestSubSteerQueuesIntoPendingSteer(t *testing.T) {
	gate := &gateProvider{ch: make(chan struct{}), text: "子收尾", entered: make(chan struct{})}
	e := New(gate, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}})
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	// 等子进入 provider 阻塞（首迭代边界的 drain 已过）再 steer：
	// 否则 steer 可能被 prepareIteration 当场 drain 落盘，PendingSteer 断言与调度竞态（CI flaky）。
	select {
	case <-gate.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("子未进入 provider 阻塞")
	}
	res := e.runSubControlTool(context.Background(), parent.ID, "sub_steer",
		`{"subthreadId":"`+child.ID+`","message":"改走 B 方案"}`)
	if res.IsErr {
		t.Fatalf("sub_steer 失败: %s", res.Output)
	}
	got, _ := e.GetSubThread(child.ID)
	if len(got.PendingSteer) != 1 {
		t.Fatalf("steer 应入队 PendingSteer，实际 %d 条", len(got.PendingSteer))
	}
	blk := got.PendingSteer[0].Blocks[0]
	if !strings.Contains(blk.Text, "改走 B 方案") || !strings.Contains(blk.Text, "Steer from parent") {
		t.Fatalf("入队 steer 应带来源标记与正文，实际 %q", blk.Text)
	}
	// 放行子：steer 在迭代边界落盘为 user 消息，子随后成功收尾。
	close(gate.ch)
	done := waitSub(t, e, child.ID, domain.StatusSucceeded, 10*time.Second)
	found := false
	for _, m := range done.Messages {
		for _, b := range m.Blocks {
			if m.Role == "user" && strings.Contains(b.Text, "改走 B 方案") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("子消息流应含落盘的 steer，实际 %+v", done.Messages)
	}
	// 终态子拒绝再转向。
	res = e.runSubControlTool(context.Background(), parent.ID, "sub_steer",
		`{"subthreadId":"`+child.ID+`","message":"再改"}`)
	if !res.IsErr || !strings.Contains(res.Output, "cannot be steered") {
		t.Fatalf("终态子 steer 应被拒，实际 %s", res.Output)
	}
}

// TestSubInterruptWakesParentInterrupted sub_interrupt 停掉跑中的子，
// 父经 WakeQueue 收到可区分的 interrupted 回报（done 块），子落 cancelled。
func TestSubInterruptWakesParentInterrupted(t *testing.T) {
	gate := &gateProvider{ch: make(chan struct{}), text: "不该跑完"}
	defer close(gate.ch)
	e := New(gate, events.NewEventBus(), tools.NewRegistry())
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: t.TempDir()}})
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	res := e.runSubControlTool(context.Background(), parent.ID, "sub_interrupt",
		`{"subthreadId":"`+child.ID+`"}`)
	if res.IsErr || !strings.Contains(res.Output, `"interrupted":true`) {
		t.Fatalf("sub_interrupt 应成功叫停，实际 %s", res.Output)
	}
	waitSub(t, e, child.ID, domain.StatusCancelled, 10*time.Second)
	// 父被 interrupted 回报唤醒跑新 turn（gate 已关？未关：父 turn 也会卡在 gate，
	// 故只断言 done 块已落进父消息流或 WakeQueue，不等父收尾）。
	dead := time.Now().Add(10 * time.Second)
	for {
		p, _ := e.GetThread(parent.ID)
		found := false
		scan := func(msgs []domain.Message) {
			for _, m := range msgs {
				for _, b := range m.Blocks {
					if b.Kind == "done" && b.Name == child.ID && strings.Contains(b.Text, "interrupted") {
						found = true
					}
				}
			}
		}
		scan(p.Messages)
		for _, b := range p.WakeQueue {
			if b.Kind == "done" && b.Name == child.ID && strings.Contains(b.Text, "interrupted") {
				found = true
			}
		}
		if found {
			break
		}
		if time.Now().After(dead) {
			t.Fatalf("父应收到 interrupted done 回报，实际 msgs=%+v queue=%+v", p.Messages, p.WakeQueue)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// 已终态再 interrupt：回 interrupted=false，不再发回报。
	res = e.runSubControlTool(context.Background(), parent.ID, "sub_interrupt",
		`{"subthreadId":"`+child.ID+`"}`)
	if res.IsErr || !strings.Contains(res.Output, `"interrupted":false`) {
		t.Fatalf("终态子 interrupt 应回 false，实际 %s", res.Output)
	}
}

// TestSubToolsGatingAndReadOnly 三工具只下发给能 spawn 的顶层 worker；
// sub_list 只读、sub_steer/sub_interrupt 按写处理；spawn 描述含队列语义。
func TestSubToolsGatingAndReadOnly(t *testing.T) {
	e := New(&stubText{text: "ok"}, events.NewEventBus(), tools.NewRegistry())
	dir := t.TempDir()
	parent := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: dir}})
	child, _, err := e.SpawnSubThread(context.Background(), parent.ID, "子", "做事", domain.KindWorker)
	if err != nil {
		t.Fatal(err)
	}
	names := func(id string) map[string]bool {
		req := e.buildReq(id)
		out := map[string]bool{}
		for _, td := range req.Tools {
			out[td.Name] = true
		}
		return out
	}
	pn, cn := names(parent.ID), names(child.ID)
	for _, n := range []string{"spawn", "sub_list", "sub_steer", "sub_interrupt", "sub_btw"} {
		if !pn[n] {
			t.Fatalf("父 Thread 应看到 %s", n)
		}
		if cn[n] {
			t.Fatalf("SubThread 不应看到 %s", n)
		}
	}
	if !e.isReadOnly("sub_list") || e.isReadOnly("sub_steer") || e.isReadOnly("sub_interrupt") || !e.isReadOnly("sub_btw") {
		t.Fatal("只读口径应为 sub_list/sub_btw=true、sub_steer/sub_interrupt=false")
	}
	def, ok := e.registry.Get("spawn")
	if !ok || !strings.Contains(def.Description, "queued") || !strings.Contains(def.Description, "never interrupts your current turn") {
		t.Fatalf("spawn 描述应含队列语义，实际 %q", def.Description)
	}
	// spawn 返回值带队列提醒。
	res := e.runSpawnTool(context.Background(), parent.ID, `{"task":"另一件"}`)
	if res.IsErr || !strings.Contains(res.Output, "will not interrupt this turn") {
		t.Fatalf("spawn 返回值应带队列提醒，实际 %s", res.Output)
	}
}
