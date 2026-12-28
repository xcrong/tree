package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/engine"
	"github.com/xcrong/tree/internal/filewrite"
	"github.com/xcrong/tree/internal/serve"
	"github.com/xcrong/tree/internal/version"
)

const (
	daemonEnv         = "TA_DAEMON"
	handoverEnv       = "TREE_HANDOVER"
	handoverBindRetry = 10 * time.Second
	shutdownHeader    = "X-Tree-Shutdown-Token"
	daemonPollWait    = 100 * time.Millisecond
	daemonMaxWait     = 10 * time.Second
	healthTimeout     = 800 * time.Millisecond
	errNotRunning     = "tree 未在运行"
)

// stopMaxWait 是 ta stop 等守护进程退出的上限：停止是协作式的，要等各在跑 Thread
// 到边界暂停落盘（engine.SuspendDrainTimeout）后再留足落盘与退出的余量。
var stopMaxWait = engine.SuspendDrainTimeout + 30*time.Second

// errStatusNotRunning 让 status 以退出码 3 表达「未在运行」，不走 log.Fatal。
var errStatusNotRunning = errors.New(errNotRunning)

// pidInfo 是 ta.pid 的 JSON 形状（0600）；token 仅供 ta stop 鉴权，不进日志。
type pidInfo struct {
	PID       int    `json:"pid"`
	Mode      string `json:"mode"` // web | tray
	Addr      string `json:"addr"`
	URL       string `json:"url"`
	Version   string `json:"version"`
	StartedAt string `json:"startedAt"` // RFC3339
	Token     string `json:"token"`
}

// daemonSession 只在 TA_DAEMON=1 的子进程里存在：收拢信号、/api/shutdown、
// 托盘菜单退出三条路径到同一个 stopCh，保证都走同一收尾。
type daemonSession struct {
	token   string
	pidPath string
	mode    string
	stopCh  chan struct{}
	once    sync.Once
}

func (d *daemonSession) requestStop() { d.once.Do(func() { close(d.stopCh) }) }

// daemonDataDir 与 domain.ThreadsDir 同目录（~/.local/share/tree），家目录取不到回退 TempDir。
func daemonDataDir() string { return filepath.Dir(domain.ThreadsDir()) }
func daemonPidPath() string { return filepath.Join(daemonDataDir(), "ta.pid") }
func daemonLogPath() string { return filepath.Join(daemonDataDir(), "ta.log") }

func newDaemonSession(mode string) (*daemonSession, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("生成关闭 token 失败: %w", err)
	}
	return &daemonSession{
		token:   hex.EncodeToString(b),
		pidPath: daemonPidPath(),
		mode:    mode,
		stopCh:  make(chan struct{}),
	}, nil
}

func (d *daemonSession) writePidfile(addr, url string) error {
	info := pidInfo{
		PID:       os.Getpid(),
		Mode:      d.mode,
		Addr:      addr,
		URL:       url,
		Version:   version.String(),
		StartedAt: time.Now().Format(time.RFC3339),
		Token:     d.token,
	}
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	return filewrite.WriteAtomic(d.pidPath, append(data, '\n'), 0o700)
}

func readPidfile() (pidInfo, error) {
	raw, err := os.ReadFile(daemonPidPath())
	if err != nil {
		return pidInfo{}, err
	}
	var info pidInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return pidInfo{}, fmt.Errorf("pidfile 格式损坏: %w", err)
	}
	return info, nil
}

// removePidfileIfOwned 只在 pidfile 的 pid 与 token 都是自己时才删，
// 为更新重启交接留口子：旧进程退出绝不误删新进程的记录。
func (d *daemonSession) removePidfileIfOwned() {
	info, err := readPidfile()
	if err == nil && info.PID == os.Getpid() && info.Token == d.token {
		_ = os.Remove(d.pidPath)
	}
}

// removePidfileIf 只在 pidfile 仍是记录里的那一条（pid+token 完全一致）时才删：
// stop/status/启动失败清理都可能与更新交接并发，无条件删会误删新守护进程刚写的记录。
func removePidfileIf(info pidInfo) {
	cur, err := readPidfile()
	if err == nil && cur.PID == info.PID && cur.Token == info.Token {
		_ = os.Remove(daemonPidPath())
	}
}

// removeStalePidfileFor 清理指定已退出子进程的残留 pidfile。
func removeStalePidfileFor(pid int) {
	info, err := readPidfile()
	if err == nil && info.PID == pid && !processAlive(pid) {
		_ = os.Remove(daemonPidPath())
	}
}

