// Package logging 是最小落盘日志：~/.local/share/tree/log/tree-YYYYMMDD-HHMMSS.log（0600），同时打 stderr。
// Key 永不落日志：调用方只传 Redacted/长度/状态码/截断 body，禁止传密钥明文。
package logging

import (
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var (
	setupOnce sync.Once
	logPath   string
)

// Setup 建目录（0700）+建文件（0600），把 slog 与标准 log 同时 tee 到文件与 stderr。
// 幂等，主线程启动时调一次即可；测试里不调也能用（走 slog 默认 stderr）。
func Setup() string {
	setupOnce.Do(func() {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.TempDir()
		}
		dir := filepath.Join(home, ".local", "share", "tree", "log")
		if mkerr := os.MkdirAll(dir, 0o700); mkerr != nil {
			return
		}
		// 旧日志清理：每次启动删 7 天前的 tree-*.log，防 Debug 日志无限堆积。
		pruneOldLogs(dir, 7*24*time.Hour)
		name := "tree-" + time.Now().Format("20060102-150405") + ".log"
		p := filepath.Join(dir, name)
		f, ferr := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if ferr != nil {
			return
		}
		mw := io.MultiWriter(f, os.Stderr)
		handler := slog.NewTextHandler(mw, &slog.HandlerOptions{Level: slog.LevelDebug})
		slog.SetDefault(slog.New(handler))
		log.SetOutput(mw)
		logPath = p
	})
	return logPath
}

// pruneOldLogs 删 dir 下超过 maxAge 的 tree-*.log（启动时调用，失败静默不挡启动）。
func pruneOldLogs(dir string, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if e.IsDir() || len(e.Name()) < 5 || e.Name()[:5] != "tree-" || filepath.Ext(e.Name()) != ".log" {
			continue
		}
		info, err := e.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// Path 返回本次日志路径（Setup 未成功时为空）。
func Path() string { return logPath }

// Trunc 按 rune 截断到 n 字，日志只记前 500 字 body 时用。
func Trunc(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ErrText 把 err 转成截断后的单行文本，透传进日志/UI 时用。
func ErrText(err error, n int) string {
	if err == nil {
		return ""
	}
	return Trunc(err.Error(), n)
}
