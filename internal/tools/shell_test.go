package tools

import (
	"context"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
)

func skipNoSh(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("exec shell tests need sh")
	}
}

// TestExecSingleTimeout 锁定单条超时：sleep 远超 timeout 时须按 timeout 返回，不hang。
func TestExecSingleTimeout(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, domain.KindWorker)
	start := time.Now()
	r, err := Execute(context.Background(), th, "exec", `{"cmd":"sleep 5","timeout":1}`)
	if err != nil {
		t.Fatalf("timeout 应回 toolresult 而非 error: %v", err)
	}
	if !r.IsErr || !strings.Contains(r.Output, "Execution timed out") {
		t.Fatalf("缺超时标记: isErr=%v %q", r.IsErr, r.Output)
	}
	if !strings.Contains(r.Output, "timeout=1s") || !strings.Contains(r.Output, "no output") {
		t.Fatalf("超时尾注缺 budget/no output: %q", r.Output)
	}
	if !regexp.MustCompile(`elapsed=1(\.[0-9]+)?s`).MatchString(r.Output) {
		t.Fatalf("超时尾注 elapsed 量级不对: %q", r.Output)
	}
	if el := time.Since(start); el > 10*time.Second {
		t.Fatalf("超时未生效，耗时 %v", el)
	}
}

// TestExecInterrupt 锁定手动中断：cancel 后须 promptly 返回 Interrupted，不hang。
func TestExecInterrupt(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, domain.KindWorker)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	r, err := Execute(ctx, th, "exec", `{"cmd":"sleep 30","timeout":60}`)
	if err != nil {
		t.Fatalf("中断应回 toolresult 而非 error: %v", err)
	}
	if !r.IsErr || !strings.Contains(r.Output, "Interrupted") {
		t.Fatalf("缺中断标记: isErr=%v %q", r.IsErr, r.Output)
	}
	if !strings.Contains(r.Output, "elapsed=") || !strings.Contains(r.Output, "no output") {
		t.Fatalf("中断尾注缺 elapsed/no output: %q", r.Output)
	}
	if el := time.Since(start); el > 20*time.Second {
		t.Fatalf("中断未生效，耗时 %v", el)
	}
}

// TestExecBackgroundNoHang 锁定本次卡死根因：`&` 后台子孙拖住管道时，
// 前台结束后须在 WaitDelay 内返回，不等后台 30s；残留后台随整组清理。
func TestExecBackgroundNoHang(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, domain.KindWorker)
	start := time.Now()
	r, err := Execute(context.Background(), th, "exec", `{"cmd":"sleep 30 & sleep 0.2; echo done","timeout":10}`)
	if err != nil {
		t.Fatalf("后台不应导致 error: %v", err)
	}
	if r.IsErr || !strings.Contains(r.Output, "done") {
		t.Fatalf("前台输出应返回: isErr=%v %q", r.IsErr, r.Output)
	}
	if strings.Contains(r.Output, "[exit 0]") {
		t.Fatalf("单条成功不应带 [exit 0] 尾注: %q", r.Output)
	}
	if el := time.Since(start); el > 20*time.Second {
		t.Fatalf("后台拖住管道，耗时 %v", el)
	}
}

// TestExecStringifiedArrayFallback 锁定本次炸点：模型把数组包成字符串时兜底拆串行。
func TestExecStringifiedArrayFallback(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, domain.KindWorker)
	r, err := Execute(context.Background(), th, "exec", `{"cmd":"[\"echo a\",\"echo b\"]","timeout":5}`)
	if err != nil {
		t.Fatalf("字符串化数组应兜底成功: %v", err)
	}
	if r.IsErr {
		t.Fatalf("兜底后全成功不应 IsErr: %q", r.Output)
	}
	for _, want := range []string{"$ echo a", "a", "$ echo b", "b", "[exit 0]"} {
		if !strings.Contains(r.Output, want) {
			t.Fatalf("缺 %q: %q", want, r.Output)
		}
	}
}

// TestExecArraySerial 锁定 string[] 串行：同 cwd 挨个跑，全成功 IsErr=false。
func TestExecArraySerial(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, domain.KindWorker)
	r, err := Execute(context.Background(), th, "exec", `{"cmd":["echo a","echo b"],"timeout":5}`)
	if err != nil {
		t.Fatalf("数组应成功: %v", err)
	}
	if r.IsErr {
		t.Fatalf("全成功不应 IsErr: %q", r.Output)
	}
	for _, want := range []string{"$ echo a", "a", "$ echo b", "b", "[exit 0]"} {
		if !strings.Contains(r.Output, want) {
			t.Fatalf("缺 %q: %q", want, r.Output)
		}
	}
}

