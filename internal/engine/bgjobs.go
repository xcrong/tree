package engine

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/events"
	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/tools"
)

// bgjobs.go 是后台 exec 的引擎侧生命周期：登记（descriptor 落盘）→ 启动 → watcher 收终态 →
// done 块按 steer 口径投递（入 PendingSteer）并与 descriptor 标终态并入同一次落盘：
// 两者写在同一份轻头记录里、单事务提交即原子，不再有「先入队再标终态」的崩溃窗口。
// 程序停止（退出/重启收尾）强制杀全部在途后台命令，绝不孤立存活在程序之外（见 ShutdownBgJobs）。
// 引擎拥有生命周期：tools 层只负责启动进程与等退出码（见 tools.StartBackgroundCmd）。

const (
	bgJobStatusRunning   = events.BgJobStatusRunning
	bgJobStatusCompleted = "completed"
	bgJobStatusFailed    = "failed"
	bgJobStatusTimeout   = "timeout"
	bgJobStatusKilled    = "killed"
	bgJobStatusLost      = "lost"

	// killed 终态文案诚实说明死因（中英同行）：后台任务不跨程序存活，
	// 程序重启/更新或退出时被终止，不是任务自身失败。
	bgKilledRestartText  = "killed: Tree 程序重启（更新）时终止了这个后台任务，后台任务不跨程序存活，需要的话请重新启动它 / killed because Tree restarted (e.g. for an update); background jobs do not survive a restart — rerun it if still needed"
	bgKilledShutdownText = "killed: Tree 程序退出时终止了这个后台任务，后台任务不跨程序存活，需要的话请重新启动它 / killed because Tree shut down; background jobs do not survive the program exiting — rerun it if still needed"
	bgKilledOrphanText   = "killed: 上一个 Tree 程序停止（重启/更新/退出）时这个后台任务还在运行，启动清理时已终止，后台任务不跨程序存活，需要的话请重新启动它 / killed during startup cleanup: the previous Tree process stopped (restart/update/exit) with this background job still running; background jobs do not survive a restart — rerun it if still needed"

	bgMaxTerminalJobs  = 8
	bgOutputCapBytes   = 64 << 20
	bgPreviewTailBytes = 64 << 10
	bgPreviewMaxBytes  = 8 << 10
)

// bgTerminalResult 汇集后台 job 终态结果，避免在各生命周期函数间传长参数列表。
type bgTerminalResult struct {
	status   string
	exitCode int
	hasExit  bool
	errText  string
}

// bgRuntime 是单个在途后台 job 的内存态（descriptor 在 domain.Thread.BgJobs 落盘，两者不混）。
type bgRuntime struct {
	jobID    string
	threadID string
	handle   *tools.BgHandle
	cancel   func()
	once     sync.Once
	killed   atomic.Bool // 程序停止强制终止标记：watcher 落 killed 且只入队不启 turn
}

func (e *Engine) bgRuntimeLocked(jobID string) *bgRuntime {
	if e.bgJobs == nil {
		e.bgJobs = map[string]*bgRuntime{}
	}
	return e.bgJobs[jobID]
}

func newBgJobID() (string, error) {
	b := make([]byte, 8)
	if _, err := cryptorand.Read(b); err != nil {
		return "", err
	}
	return "bg_" + hex.EncodeToString(b), nil
}

func bgJobIndexLocked(t *domain.Thread, jobID string) int {
	for i := range t.BgJobs {
		if t.BgJobs[i].ID == jobID {
			return i
		}
	}
	return -1
}

// countRunningBgJobs 数与事件/快照共用的在途口径（events.CountRunningBgJobs）。
func countRunningBgJobs(t *domain.Thread) int {
	if t == nil {
		return 0
	}
	return events.CountRunningBgJobs(t.BgJobs)
}

