package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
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

func skipNoShBg(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("background exec tests need sh")
	}
	if _, err := osexec.LookPath("sh"); err != nil {
		t.Skip("background exec tests need sh")
	}
}

func newBgTestEngine(t *testing.T, ws string) (*Engine, domain.Thread) {
	t.Helper()
	e := New(&stubText{text: "收到回调"}, events.NewEventBus(), tools.NewRegistry())
	store := t.TempDir()
	e.SetStoreDir(store)
	th := e.CreateThread(context.Background(), "父", []domain.Workspace{{Path: ws}})
	e.mu.Lock()
	e.threads[th.ID].BranchID = ""
	e.mu.Unlock()
	return e, th
}

// runBgExecTool 经 runTools 的 exec-background 特判发一条 exec 调用，返回其 toolresult 消息与耗时。
func runBgExecTool(t *testing.T, e *Engine, threadID, callID, argsJSON string) (domain.Message, time.Duration) {
	t.Helper()
	if !strings.Contains(argsJSON, `"description"`) {
		argsJSON = `{"description":"后台任务，期望完成",` + strings.TrimPrefix(argsJSON, "{")
	}
	calls := []providers.Block{{Kind: "toolcall", ToolID: callID, Name: "exec", Args: argsJSON}}
	start := time.Now()
	if ok := e.runTools(context.Background(), threadID, "task_bg", calls); !ok {
		t.Fatal("runTools 应返回 true（拒绝也回 toolresult 不炸 loop）")
	}
	elapsed := time.Since(start)
	// 按 ToolID 倒序找 toolresult 而非取末条：job 完成唤醒的轮次可能并发往尾部追加消息。
	findResult := func(msgs []domain.Message) (domain.Message, bool) {
		for i := len(msgs) - 1; i >= 0; i-- {
			for _, b := range msgs[i].Blocks {
				if b.ToolID == callID {
					return msgs[i], true
				}
			}
		}
		return domain.Message{}, false
	}
	th, okT := e.GetThread(threadID)
	if okT {
		if msg, found := findResult(th.Messages); found {
			return msg, elapsed
		}
		t.Fatal("应追加 toolresult")
	}
	s, okS := e.GetSubThread(threadID)
	if !okS {
		t.Fatalf("Thread %s 不存在", threadID)
	}
	if msg, found := findResult(s.Messages); found {
		return msg, elapsed
	}
	t.Fatal("SubThread 应追加 toolresult")
	return domain.Message{}, elapsed
}

func bgDoneBlocks(th domain.Thread) []domain.Block {
	var out []domain.Block
	for _, m := range th.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "done" && b.Args == "exec" {
				out = append(out, b)
			}
		}
	}
	for _, m := range th.PendingSteer {
		for _, b := range m.Blocks {
			if b.Kind == "done" && b.Args == "exec" {
				out = append(out, b)
			}
		}
	}
	return out
}

