// 桌面形态（Wails 3 壳）的在线更新策略：复用核心的清单/缓存/白名单/checksums/版本判定/
// 重启收尾，只注入归档资产匹配、归档安装、备份回滚、版本探测与桌面重启。
// 桌面产物是归档（macOS .app zip、Linux tar.gz、Windows zip），与 CLI 裸二进制不同。
package updater

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/xcrong/tree/internal/apicontract"
)

const (
	updateDesktopDevErr     = "开发/本地构建不支持在线更新（检测到 go-build、临时目录或 wails.yaml/.git，请手动安装发布归档）"
	updateDesktopAppDir     = "TreeAgent.app"
	updateDesktopAppExe     = "Contents/MacOS/TreeAgent"
	updateDesktopLinuxExe   = "TreeAgent"
	updateDesktopWindowsExe = "TreeAgent.exe"
	updateDesktopStale      = ".stale"
	updateDesktopNew        = ".new"
	updateDesktopRollback   = ".rollback"
	updateDesktopDelay      = "2"
)

// desktopStrategy 保存桌面形态安装/回滚后的规范可执行路径：换包后 os.Executable()
// 在 Linux（/proc/self/exe）与 macOS（_NSGetExecutablePath）会指向被改名的 .backup，
// 重启与版本探测必须打规范路径而非当时进程的自报路径。
type desktopStrategy struct {
	updater         *Updater
	mu              sync.Mutex
	targetExe       string
	pendingRollback bool
}

// NewDesktop 组装桌面形态更新器（current 传 internal/version.Version，与窗口标题同源）。
// 调用方还需 SetPrepareRestart/SetAbortRestart/SetQuit 注入引擎收尾与退出回调。
func NewDesktop(current string) *Updater {
	u := New(current)
	d := &desktopStrategy{updater: u}
	u.SetStrategy(Strategy{
		MatchAsset:   matchDesktopAsset,
		Install:      d.install,
		Restart:      d.restart,
		BackupExists: desktopBackupExists,
		Rollback:     d.rollback,
		ReadVersion:  d.readVersion,
		DevErr:       updateDesktopDevErr,
	})
	// 核心挡 go-build/临时目录，桌面再挡本地构建目录（desktop/bin/** 等）。
	u.isDevExe = func(exe string) bool { return isDevBinary(exe) || isDesktopLocalBuild(exe) }
	return u
}

// matchDesktopAsset 按归一化名精确匹配 `treeagent-<goos>-<goarch>.zip|.tar.gz`；
// 大小写与 `_`/`-` 归一，未命中回含平台的中文错。
func matchDesktopAsset(assets []ReleaseAsset, goos, goarch string) (ReleaseAsset, error) {
	prefix := "treeagent-" + normalizeAssetName(goos) + "-" + normalizeAssetName(goarch)
	for _, ext := range []string{".zip", ".tar.gz"} {
		want := prefix + ext
		for _, a := range assets {
			if a.Size > 0 && normalizeAssetName(a.Name) == want {
				return a, nil
			}
		}
	}
	return ReleaseAsset{}, fmt.Errorf("当前平台 %s/%s 暂无可用桌面更新资产", goos, goarch)
}

// isDesktopLocalBuild 沿 exe 向上若干级找 wails.yaml 或 .git：仓库/本地构建里的
// 桌面产物不得在线自更新，避免把 /Applications 或源码产物覆盖掉。
func isDesktopLocalBuild(exe string) bool {
	dir := filepath.Dir(exe)
	for i := 0; i < 8; i++ {
		for _, marker := range []string{"wails.yaml", ".git"} {
			if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
				return true
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return false
}

func (d *desktopStrategy) setTarget(exe string, pendingRollback bool) {
	d.mu.Lock()
	d.targetExe, d.pendingRollback = exe, pendingRollback
	d.mu.Unlock()
}

func (d *desktopStrategy) canonicalExe(exe string) string {
	d.mu.Lock()
	t := d.targetExe
	d.mu.Unlock()
	if t != "" {
		return t
	}
	return desktopCanonicalExe(exe)
}

func (d *desktopStrategy) readVersion(exe string) string {
	target := d.canonicalExe(exe)
	if runtime.GOOS == "windows" {
		// Windows 回滚暂存产物还没换到 exe 路径，探测 .rollback 拷贝的版本。
		d.mu.Lock()
		pending := d.pendingRollback
		d.mu.Unlock()
		if pending {
			target += updateDesktopRollback
		}
	}
	return readBinaryVersion(target)
}

func (d *desktopStrategy) install(ctx context.Context, dl, exe string, _ ReleaseInfo, _ ReleaseAsset) error {
	return desktopInstall(d, dl, exe)
}

func (d *desktopStrategy) rollback(exe string) error {
	return desktopRollback(d, exe)
}

func (d *desktopStrategy) restart(exe string) bool {
	return desktopRestart(d, d.canonicalExe(exe))
}

// desktopErrNoBackup 统一无备份哨兵，transport 按 ErrNoBackup 回 409。
func desktopErrNoBackup() error { return fmt.Errorf("%w", apicontract.ErrNoBackup) }
