package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/filewrite"
	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/providers"
)

// startFailure 是 ~/.local/share/tree/start.json 的形状（v=1，0600 原子写）：
// 记录上次启动失败的时间与可读原因，供 ta status 在进程退掉后仍能说明原因。
type startFailure struct {
	V      int    `json:"v"`
	At     string `json:"at"` // RFC3339
	Reason string `json:"reason"`
}

const startFailureMaxReason = 2000

func startFailurePath() string {
	return filepath.Join(daemonDataDir(), "start.json")
}

// writeStartFailure 先落盘失败原因再由调用方清 pidfile，保证 status 读得到失败信息。
// 写失败静默，不遮蔽原始启动错误。
func writeStartFailure(reason string) {
	writeStartFailureAt(startFailurePath(), reason)
}

func writeStartFailureAt(path, reason string) {
	reason = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(reason, "\r", " "), "\n", " "))
	if reason == "" {
		reason = "未知原因"
	}
	reason = logging.HeadRunes(reason, startFailureMaxReason)
	data, err := json.MarshalIndent(startFailure{
		V:      1,
		At:     time.Now().Format(time.RFC3339),
		Reason: reason,
	}, "", "  ")
	if err != nil {
		return
	}
	_ = filewrite.WriteAtomic(path, append(data, '\n'), 0o700)
}

// clearStartFailure 启动成功（端口已监听）后删除上次失败留痕。
func clearStartFailure() {
	clearStartFailureAt(startFailurePath())
}

func clearStartFailureAt(path string) {
	_ = os.Remove(path)
}

// readStartFailure 按信任边界读 start.json：形状不对（版本/时间/原因缺失、非 JSON、过大）
// 一律当作「无失败记录」，绝不把损坏文件变成 status 命令的错误。
func readStartFailure() (startFailure, bool) {
	return readStartFailureAt(startFailurePath())
}

func readStartFailureAt(path string) (startFailure, bool) {
	f, err := os.Open(path)
	if err != nil {
		return startFailure{}, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return startFailure{}, false
	}
	var out startFailure
	if err := json.Unmarshal(raw, &out); err != nil {
		return startFailure{}, false
	}
	if out.V != 1 {
		return startFailure{}, false
	}
	if _, err := time.Parse(time.RFC3339, out.At); err != nil {
		return startFailure{}, false
	}
	if strings.TrimSpace(out.Reason) == "" || len(out.Reason) > startFailureMaxReason*4 {
		return startFailure{}, false
	}
	return out, true
}

// printLastStartFailure 打印上次启动失败原因（无记录时静默）。
func printLastStartFailure() {
	if f, ok := readStartFailure(); ok {
		fmt.Printf("上次启动失败（%s）：%s\n", f.At, f.Reason)
	}
}

// preflightConfig 交接前的无副作用配置自检：配置语法/供应商字段损坏时新实例
// loadFullConfig 必失败，提前拦下可保住旧进程；缺配置视为正常（降级启动）。
func preflightConfig() error {
	path, err := providers.DefaultConfigPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	_, err = providers.LoadConfigFileFull(path)
	return err
}