// pruneBgJobsLocked 保留全部 running 与最近 8 条终态（调用方须持 e.mu，与终态标记同一次落盘）。
func pruneBgJobsLocked(t *domain.Thread) {
	var terminalIdx []int
	for i, j := range t.BgJobs {
		if j.Status != bgJobStatusRunning {
			terminalIdx = append(terminalIdx, i)
		}
	}
	if len(terminalIdx) <= bgMaxTerminalJobs {
		return
	}
	drop := map[int]bool{}
	for _, i := range terminalIdx[:len(terminalIdx)-bgMaxTerminalJobs] {
		drop[i] = true
	}
	kept := make([]domain.BackgroundJob, 0, len(t.BgJobs)-len(drop))
	for i, j := range t.BgJobs {
		if drop[i] {
			// 终态日志随 descriptor 一并回收（唤醒块已含预览，旧日志全文不再保留）。
			_ = os.Remove(j.OutputPath)
			_ = os.Remove(j.PidPath)
			_ = os.Remove(j.ExitPath)
			continue
		}
		kept = append(kept, j)
	}
	t.BgJobs = kept
}

func resolveBgCwd(t *domain.Thread, cwdArg string) (string, error) {
	if cwdArg == "" {
		if dir, err := t.DefaultCWD(); err == nil {
			return dir, nil
		}
		if len(t.Workspaces) > 0 && t.Workspaces[0].Path != "" {
			return filepath.Clean(t.Workspaces[0].Path), nil
		}
		return t.DefaultCWD()
	}
	if filepath.IsAbs(cwdArg) {
		return filepath.Clean(cwdArg), nil
	}
	base, err := t.DefaultCWD()
	if err != nil {
		if len(t.Workspaces) > 0 && t.Workspaces[0].Path != "" {
			base = filepath.Clean(t.Workspaces[0].Path)
		} else {
			return "", err
		}
	}
	return filepath.Clean(filepath.Join(base, cwdArg)), nil
}

func (e *Engine) bgJobDir(threadID string) string {
	e.mu.Lock()
	storeDir := e.storeDir
	e.mu.Unlock()
	if storeDir != "" {
		if dir, err := domain.ThreadArtifactDir(storeDir, threadID, "bg-jobs"); err == nil {
			return dir
		}
	}
	return filepath.Join(os.TempDir(), "tree-bg-jobs", threadID)
}

