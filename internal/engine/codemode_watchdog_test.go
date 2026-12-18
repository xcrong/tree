package engine

import (
	"context"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/tools"
)

// 物化阶段（Export/String/异常文案）会再进 JS；看门狗若在 RunString 返回就停掉，
// getter/toString 死循环会把 turn goroutine 永久挂死。短超时下必须在期限附近返回错误。
func TestCodemodeMaterializeHangInterrupted(t *testing.T) {
	cases := []struct {
		name string
		code string
	}{
		{"getter", `return {get a(){for(;;){}}}`},
		{"toString", `return {f:()=>1, toString(){for(;;){}}}`},
		{"throwToString", `throw {toString(){for(;;){}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, th, _ := codemodeSetup(t)
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			type out struct {
				res     tools.Result
				elapsed time.Duration
			}
			ch := make(chan out, 1)
			go func() {
				start := time.Now()
				res := e.runCodemode(ctx, th.ID, codemodeArgs(t, tc.code))
				ch <- out{res: res, elapsed: time.Since(start)}
			}()
			select {
			case o := <-ch:
				if !o.res.IsErr {
					t.Fatalf("死循环应被中断报错，实际成功: %q", o.res.Output)
				}
				if o.elapsed > 5*time.Second {
					t.Fatalf("应在超时期限附近返回，实际耗时 %v", o.elapsed)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("codemode 在物化阶段挂死（看门狗已提前停止）")
			}
		})
	}
}