// TestExecArrayContinuesAfterFailure 锁定数组失败语义：非零退出继续往下跑，整体 IsErr。
func TestExecArrayContinuesAfterFailure(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, domain.KindWorker)
	r, err := Execute(context.Background(), th, "exec", `{"cmd":["false","echo after"],"timeout":5}`)
	if err != nil {
		t.Fatalf("数组失败应回 toolresult: %v", err)
	}
	if !r.IsErr {
		t.Fatalf("有失败整体应 IsErr: %q", r.Output)
	}
	for _, want := range []string{"[exit 1]", "after"} {
		if !strings.Contains(r.Output, want) {
			t.Fatalf("缺 %q: %q", want, r.Output)
		}
	}
}

// TestExecSingleNonZeroExit 锁定单条非零退出尾注：带 [exit N] + 命令回显（单条 cmd 没有
// `$ cmd` 前缀，只回一个 [exit 1] 时模型看不出是哪条命令，也分不清无匹配与崩溃）。
func TestExecSingleNonZeroExit(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, domain.KindWorker)
	r, err := Execute(context.Background(), th, "exec", `{"cmd":"echo oops; exit 3","timeout":5}`)
	if err != nil {
		t.Fatalf("非零退出应回 toolresult: %v", err)
	}
	if !r.IsErr || !strings.Contains(r.Output, "oops") || !strings.Contains(r.Output, "[exit 3]") || !strings.Contains(r.Output, "$ echo oops; exit 3") {
		t.Fatalf("单条非零尾注不对: isErr=%v %q", r.IsErr, r.Output)
	}
	r, err = Execute(context.Background(), th, "exec", `{"cmd":"exit 7","timeout":5}`)
	if err != nil {
		t.Fatalf("非零退出应回 toolresult: %v", err)
	}
	if !r.IsErr || r.Output != "[exit 7] $ exit 7" {
		t.Fatalf("空输出非零 Output 应恰为 [exit 7] + 命令回显: isErr=%v %q", r.IsErr, r.Output)
	}
}

// TestExecSingleTimeoutPartialOutput 锁定单条超时部分输出：尾注须区分已有输出。
func TestExecSingleTimeoutPartialOutput(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, domain.KindWorker)
	r, err := Execute(context.Background(), th, "exec", `{"cmd":"echo hi; sleep 5","timeout":1}`)
	if err != nil {
		t.Fatalf("超时应回 toolresult 而非 error: %v", err)
	}
	if !r.IsErr || !strings.Contains(r.Output, "hi") || !strings.Contains(r.Output, "timeout=1s") || !strings.Contains(r.Output, "output above is partial") {
		t.Fatalf("超时部分输出尾注不对: isErr=%v %q", r.IsErr, r.Output)
	}
	if strings.Contains(r.Output, "no output") {
		t.Fatalf("已有输出不应称 no output: %q", r.Output)
	}
}

// TestExecSignalDeath 锁定信号死亡尾注：须区别于正常非零退出。
func TestExecSignalDeath(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, domain.KindWorker)
	r, err := Execute(context.Background(), th, "exec", `{"cmd":"kill -TERM $$","timeout":5}`)
	if err != nil {
		t.Fatalf("信号死亡应回 toolresult: %v", err)
	}
	if !r.IsErr || !strings.Contains(r.Output, "[killed by signal: terminated]") {
		t.Fatalf("信号死亡尾注不对: isErr=%v %q", r.IsErr, r.Output)
	}
}

// TestExecArrayTimeoutSkipsRemaining 锁定数组超时熔断：须交代未跑命令数。
func TestExecArrayTimeoutSkipsRemaining(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, domain.KindWorker)
	r, err := Execute(context.Background(), th, "exec", `{"cmd":["echo a","sleep 5","echo never"],"timeout":1}`)
	if err != nil {
		t.Fatalf("数组超时应回 toolresult: %v", err)
	}
	if !r.IsErr {
		t.Fatalf("数组超时应 IsErr: %q", r.Output)
	}
	for _, want := range []string{"$ echo a", "[exit 0]", "timeout=1s", "skipped 1 command(s) not run"} {
		if !strings.Contains(r.Output, want) {
			t.Fatalf("缺 %q: %q", want, r.Output)
		}
	}
	if strings.Contains(r.Output, "never") {
		t.Fatalf("熔断后命令不应执行: %q", r.Output)
	}
}

// TestExecArrayInterruptSkipsRemaining 锁定数组段内中断熔断：须交代未跑命令数。
func TestExecArrayInterruptSkipsRemaining(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, domain.KindWorker)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	r, err := Execute(ctx, th, "exec", `{"cmd":["sleep 5","echo x","echo y"],"timeout":60}`)
	if err != nil {
		t.Fatalf("数组中断应回 toolresult: %v", err)
	}
	if !r.IsErr || !strings.Contains(r.Output, "Interrupted") || !strings.Contains(r.Output, "skipped 2 command(s) not run") {
		t.Fatalf("数组中断尾注不对: isErr=%v %q", r.IsErr, r.Output)
	}
	if strings.Contains(r.Output, "$ echo x") {
		t.Fatalf("熔断后命令段不应出现: %q", r.Output)
	}
}