// runBackgroundExec 是 exec-background 的引擎受理点（runTools 顶层特判与 codDispatch 嵌套拦截共用，镜像 runSpawnTool）：
// 只受理顶层 Thread（SubThread 在此拒），登记先于启动落盘，启动失败只回 IsErr 不投递 done 块。
func (e *Engine) runBackgroundExec(callCtx context.Context, threadID, toolCallID string, spec tools.BackgroundExecSpec) (res tools.Result) {
	start := time.Now()
	origin, parent := toolCallOriginFromCtx(callCtx)
	defer func() {
		status, errKind, msg := toolResultStatus("exec", res, nil)
		e.recordToolUse(domain.ToolUse{
			Ts: start.UnixMilli(), DurMs: time.Since(start).Milliseconds(),
			Tool: "exec", Thread: threadID, Origin: origin, Parent: parent, CallID: toolCallID,
			Status: status, ErrKind: errKind, ErrMsg: sanitizeToolErrMsg(msg),
			ArgsBytes: len(spec.Cmd), OutBytes: len(res.Output), ExitCode: -1, Bg: true, Desc: spec.Desc,
		})
	}()
	jobID, err := newBgJobID()
	if err != nil {
		return tools.Result{Output: fmt.Sprintf("background exec id generation failed: %v", err), IsErr: true}
	}
	// 先取 Thread 快照定 cwd 与路径（纯字符串运算），上限检查与登记在同一持锁段内原子完成。
	e.mu.Lock()
	t, okT := e.threads[threadID]
	_, okS := e.subThreads[threadID]
	if okS && !okT {
		e.mu.Unlock()
		return tools.Result{Output: "background exec is only available to a top-level Thread exec call", IsErr: true}
	}
	if !okT || t == nil {
		e.mu.Unlock()
		return tools.Result{Output: "Thread not found", IsErr: true}
	}
	if t.Status == domain.StatusArchived {
		e.mu.Unlock()
		return tools.Result{Output: "Thread 已归档，取消归档后可发", IsErr: true}
	}
	if e.bgClosed.Load() || e.restarting.Load() {
		e.mu.Unlock()
		return tools.Result{Output: "background exec unavailable: program is stopping or restarting", IsErr: true}
	}
	if t.Kind == "" {
		e.mu.Unlock()
		return tools.Result{Output: "background exec unavailable: Thread has no kind", IsErr: true}
	}
	dir, err := resolveBgCwd(t, spec.Cwd)
	if err != nil {
		e.mu.Unlock()
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	// 上限判定用计数口径（big 未载入时 BgJobs 是 nil，数数组会把在途数误算成 0 放行）。
	_, runningBg, _ := e.inflightSnapshotLocked(threadID)
	if err := domain.CheckRunningBgJobLimit(runningBg); err != nil {
		e.mu.Unlock()
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	e.mu.Unlock()

	baseDir := e.bgJobDir(threadID)
	outputPath := filepath.Join(baseDir, jobID+".log")
	pidPath := filepath.Join(baseDir, jobID+".pid")
	exitPath := filepath.Join(baseDir, jobID+".exit")
	ttl := tools.ClampBgTimeout(spec.Timeout)
	timeoutSec := int(math.Ceil(ttl.Seconds()))
	desc := domain.BackgroundJob{
		ID: jobID, ToolCallID: toolCallID, Cmd: spec.Cmd, Cwd: dir,
		OutputPath: outputPath, PidPath: pidPath, ExitPath: exitPath, StartedAt: time.Now().UTC(),
		TimeoutSec: timeoutSec, Status: bgJobStatusRunning,
	}

	// 登记必须在 Start 成功前持 e.mu 完成并 save：防极快结束的 job 在 watcher 收尾时找不到 descriptor。
	e.mu.Lock()
	t, okT = e.threads[threadID]
	if !okT || t == nil || t.Status == domain.StatusArchived {
		e.mu.Unlock()
		return tools.Result{Output: "Thread not found", IsErr: true}
	}
	// 登记要动明细数组（住 thread_big）：先载入，读失败就不受理（不能写坏盘上登记）。
	if !e.ensureBigLocked(threadID) {
		e.mu.Unlock()
		return tools.Result{Output: "background exec unavailable: thread big fields unreadable", IsErr: true}
	}
	if err := domain.CheckRunningBgJobLimit(countRunningBgJobs(t)); err != nil {
		e.mu.Unlock()
		return tools.Result{Output: err.Error(), IsErr: true}
	}
	t.BgJobs = append(t.BgJobs, desc)
	e.markBigDirtyLocked(threadID)
	e.inflightChangedLocked(threadID)
	e.mu.Unlock()

	bgCtx, cancelCtx := context.WithTimeout(context.WithoutCancel(callCtx), ttl)
	handle, err := tools.StartBackgroundCmd(bgCtx, spec.Cmd, dir, outputPath, pidPath, exitPath)
	if err != nil {
		cancelCtx()
		// 启动失败：不投递 done 块，descriptor 直接标 failed 落盘（保留现场供排查，不占终态名额外的特殊路径）。
		e.mu.Lock()
		if tt, ok := e.threads[threadID]; ok && tt != nil {
			if idx := bgJobIndexLocked(tt, jobID); idx >= 0 && tt.BgJobs[idx].Status == bgJobStatusRunning {
				tt.BgJobs[idx].Status = bgJobStatusFailed
				tt.BgJobs[idx].ErrText = err.Error()
				pruneBgJobsLocked(tt)
				e.markBigDirtyLocked(threadID)
				e.inflightChangedLocked(threadID)
			}
		}
		e.mu.Unlock()
		return tools.Result{Output: fmt.Sprintf("background exec %s failed to start: %v", jobID, err), IsErr: true}
	}

	rt := &bgRuntime{jobID: jobID, threadID: threadID, handle: handle, cancel: func() {
		cancelCtx()
		handle.Cancel()
	}}
	// 启动后回填 pid/pgid 再 save 一次，并同锁登记 runtime（watcher 只在此后启动，finish 必能找到 runtime）。
	// 同锁段复查停机门与 descriptor 存活：归档/停机已抢先时立即整组杀并报错，绝不留无主进程。
	e.mu.Lock()
	tt, okTT := e.threads[threadID]
	idx := -1
	if okTT && tt != nil {
		idx = bgJobIndexLocked(tt, jobID)
	}
	aborted := e.bgClosed.Load() || e.restarting.Load() || !okTT || tt == nil || tt.Status == domain.StatusArchived || idx < 0
	if aborted {
		e.mu.Unlock()
		cancelCtx()
		handle.Cancel()
		// descriptor 若还在（停机路径）标 failed 落盘供排查；归档已清则无可标。
		e.mu.Lock()
		if tt2, ok2 := e.threads[threadID]; ok2 && tt2 != nil {
			if idx2 := bgJobIndexLocked(tt2, jobID); idx2 >= 0 && tt2.BgJobs[idx2].Status == bgJobStatusRunning {
				tt2.BgJobs[idx2].Status = bgJobStatusFailed
				tt2.BgJobs[idx2].ErrText = "background exec aborted before start completed: program stopping or thread archived"
				pruneBgJobsLocked(tt2)
				e.markBigDirtyLocked(threadID)
				e.inflightChangedLocked(threadID)
			}
		}
		e.mu.Unlock()
		if e.bgClosed.Load() || e.restarting.Load() {
			return tools.Result{Output: "background exec unavailable: program is stopping or restarting", IsErr: true}
		}
		return tools.Result{Output: "background exec aborted: thread archived while starting", IsErr: true}
	}
	if e.bgJobs == nil {
		e.bgJobs = map[string]*bgRuntime{}
	}
	e.bgJobs[jobID] = rt
	tt.BgJobs[idx].PID = handle.PID
	tt.BgJobs[idx].PGID = handle.PGID
	// 回填改的是 thread_big 里的登记（计数不变，故须显式标 big 脏）。
	// pid/pgid 只供服务端收尸，不进 DTO：这次回填不 bump 版本也不发事件。
	e.markBigDirtyLocked(threadID)
	e.saveThreadLocked(tt)
	e.mu.Unlock()

	go e.watchBgJob(threadID, jobID, rt, bgCtx, cancelCtx, handle, outputPath)

	out, merr := json.Marshal(map[string]any{"jobId": jobID, "logPath": outputPath, "pid": handle.PID, "status": bgJobStatusRunning})
	if merr != nil {
		return tools.Result{Output: fmt.Sprintf("background exec started: jobId=%s logPath=%s pid=%d", jobID, outputPath, handle.PID)}
	}
	return tools.Result{Output: string(out)}
}

// watchBgJob 等待正常启动的后台命令：wait 走 chan，200ms ticker 守日志上限。
// 判定 timeout 须在自持 cancel 之前先取 ctx.Err()（沿用 runExecCmds 先取错误再 cancel 的坑口径）。
func (e *Engine) watchBgJob(threadID, jobID string, rt *bgRuntime, ctx context.Context, cancel context.CancelFunc, handle *tools.BgHandle, outputPath string) {
	waitCh := make(chan tools.BgWaitResult, 1)
	go func() { waitCh <- handle.Wait() }()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	capped := false
	for {
		select {
		case res := <-waitCh:
			ctxErr := ctx.Err()
			tools.CleanupGroup(handle.PID)
			cancel()
			if rt.killed.Load() {
				e.finishBgJob(threadID, jobID, bgTerminalResult{status: bgJobStatusKilled, exitCode: res.ExitCode, hasExit: res.HasExit, errText: e.bgKillTextOrDefault()})
				return
			}
			// sidecar 已有退出码时以它为准（timeout 与自然完成同刻到达时不误标 timeout）。
			if res.HasExit {
				status := bgJobStatusFailed
				if res.ExitCode == 0 {
					status = bgJobStatusCompleted
				}
				e.finishBgJob(threadID, jobID, bgTerminalResult{status: status, exitCode: res.ExitCode, hasExit: true, errText: res.ErrText})
				return
			}
			if capped {
				e.finishBgJob(threadID, jobID, bgTerminalResult{status: bgJobStatusFailed, exitCode: res.ExitCode, hasExit: res.HasExit, errText: "output capped at 64MB"})
				return
			}
			if ctxErr == context.DeadlineExceeded {
				e.finishBgJob(threadID, jobID, bgTerminalResult{status: bgJobStatusTimeout, exitCode: res.ExitCode, hasExit: res.HasExit, errText: res.ErrText})
				return
			}
			status := res.Category
			if status != bgJobStatusCompleted && status != bgJobStatusFailed {
				if res.HasExit && res.ExitCode == 0 {
					status = bgJobStatusCompleted
				} else {
					status = bgJobStatusFailed
				}
			}
			e.finishBgJob(threadID, jobID, bgTerminalResult{status: status, exitCode: res.ExitCode, hasExit: res.HasExit, errText: res.ErrText})
			return
		case <-ticker.C:
			if capped {
				continue
			}
			if info, err := os.Stat(outputPath); err == nil && info.Size() > bgOutputCapBytes {
				capped = true
				handle.Cancel()
			}
		}
	}
}

// finishBgJob 双守卫恰好一次：sync.Once 防并发双调重复入队，持锁查 Status==running 防归档已清 descriptor 后复活。
func (e *Engine) finishBgJob(threadID, jobID string, res bgTerminalResult) {
	e.mu.Lock()
	rt := e.bgRuntimeLocked(jobID)
	if rt == nil {
		rt = &bgRuntime{jobID: jobID, threadID: threadID}
		if e.bgJobs == nil {
			e.bgJobs = map[string]*bgRuntime{}
		}
		e.bgJobs[jobID] = rt
	}
	e.mu.Unlock()
	rt.once.Do(func() { e.finishBgJobOnce(rt, threadID, jobID, res) })
}

func (e *Engine) finishBgJobOnce(rt *bgRuntime, threadID, jobID string, res bgTerminalResult) {
	e.mu.Lock()
	t, ok := e.threads[threadID]
	if !ok || t == nil {
		delete(e.bgJobs, jobID)
		e.mu.Unlock()
		return
	}
	// 登记明细住 thread_big：未载入时 BgJobs 是 nil，查找必然落空、把这次收尾静默丢掉。
	// 读盘失败也按丢弃处理（descriptor 原样留盘，下次启动 reattach 再收尾），绝不复活已清登记。
	if !e.ensureBigLocked(threadID) {
		delete(e.bgJobs, jobID)
		e.mu.Unlock()
		return
	}
	idx := bgJobIndexLocked(t, jobID)
	if idx < 0 || t.BgJobs[idx].Status != bgJobStatusRunning {
		// 归档已清 descriptor（或已终态）：丢弃不复活。
		delete(e.bgJobs, jobID)
		e.mu.Unlock()
		return
	}
	desc := t.BgJobs[idx]
	e.mu.Unlock()

	// 日志尾部读取是文件 IO，放在锁外；随后同一临界区里改完内存态再收口一次落盘。
	duration := time.Since(desc.StartedAt)
	if duration < 0 {
		duration = 0
	}
	preview := readBgPreview(desc.OutputPath)
	timeout := time.Duration(desc.TimeoutSec) * time.Second
	text := prompt.BuildWakeExec(jobID, desc.Cmd, res.status, res.exitCode, res.hasExit, duration, timeout, desc.OutputPath, preview, res.errText)
	blk := domain.Block{Kind: "done", Name: jobID, Args: "exec", Text: text}

	// done 入 PendingSteer 与 descriptor 标终态同住 thread_big 的同一行，一次落盘单事务提交即原子：
	// 无中间态，重挂也无须靠扫消息流去重（见 reattachBgJobs）。
	e.mu.Lock()
	t, ok = e.threads[threadID]
	if !ok || t == nil {
		delete(e.bgJobs, jobID)
		e.mu.Unlock()
		return
	}
	if !e.markBgJobTerminalFieldsLocked(threadID, jobID, res) {
		// 二次持锁间已被归档/删除清掉（或已终态）：丢弃不复活。
		delete(e.bgJobs, jobID)
		e.mu.Unlock()
		return
	}
	delete(e.bgJobs, jobID)

	// 与 enqueueWake 同护卫：已归档/工种空不投递（descriptor 已标终态，不再复活）。
	if t.Status == domain.StatusArchived || t.Kind == "" {
		e.inflightChangedLocked(threadID)
		e.mu.Unlock()
		return
	}
	t.PendingSteer = append(t.PendingSteer, stampMsg(domain.Message{Role: "user", Blocks: []domain.Block{blk}}))
	e.markBigDirtyLocked(threadID)
	// 程序停止收尾（killed）：只入队不启 turn，留盘待下次启动尾扫消费（ResumeInterrupted）。
	if rt.killed.Load() {
		e.inflightChangedLocked(threadID)
		e.mu.Unlock()
		return
	}
	// 空闲/终态窗当场 drain 起新 turn；跑中留给当前 loop 在最近稳定空隙 drain 进下一迭代；
	// paused/suspended 由守卫拒绝（只入队，等用户恢复/系统续跑）。
	// started 时 drain 已 bumpRev+落盘+发事件（含本次入队与标终态），无须再 save。
	runCtx, taskID, started := e.startSteerTurnLocked(threadID)
	if started {
		e.mu.Unlock()
		slog.Info("bg 完成已唤醒 Thread", "thread", threadID, "job", jobID, "task", taskID)
		go e.runLoop(runCtx, threadID, taskID)
		return
	}
	e.inflightChangedLocked(threadID)
	e.mu.Unlock()
	// 后台 job 收尾后复核被推迟的 Super 终态回调：此前因本 job 在跑判不就绪，若上面没起新 turn
	// （暂停/系统收尾等）此刻已无在跑 job，按原 rev/正文补发一次；起了新 turn 则 startTurnLocked
	// 已作废旧记录（新终态自会发），此处 no-op。
	e.maybeNotifySuperSettled(threadID)
}

// markBgJobTerminalFieldsLocked 只改内存态：descriptor 标终态并修剪（调用方须持 e.mu，落盘由调用方同事务收口）。
// 回 false 表示 descriptor 已不在或已终态（归档/删除抢先清掉）。
func (e *Engine) markBgJobTerminalFieldsLocked(threadID, jobID string, res bgTerminalResult) bool {
	t, ok := e.threads[threadID]
	if !ok || t == nil {
		return false
	}
	// 没载入明细就找不到 descriptor（会误判成「已清」）：先载入，读失败按「不可标」处理。
	if !e.ensureBigLocked(threadID) {
		return false
	}
	idx := bgJobIndexLocked(t, jobID)
	if idx < 0 || t.BgJobs[idx].Status != bgJobStatusRunning {
		return false
	}
	t.BgJobs[idx].Status = res.status
	t.BgJobs[idx].ExitCode = res.exitCode
	t.BgJobs[idx].HasExit = res.hasExit
	t.BgJobs[idx].ErrText = res.errText
	pruneBgJobsLocked(t)
	e.markBigDirtyLocked(threadID)
	return true
}

// markBgJobTerminalLocked 标终态、修剪并同步在途通知（调用方须持 e.mu）；不入队唤醒块。
// 供重挂去重分支用（done 块已在队列里，只补标终态）。
func (e *Engine) markBgJobTerminalLocked(rt *bgRuntime, threadID, jobID string, res bgTerminalResult) {
	if e.bgJobs != nil && e.bgJobs[jobID] == rt {
		delete(e.bgJobs, jobID)
	}
	if e.markBgJobTerminalFieldsLocked(threadID, jobID, res) {
		e.inflightChangedLocked(threadID)
	}
}

// readBgPreview 读日志尾部窗口（≤64KB）再截 ≤8KB 预览，绝不整文件读入内存。
func readBgPreview(path string) string {
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	var buf []byte
	if info.Size() > bgPreviewTailBytes {
		if _, err := f.Seek(info.Size()-bgPreviewTailBytes, io.SeekStart); err != nil {
			return ""
		}
		buf = make([]byte, bgPreviewTailBytes)
		n, _ := io.ReadFull(f, buf)
		buf = buf[:n]
		// 尾部窗口起点多半在半行中间：跳到下一个换行后展示。
		if i := strings.IndexByte(string(buf), '\n'); i >= 0 && i+1 < len(buf) {
			buf = buf[i+1:]
		}
	} else {
		buf = make([]byte, min(int64(bgPreviewTailBytes), info.Size()))
		n, _ := io.ReadFull(f, buf)
		buf = buf[:n]
	}
	if len(buf) > bgPreviewMaxBytes {
		buf = buf[len(buf)-bgPreviewMaxBytes:]
		if i := strings.IndexByte(string(buf), '\n'); i >= 0 && i+1 < len(buf) {
			buf = buf[i+1:]
		}
	}
	return string(buf)
}

var bgResultStatusRe = regexp.MustCompile(`<backgroundExecResult[^>]*\bstatus="([^"]*)"`)
var bgResultExitRe = regexp.MustCompile(`<backgroundExecResult[^>]*\bexitCode="(-?\d+)"`)

// parseBgDoneStatus 从已落盘 done 块文本解析终态（解析不到回 lost）。
func parseBgDoneStatus(text string) (string, int, bool) {
	status := bgJobStatusLost
	if m := bgResultStatusRe.FindStringSubmatch(text); m != nil && m[1] != "" {
		status = m[1]
	}
	exitCode, hasExit := 0, false
	if m := bgResultExitRe.FindStringSubmatch(text); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			exitCode, hasExit = n, true
		}
	}
	return status, exitCode, hasExit
}

