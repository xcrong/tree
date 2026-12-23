//go:build !windows

package tools

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// flock 被信号打断（EINTR）后应继续重试并成功拿锁。
func TestLockToolFileRetryEINTR(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "tool.lock")
	calls := 0
	unlock, err := lockToolFileWithFlock(context.Background(), lockPath, 5*time.Millisecond, time.Second,
		func(_ context.Context, fd, op int) error {
			calls++
			if calls <= 2 {
				return syscall.EINTR
			}
			return syscall.Flock(fd, op)
		})
	if err != nil {
		t.Fatalf("EINTR 后应重试并成功加锁: %v", err)
	}
	unlock()
	if calls != 3 {
		t.Fatalf("应重试 2 次 EINTR 后成功，实际调用 %d 次", calls)
	}
	unlock2, err := lockToolFile(context.Background(), lockPath, 5*time.Millisecond, time.Second)
	if err != nil {
		t.Fatalf("解锁后应可再次加锁: %v", err)
	}
	unlock2()
}

// EINTR 无限重试时仍须尊重 ctx 与等锁超时，不得无限等待。
func TestLockToolFileEINTRRespectsCtxAndTimeout(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "tool.lock")
	alwaysEINTR := func(_ context.Context, fd, op int) error { return syscall.EINTR }

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := lockToolFileWithFlock(ctx, lockPath, 5*time.Millisecond, time.Second, alwaysEINTR)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("EINTR 重试应尊重 ctx 超时: %v", err)
	}

	_, err = lockToolFileWithFlock(context.Background(), lockPath, 5*time.Millisecond, 40*time.Millisecond, alwaysEINTR)
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for tool lock") {
		t.Fatalf("EINTR 重试应尊重等锁超时: %v", err)
	}
}

// 锁竞争（EAGAIN/EWOULDBLOCK）应继续在同一 ctx/超时内重试直到拿锁。
func TestLockToolFileRetryEWOULDBLOCK(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "tool.lock")
	calls := 0
	unlock, err := lockToolFileWithFlock(context.Background(), lockPath, 5*time.Millisecond, time.Second,
		func(_ context.Context, fd, op int) error {
			calls++
			if calls == 1 {
				return syscall.EWOULDBLOCK
			}
			return syscall.Flock(fd, op)
		})
	if err != nil {
		t.Fatalf("EWOULDBLOCK 后应重试并成功加锁: %v", err)
	}
	defer unlock()
	if calls != 2 {
		t.Fatalf("应重试 1 次后成功，实际调用 %d 次", calls)
	}
}

// 最小复现：非 EINTR/EAGAIN/EWOULDBLOCK 错误（EIO）必须立即原样包装返回并关闭 fd，
// 不得在 for 内无限空转或泄漏文件描述符。seam 受 ctx/poll 控制且带看门狗，修复前也不会挂死测试。
func TestLockToolFileFatalErrorClosesFD(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "tool.lock")
	wantErr := fmt.Errorf("flock: %w", syscall.EIO)
	var capturedFD int
	calls := 0
	done := make(chan error, 1)
	go func() {
		_, err := lockToolFileWithFlock(context.Background(), lockPath, 5*time.Millisecond, time.Second,
			func(ctx context.Context, fd, op int) error {
				calls++
				if calls > 20 {
					return fmt.Errorf("seam invoked too many times: %w", ctx.Err())
				}
				capturedFD = fd
				return wantErr
			})
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, syscall.EIO) {
			t.Fatalf("非重试错误应原样包装返回 EIO: %v", err)
		}
		if calls != 1 {
			t.Fatalf("非重试错误不应再次调用 flock，实际调用 %d 次", calls)
		}
		if flockErr := syscall.Flock(capturedFD, syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(flockErr, syscall.EBADF) {
			t.Fatalf("返回错误时锁文件 fd 必须已关闭，flock(fail) = %v", flockErr)
		}
	case <-time.After(time.Second):
		t.Fatal("遇到 EIO 时 lockToolFileWithFlock 无限空转")
	}
}
