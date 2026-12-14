// Package filewrite 收敛全仓的 tmp+rename 小文件原子写：写→0600→Sync→Close→rename，
// 中途失败只清 tmp 不留残。供Thread数据（0600）与供应商配置（0600）共用，避免各抄一份。
package filewrite

import (
	"fmt"
	"os"
	"path/filepath"
)

// WriteAtomic 把 data 原子写入 dst（0600）：tmp 建在 dst 同目录（同文件系统才可 rename）。
// dirMode 是 dst 父目录不存在时的 MkdirAll 权限（敏感数据用 0700）。
// 失败时 dst 原文件不受影响；返回的 error 由调用方包装成业务文案。
func WriteAtomic(dst string, data []byte, dirMode os.FileMode) error {
	dir := filepath.Dir(dst)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, dirMode); err != nil {
			return fmt.Errorf("建目录失败: %w", err)
		}
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("建临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("写临时文件失败: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("改权限失败: %w", err)
	}
	// 落盘顺序：tmp.Sync 落盘内容（崩溃防丢 rename），再 Close，再 rename。
	// 无 dir Sync：目录项持久性靠 OS/rename 原子性兜底，跨平台 portable 取舍；
	// 崩溃窗口内最多丢最后一次 Sync，由上层 Sync 重试补齐。
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("同步临时文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("关临时文件失败: %w", err)
	}
	if err := os.Rename(tmpName, dst); err != nil {
		cleanup()
		return fmt.Errorf("落盘失败: %w", err)
	}
	return nil
}