// reattachBgJobs 启动清理：上个进程已停止，对遗留 running descriptor 做收尾——
// 已完成（sidecar/既有 done 块）照常投递，未结束的孤儿整组杀掉落 killed，绝不收养续跑（防无主进程泄漏；幂等护栏，AbortRestart 重入安全）。
func (e *Engine) reattachBgJobs() {
	type todo struct {
		threadID string
		desc     domain.BackgroundJob
	}
	e.mu.Lock()
	var todos []todo
	for _, t := range e.threads {
		if t == nil {
			continue
		}
		// 计数口径：没有 running 登记就不必为它把 thread_big 载入内存。
		if !e.bigLoaded[t.ID] && t.RunningBgJobs == 0 {
			continue
		}
		if !e.ensureBigLocked(t.ID) {
			slog.Warn("后台 exec 登记读取失败，启动清理跳过该 Thread", "thread", t.ID)
			continue
		}
		for _, j := range t.BgJobs {
			if j.Status != bgJobStatusRunning {
				continue
			}
			if e.bgJobs != nil {
				if _, exists := e.bgJobs[j.ID]; exists {
					continue
				}
			}
			todos = append(todos, todo{threadID: t.ID, desc: j})
		}
	}
	e.mu.Unlock()

	for _, td := range todos {
		jobID := td.desc.ID
		pid := td.desc.PID
		rt := &bgRuntime{jobID: jobID, threadID: td.threadID, cancel: func() { tools.CleanupGroup(pid) }}
		e.mu.Lock()
		if e.bgJobs == nil {
			e.bgJobs = map[string]*bgRuntime{}
		}
		if _, exists := e.bgJobs[jobID]; exists {
			e.mu.Unlock()
			continue
		}
		e.bgJobs[jobID] = rt
		e.mu.Unlock()

		// 先扫轻头里的 done 块（PendingSteer/WakeQueue，不读消息流）：命中只标终态不重投递。
		// 新写入路径 done 与终态同一次落盘，此处只兜旧盘/异常刷新的残余。
		if status, exitCode, hasExit, found := e.findBgDoneBlock(td.threadID, jobID); found {
			e.mu.Lock()
			e.markBgJobTerminalLocked(rt, td.threadID, jobID, bgTerminalResult{status: status, exitCode: exitCode, hasExit: hasExit})
			e.mu.Unlock()
			continue
		}
		if code, ok := tools.ReadExitSidecar(td.desc.ExitPath); ok {
			status := bgJobStatusFailed
			if code == 0 {
				status = bgJobStatusCompleted
			}
			e.finishBgJob(td.threadID, jobID, bgTerminalResult{status: status, exitCode: code, hasExit: true})
			continue
		}
		// PID 身份解析：登记回填前崩溃时读 pidfile（脚本头 $$），pgid 缺省即 pid（组长）。
		if pid <= 0 && td.desc.PidPath != "" {
			if p, ok := tools.ReadBgPidFile(td.desc.PidPath); ok {
				pid = p
			}
		}
		pgid := td.desc.PGID
		if pgid <= 0 {
			pgid = pid
		}
		// 身份校验通过（组长仍在）或进程组仍有存活子孙才整组杀：防 PID 复用误杀无关进程组。
		if (pid > 0 && tools.SameBgProcess(pid, pgid)) || (pgid > 0 && tools.BgGroupAlive(pgid)) {
			tools.KillBgGroup(pid, pgid)
			e.finishBgJob(td.threadID, jobID, bgTerminalResult{status: bgJobStatusKilled, errText: bgKilledOrphanText})
			continue
		}
		e.finishBgJob(td.threadID, jobID, bgTerminalResult{status: bgJobStatusLost, errText: "background exec lost: pid not alive and no exit sidecar"})
	}
}