// runDaemonStart 是父进程入口：先拒重复启动，再 re-exec 自己并轮询健康。
func runDaemonStart(o serveOptions, useTray bool) error {
	addr, err := o.listenAddr()
	if err != nil {
		return err
	}
	if err := serve.CheckLoopbackOnly(addr, o.allowRemote); err != nil {
		return err
	}
	if pf, err := readPidfile(); err == nil && processAlive(pf.PID) {
		probe := pf.URL
		if probe == "" {
			probe = serve.BrowserURL(addr)
		}
		if healthOK(probe, healthTimeout) {
			return fmt.Errorf("tree 已在运行（pid %d，%s），请先执行 ta stop", pf.PID, pf.URL)
		}
	}

	logPath := daemonLogPath()
	// 新一轮启动前清掉上次失败留痕，避免子进程没来得及写原因时 status 读到旧原因。
	clearStartFailure()
	cmd, err := startDaemonProcess(logPath)
	if err != nil {
		return fmt.Errorf("启动后台进程失败: %w", err)
	}
	probe := serve.BrowserURL(addr)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	deadline := time.Now().Add(daemonMaxWait)
	for {
		// --addr 带端口 0 时 BrowserURL 的端口是假值，只有子进程落盘的真实 URL 才能探。
		if pf, err := readPidfile(); err == nil && pf.PID == cmd.Process.Pid && pf.URL != "" {
			probe = pf.URL
		}
		if healthOK(probe, healthTimeout) {
			clearStartFailure()
			pid, mode, url := cmd.Process.Pid, "web", probe
			if useTray {
				mode = "tray"
			}
			if pf, err := readPidfile(); err == nil && pf.PID == pid {
				pid, mode, url = pf.PID, pf.Mode, pf.URL
			}
			fmt.Printf("tree 已后台启动（%s）：%s，pid %d\n", mode, url, pid)
			return nil
		}
		select {
		case err := <-exited:
			if _, ok := readStartFailure(); !ok {
				writeStartFailure(fmt.Sprintf("后台进程提前退出：%v", err))
			}
			removeStalePidfileFor(cmd.Process.Pid)
			return fmt.Errorf("后台进程提前退出：%v\n%s", err, tailLog(logPath))
		case <-time.After(daemonPollWait):
		}
		if time.Now().After(deadline) {
			if _, ok := readStartFailure(); !ok {
				writeStartFailure(fmt.Sprintf("后台服务 %s/api/health 在 %s 内未就绪", probe, daemonMaxWait))
			}
			abortStartedChild(cmd)
			return fmt.Errorf("后台服务 %s/api/health 在 %s 内未就绪，已停止刚拉起的进程，请查看日志 %s\n%s",
				probe, daemonMaxWait, logPath, tailLog(logPath))
		}
	}
}

// abortStartedChild 等就绪超时后收掉刚拉起的子进程，避免留下探不到健康的孤儿实例：
// pidfile 已落盘就走 /api/shutdown 优雅停并等它退，否则直接 Kill。
func abortStartedChild(cmd *exec.Cmd) {
	pid := cmd.Process.Pid
	if pf, err := readPidfile(); err == nil && pf.PID == pid && pf.URL != "" && pf.Token != "" {
		if postShutdown(pf.URL, pf.Token) == nil {
			stopDeadline := time.Now().Add(daemonMaxWait)
			for time.Now().Before(stopDeadline) && processAlive(pid) {
				time.Sleep(daemonPollWait)
			}
		}
	}
	if processAlive(pid) {
		_ = cmd.Process.Kill()
	}
	removeStalePidfileFor(pid)
}

// startDaemonProcess 用 os.Executable + 相同参数拉起自己，env 带哨兵 TA_DAEMON=1，
// 脱离终端并把 stdout/stderr 追加到 ta.log（0600）。
func startDaemonProcess(logPath string) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// 全新机器上数据目录还不存在（ThreadsDir 只在 store 用时才建），先建再开日志。
	if err := os.MkdirAll(daemonDataDir(), 0o700); err != nil {
		return nil, fmt.Errorf("建数据目录 %s 失败: %w", daemonDataDir(), err)
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开日志 %s 失败: %w", logPath, err)
	}
	defer logFile.Close()
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = append(os.Environ(), daemonEnv+"=1")
	cmd.SysProcAttr = daemonSysProcAttr()
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

// postShutdown 向运行中实例发 POST /api/shutdown（带 pidfile 里的 token）。
func postShutdown(baseURL, token string) error {
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/shutdown", nil)
	if err != nil {
		return err
	}
	req.Header.Set(shutdownHeader, token)
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("服务返回 %d", resp.StatusCode)
	}
	return nil
}

