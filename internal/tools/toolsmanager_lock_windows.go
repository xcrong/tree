//go:build windows

package tools

import (
	"context"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// lockToolFile 用 LockFileEx(NB) 在工具目录内互斥下载；锁随句柄关闭自动释放，
// 进程崩溃也不会留死锁。轮询而非阻塞等待，以便 ctx 取消能立即返回。
func lockToolFile(ctx context.Context, lockPath string, poll, timeout time.Duration) (func(), error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open tool lock: %w", err)
	}
	h := windows.Handle(f.Fd())
	var ov windows.Overlapped
	deadline := time.Now().Add(timeout)
	for {
		err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov)
		if err == nil {
			return func() {
				_ = windows.UnlockFileEx(h, 0, 1, 0, &ov)
				_ = f.Close()
			}, nil
		}
		if err != windows.ERROR_LOCK_VIOLATION {
			_ = f.Close()
			return nil, fmt.Errorf("lock tool file: %w", err)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("timed out waiting for tool lock %s", lockPath)
		}
		if err := sleepCtx(ctx, poll); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
}
