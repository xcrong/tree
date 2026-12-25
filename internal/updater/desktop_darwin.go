package updater

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// desktopAppDir 从 exe 路径识别标准 macOS bundle：必须是
// .../TreeAgent.app/Contents/MacOS/TreeAgent（或换包后运行中的 .app.backup）。
// 返回 bundle 父目录与 app 目录名。
func desktopAppDir(exe string) (parent, app string, ok bool) {
	if filepath.Base(exe) != updateDesktopLinuxExe ||
		filepath.Base(filepath.Dir(exe)) != "MacOS" ||
		filepath.Base(filepath.Dir(filepath.Dir(exe))) != "Contents" {
		return "", "", false
	}
	bundlePath := filepath.Dir(filepath.Dir(filepath.Dir(exe))) // .../TreeAgent.app
	app = filepath.Base(bundlePath)
	if app != updateDesktopAppDir && app != updateDesktopAppDir+updateBackupSuffix {
		return "", "", false
	}
	return filepath.Dir(bundlePath), app, true
}

func desktopCanonicalBundle(app string) string {
	return strings.TrimSuffix(app, updateBackupSuffix)
}

func desktopCanonicalExe(exe string) string {
	parent, app, ok := desktopAppDir(exe)
	if !ok {
		return exe
	}
	return filepath.Join(parent, desktopCanonicalBundle(app), filepath.FromSlash(updateDesktopAppExe))
}

// desktopInstall（macOS）：把更新包挪出 bundle → 解压到 bundle 父目录临时目录 →
// <bundle>→<bundle>.backup → 新 bundle 就位；第二步失败恢复 backup。
func desktopInstall(d *desktopStrategy, dl, exe string) error {
	parent, app, ok := desktopAppDir(exe)
	if !ok || app != updateDesktopAppDir {
		return fmt.Errorf("仅支持从 %s/%s 自更新桌面版，当前路径不是发布 bundle: %s",
			updateDesktopAppDir, updateDesktopAppExe, exe)
	}
	bundle := filepath.Join(parent, app)
	canonicalExe := filepath.Join(bundle, filepath.FromSlash(updateDesktopAppExe))

	// 核心把下载物落在 filepath.Dir(exe)=Contents/MacOS，重命名 bundle 后该路径即失效；
	// 先把 dl 挪到 bundle 父目录（中心 defer 删的是旧路径，所以这自己 defer 删新路径）。
	moved := filepath.Join(parent, filepath.Base(dl))
	if moved != dl {
		if err := os.Rename(dl, moved); err != nil {
			return fmt.Errorf("移出下载包失败: %w", err)
		}
		dl = moved
		defer os.Remove(dl)
	}
	extractDir, err := os.MkdirTemp(parent, ".tree-update-app-*")
	if err != nil {
		return fmt.Errorf("建解压临时目录失败: %w", err)
	}
	defer os.RemoveAll(extractDir)

	wantRel := updateDesktopAppDir + "/" + updateDesktopAppExe
	if err := extractZipUpdate(dl, extractDir, wantRel, 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(extractDir, updateDesktopAppDir, "Contents", "Info.plist")); err != nil {
		return fmt.Errorf("更新包缺少 %s/Contents/Info.plist", updateDesktopAppDir)
	}
	newBundle := filepath.Join(extractDir, updateDesktopAppDir)
	backup := bundle + updateBackupSuffix
	_ = os.RemoveAll(backup)
	if err := os.Rename(bundle, backup); err != nil {
		return fmt.Errorf("备份当前应用失败: %w", err)
	}
	if err := os.Rename(newBundle, bundle); err != nil {
		_ = os.Rename(backup, bundle) // 第二步失败恢复 backup
		return fmt.Errorf("替换新应用失败，已恢复备份: %w", err)
	}
	d.setTarget(canonicalExe, false)
	return nil
}

func desktopBackupExists() bool {
	exe, err := locateExecutable()
	if err != nil {
		return false
	}
	parent, app, ok := desktopAppDir(exe)
	if !ok {
		return false
	}
	backup := filepath.Join(parent, app)
	if app == updateDesktopAppDir {
		backup += updateBackupSuffix
	}
	_, err = os.Stat(backup)
	return err == nil
}

// desktopRollback（macOS）：把 <bundle>.backup 换回 <bundle>，当前 bundle 先移走再删。
func desktopRollback(d *desktopStrategy, exe string) error {
	parent, app, ok := desktopAppDir(exe)
	if !ok {
		return desktopErrNoBackup()
	}
	bundle := filepath.Join(parent, desktopCanonicalBundle(app))
	backup := bundle + updateBackupSuffix
	if _, err := os.Stat(backup); err != nil {
		return desktopErrNoBackup()
	}
	stale := bundle + updateDesktopStale
	_ = os.RemoveAll(stale)
	if _, err := os.Stat(bundle); err == nil {
		if err := os.Rename(bundle, stale); err != nil {
			return fmt.Errorf("回滚移走当前应用失败: %w", err)
		}
	}
	if err := os.Rename(backup, bundle); err != nil {
		_ = os.Rename(stale, bundle)
		return fmt.Errorf("回滚替换应用失败: %w", err)
	}
	_ = os.RemoveAll(stale)
	d.setTarget(filepath.Join(bundle, filepath.FromSlash(updateDesktopAppExe)), false)
	return nil
}

// desktopRestart（macOS）：先起游离子进程等旧进程退干净（释放单实例锁）后 open -na 新包，
// 再走注入的 quit 回调退出；路径以 argv 参数传递，不拼进 shell 字符串。
func desktopRestart(d *desktopStrategy, exe string) bool {
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if parent, app, ok := desktopAppDir(exe); ok {
		bundle = filepath.Join(parent, desktopCanonicalBundle(app))
	}
	cmd := exec.Command("/bin/sh", "-c", "sleep "+updateDesktopDelay+"; exec open -na \"$1\"", "tree-update", bundle)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		slog.Error("桌面延迟拉起失败，保持当前进程存活", "bundle", bundle, "err", err)
		return false
	}
	_ = cmd.Process.Release()
	slog.Info("在线更新完成，退出旧实例并拉起新应用", "bundle", bundle)
	d.updater.quitApp()
	return true
}
