package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

// logDefaultLines 是 ta log 默认打印的末尾行数；-f 也先打这一段再接新增。
const logDefaultLines = 50

// logPollInterval 是 -f 的轮询间隔：ta.log 是纯追加文件，轮询足够跟手，
// 不引入 fsnotify 依赖（且轮转/重建同样靠尺寸+inode 判定覆盖）。
var logPollInterval = 200 * time.Millisecond

// newLogCmd 查看后台服务日志 ta.log 末尾；-f 持续跟踪新增（含轮转）。
func newLogCmd() *cobra.Command {
	var lines int
	var follow bool
	cmd := &cobra.Command{
		Use:   "log",
		Short: "查看后台服务日志末尾（-f 持续跟踪输出）",
		Long: `查看后台服务日志（~/.local/share/tree/ta.log）末尾，默认最后 50 行。

  ta log           查看日志末尾
  ta log -n 200    查看最后 200 行
  ta log -f        先打末尾再持续跟踪新增（Ctrl+C 退出）

日志按 10MB 轮转（ta.log.1…4），-f 会自动跟进轮转后的新文件。`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if lines < 0 {
				return fmt.Errorf("-n 不能为负数")
			}
			return runLog(daemonLogPath(), lines, follow, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().IntVarP(&lines, "lines", "n", logDefaultLines, "显示末尾行数（-f 时先打印这一段）")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "持续跟踪新增日志（Ctrl+C 退出）")
	return cmd
}

// runLog 是 ta log 的实现：无 -f 打印末尾 lines 行即退出；-f 先打末尾再接新增。
func runLog(path string, lines int, follow bool, out, errOut io.Writer) error {
	if !follow {
		f, err := os.Open(path)
		if err != nil {
			return logOpenError(path, err)
		}
		defer f.Close()
		tail, err := tailLines(f, lines)
		if err != nil {
			return fmt.Errorf("读取日志 %s 失败: %w", path, err)
		}
		writeLogLines(out, tail)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return followLog(ctx, path, lines, out, errOut, logPollInterval)
}

// logOpenError 把「还没后台日志」与真正打开失败分开说清：
// ta.log 只由 ta start 后台模式写入，前台 ta web 的日志在终端。
func logOpenError(path string, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("还没有后台日志 %s（ta start 后台启动后才会写入；前台 ta web 直接看终端输出）", path)
	}
	return fmt.Errorf("打开日志 %s 失败: %w", path, err)
}

// tailLines 读文件末尾最多 n 行：从尾部按块反向读，不把整个日志（轮转上限 10MB）读进内存。
func tailLines(f *os.File, n int) ([]string, error) {
	if n <= 0 {
		return nil, nil
	}
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const chunk = 64 << 10
	var buf []byte
	end := st.Size()
	for end > 0 {
		readSize := int64(chunk)
		if readSize > end {
			readSize = end
		}
		start := end - readSize
		block := make([]byte, readSize)
		if _, err := f.ReadAt(block, start); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		buf = append(block, buf...)
		end = start
		// 换行数严格大于 n 才停：块首可能截在行中间，多留一个换行保证凑够 n 整行。
		if bytes.Count(buf, []byte("\n")) > n {
			break
		}
	}
	return lastLines(buf, n), nil
}

// lastLines 把尾部字节切成最多 n 行；空内容返回 nil（不打印空行）。
func lastLines(data []byte, n int) []string {
	text := strings.TrimRight(string(data), "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

func writeLogLines(w io.Writer, lines []string) {
	for _, ln := range lines {
		fmt.Fprintln(w, ln)
	}
}

// followLog 先打印末尾 lines 行再持续输出新增内容，直到 ctx 结束返回 nil。
// 跟踪三件事：首次打开打末尾；文件轮转（改名 + 新建）时先吐完旧句柄剩余内容再切新文件；
// 被外部截断时回到文件头重读。文件还没出现时等它出现（ta start 前就开着 -f 也能接上）。
func followLog(ctx context.Context, path string, lines int, out, errOut io.Writer, poll time.Duration) error {
	var (
		f          *os.File // nil 表示当前没跟着文件（还没出现 / 轮转间隙）
		off        int64
		tailDone   bool // 首次真正打开才打末尾 lines 行
		waitHinted bool
	)
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	for {
		if f == nil {
			nf, err := os.Open(path)
			switch {
			case err == nil:
				f, off = nf, 0
				if !tailDone {
					tailDone = true
					tail, terr := tailLines(nf, lines)
					if terr != nil {
						_ = nf.Close()
						f = nil
						return fmt.Errorf("读取日志 %s 失败: %w", path, terr)
					}
					writeLogLines(out, tail)
					if off, err = nf.Seek(0, io.SeekEnd); err != nil {
						_ = nf.Close()
						f = nil
						return fmt.Errorf("定位日志末尾 %s 失败: %w", path, err)
					}
				}
			case errors.Is(err, os.ErrNotExist):
				if !waitHinted {
					waitHinted = true
					fmt.Fprintf(errOut, "等待后台日志出现：%s（ta start 后写入，Ctrl+C 退出）\n", path)
				}
			default:
				return fmt.Errorf("打开日志 %s 失败: %w", path, err)
			}
		}
		if f != nil {
			pst, serr := os.Stat(path)
			fst, ferr := f.Stat()
			if ferr != nil {
				return fmt.Errorf("读取日志 %s 状态失败: %w", path, ferr)
			}
			switch {
			case serr == nil && os.SameFile(fst, pst):
				if pst.Size() < off {
					off = 0 // 被外部截断：回到文件头
				}
				if err := pumpLog(f, &off, out); err != nil {
					return fmt.Errorf("读取日志 %s 失败: %w", path, err)
				}
			case serr == nil || errors.Is(serr, os.ErrNotExist):
				// 轮转：path 已是新文件（或改名完还没建新文件）。先把旧句柄里
				// 轮转瞬间写入的剩余内容吐完再切，这几行不丢。
				if err := pumpLog(f, &off, out); err != nil {
					return fmt.Errorf("读取日志 %s 失败: %w", path, err)
				}
				_ = f.Close()
				f = nil
				continue // 立刻重开新文件，不等下一个 tick
			default:
				return fmt.Errorf("读取日志 %s 状态失败: %w", path, serr)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// pumpLog 把 f 从 *off 起的新增内容写进 out，并前移 *off。
func pumpLog(f *os.File, off *int64, out io.Writer) error {
	if _, err := f.Seek(*off, io.SeekStart); err != nil {
		return err
	}
	n, err := io.Copy(out, f)
	*off += n
	return err
}
