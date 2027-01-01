package tools

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
)

func fakeFindGrepToolEnv(t *testing.T, scripts map[string]string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake unix shell scripts not applicable on windows")
	}
	toolsDir := t.TempDir()
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(toolsDir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TREE_TOOLS_DIR", toolsDir)
	t.Setenv("TREE_OFFLINE", "1")
}

type warnCapture struct {
	mu   sync.Mutex
	msgs []string
}

func (w *warnCapture) Enabled(context.Context, slog.Level) bool { return true }
func (w *warnCapture) Handle(_ context.Context, r slog.Record) error {
	if r.Level < slog.LevelWarn {
		return nil
	}
	var b strings.Builder
	b.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value.Any())
		return true
	})
	w.mu.Lock()
	w.msgs = append(w.msgs, b.String())
	w.mu.Unlock()
	return nil
}
func (w *warnCapture) WithAttrs([]slog.Attr) slog.Handler { return w }
func (w *warnCapture) WithGroup(string) slog.Handler      { return w }
func (w *warnCapture) joined() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.msgs, "\n")
}

func captureToolWarnings(t *testing.T) *warnCapture {
	t.Helper()
	c := &warnCapture{}
	prev := slog.Default()
	slog.SetDefault(slog.New(c))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return c
}

// 1（High）：非 git 目录里的 .gitignore 应被 grep 与 find 同等尊重。
func TestGrepRespectsGitignoreWithoutGitDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("ignored.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ignored.txt"), []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ok.txt"), []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	th := &domain.Thread{ID: "th_gitign", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}}}
	ctx := context.Background()

	for _, args := range []string{`{"pattern":"needle"}`, `{"pattern":"needle","path":` + quoteJSON(dir) + `}`} {
		r, err := Execute(ctx, th, "grep", args)
		if err != nil || r.IsErr {
			t.Fatalf("grep %s 应成功: %v %q", args, err, r.Output)
		}
		if !strings.Contains(r.Output, "ok.txt:1: needle") {
			t.Fatalf("普通文件应命中: %q", r.Output)
		}
		if strings.Contains(r.Output, "ignored.txt") {
			t.Fatalf("非 git 目录应尊重 .gitignore，不应搜出 ignored.txt: %q", r.Output)
		}
	}
	rf, err := Execute(ctx, th, "find", `{"pattern":"*.txt"}`)
	if err != nil || rf.IsErr {
		t.Fatalf("find 应成功: %v %q", err, rf.Output)
	}
	if !strings.Contains(rf.Output, "ok.txt") || strings.Contains(rf.Output, "ignored.txt") {
		t.Fatalf("find 口径应一致: %q", rf.Output)
	}
}

// 2（Medium）：达 limit 停子进程时须复用 configureCmd，杀掉整进程组（含继承 stdout 的后台子孙），
// 否则 ReadBytes 会一直等后台子孙关闭管道。
// 脚本直接 `sleep 8 &`（不再套一层 subshell）：后台子进程在 shell 打印输出行之前已 fork 完毕，
// 杀组时没有并发 fork 的新子进程逃逸快照，避免偶发卡到 8s 的测试抖动。
func TestGrepLimitKillsProcessGroup(t *testing.T) {
	fakeFindGrepToolEnv(t, map[string]string{
		"rg": `sleep 8 &
for i in 1 2 3; do
  printf '{"type":"match","data":{"path":{"text":"./a.txt"},"lines":{"text":"hit\\n"},"line_number":%d}}\n' "$i"
done
`,
	})
	dir := t.TempDir()
	th := &domain.Thread{ID: "th_pg", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}}}
	type outcome struct {
		res Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := Execute(context.Background(), th, "grep", `{"pattern":"hit","limit":2}`)
		ch <- outcome{r, err}
	}()
	select {
	case got := <-ch:
		if got.err != nil || got.res.IsErr {
			t.Fatalf("limit grep 应成功: %v %q", got.err, got.res.Output)
		}
		if !strings.Contains(got.res.Output, "2 matches limit reached") {
			t.Fatalf("缺截断通知: %q", got.res.Output)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("达 limit 后未杀掉继承 stdout 的后台子孙，grep 卡住")
	}
}

