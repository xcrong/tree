// Package filewrite 收敛全仓的 tmp+rename 小文件原子写：写 tmp→定权限→Sync→Close→rename，
// 中途失败只清 tmp 不留残。供敏感数据（0600）与工具写用户工作区文件（随原文件权限）共用，
// 避免各抄一份。
package filewrite

import (
	"fmt"
	"os"
	"path/filepath"
)

// WriteAtomic 把 data 原子写入 dst（0600）：tmp 建在 dst 同目录（同文件系统才可 rename）。
// dirMode 是 dst 父目录不存在时的 MkdirAll 权限（敏感数据用 0700）。
// 失败时 dst 原文件不受影响；返回的 error 由调用方包装成业务文案。
// 敏感数据口径：无论新建还是覆写都强制 0600，不沿用已有文件可能更宽松的权限位。
// 不跟随符号链接：dst 若是链接，rename 直接替换链接本身，链接目标不被写穿
// （避免配置目录里被放的链接把敏感写重定向到任意目标）。
func WriteAtomic(dst string, data []byte, dirMode os.FileMode) error {
	return writeAtomic(dst, data, 0o600, dirMode, false, false)
}

// WriteAtomicMode 同 WriteAtomic，但新文件用 perm 且已有文件保留原权限位
// （os.WriteFile 覆写既有文件不改 mode，改名替换必须显式对齐，否则 0755 脚本变 0644）。
// 供工具写用户工作区文件用：跟随符号链接写穿到目标（与 os.WriteFile 一致），
// 且保留 os.WriteFile 的两个可见拒绝语义——已有目标不可写（如 0444）拒绝、
// 悬空链接的目标父目录不存在时不替它创建。
func WriteAtomicMode(dst string, data []byte, perm, dirMode os.FileMode) error {
	return writeAtomic(dst, data, perm, dirMode, true, true)
}

// writeAtomic 的实现骨架；keepExistingPerm 为真时沿用 dst 现有权限位，
// followLinks 为真时写穿符号链接到目标文件。
func writeAtomic(dst string, data []byte, perm, dirMode os.FileMode, keepExistingPerm, followLinks bool) error {
	target := dst
	viaLink := false
	if followLinks {
		target = followSymlink(dst)
		viaLink = target != dst
	}
	if keepExistingPerm {
		if fi, err := os.Stat(target); err == nil {
			perm = fi.Mode().Perm()
		}
	}
	dir := filepath.Dir(target)
	if viaLink {
		// 写穿链接时必须对齐 os.WriteFile：目标父目录不存在就 ENOENT，不替链接目标 MkdirAll。
		if _, err := os.Stat(dir); err != nil {
			return fmt.Errorf("建临时文件失败: %w", err)
		}
	} else if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, dirMode); err != nil {
			return fmt.Errorf("建目录失败: %w", err)
		}
	}
	// rename 无视目标文件自身的写权限位（可写目录里的 0444 文件会被静默替换）。
	// 对齐 os.WriteFile：已有目标不可写就拒绝。O_WRONLY 不截断，既探测权限又不改内容；
	// 写失败时原文件保持原样（下面所有失败路径只清 tmp）。
	if f, err := os.OpenFile(target, os.O_WRONLY, 0); err == nil {
		_ = f.Close()
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("目标文件不可写: %w", err)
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
	if err := tmp.Chmod(perm); err != nil {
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
	if err := os.Rename(tmpName, target); err != nil {
		cleanup()
		return fmt.Errorf("落盘失败: %w", err)
	}
	return nil
}

// followSymlink 返回 dst 解析掉尾链后的真实路径；不是链接（或链接解析不了）时原样返回。
// 悬空链接（目标尚不存在）单独处理：EvalSymlinks 报 ENOENT，但此时也要写到链接目标，
// 否则 rename 会把链接替换成普通文件，与 os.WriteFile 的写穿语义不符。
func followSymlink(dst string) string {
	if resolved, err := filepath.EvalSymlinks(dst); err == nil {
		return resolved
	}
	fi, err := os.Lstat(dst)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		// dst 不存在（写新文件）或非链接：按词法路径写。
		return dst
	}
	link, err := os.Readlink(dst)
	if err != nil {
		return dst
	}
	if !filepath.IsAbs(link) {
		link = filepath.Join(filepath.Dir(dst), link)
	}
	// 目标的父目录可能也不存在：能解析就解析（链上还有别的链接），否则用词法结果。
	if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(link)); err == nil {
		return filepath.Join(resolvedDir, filepath.Base(link))
	}
	return filepath.Clean(link)
}
