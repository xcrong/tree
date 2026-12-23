//go:build !windows

package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// lockToolFile 用 flock(NB) 在工具目录内互斥下载；锁随 fd 关闭自动释放，
// 进程崩溃也不会留死锁。轮询而非阻塞等待，以便 ctx 取消能立即返回。
func lockToolFile(ctx context.Context, lockPath string, poll, timeout time.Duration) (func(), error) {
	return lockToolFileWithFlock(ctx, lockPath, poll, timeout, func(_ context.Context, fd, op int) error {
		return syscall.Flock(fd, op)
	})
}

func lockToolFileWithFlock(ctx context.Context, lockPath string, poll, timeout time.Duration, flock func(context.Context, int, int) error) (func(), error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open tool lock: %w", err)
	}
	deadline := time.Now().Add(timeout)
	for {
		err := flock(ctx, int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		// 只有锁竞争与信号中断才重试；其它错误立即返回并关闭 fd，避免空转与描述符泄漏。
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, fmt.Errorf("lock tool file %s: %w", lockPath, err)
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