// 3（Medium）：find 只剥行尾 \r\n，不得剥掉合法文件名首尾空格。
func TestFindPreservesFilenameWhitespace(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{" lead.txt", "trail.txt ", "normal.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	th := &domain.Thread{ID: "th_ws", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}}}
	r, err := Execute(context.Background(), th, "find", `{"pattern":"*"}`)
	if err != nil || r.IsErr {
		t.Fatalf("find 应成功: %v %q", err, r.Output)
	}
	lines := strings.Split(r.Output, "\n")
	for _, want := range []string{" lead.txt", "trail.txt ", "normal.txt"} {
		found := false
		for _, line := range lines {
			if line == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("find 输出应原样保留 %q，实际 %q", want, r.Output)
		}
	}
}

// 4（Low）：极大 limit 不得溢出为负数（--max-results 参数与翻倍通知）。
func TestFindAndGrepLimitNoOverflow(t *testing.T) {
	if got := clampedDoubleLimit(math.MaxInt/2 + 1); got != math.MaxInt {
		t.Fatalf("翻倍通知应钳到 MaxInt，实得 %d", got)
	}
	if got := clampedDoubleLimit(10); got != 20 {
		t.Fatalf("常规翻倍应为 20，实得 %d", got)
	}
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	fakeFindGrepToolEnv(t, map[string]string{
		"fd": "printf '%s\\n' \"$@\" > " + quoteJSON(argsFile) + "\necho a.txt\n",
	})
	dir := t.TempDir()
	ws := []domain.Workspace{{Path: dir}}
	_, err := runFind(context.Background(), ws, func() (string, error) { return dir, nil }, "*", "", math.MaxInt)
	if err != nil {
		t.Fatalf("极大 limit find 应成功: %v", err)
	}
	data, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(data)), "\n")
	for i, a := range args {
		if a == "--max-results" && i+1 < len(args) {
			if args[i+1] != strconv.Itoa(math.MaxInt) {
				t.Fatalf("--max-results 不应溢出: %q", args[i+1])
			}
		}
	}
}

// 5（Low）：rg --json / base64 解析异常须 slog.Warn，不得静默降级为 No matches found。
func TestGrepWarnsOnProtocolAnomalies(t *testing.T) {
	warnings := captureToolWarnings(t)
	fakeFindGrepToolEnv(t, map[string]string{
		"rg": `printf 'not-json\n'
printf '{"type":"match","data":{"path":{"bytes":"!!!"},"lines":{"text":"hit\\n"},"line_number":1}}\n'
`,
	})
	dir := t.TempDir()
	th := &domain.Thread{ID: "th_proto", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}}}
	r, err := Execute(context.Background(), th, "grep", `{"pattern":"hit"}`)
	if err != nil || r.IsErr || r.Output != "No matches found" {
		t.Fatalf("协议异常应优雅降级: %v %q", err, r.Output)
	}
	logged := warnings.joined()
	if !strings.Contains(logged, "json") || !strings.Contains(logged, "base64") {
		t.Fatalf("解析异常应留下 slog.Warn，实际日志 %q", logged)
	}
}

// 5（Low）：fd 非零退出但有结果时不得完全吞错，至少 slog.Warn。
func TestFindWarnsOnNonZeroExitWithResults(t *testing.T) {
	warnings := captureToolWarnings(t)
	fakeFindGrepToolEnv(t, map[string]string{
		"fd": `echo a.txt
echo "fd permission denied" >&2
exit 2
`,
	})
	dir := t.TempDir()
	th := &domain.Thread{ID: "th_fderr", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}}}
	r, err := Execute(context.Background(), th, "find", `{"pattern":"*.txt"}`)
	if err != nil || r.IsErr || !strings.Contains(r.Output, "a.txt") {
		t.Fatalf("已有结果应返回: %v %q", err, r.Output)
	}
	if !strings.Contains(warnings.joined(), "fd") || !strings.Contains(warnings.joined(), "2") {
		t.Fatalf("fd 非零退出应留下 slog.Warn，实际日志 %q", warnings.joined())
	}
}
