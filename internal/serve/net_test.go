package serve

import "testing"

// TestExposedBindRequiresAllowRemote 锁 --addr 的暴露面：服务没有任何鉴权（谁连上谁就能读写文件、
// 跑命令），故监听非本机地址必须是显式知情选择（--allow-remote），默认直接拒启。
func TestExposedBindRequiresAllowRemote(t *testing.T) {
	cases := []struct {
		addr        string
		allowRemote bool
		wantErr     bool
	}{
		{addr: "127.0.0.1:3417"},
		{addr: "localhost:3417"},
		{addr: "[::1]:3417"},
		{addr: ":3417", wantErr: true},
		{addr: "0.0.0.0:3417", wantErr: true},
		{addr: "[::]:3417", wantErr: true},
		{addr: "192.168.1.5:3417", wantErr: true},
		{addr: ":3417", allowRemote: true},
		{addr: "0.0.0.0:3417", allowRemote: true},
	}
	for _, c := range cases {
		err := CheckLoopbackOnly(c.addr, c.allowRemote)
		if (err != nil) != c.wantErr {
			t.Fatalf("CheckLoopbackOnly(%q, allowRemote=%v) err=%v，wantErr=%v", c.addr, c.allowRemote, err, c.wantErr)
		}
	}
}
