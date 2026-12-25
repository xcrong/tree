package updater

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	updateBackupSuffix = ".backup"
	updateDevErr       = "开发模式不支持在线更新（检测到 go-build 或临时目录，请手动构建替换）"
)

// installBinary 是 CLI 形态的默认安装：原地替换裸二进制，先备份 .backup，
// 第二步失败即恢复 backup；成功保留 backup 供 Rollback。
func installBinary(dl, exe string) error {
	if err := os.Chmod(dl, 0o755); err != nil {
		return fmt.Errorf("chmod 新二进制失败: %w", err)
	}
	backup := exe + updateBackupSuffix
	_ = os.Remove(backup) // 先删旧 backup
	if err := os.Rename(exe, backup); err != nil {
		return fmt.Errorf("备份当前二进制失败: %w", err)
	}
	if err := os.Rename(dl, exe); err != nil {
		_ = os.Rename(backup, exe) // 第二步失败恢复 backup
		return fmt.Errorf("替换新二进制失败，已恢复备份: %w", err)
	}
	return nil
}

// locateExecutable 定位正在跑的二进制并还原到规范路径（os.Executable + EvalSymlinks）。
// Linux 上 /proc/self/exe 跟着 inode 走：installBinary 把运行中的 exe rename 成 .backup 后
// 它指向 .backup；不剥后缀，交接重启会拉起旧版、回滚会去找 .backup.backup。
func locateExecutable() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("定位当前二进制失败: %w", err)
	}
	if rp, err := filepath.EvalSymlinks(p); err == nil {
		p = rp
	}
	return strings.TrimSuffix(p, updateBackupSuffix), nil
}

// exeBackupExists 供 CheckUpdate 填 CanRollback：.backup 文件存在即 true。
func exeBackupExists() bool {
	exe, err := locateExecutable()
	if err != nil {
		return false
	}
	_, err = os.Stat(exe + updateBackupSuffix)
	return err == nil
}

// isDevBinary 开发模式守卫：路径含 go-build 或在系统临时目录下拒绝在线更新。
func isDevBinary(exe string) bool {
	if strings.Contains(exe, "go-build") {
		return true
	}
	tmp := os.TempDir()
	if tmp == "" {
		return false
	}
	rel, err := filepath.Rel(tmp, exe)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// runVersionProbe 外部进程探版本（`exe --version` 首行），供回滚填 Version。
func runVersionProbe(exe string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--version")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	return line, nil
}

// readBinaryVersion 读目标二进制版本（`exe --version`，读不出则空串）。
func readBinaryVersion(exe string) string {
	type res struct{ out string }
	ch := make(chan res, 1)
	go func() {
		// 用外部进程探版本：超时/失败都回空，不阻塞回滚。
		out, err := runVersionProbe(exe)
		if err != nil {
			ch <- res{}
			return
		}
		ch <- res{out: out}
	}()
	select {
	case r := <-ch:
		return r.out
	case <-time.After(10 * time.Second):
		return ""
	}
}
