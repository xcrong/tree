package updater

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
)

// 并发保护锁定：在线更新/回滚必须串行。修复前 postUpdate 无互斥，双击更新按钮或两个
// 客户端同时打进来会并发 downloadFile + Strategy.Install/installBinary 互相覆盖 exe 与
// .backup，甚至一边替换一边校验。这里用 Strategy.Install 阻塞点把第一次更新停在中途，
// 断言第二发立刻回 ErrConflict（transport 按 sentinel 转 409）且不再触发下载/安装。
func TestPerformUpdateRejectsConcurrentUpdateInFlight(t *testing.T) {
	u, exe := newConflictTestUpdater(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	var downloads, installs atomic.Int64
	u.downloadFile = func(_ context.Context, _, dir string, _ func(int64, int64)) (string, error) {
		downloads.Add(1)
		return writeTemp(t, dir, []byte("new-binary"))
	}
	u.SetStrategy(Strategy{Install: func(context.Context, string, string, ReleaseInfo, ReleaseAsset) error {
		installs.Add(1)
		enteredOnce.Do(func() { close(entered) })
		<-release
		return nil
	}})

	type outcome struct {
		res apicontract.UpdateResult
		err error
	}
	first := make(chan outcome, 1)
	go func() {
		res, err := u.PerformUpdate(context.Background())
		first <- outcome{res, err}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("第一次更新未进入安装阶段")
	}

	secondErr := make(chan error, 1)
	go func() {
		_, err := u.PerformUpdate(context.Background())
		secondErr <- err
	}()
	select {
	case err := <-secondErr:
		if !errors.Is(err, apicontract.ErrConflict) {
			t.Fatalf("并发第二发应回包 ErrConflict 的错误，实际 %v", err)
		}
		if !strings.Contains(err.Error(), "在线更新正在进行中") {
			t.Fatalf("冲突文案应点明「在线更新正在进行中」，实际 %q", err.Error())
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("第二次 PerformUpdate 未被拒绝（仍在下载/安装，会覆盖第一次的产物）")
	}
	if got := downloads.Load(); got != 1 {
		t.Fatalf("被拒的第二发不应再下载，实际 downloadFile 调用 %d 次", got)
	}
	if got := installs.Load(); got != 1 {
		t.Fatalf("被拒的第二发不应再安装，实际 Install 调用 %d 次", got)
	}

	close(release)
	select {
	case o := <-first:
		if o.err != nil || !o.res.Updated || o.res.Version != "v9.9.9" {
			t.Fatalf("放行后第一次更新应成功，实际 res=%+v err=%v", o.res, o.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("第一次更新未在放行后完成")
	}
	if got, rerr := os.ReadFile(exe); rerr != nil || string(got) != "old-binary" {
		t.Fatalf("Install 是桩，exe 不应被改（读回 err=%v 内容=%q）", rerr, got)
	}
}

// 成功后的重启窗口：PerformUpdate 回 Updated:true 到 ScheduleRestart 交接完之间还有 500ms，
// 这段窗口内第二发 /api/update 或 /api/rollback 若放行会在即将被替换的进程里再跑一轮
// 下载/安装。同一 Updater 两个入口都必须拒。
func TestPerformUpdateAndRollbackRejectedAfterUpdateSucceeded(t *testing.T) {
	u, exe := newConflictTestUpdater(t)
	var downloads atomic.Int64
	u.downloadFile = func(_ context.Context, _, dir string, _ func(int64, int64)) (string, error) {
		downloads.Add(1)
		return writeTemp(t, dir, []byte("new-binary"))
	}
	res, err := u.PerformUpdate(context.Background())
	if err != nil || !res.Updated {
		t.Fatalf("首次更新应成功，实际 res=%+v err=%v", res, err)
	}
	if got, rerr := os.ReadFile(exe); rerr != nil || string(got) != "new-binary" {
		t.Fatalf("exe 应已替换为新版（读回 err=%v 内容=%q）", rerr, got)
	}
	if _, serr := os.Stat(exe + updateBackupSuffix); serr != nil {
		t.Fatalf("成功更新应留下 .backup 供回滚: %v", serr)
	}

	if _, err := u.PerformUpdate(context.Background()); !errors.Is(err, apicontract.ErrConflict) {
		t.Fatalf("等待重启期间再更新应回 ErrConflict，实际 %v", err)
	} else if !strings.Contains(err.Error(), "等待重启") {
		t.Fatalf("冲突文案应点明「等待重启」，实际 %q", err.Error())
	}
	if _, err := u.Rollback(context.Background()); !errors.Is(err, apicontract.ErrConflict) {
		t.Fatalf("等待重启期间回滚应回 ErrConflict，实际 %v", err)
	}
	if got := downloads.Load(); got != 1 {
		t.Fatalf("等待重启期间不应再下载，实际 downloadFile 调用 %d 次", got)
	}
	if got, rerr := os.ReadFile(exe); rerr != nil || string(got) != "new-binary" {
		t.Fatalf("等待重启期间 exe 不应被改动（读回 err=%v 内容=%q）", rerr, got)
	}
}

// PerformUpdate 与 Rollback 互斥（双向）：在途更新时回滚必须冲突，在途回滚时更新必须冲突。
func TestPerformUpdateAndRollbackMutuallyExclusive(t *testing.T) {
	t.Run("在途更新时回滚", func(t *testing.T) {
		u, _ := newConflictTestUpdater(t)
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		u.downloadFile = func(_ context.Context, _, dir string, _ func(int64, int64)) (string, error) {
			return writeTemp(t, dir, []byte("new-binary"))
		}
		u.SetStrategy(Strategy{Install: func(context.Context, string, string, ReleaseInfo, ReleaseAsset) error {
			once.Do(func() { close(entered) })
			<-release
			return nil
		}})
		done := make(chan error, 1)
		go func() {
			_, err := u.PerformUpdate(context.Background())
			done <- err
		}()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("更新未进入安装阶段")
		}
		_, rerr := u.Rollback(context.Background())
		if !errors.Is(rerr, apicontract.ErrConflict) || !strings.Contains(rerr.Error(), "在线更新正在进行中") {
			close(release)
			t.Fatalf("更新在途时回滚应回「在线更新正在进行中」的 ErrConflict，实际 %v", rerr)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("第一次更新应成功，实际 %v", err)
		}
	})

	t.Run("在途回滚时更新", func(t *testing.T) {
		u, _ := newConflictTestUpdater(t)
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		var downloads atomic.Int64
		u.downloadFile = func(_ context.Context, _, dir string, _ func(int64, int64)) (string, error) {
			downloads.Add(1)
			return writeTemp(t, dir, []byte("new-binary"))
		}
		u.SetStrategy(Strategy{
			Rollback: func(string) error {
				once.Do(func() { close(entered) })
				<-release
				return nil
			},
			ReadVersion: func(string) string { return "v1.0.0" },
		})
		done := make(chan error, 1)
		go func() {
			_, err := u.Rollback(context.Background())
			done <- err
		}()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("回滚未进入 Strategy.Rollback")
		}
		_, uerr := u.PerformUpdate(context.Background())
		if !errors.Is(uerr, apicontract.ErrConflict) || !strings.Contains(uerr.Error(), "回滚正在进行中") {
			close(release)
			t.Fatalf("回滚在途时更新应回「回滚正在进行中」的 ErrConflict，实际 %v", uerr)
		}
		if got := downloads.Load(); got != 0 {
			close(release)
			t.Fatalf("被拒的更新不应下载，实际 downloadFile 调用 %d 次", got)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("回滚应成功，实际 %v", err)
		}
	})
}

// newConflictTestUpdater 造一个能真正跑完整更新流程的 Updater：假 release 服务 +
// 假 exe；downloadFile 由各用例按需注入。
func newConflictTestUpdater(t *testing.T) (*Updater, string) {
	t.Helper()
	assetName := "tree-" + runtime.GOOS + "-" + runtime.GOARCH
	srv := fakeReleaseServer(t, []ReleaseAsset{
		{Name: assetName, BrowserDownloadURL: "https://github.com/xcrong/tree/releases/download/v9.9.9/" + assetName, Size: 10},
	})
	exe := filepath.Join(t.TempDir(), "tree")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("写假 exe 失败: %v", err)
	}
	u := newTestUpdater(t, exe, srv.URL)
	u.downloadFile = func(_ context.Context, _, dir string, _ func(int64, int64)) (string, error) {
		return writeTemp(t, dir, []byte("new-binary"))
	}
	return u, exe
}

// 重启失败后（abortPrepare 已把进程留在旧代码上）「等待重启」是陈旧状态：claimOp 若照旧只说
// 「更新已完成，正在等待重启」，用户会一直等一个不会发生的重启而不知需手动重启进程。
// 失败态下冲突文案必须点明自动重启未成功并提示手动重启；成功前的等待窗口文案保持不变。
func TestClaimOpAfterRestartFailureHintsManualRestart(t *testing.T) {
	u, _ := newConflictTestUpdater(t)
	var aborts atomic.Int64
	u.SetAbortRestart(func() { aborts.Add(1) })
	// 走完真实成功更新 → markRestartPending，再让 ScheduleRestart 的 Restart 返回 false（拉起失败）。
	u.SetStrategy(Strategy{Restart: func(string) bool { return false }})
	if res, err := u.PerformUpdate(context.Background()); err != nil || !res.Updated {
		t.Fatalf("首次更新应成功，实际 res=%+v err=%v", res, err)
	}
	u.ScheduleRestart()
	deadline := time.Now().Add(5 * time.Second)
	for aborts.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if aborts.Load() == 0 {
		t.Fatal("重启失败后应调用 abortRestart 回滚收尾")
	}

	_, err := u.PerformUpdate(context.Background())
	if !errors.Is(err, apicontract.ErrConflict) {
		t.Fatalf("重启失败后仍应拒绝写 exe（回 ErrConflict），实际 %v", err)
	}
	if !strings.Contains(err.Error(), "手动重启") {
		t.Fatalf("重启失败后的冲突文案应提示手动重启，实际 %q", err.Error())
	}
}
