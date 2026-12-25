package updater

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

func desktopCanonicalExe(exe string) string {
	clean := strings.TrimSuffix(exe, updateBackupSuffix)
	clean = strings.TrimSuffix(clean, updateDesktopStale)
	clean = strings.TrimSuffix(clean, updateDesktopNew)
	return strings.TrimSuffix(clean, updateDesktopRollback)
}

// desktopInstall（Windows）：运行中的 exe 不能覆盖，只把校验过的新 exe 暂存为 exe+".new"，
// 真正交换留到重启阶段做。
func desktopInstall(d *desktopStrategy, dl, exe string) error {
	extractDir, err := os.MkdirTemp(filepath.Dir(exe), ".tree-update-*")
	if err != nil {
		return fmt.Errorf("建解压临时目录失败: %w", err)
	}
	defer os.RemoveAll(extractDir)
	if err := extractZipUpdate(dl, extractDir, updateDesktopWindowsExe, 0o755); err != nil {
		return err
	}
	pending := exe + updateDesktopNew
	_ = os.Remove(pending)
	if err := os.Rename(filepath.Join(extractDir, updateDesktopWindowsExe), pending); err != nil {
		return fmt.Errorf("暂存新程序失败: %w", err)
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

// desktopRollback（Windows）：把 exe+".backup" 暂存为 exe+".rollback"，
// 实际换回在重启交换阶段做（运行中的 exe 要等退出前换）。
func desktopRollback(d *desktopStrategy, exe string) error {
	target := desktopCanonicalExe(exe)
	backup := target + updateBackupSuffix
	if _, err := os.Stat(backup); err != nil {
		return desktopErrNoBackup()
	}
	staged := target + updateDesktopRollback
	_ = os.Remove(staged)
	src, err := os.Open(backup)
	if err != nil {
		return fmt.Errorf("打开回滚备份失败: %w", err)
	}
	defer src.Close()
	dst, err := os.OpenFile(staged, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return fmt.Errorf("暂存回滚备份失败: %w", err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(staged)
		return fmt.Errorf("写入回滚暂存失败: %w", err)
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(staged)
		return fmt.Errorf("落盘回滚暂存失败: %w", err)
	}
	d.setTarget(target, true)
	return nil
}

// desktopRestart（Windows）：先做交换（更新：旧 exe→exe.backup，.new→exe；
// 回滚：旧 exe→exe.stale，.rollback→exe），再起游离子进程延迟拉起新 exe，最后退出。
func desktopRestart(d *desktopStrategy, exe string) bool {
	d.mu.Lock()
	pendingRollback := d.pendingRollback
	d.mu.Unlock()
	if pendingRollback {
		stale := exe + updateDesktopStale
		if err := os.Remove(stale); err != nil && !os.IsNotExist(err) {
			slog.Warn("清理旧暂存程序失败", "path", stale, "err", err)
		}
		if err := os.Rename(exe, stale); err != nil {
			slog.Error("回滚交换当前程序失败", "exe", exe, "err", err)
			return false
		}
		if err := os.Rename(exe+updateDesktopRollback, exe); err != nil {
			_ = os.Rename(stale, exe)
			slog.Error("回滚换回备份失败", "exe", exe, "err", err)
			return false
		}
		_ = os.Remove(stale)
		d.setTarget(exe, false)
	} else {
		newExe := exe + updateDesktopNew
		backup := exe + updateBackupSuffix
		if _, err := os.Stat(newExe); err != nil {
			slog.Error("缺少待安装的新程序", "path", newExe, "err", err)
			return false
		}
		_ = os.Remove(backup)
		if err := os.Rename(exe, backup); err != nil {
			slog.Error("备份当前程序失败", "exe", exe, "err", err)
			return false
		}
		if err := os.Rename(newExe, exe); err != nil {
			_ = os.Rename(backup, exe)
			slog.Error("替换新程序失败，已恢复备份", "exe", exe, "err", err)
			return false
		}
	}

	// 路径经环境变量传给子进程，不拼进 PowerShell 命令字符串；等待旧进程退干净再拉起。
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden",
		"-Command", "Start-Sleep -Seconds "+updateDesktopDelay+"; Start-Process -FilePath $env:TREE_RELAUNCH_EXE")
	cmd.Env = append(os.Environ(), "TREE_RELAUNCH_EXE="+exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
		HideWindow:    true,
	}
	if err := cmd.Start(); err != nil {
		slog.Error("桌面延迟拉起失败，保持当前进程存活", "exe", exe, "err", err)
		return false
	}
	_ = cmd.Process.Release()
	slog.Info("在线更新完成，退出旧实例并拉起新程序", "exe", exe)
	d.updater.quitApp()
	return true
}