func waitBgJobStatus(t *testing.T, e *Engine, threadID, jobID, want string) domain.BackgroundJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		th, ok := e.GetThread(threadID)
		if ok {
			for _, j := range th.BgJobs {
				if j.ID == jobID && j.Status == want {
					return j
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	th, _ := e.GetThread(threadID)
	t.Fatalf("等待 bg job %s 状态 %s 超时，当前 %+v", jobID, want, th.BgJobs)
	return domain.BackgroundJob{}
}

// waitBgIdle 等唤醒 turn 链完全落定（非 running 且两队列皆空），防测试结束时在飞 loop 还在写盘撞 TempDir 清理。
func waitBgIdle(t *testing.T, e *Engine, threadID string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		e.mu.Lock()
		running := e.running[threadID]
		th, ok := e.threads[threadID]
		queued := 0
		if ok && th != nil {
			queued = len(th.WakeQueue) + len(th.PendingSteer)
		}
		e.mu.Unlock()
		if !running && queued == 0 {
			if l := e.threadLock(threadID); l.TryLock() {
				l.Unlock()
				time.Sleep(50 * time.Millisecond)
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("等待 bg wake turn 落定超时")
}

func bgJobFromToolResult(t *testing.T, e *Engine, threadID string, msg domain.Message) domain.BackgroundJob {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal([]byte(msg.Blocks[0].Text), &got); err != nil {
		t.Fatalf("bg toolresult 非 JSON: %v %q", err, msg.Blocks[0].Text)
	}
	jobID, _ := got["jobId"].(string)
	if jobID == "" {
		t.Fatalf("bg toolresult 缺 jobId: %v", got)
	}
	th, _ := e.GetThread(threadID)
	for _, j := range th.BgJobs {
		if j.ID == jobID {
			return j
		}
	}
	t.Fatalf("descriptor %s 不存在，BgJobs=%+v", jobID, th.BgJobs)
	return domain.BackgroundJob{}
}

// ① 立即返回：sleep 2 的 bg 调用 <1s 返回且含 jobId/logPath，turn 不被阻塞。
func TestBgJobImmediateReturn(t *testing.T) {
	skipNoShBg(t)
	e, th := newBgTestEngine(t, t.TempDir())
	msg, elapsed := runBgExecTool(t, e, th.ID, "c1", `{"cmd":"sleep 2","background":true,"timeout":10}`)
	if elapsed >= time.Second {
		t.Fatalf("bg 调用应立即返回，耗时 %v", elapsed)
	}
	if msg.Blocks[0].IsErr {
		t.Fatalf("bg 启动不应标错: %+v", msg.Blocks[0])
	}
	job := bgJobFromToolResult(t, e, th.ID, msg)
	if !strings.Contains(msg.Blocks[0].Text, job.ID) || !strings.Contains(msg.Blocks[0].Text, job.OutputPath) {
		t.Fatalf("toolresult 应含 jobId 与 logPath，实际 %q job=%+v", msg.Blocks[0].Text, job)
	}
	waitBgJobStatus(t, e, th.ID, job.ID, bgJobStatusCompleted)
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	waitBgIdle(t, e, th.ID)
}

// ② 完成唤醒：echo 结束后父空闲时恰启一个新 turn，done 块 Args=="exec" 且文本含 completed/backgroundExecResult/logPath。
func TestBgJobCompletionWakesParent(t *testing.T) {
	skipNoShBg(t)
	e, th := newBgTestEngine(t, t.TempDir())
	msg, _ := runBgExecTool(t, e, th.ID, "c1", `{"cmd":"sleep 0.3; echo hi","background":true,"timeout":10}`)
	job := bgJobFromToolResult(t, e, th.ID, msg)
	waitBgJobStatus(t, e, th.ID, job.ID, bgJobStatusCompleted)
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	blocks := bgDoneBlocks(done)
	if len(blocks) != 1 {
		t.Fatalf("应恰一条 bg done 块，实际 %d: %+v", len(blocks), blocks)
	}
	b := blocks[0]
	if b.Name != job.ID {
		t.Fatalf("done Name 应为 jobID %s，实际 %s", job.ID, b.Name)
	}
	for _, want := range []string{"completed", "backgroundExecResult", job.OutputPath, "hi"} {
		if !strings.Contains(b.Text, want) {
			t.Fatalf("done 文本缺 %q: %q", want, b.Text)
		}
	}
	waitBgIdle(t, e, th.ID)
}

// ③ 终态文案表：exit 0 completed、exit 3 failed(exit 3)、超时 timeout。
func TestBgJobTerminalTexts(t *testing.T) {
	skipNoShBg(t)
	cases := []struct {
		name    string
		args    string
		status  string
		wantSub []string
	}{
		{"exit0", `{"cmd":"sleep 0.3; echo ok","background":true,"timeout":10}`, bgJobStatusCompleted, []string{"completed", "exit 0"}},
		{"exit3", `{"cmd":"echo oops; exit 3","background":true,"timeout":10}`, bgJobStatusFailed, []string{"failed", "exit 3"}},
		{"timeout", `{"cmd":"sleep 5","background":true,"timeout":1}`, bgJobStatusTimeout, []string{"failed (timeout after 1s)"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, th := newBgTestEngine(t, t.TempDir())
			msg, _ := runBgExecTool(t, e, th.ID, "c1", tc.args)
			if msg.Blocks[0].IsErr {
				t.Fatalf("bg 启动不应标错: %+v", msg.Blocks[0])
			}
			job := bgJobFromToolResult(t, e, th.ID, msg)
			waitBgJobStatus(t, e, th.ID, job.ID, tc.status)
			done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
			blocks := bgDoneBlocks(done)
			if len(blocks) != 1 {
				t.Fatalf("应恰一条 bg done，实际 %+v", blocks)
			}
			for _, want := range tc.wantSub {
				if !strings.Contains(blocks[0].Text, want) {
					t.Fatalf("done 文本缺 %q: %q", want, blocks[0].Text)
				}
			}
			waitBgIdle(t, e, th.ID)
		})
	}
}

// ④ 上限：第 5 个运行中 job 被拒，任一结束后可再启。
func TestBgJobLimit(t *testing.T) {
	skipNoShBg(t)
	e, th := newBgTestEngine(t, t.TempDir())
	var firstJob string
	for i := 0; i < 4; i++ {
		msg, _ := runBgExecTool(t, e, th.ID, fmt.Sprintf("c%d", i), `{"cmd":"sleep 5","background":true,"timeout":10}`)
		if msg.Blocks[0].IsErr {
			t.Fatalf("第 %d 个 bg 不应被拒: %+v", i+1, msg.Blocks[0])
		}
		job := bgJobFromToolResult(t, e, th.ID, msg)
		if i == 0 {
			firstJob = job.ID
		}
	}
	msg, _ := runBgExecTool(t, e, th.ID, "c5", `{"cmd":"sleep 5","background":true,"timeout":10}`)
	if !msg.Blocks[0].IsErr {
		t.Fatalf("第 5 个运行中 bg 应被拒: %+v", msg.Blocks[0])
	}
	waitBgJobStatus(t, e, th.ID, firstJob, bgJobStatusCompleted)
	msg, _ = runBgExecTool(t, e, th.ID, "c6", `{"cmd":"echo again","background":true,"timeout":10}`)
	if msg.Blocks[0].IsErr {
		t.Fatalf("任一结束后应可再启: %+v", msg.Blocks[0])
	}
	job := bgJobFromToolResult(t, e, th.ID, msg)
	waitBgJobStatus(t, e, th.ID, job.ID, bgJobStatusCompleted)
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	waitBgIdle(t, e, th.ID)
}

// ⑤ 归档杀+封：运行中 job 写标记，ArchiveThread 后停写、BgJobs 清空、解归档宽限内无 wake turn。
func TestBgJobArchiveKillsAndSeals(t *testing.T) {
	skipNoShBg(t)
	ws := t.TempDir()
	e, th := newBgTestEngine(t, ws)
	marker := filepath.Join(ws, "marker.txt")
	cmdStr := fmt.Sprintf("while true; do echo x >> '%s'; sleep 0.05; done", marker)
	argsJSON, _ := json.Marshal(map[string]any{"cmd": cmdStr, "background": true, "timeout": 30})
	msg, _ := runBgExecTool(t, e, th.ID, "c1", string(argsJSON))
	if msg.Blocks[0].IsErr {
		t.Fatalf("bg 启动不应标错: %+v", msg.Blocks[0])
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if info, err := os.Stat(marker); err == nil && info.Size() > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("标记文件未开始写入")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := e.ArchiveThread(th.ID, true); err != nil {
		t.Fatalf("归档失败: %v", err)
	}
	got, _ := e.GetThread(th.ID)
	if len(got.BgJobs) != 0 {
		t.Fatalf("归档后 BgJobs 应清空，实际 %+v", got.BgJobs)
	}
	// kill 落地后标记不应再增长：轮询至大小稳定（连续两次同值），不固定 sleep 猜。
	var stableSize int64 = -1
	waitFor(t, "标记停止增长", 10*time.Second, func() bool {
		info, err := os.Stat(marker)
		if err != nil {
			return false
		}
		if info.Size() == stableSize {
			return true
		}
		stableSize = info.Size()
		time.Sleep(200 * time.Millisecond) // 观察窗：写入周期 50ms，200ms 无增长即已停
		return false
	})
	if err := e.ArchiveThread(th.ID, false); err != nil {
		t.Fatalf("取消归档失败: %v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	got, _ = e.GetThread(th.ID)
	if got.Status != domain.StatusPending {
		t.Fatalf("解归档宽限内不应有 wake turn，Status=%s", got.Status)
	}
	if blocks := bgDoneBlocks(got); len(blocks) != 0 {
		t.Fatalf("解归档后不应补唤醒，done=%+v", blocks)
	}
}

// ⑥ 删除杀：running 后台命令不挡 DeleteThread——删 Thread 连同整组杀进程（删后无孤儿、runtime 不滞留）。
func TestBgJobDeleteKillsRunning(t *testing.T) {
	skipNoShBg(t)
	e, th := newBgTestEngine(t, t.TempDir())
	msg, _ := runBgExecTool(t, e, th.ID, "c1", `{"cmd":"sleep 30","background":true,"timeout":60}`)
	if msg.Blocks[0].IsErr {
		t.Fatalf("bg 启动不应标错: %+v", msg.Blocks[0])
	}
	job := bgJobFromToolResult(t, e, th.ID, msg)
	if err := e.DeleteThread(th.ID); err != nil {
		t.Fatalf("有 running bg 时 DeleteThread 应成功: %v", err)
	}
	if _, ok := e.GetThread(th.ID); ok {
		t.Fatal("删除后 Thread 应已摘除")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && tools.PidAlive(job.PID) {
		time.Sleep(20 * time.Millisecond)
	}
	if tools.PidAlive(job.PID) {
		t.Fatalf("删除后 bg 进程应已被杀 pid=%d", job.PID)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		e.mu.Lock()
		left := len(e.bgJobs)
		e.mu.Unlock()
		if left == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("删除后不应残留 bg runtime")
}

// ⑦ 程序停止强制杀：PrepareRestart 杀在途 bg 并落 killed 唤醒块，新进程只消费 killed 通知、不收养续跑。
func TestBgJobPrepareRestartKillsBg(t *testing.T) {
	skipNoShBg(t)
	dir := t.TempDir()
	e1 := New(&stubText{text: "e1回调"}, events.NewEventBus(), tools.NewRegistry())
	e1.SetStoreDir(dir)
	th := e1.CreateThread(context.Background(), "父", []domain.Workspace{{Path: dir}})
	msg, _ := runBgExecTool(t, e1, th.ID, "c1", `{"cmd":"sleep 30","background":true,"timeout":60}`)
	job := bgJobFromToolResult(t, e1, th.ID, msg)

	if err := e1.PrepareRestart(); err != nil {
		t.Fatalf("PrepareRestart 失败: %v", err)
	}
	// 同步收尾：进程已死、descriptor 已 killed、唤醒块只入队未启 turn。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && tools.PidAlive(job.PID) {
		time.Sleep(20 * time.Millisecond)
	}
	if tools.PidAlive(job.PID) {
		t.Fatalf("PrepareRestart 后 bg 进程仍存活 pid=%d（孤儿泄漏）", job.PID)
	}
	got1, _ := e1.GetThread(th.ID)
	foundKilled := false
	for _, j := range got1.BgJobs {
		if j.ID == job.ID && j.Status == bgJobStatusKilled {
			foundKilled = true
		}
	}
	if !foundKilled {
		t.Fatalf("PrepareRestart 后 job 应 killed，实际 %+v", got1.BgJobs)
	}
	if len(got1.PendingSteer) != 1 {
		t.Fatalf("killed done 应只入 PendingSteer 未启 turn，PendingSteer=%+v Status=%s", got1.PendingSteer, got1.Status)
	}

	e2 := New(&stubText{text: "e2回调"}, events.NewEventBus(), tools.NewRegistry())
	e2.SetStoreDir(dir)
	if err := e2.LoadThreads(true); err != nil {
		t.Fatalf("LoadThreads 失败: %v", err)
	}
	e2.ensureTestSnapshotBinding() // 落盘的显式绑定 ID 需 resolver 才能解析（见 export_test.go）
	e2.ResumeInterrupted()
	done := waitThread(t, e2, th.ID, domain.StatusSucceeded, 10*time.Second)
	blocks := bgDoneBlocks(done)
	if len(blocks) != 1 {
		t.Fatalf("重启后应恰一次 killed wake，实际 %d: %+v", len(blocks), blocks)
	}
	if !strings.Contains(blocks[0].Text, "killed") {
		t.Fatalf("wake 应为 killed 通知: %q", blocks[0].Text)
	}
	waitBgIdle(t, e2, th.ID)
}

// ⑦ 子况：已预置同 Name done 块再 Resume 不重复入队；pid 死无 sidecar 走 lost；pid 仍活着的孤儿被整组杀掉落 killed。
func TestBgJobReattachDedupAndLost(t *testing.T) {
	skipNoShBg(t)
	t.Run("已完成done不重复入队", func(t *testing.T) {
		e, th := newBgTestEngine(t, t.TempDir())
		jobID := "bg_0123456789abcdef"
		text := "Background exec " + jobID + " (echo hi) completed (exit 0, 1s)\n<backgroundExecResult id=\"" + jobID + "\" status=\"completed\" exitCode=\"0\" duration=\"1s\">\nhi\n</backgroundExecResult>\nFull output log: /tmp/x.log\nCheck the artifacts and output above, then continue the work."
		e.mu.Lock()
		tt := e.threads[th.ID]
		tt.Messages = append(tt.Messages, stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{{Kind: "done", Name: jobID, Args: "exec", Text: text}}}))
		tt.BgJobs = []domain.BackgroundJob{{ID: jobID, ToolCallID: "c1", Cmd: "echo hi", Status: bgJobStatusRunning, StartedAt: time.Now().UTC(), TimeoutSec: 60, PID: 2147483647}}
		e.saveThreadLocked(tt)
		e.mu.Unlock()

		e.ResumeInterrupted()
		got, _ := e.GetThread(th.ID)
		var found *domain.BackgroundJob
		for i := range got.BgJobs {
			if got.BgJobs[i].ID == jobID {
				found = &got.BgJobs[i]
			}
		}
		if found == nil || found.Status != bgJobStatusCompleted || !found.HasExit || found.ExitCode != 0 {
			t.Fatalf("已完成 job 应只标终态，实际 %+v", found)
		}
		if blocks := bgDoneBlocks(got); len(blocks) != 1 {
			t.Fatalf("不应重复入队，done 块数=%d", len(blocks))
		}
		if got.Status == domain.StatusRunning || got.Status == domain.StatusSucceeded && len(got.WakeQueue) > 0 {
			t.Fatalf("不应起 wake turn，Status=%s WakeQueue=%+v", got.Status, got.WakeQueue)
		}
	})
	t.Run("pid死无sidecar走lost", func(t *testing.T) {
		e, th := newBgTestEngine(t, t.TempDir())
		dead := osexec.Command("sleep", "0.01")
		if err := dead.Start(); err != nil {
			t.Fatalf("起短进程失败: %v", err)
		}
		deadPID := dead.Process.Pid
		_ = dead.Wait()

		jobID := "bg_fedcba9876543210"
		e.mu.Lock()
		tt := e.threads[th.ID]
		tt.BgJobs = []domain.BackgroundJob{{ID: jobID, ToolCallID: "c1", Cmd: "sleep 5", Status: bgJobStatusRunning, StartedAt: time.Now().UTC(), TimeoutSec: 900, PID: deadPID, OutputPath: filepath.Join(t.TempDir(), "lost.log"), ExitPath: filepath.Join(t.TempDir(), "lost.exit")}}
		e.saveThreadLocked(tt)
		e.mu.Unlock()

		e.ResumeInterrupted()
		waitBgJobStatus(t, e, th.ID, jobID, bgJobStatusLost)
		done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
		blocks := bgDoneBlocks(done)
		if len(blocks) != 1 || !strings.Contains(blocks[0].Text, "lost") {
			t.Fatalf("lost 应恰一条含 lost 的 done，实际 %+v", blocks)
		}
		waitBgIdle(t, e, th.ID)
	})
	t.Run("孤儿仍活着被杀落killed", func(t *testing.T) {
		e, th := newBgTestEngine(t, t.TempDir())
		outPath := filepath.Join(t.TempDir(), "orphan.log")
		exitPath := outPath + ".exit"
		handle, err := tools.StartBackgroundCmd(context.Background(), "sleep 30", t.TempDir(), outPath, outPath+".pid", exitPath)
		if err != nil {
			t.Fatalf("起孤儿进程失败: %v", err)
		}
		t.Cleanup(func() { handle.Cancel() })
		jobID := "bg_13579bdf02468ace"
		e.mu.Lock()
		tt := e.threads[th.ID]
		tt.BgJobs = []domain.BackgroundJob{{ID: jobID, ToolCallID: "c1", Cmd: "sleep 30", Status: bgJobStatusRunning, StartedAt: time.Now().UTC(), TimeoutSec: 900, PID: handle.PID, PGID: handle.PGID, OutputPath: outPath, PidPath: outPath + ".pid", ExitPath: exitPath}}
		e.saveThreadLocked(tt)
		e.mu.Unlock()

		e.ResumeInterrupted()
		waitBgJobStatus(t, e, th.ID, jobID, bgJobStatusKilled)
		// 孤儿已整组杀；Wait 回收本进程子进程后 PidAlive 必假（未回收时僵尸仍见于 kill(pid,0)）。
		waitDone := make(chan struct{})
		go func() { handle.Wait(); close(waitDone) }()
		select {
		case <-waitDone:
		case <-time.After(5 * time.Second):
			t.Fatal("孤儿进程未被杀掉")
		}
		if tools.PidAlive(handle.PID) {
			t.Fatalf("孤儿进程仍存活 pid=%d", handle.PID)
		}
		done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
		blocks := bgDoneBlocks(done)
		if len(blocks) != 1 || !strings.Contains(blocks[0].Text, "killed") {
			t.Fatalf("孤儿清理应恰一条 killed wake，实际 %+v", blocks)
		}
		waitBgIdle(t, e, th.ID)
	})
}

// ⑧ finish 并发双调只入队一条。
func TestBgJobFinishConcurrentOnce(t *testing.T) {
	skipNoShBg(t)
	e, th := newBgTestEngine(t, t.TempDir())
	jobID := "bg_aaaaaaaaaaaaaaaa"
	outPath := filepath.Join(t.TempDir(), "out.log")
	if err := os.WriteFile(outPath, []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	tt := e.threads[th.ID]
	tt.BgJobs = []domain.BackgroundJob{{ID: jobID, ToolCallID: "c1", Cmd: "echo hi", OutputPath: outPath, ExitPath: outPath + ".exit", Status: bgJobStatusRunning, StartedAt: time.Now().UTC(), TimeoutSec: 60}}
	rt := &bgRuntime{jobID: jobID, threadID: th.ID}
	if e.bgJobs == nil {
		e.bgJobs = map[string]*bgRuntime{}
	}
	e.bgJobs[jobID] = rt
	e.saveThreadLocked(tt)
	e.mu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.finishBgJob(th.ID, jobID, bgTerminalResult{status: bgJobStatusCompleted, exitCode: 0, hasExit: true})
		}()
	}
	wg.Wait()
	waitBgJobStatus(t, e, th.ID, jobID, bgJobStatusCompleted)
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	if blocks := bgDoneBlocks(done); len(blocks) != 1 {
		t.Fatalf("并发双调应只入队一条，实际 %d: %+v", len(blocks), blocks)
	}
	waitBgIdle(t, e, th.ID)
}

// ⑨ 拒绝域：tools.Execute 直调 background/数组>1/非 bool 均 IsErr；SubThread 调用方亦 IsErr。
func TestBgJobDispatchRejected(t *testing.T) {
	th := &domain.Thread{ID: "th_1", Kind: domain.KindWorker, Workspaces: []domain.Workspace{{Path: t.TempDir()}}}
	cases := []struct {
		name string
		args string
	}{
		{"background true", `{"cmd":"echo hi","background":true}`},
		{"array over 1 with background", `{"cmd":["echo a","echo b"],"background":true}`},
		{"background non-bool", `{"cmd":"echo hi","background":"yes"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := tools.Execute(context.Background(), th, "exec", tc.args)
			if !r.IsErr {
				t.Fatalf("应回 IsErr，实际 %+v", r)
			}
		})
	}

	skipNoShBg(t)
	e, parent := newBgTestEngine(t, t.TempDir())
	e.mu.Lock()
	subID := e.nextThreadID()
	e.subThreads[subID] = &domain.SubThread{ID: subID, ParentThreadID: parent.ID, Kind: domain.KindWorker, Title: "子", Workspaces: parent.Workspaces}
	e.threads[parent.ID].Children = append(e.threads[parent.ID].Children, subID)
	e.mu.Unlock()
	msg, _ := runBgExecTool(t, e, subID, "c1", `{"cmd":"echo hi","background":true}`)
	if !msg.Blocks[0].IsErr {
		t.Fatalf("SubThread bg 应回 IsErr toolresult，实际 %+v", msg.Blocks[0])
	}
}

// ⑩ codemode 嵌套：tools.exec{...,background:true} 与顶层 exec 同语义（立即返回、完成唤醒），
// 参数面同源、语义面靠 codDispatch 拦截共用 runBackgroundExec。
func TestBgJobViaCodemodeNested(t *testing.T) {
	skipNoShBg(t)
	e, th := newBgTestEngine(t, t.TempDir())
	start := time.Now()
	res := e.runCodemode(context.Background(), th.ID, codemodeArgs(t, `const r = await tools.exec({cmd:"sleep 3; echo nested-bg-done", background:true, timeout:10}); text(String(r));`))
	elapsed := time.Since(start)
	if res.IsErr {
		t.Fatalf("codemode 嵌套 bg 不应标错: %+v", res)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("嵌套 bg 应立即返回而非等命令结束，耗时 %v 输出 %q", elapsed, res.Output)
	}
	now, ok := e.GetThread(th.ID)
	if !ok || len(now.BgJobs) == 0 {
		t.Fatalf("嵌套 bg 应已登记 descriptor，BgJobs=%+v", now.BgJobs)
	}
	job := now.BgJobs[len(now.BgJobs)-1]
	if !strings.Contains(res.Output, job.ID) || !strings.Contains(res.Output, job.OutputPath) {
		t.Fatalf("嵌套 bg 返回应含 jobId 与 logPath，实际 %q job=%+v", res.Output, job)
	}
	waitBgJobStatus(t, e, th.ID, job.ID, bgJobStatusCompleted)
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	found := false
	for _, b := range bgDoneBlocks(done) {
		if strings.Contains(b.Text, "nested-bg-done") {
			found = true
		}
	}
	if !found {
		t.Fatalf("完成唤醒应含嵌套命令输出，done=%+v", bgDoneBlocks(done))
	}
	waitBgIdle(t, e, th.ID)
}

// 程序停止收尾：ShutdownBgJobs 同步杀全部在途 bg、落 killed 且只入队不启 turn（防孤儿泄漏）。
func TestBgJobShutdownKillsAll(t *testing.T) {
	skipNoShBg(t)
	e, th := newBgTestEngine(t, t.TempDir())
	msg1, _ := runBgExecTool(t, e, th.ID, "c1", `{"cmd":"sleep 30","background":true,"timeout":60}`)
	job1 := bgJobFromToolResult(t, e, th.ID, msg1)
	msg2, _ := runBgExecTool(t, e, th.ID, "c2", `{"cmd":"sleep 30","background":true,"timeout":60}`)
	job2 := bgJobFromToolResult(t, e, th.ID, msg2)

	e.ShutdownBgJobs(false)

	for _, job := range []domain.BackgroundJob{job1, job2} {
		waitBgJobStatus(t, e, th.ID, job.ID, bgJobStatusKilled)
	}
	got, _ := e.GetThread(th.ID)
	if got.Status == domain.StatusRunning {
		t.Fatalf("ShutdownBgJobs 不得启 turn，Status=%s", got.Status)
	}
	if len(got.PendingSteer) != 2 {
		t.Fatalf("两条 killed done 应只入 PendingSteer，PendingSteer=%d Status=%s", len(got.PendingSteer), got.Status)
	}
	for _, job := range []domain.BackgroundJob{job1, job2} {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && tools.PidAlive(job.PID) {
			time.Sleep(20 * time.Millisecond)
		}
		if tools.PidAlive(job.PID) {
			t.Fatalf("bg 进程应已被杀 pid=%d", job.PID)
		}
	}
}

// Interrupt 只停当前 turn：后台命令用独立 ctx，停机后仍应跑完并正常唤醒。
func TestBgJobInterruptKeepsRunning(t *testing.T) {
	skipNoShBg(t)
	e, th := newBgTestEngine(t, t.TempDir())
	msg, _ := runBgExecTool(t, e, th.ID, "c1", `{"cmd":"sleep 1; echo interrupt-survived","background":true,"timeout":10}`)
	job := bgJobFromToolResult(t, e, th.ID, msg)
	_ = e.Interrupt(th.ID)
	waitBgJobStatus(t, e, th.ID, job.ID, bgJobStatusCompleted)
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	found := false
	for _, b := range bgDoneBlocks(done) {
		if strings.Contains(b.Text, "interrupt-survived") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Interrupt 后 bg 应照常完成并唤醒，done=%+v", bgDoneBlocks(done))
	}
	waitBgIdle(t, e, th.ID)
}

// 日志超 64MB 封顶即杀并标 failed（200ms ticker 守上限）。
func TestBgJobOutputCapped(t *testing.T) {
	skipNoShBg(t)
	e, th := newBgTestEngine(t, t.TempDir())
	msg, _ := runBgExecTool(t, e, th.ID, "c1", `{"cmd":"while true; do head -c 1000000 /dev/zero | tr '\\0' 'x'; done","background":true,"timeout":60}`)
	if msg.Blocks[0].IsErr {
		t.Fatalf("封顶用例启动不应标错: %+v", msg.Blocks[0])
	}
	job := bgJobFromToolResult(t, e, th.ID, msg)
	desc := waitBgJobStatus(t, e, th.ID, job.ID, bgJobStatusFailed)
	if !strings.Contains(desc.ErrText, "capped") {
		t.Fatalf("超限应标 capped failed，实际 desc=%+v", desc)
	}
	waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	waitBgIdle(t, e, th.ID)
}

// 启动清理：sidecar 已记退出码时照常投递完成唤醒（进程可已死，与孤儿 killed 分支区分）。
func TestBgJobReattachSidecarCompleted(t *testing.T) {
	e, th := newBgTestEngine(t, t.TempDir())
	outPath := filepath.Join(t.TempDir(), "sidecar.log")
	if err := os.WriteFile(outPath, []byte("sidecar-marker\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exitPath := outPath + ".exit"
	if err := os.WriteFile(exitPath, []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}
	jobID := "bg_2468ace013579bdf"
	e.mu.Lock()
	tt := e.threads[th.ID]
	tt.BgJobs = []domain.BackgroundJob{{ID: jobID, ToolCallID: "c1", Cmd: "echo sidecar-marker", Status: bgJobStatusRunning, StartedAt: time.Now().UTC(), TimeoutSec: 60, PID: 2147483647, OutputPath: outPath, PidPath: outPath + ".pid", ExitPath: exitPath}}
	e.saveThreadLocked(tt)
	e.mu.Unlock()

	e.ResumeInterrupted()
	desc := waitBgJobStatus(t, e, th.ID, jobID, bgJobStatusCompleted)
	if !desc.HasExit || desc.ExitCode != 0 {
		t.Fatalf("sidecar 应以退出码 0 落终态，实际 %+v", desc)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	blocks := bgDoneBlocks(done)
	if len(blocks) != 1 || !strings.Contains(blocks[0].Text, "sidecar-marker") {
		t.Fatalf("sidecar 完成应恰一条含标记的 wake，实际 %+v", blocks)
	}
	waitBgIdle(t, e, th.ID)
}

// 启动清理去重（WakeQueue 命中分支）：done 已在队列里时只标终态、不重复入队，最终恰一条被消费。
func TestBgJobReattachWakeQueueDedup(t *testing.T) {
	e, th := newBgTestEngine(t, t.TempDir())
	jobID := "bg_13579bdf2468ace0"
	text := "Background exec " + jobID + " (echo hi) completed (exit 0, 1s)\n<backgroundExecResult id=\"" + jobID + "\" status=\"completed\" exitCode=\"0\" duration=\"1s\">\nhi\n</backgroundExecResult>\nFull output log: /tmp/x.log\nCheck the artifacts and output above, then continue the work."
	e.mu.Lock()
	tt := e.threads[th.ID]
	tt.WakeQueue = append(tt.WakeQueue, domain.Block{Kind: "done", Name: jobID, Args: "exec", Text: text})
	tt.BgJobs = []domain.BackgroundJob{{ID: jobID, ToolCallID: "c1", Cmd: "echo hi", Status: bgJobStatusRunning, StartedAt: time.Now().UTC(), TimeoutSec: 60, PID: 2147483647}}
	e.saveThreadLocked(tt)
	e.mu.Unlock()

	e.ResumeInterrupted()
	desc := waitBgJobStatus(t, e, th.ID, jobID, bgJobStatusCompleted)
	if !desc.HasExit || desc.ExitCode != 0 {
		t.Fatalf("WakeQueue 命中应只标终态，实际 %+v", desc)
	}
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	if blocks := bgDoneBlocks(done); len(blocks) != 1 {
		t.Fatalf("不应重复入队，done 块数=%d %+v", len(blocks), blocks)
	}
	waitBgIdle(t, e, th.ID)
}

// ⑪ steer 口径：跑中完成的后台命令 → done 只进 PendingSteer（不占 WakeQueue）、不新起 turn，
// 而是在同一 turn 的下一迭代（continue-new）被下一次请求带上。
func TestBgJobDoneSteeredIntoRunningTurn(t *testing.T) {
	skipNoShBg(t)
	gate := make(chan struct{})
	entered := make(chan struct{})
	var calls atomic.Int64
	sawDone := false
	prov := &funcProvider{fn: func(ctx context.Context, req providers.ChatReq, _ func(providers.StreamEvent)) (providers.Message, error) {
		switch calls.Add(1) {
		case 1:
			return providers.Message{Role: "assistant", Blocks: []providers.Block{
				{Kind: "text", Text: "起后台命令"},
				{Kind: "toolcall", ToolID: "c1", Name: "exec", Args: `{"description":"后台睡眠，期望完成","cmd":"sleep 0.2; echo mid-turn","background":true,"timeout":10}`},
			}}, nil
		case 2:
			close(entered)
			select {
			case <-ctx.Done():
				return providers.Message{}, ctx.Err()
			case <-gate:
			}
			return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "先回一句"}}}, nil
		}
		for _, m := range req.Messages {
			for _, b := range m.Blocks {
				if b.Kind == "done" && b.Args == "exec" {
					sawDone = true
				}
			}
		}
		return providers.Message{Role: "assistant", Blocks: []providers.Block{{Kind: "text", Text: "收到后台结果"}}}, nil
	}}
	bus := events.NewEventBus()
	e := New(prov, bus, tools.NewRegistry())
	th := e.CreateThread(context.Background(), "跑中消费", []domain.Workspace{{Path: t.TempDir()}})
	sub := subscribeEvents(t, bus)
	if _, err := e.Prompt(context.Background(), th.ID, "开始"); err != nil {
		t.Fatalf("prompt 失败: %v", err)
	}
	<-entered
	// 等后台命令完成：done 此时只能进 PendingSteer，绝不抢起新 turn。
	deadline := time.Now().Add(10 * time.Second)
	for {
		cur, _ := e.GetThread(th.ID)
		completed := false
		for _, j := range cur.BgJobs {
			if j.Status == bgJobStatusCompleted {
				completed = true
			}
		}
		if completed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("等后台命令完成超时，BgJobs=%+v", cur.BgJobs)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cur, _ := e.GetThread(th.ID); len(cur.WakeQueue) != 0 || len(cur.PendingSteer) == 0 {
		t.Fatalf("跑中 done 应进 PendingSteer 不占 WakeQueue：wakeQueue=%d pendingSteer=%d", len(cur.WakeQueue), len(cur.PendingSteer))
	}
	close(gate)
	done := waitThread(t, e, th.ID, domain.StatusSucceeded, 10*time.Second)
	if !sawDone {
		t.Fatalf("下一迭代请求应带上 done 块，实际 calls=%d msgs=%+v", calls.Load(), done.Messages)
	}
	if calls.Load() != 3 {
		t.Fatalf("应同 turn 3 次请求（工具轮→半答→续答），实际 %d", calls.Load())
	}
	started := 0
drain:
	for {
		select {
		case ev := <-sub:
			if ev.Type == events.EventTurnStarted {
				started++
			}
		default:
			break drain
		}
	}
	if started != 1 {
		t.Fatalf("应恰 1 个 turn_started（同 turn 续跑而非另起），实际 %d", started)
	}
	waitBgIdle(t, e, th.ID)
}
