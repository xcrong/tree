package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// bg.go 是后台 exec 的启动器：引擎拥有生命周期（登记/唤醒在 engine），
// 本文件只负责把一条命令放进独立进程组、直写输出文件，并以 sidecar 回退出码。

// BackgroundExecSpec 是 ParseBackgroundExec 的解析结果，供引擎启动后台任务。
type BackgroundExecSpec struct {
	Cmd        string
	Cwd        string
	Timeout    time.Duration
	Background bool
	Desc       string // description 首字段（统计/展示用，不参与执行）
}

// 后台 timeout 语义与前台不同：缺省与硬上限同为 900s（最长存活期），不读 TREE_EXEC_TIMEOUT。
const (
	execBgDefaultTimeout = 900 * time.Second
	execBgMaxTimeout     = 900 * time.Second
)

// ParseBackgroundExec 解析 exec 参数：复用 parseExecCmd，background 用 boolArg 严格校验；
// background=true 时只许单条命令且 timeout 按后台语义钳制，前台路径行为不变。
func ParseBackgroundExec(argsJSON string) (BackgroundExecSpec, error) {
	args, err := ParseArgsMap(argsJSON)
	if err != nil {
		return BackgroundExecSpec{}, fmt.Errorf("Tool args are not JSON: %w", err)
	}
	NormalizeArgs("exec", args)
	bg, err := boolArg(args, "background")
	if err != nil {
		return BackgroundExecSpec{}, err
	}
	cmds, err := parseExecCmd(args)
	if err != nil {
		return BackgroundExecSpec{}, err
	}
	if bg && len(cmds) != 1 {
		return BackgroundExecSpec{}, fmt.Errorf("background exec allows a single command only, got %d", len(cmds))
	}
	cwd, err := stringArg(args, "cwd", false)
	if err != nil {
		return BackgroundExecSpec{}, err
	}
	var timeout time.Duration
	if bg {
		timeout, err = parseBgTimeout(args)
	} else {
		timeout, err = parseExecTimeout(args)
	}
	if err != nil {
		return BackgroundExecSpec{}, err
	}
	return BackgroundExecSpec{Cmd: cmds[0], Cwd: cwd, Timeout: timeout, Background: bg, Desc: CallDescription(argsJSON)}, nil
}

func parseBgTimeout(args map[string]any) (time.Duration, error) {
	secs, ok, err := numberArg(args, "timeout")
	if err != nil {
		return 0, err
	}
	if !ok {
		return execBgDefaultTimeout, nil
	}
	if secs <= 0 {
		return 0, argErrf("timeout needs a positive number of seconds")
	}
	d := time.Duration(secs * float64(time.Second))
	if d > execBgMaxTimeout {
		d = execBgMaxTimeout
	}
	return d, nil
}

// ClampBgTimeout 把时长钳到后台存活期上限（供引擎登记 descriptor 时复用同一口径）。
func ClampBgTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return execBgDefaultTimeout
	}
	if d > execBgMaxTimeout {
		return execBgMaxTimeout
	}
	return d
}

// BgWaitResult 是后台命令的终态：sidecar 存在时以 sidecar 码为准（命令内显式 exit 会绕过 sidecar，此时回退进程退出码）。
type BgWaitResult struct {
	ExitCode int
	HasExit  bool
	ErrText  string
	Category string // completed|failed
}

// BgHandle 是一条已启动后台命令的句柄：Wait 只能经此调用一次（Once 缓存结果）。
type BgHandle struct {
	PID      int
	PGID     int
	PidPath  string
	ExitPath string

	cmd    *exec.Cmd
	out    *os.File
	once   sync.Once
	result BgWaitResult
}

// Cancel 杀整组：unix Kill(-pgid)（pgid 即 pid），windows 由 cleanupGroup 走 taskkill 整树后 Process.Kill 兜底。
func (h *BgHandle) Cancel() {
	if h == nil || h.cmd == nil {
		return
	}
	cleanupGroup(h.PID)
	if h.cmd.Process != nil {
		_ = h.cmd.Process.Kill()
	}
}

// CleanupGroup 导出整组清理（引擎 watcher 在 Wait 返回后收尾残留用，与前台同一实现）。
func CleanupGroup(pid int) { cleanupGroup(pid) }

