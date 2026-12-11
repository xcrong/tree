package tools

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/session"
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
	th := testThread(t, session.KindWorker)
	start := time.Now()
	r, err := Execute(context.Background(), th, "exec", `{"cmd":"sleep 5","timeout":1}`)
	if err != nil {
		t.Fatalf("timeout 应回 toolresult 而非 error: %v", err)
	}
	if !r.IsErr || !strings.Contains(r.Output, "Execution timed out") {
		t.Fatalf("缺超时标记: isErr=%v %q", r.IsErr, r.Output)
	}
	if el := time.Since(start); el > 10*time.Second {
		t.Fatalf("超时未生效，耗时 %v", el)
	}
}

// TestExecInterrupt 锁定手动中断：cancel 后须 promptly 返回 Interrupted，不hang。
func TestExecInterrupt(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, session.KindWorker)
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
	if el := time.Since(start); el > 20*time.Second {
		t.Fatalf("中断未生效，耗时 %v", el)
	}
}

// TestExecBackgroundNoHang 锁定本次卡死根因：`&` 后台子孙拖住管道时，
// 前台结束后须在 WaitDelay 内返回，不等后台 30s；残留后台随整组清理。
func TestExecBackgroundNoHang(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, session.KindWorker)
	start := time.Now()
	r, err := Execute(context.Background(), th, "exec", `{"cmd":"sleep 30 & sleep 0.2; echo done","timeout":10}`)
	if err != nil {
		t.Fatalf("后台不应导致 error: %v", err)
	}
	if r.IsErr || !strings.Contains(r.Output, "done") {
		t.Fatalf("前台输出应返回: isErr=%v %q", r.IsErr, r.Output)
	}
	if el := time.Since(start); el > 20*time.Second {
		t.Fatalf("后台拖住管道，耗时 %v", el)
	}
}

// TestExecStringifiedArrayFallback 锁定本次炸点：模型把数组包成字符串时兜底拆串行。
func TestExecStringifiedArrayFallback(t *testing.T) {
	skipNoSh(t)
	th := testThread(t, session.KindWorker)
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
	th := testThread(t, session.KindWorker)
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
	th := testThread(t, session.KindWorker)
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
