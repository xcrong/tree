package updater

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func desktopCanonicalExe(exe string) string {
	clean := strings.TrimSuffix(exe, updateBackupSuffix)
	return strings.TrimSuffix(clean, updateDesktopStale)
}

// desktopInstall（Linux）：解压 tar.gz 到 exe 所在目录临时目录，
// 沿用「exe→exe.backup，新 exe 就位，失败恢复」的交换语义。
func desktopInstall(d *desktopStrategy, dl, exe string) error {
	extractDir, err := os.MkdirTemp(filepath.Dir(exe), ".tree-update-*")
	if err != nil {
		return fmt.Errorf("建解压临时目录失败: %w", err)
	}
	defer os.RemoveAll(extractDir)
	if err := extractTarGzUpdate(dl, extractDir, updateDesktopLinuxExe, 0o755); err != nil {
		return err
	}
	newExe := filepath.Join(extractDir, updateDesktopLinuxExe)
	backup := exe + updateBackupSuffix
	_ = os.Remove(backup)
	if err := os.Rename(exe, backup); err != nil {
		return fmt.Errorf("备份当前二进制失败: %w", err)
	}
	if err := os.Rename(newExe, exe); err != nil {
		_ = os.Rename(backup, exe) // 第二步失败恢复 backup
		return fmt.Errorf("替换新二进制失败，已恢复备份: %w", err)
	}
	d.setTarget(exe, false)
	return nil
}

func desktopBackupExists() bool {
	exe, err := locateExecutable()
	if err != nil {
		return false
	}
	_, err = os.Stat(desktopCanonicalExe(exe) + updateBackupSuffix)
	return err == nil
}

// desktopRollback（Linux）：把 exe.backup 换回 exe，当前 exe 先移走再删。
func desktopRollback(d *desktopStrategy, exe string) error {
	target := desktopCanonicalExe(exe)
	backup := target + updateBackupSuffix
	if _, err := os.Stat(backup); err != nil {
		return desktopErrNoBackup()
	}
	stale := target + updateDesktopStale
	_ = os.Remove(stale)
	if err := os.Rename(target, stale); err != nil {
		return fmt.Errorf("回滚移走当前二进制失败: %w", err)
	}
	if err := os.Rename(backup, target); err != nil {
		_ = os.Rename(stale, target)
		return fmt.Errorf("回滚替换失败: %w", err)
	}
	_ = os.Remove(stale)
	_ = os.Chmod(target, 0o755)
	d.setTarget(target, false)
	return nil
}

// desktopRestart（Linux）：syscall.Exec 原地换进程；失败则不退出（交回 abortPrepare 续跑被中断 Thread）。
func desktopRestart(d *desktopStrategy, exe string) bool {
	slog.Info("桌面在线更新完成，原地重启", "exe", exe)
	if err := syscall.Exec(exe, os.Args, os.Environ()); err != nil {
		slog.Error("原地重启失败，保持当前进程存活（请手动重启）", "exe", exe, "err", err)
		return false
	}
	return true
}