// Wait 是唯一 Wait 调用方：收进程退出码，并优先以 sidecar 码为准。
func (h *BgHandle) Wait() BgWaitResult {
	h.once.Do(func() {
		err := h.cmd.Wait()
		if h.out != nil {
			_ = h.out.Close()
		}
		res := BgWaitResult{ExitCode: -1, Category: "failed"}
		if code, ok := readExitSidecar(h.ExitPath); ok {
			res.ExitCode, res.HasExit = code, true
			if code == 0 {
				res.Category = "completed"
			}
			h.result = res
			return
		}
		switch {
		case h.cmd.ProcessState != nil && h.cmd.ProcessState.Success():
			res.ExitCode, res.HasExit, res.Category = 0, true, "completed"
		case h.cmd.ProcessState != nil && h.cmd.ProcessState.ExitCode() >= 0:
			res.ExitCode, res.HasExit = h.cmd.ProcessState.ExitCode(), true
		case err != nil:
			res.ErrText = err.Error()
		}
		h.result = res
	})
	return h.result
}

func readExitSidecar(path string) (int, bool) {
	if path == "" {
		return 0, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return 0, false
	}
	return n, true
}

// ReadExitSidecar 导出 sidecar 读取（引擎启动清理判终态共用同一口径）。
func ReadExitSidecar(path string) (int, bool) { return readExitSidecar(path) }

// ReadBgPidFile 读 pidfile（脚本头写入的 $$，与 sidecar 同格式纯整数）：
// 引擎在登记回填 PID 前崩溃时靠它解析真实 pid 再做身份校验（见 SameBgProcess）。
func ReadBgPidFile(path string) (int, bool) { return readExitSidecar(path) }

// StartBackgroundCmd 启动一条后台命令：ctx 由引擎派生（WithTimeout(WithoutCancel(...), ttl)），
// stdout/stderr 直写 outputPath（同一 *os.File）；退出码经脚本尾部写入 env TREE_BG_EXIT_FILE 指定的 sidecar，
// 路径只走 env 不拼进脚本字符串（避免引号逃逸即命令注入面）。
// pidPath 非空时脚本头先把 $$ 写 pidfile（登记回填前的崩溃窗口兜底）。
func StartBackgroundCmd(ctx context.Context, cmdStr, dir, outputPath, pidPath, exitPath string) (*BgHandle, error) {
	if strings.TrimSpace(cmdStr) == "" {
		return nil, fmt.Errorf("cmd is empty")
	}
	if outputPath == "" {
		return nil, fmt.Errorf("background output path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o700); err != nil {
		return nil, err
	}
	if exitPath != "" {
		if err := os.MkdirAll(filepath.Dir(exitPath), 0o700); err != nil {
			return nil, err
		}
	}
	if pidPath != "" {
		if err := os.MkdirAll(filepath.Dir(pidPath), 0o700); err != nil {
			return nil, err
		}
	}
	out, err := os.OpenFile(outputPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	script := cmdStr + "\n__tree_bg_ec=$?; printf '%s' \"$__tree_bg_ec\" > \"$TREE_BG_EXIT_FILE\"\nexit $__tree_bg_ec\n"
	if pidPath != "" {
		script = "printf '%s' \"$$\" > \"$TREE_BG_PID_FILE\"\n" + script
	}
	c := exec.CommandContext(ctx, "sh", "-c", script)
	c.Dir = dir
	configureCmd(c)
	c.Stdout = out
	c.Stderr = out
	if exitPath != "" {
		c.Env = append(os.Environ(), "TREE_BG_EXIT_FILE="+exitPath)
	}
	if pidPath != "" {
		c.Env = append(c.Env, "TREE_BG_PID_FILE="+pidPath)
	}
	if err := c.Start(); err != nil {
		_ = out.Close()
		return nil, err
	}
	pid := 0
	if c.Process != nil {
		pid = c.Process.Pid
	}
	// Setpgid 使子进程即组长，pgid==pid；非 unix 无进程组，同 pid 即可。
	return &BgHandle{PID: pid, PGID: pid, PidPath: pidPath, ExitPath: exitPath, cmd: c, out: out}, nil
}