// findBgDoneBlock 在盘上找同 Name 的 done 块（重挂去重用）：先扫轻头（WakeQueue/PendingSteer，不读消息流），
// 再回退扫消息流（旧盘/异常崩溃的残余落此，才需懒载入）。
func (e *Engine) findBgDoneBlock(threadID, jobID string) (string, int, bool, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.threads[threadID]
	if !ok || t == nil {
		return "", 0, false, false
	}
	// 队列明细在 thread_big：先载入才能扫（读失败就退到消息流那条兜底路）。
	if !e.ensureBigLocked(threadID) {
		slog.Warn("后台 exec 去重扫描：队列明细读取失败，退回扫消息流", "thread", threadID)
	}
	for _, b := range t.WakeQueue {
		if b.Kind == "done" && b.Name == jobID {
			s, c, h := parseBgDoneStatus(b.Text)
			return s, c, h, true
		}
	}
	for _, m := range t.PendingSteer {
		for _, b := range m.Blocks {
			if b.Kind == "done" && b.Name == jobID {
				s, c, h := parseBgDoneStatus(b.Text)
				return s, c, h, true
			}
		}
	}
	if !e.ensureMsgsLocked(threadID) {
		e.warnConvLoadFailureLocked(threadID, "后台 exec 去重扫描消息流")
		return "", 0, false, false
	}
	for _, m := range t.Messages {
		for _, b := range m.Blocks {
			if b.Kind == "done" && b.Name == jobID {
				s, c, h := parseBgDoneStatus(b.Text)
				return s, c, h, true
			}
		}
	}
	return "", 0, false, false
}