// runStop 全平台统一走 HTTP /api/shutdown，不用 SIGTERM/taskkill（Windows 无 SIGTERM，
// 硬杀丢数据）。不存在/已死/不健康一律幂等报未在运行并返回 0。
func runStop() error {
	pf, err := readPidfile()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Println(errNotRunning + "（无 pidfile）")
			return nil
		}
		return fmt.Errorf("读取 pidfile 失败: %w", err)
	}
	if !processAlive(pf.PID) {
		removePidfileIf(pf)
		fmt.Printf("%s（pid %d 已退出，已清理过期 pidfile）\n", errNotRunning, pf.PID)
		return nil
	}
	probe := pf.URL
	if probe == "" || !healthOK(probe, healthTimeout) {
		fmt.Printf("%s（pid %d 健康探测失败）\n", errNotRunning, pf.PID)
		return nil
	}
	if pf.Token == "" {
		return fmt.Errorf("停止失败：pidfile 缺少关闭 token，请查看日志 %s", daemonLogPath())
	}
	if err := postShutdown(pf.URL, pf.Token); err != nil {
		return fmt.Errorf("停止失败：%v；请查看日志 %s", err, daemonLogPath())
	}
	// 停止是协作式的：在跑的 Thread 等当前这一步跑完在边界落 suspended，进程落盘后才删 pidfile 退出。
	// 所以等到「pidfile 消失或进程退出」为止，不以端口探测失败为准（Shutdown 先关监听再收尾，端口早于进程退出就没了）。
	deadline := time.Now().Add(stopMaxWait)
	startedWaiting := time.Now()
	hinted := false
	for time.Now().Before(deadline) {
		if _, err := readPidfile(); errors.Is(err, os.ErrNotExist) {
			fmt.Println("tree 已停止")
			return nil
		}
		if !processAlive(pf.PID) {
			removePidfileIf(pf)
			fmt.Println("tree 已停止")
			return nil
		}
		if !hinted && time.Since(startedWaiting) > time.Second {
			hinted = true
			fmt.Printf("等各在跑的 Thread 到边界暂停后停止（最长 %s）…\n", stopMaxWait)
		}
		time.Sleep(daemonPollWait)
	}
	return fmt.Errorf("等待 tree 停止超时（pid %d），请查看日志 %s", pf.PID, daemonLogPath())
}

// runStatus 读 pidfile + 短超时探健康，运行中返回 nil，未运行返回 errStatusNotRunning（main 转退出码 3）。
func runStatus() error {
	pf, err := readPidfile()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Println(errNotRunning)
			printLastStartFailure()
			return errStatusNotRunning
		}
		fmt.Printf("%s（%v）\n", errNotRunning, err)
		printLastStartFailure()
		return errStatusNotRunning
	}
	if !processAlive(pf.PID) {
		removePidfileIf(pf)
		fmt.Printf("%s（pid %d 已退出，已清理过期 pidfile）\n", errNotRunning, pf.PID)
		printLastStartFailure()
		return errStatusNotRunning
	}
	if pf.URL == "" || !healthOK(pf.URL, healthTimeout) {
		fmt.Printf("%s（pid %d 健康探测失败）\n", errNotRunning, pf.PID)
		printLastStartFailure()
		return errStatusNotRunning
	}
	fmt.Println("tree 运行中")
	fmt.Printf("  模式: %s\n", pf.Mode)
	fmt.Printf("  PID: %d\n", pf.PID)
	fmt.Printf("  地址: %s\n", pf.Addr)
	fmt.Printf("  URL: %s\n", pf.URL)
	fmt.Printf("  版本: %s\n", pf.Version)
	fmt.Printf("  运行时间: %s\n", formatUptime(pf.StartedAt))
	printLastStartFailure()
	return nil
}

func formatUptime(started string) string {
	t, err := time.Parse(time.RFC3339, started)
	if err != nil {
		return "未知"
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	d = d.Truncate(time.Second)
	h := int(d / time.Hour)
	m := int(d % time.Hour / time.Minute)
	s := int(d % time.Minute / time.Second)
	switch {
	case h > 0:
		return fmt.Sprintf("%d小时%d分%d秒", h, m, s)
	case m > 0:
		return fmt.Sprintf("%d分%d秒", m, s)
	default:
		return fmt.Sprintf("%d秒", s)
	}
}

func healthOK(base string, timeout time.Duration) bool {
	tr := &http.Transport{Proxy: nil}
	defer tr.CloseIdleConnections()
	client := &http.Client{Timeout: timeout, Transport: tr}
	resp, err := client.Get(strings.TrimRight(base, "/") + "/api/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	return resp.StatusCode == http.StatusOK
}

func tailLog(path string) string {
	// ta.log 虽已按大小轮转，失败时只读末尾一小段，不把整文件读进内存。
	f, err := os.Open(path)
	if err != nil {
		return fmt.Sprintf("（日志不可读 %s: %v）", path, err)
	}
	defer f.Close()
	const maxRead = 64 << 10
	if st, err := f.Stat(); err == nil && st.Size() > maxRead {
		if _, err := f.Seek(st.Size()-maxRead, io.SeekStart); err != nil {
			return fmt.Sprintf("（日志不可读 %s: %v）", path, err)
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRead))
	if err != nil {
		return fmt.Sprintf("（日志不可读 %s: %v）", path, err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > 15 {
		lines = lines[len(lines)-15:]
	}
	return "日志末尾：\n" + strings.Join(lines, "\n")
}