// bgKillTextOrDefault 取 ShutdownBgJobs 记下的 killed 文案；未记（异常路径）回退出文案。
func (e *Engine) bgKillTextOrDefault() string {
	if v := e.bgKillText.Load(); v != nil {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return bgKilledShutdownText
}

// ShutdownBgJobs 程序停止（优雅退出/重启收尾）强制终止全部在途后台命令：
// 后台进程绝不孤立存活在程序之外（防泄露）——先置 killed 标记再整组杀，同步落 killed 终态与 done 块。
// done 块只入 PendingSteer 不启 turn，留盘待下次启动尾扫消费；与 watcher 的 finish 经 Once 恰好一次。
// restart=true 表示更新重启收尾，killed 文案诚实说明是重启/更新杀的（与普通退出分开）。
func (e *Engine) ShutdownBgJobs(restart bool) {
	killText := bgKilledShutdownText
	if restart {
		killText = bgKilledRestartText
	}
	e.bgKillText.Store(killText)
	e.bgClosed.Store(true)
	e.mu.Lock()
	rts := make([]*bgRuntime, 0, len(e.bgJobs))
	for _, rt := range e.bgJobs {
		if rt != nil {
			rts = append(rts, rt)
		}
	}
	e.mu.Unlock()
	for _, rt := range rts {
		rt.killed.Store(true)
		if rt.cancel != nil {
			rt.cancel()
		}
		e.finishBgJob(rt.threadID, rt.jobID, bgTerminalResult{status: bgJobStatusKilled, errText: killText})
	}
}

// collectBgRuntimesLocked 收集并摘除某 Thread 的在途 runtime（调用方须持 e.mu；归档/删除路径用）。
func (e *Engine) collectBgRuntimesLocked(threadID string) []*bgRuntime {
	if e.bgJobs == nil {
		return nil
	}
	var out []*bgRuntime
	for id, rt := range e.bgJobs {
		if rt != nil && rt.threadID == threadID {
			out = append(out, rt)
			delete(e.bgJobs, id)
		}
	}
	return out
}
