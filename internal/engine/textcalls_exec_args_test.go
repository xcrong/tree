package engine

import (
	"testing"

	"github.com/xcrong/tree/internal/tools"
)

// 复现：pipe 推断 exec 只新建 map 拷 cmd/cwd，workdir/timeout/background 被静默丢弃
// （后台命令退化成前台被 60s 片段超时杀掉、workdir 跑在 Workspace 根）。
// 锁死口径：atem 已知名 / atem 推断名 / pipe 显式名 / pipe 推断名 四条路径
// 同一组参数进来，解析出的 args 逐字节一致（exec 别名统一归一成 cmd/cwd）。
func TestTextCallExecArgsPreservedAcrossPaths(t *testing.T) {
	reg := tools.NewRegistry()
	closeInvoke := "</atem:invoke" + ">"
	closeParam := "</atem:parameter" + ">"
	closeCalls := "</atem:function_calls" + ">"
	param := func(name, value string) string {
		return "<atem:parameter" + ` name="` + name + `">` + value + closeParam
	}
	wantBuild := `{"background":true,"cmd":"make build","cwd":"/repo","timeout":300}`
	cases := []struct {
		name string
		text string
		want string
	}{
		{
			name: "atem 已知名",
			text: "<atem:function_calls><atem:invoke" + ` name="exec">` +
				param("command", "make build") + param("workdir", "/repo") + param("timeout", "300") + param("background", "true") +
				closeInvoke + closeCalls,
			want: wantBuild,
		},
		{
			name: "atem 推断名",
			text: "<atem:function_calls><atem:invoke" + ` name="fn_fc8e5e00bc85">` +
				param("cmd", "make build") + param("workdir", "/repo") + param("timeout", "300") + param("background", "true") +
				closeInvoke + closeCalls,
			want: wantBuild,
		},
		{
			name: "pipe 显式名",
			text: `<|close|>tool<|sep|>fn_1<|tool|><|sep|>{"name":"exec","arguments":{"command":"make build","workdir":"/repo","timeout":300,"background":true}}`,
			want: wantBuild,
		},
		{
			name: "pipe 推断名 command",
			text: `<|close|>tool<|sep|>fn_2<|tool|><|sep|>{"command":"make build","workdir":"/repo","timeout":300,"background":true}`,
			want: wantBuild,
		},
		{
			name: "pipe 推断名 cmd+workdir",
			text: `<|close|>tool<|sep|>fn_3<|tool|><|sep|>{"cmd":"git status","workdir":"/repo","timeout":300,"background":true}`,
			want: `{"background":true,"cmd":"git status","cwd":"/repo","timeout":300}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseTextToolCalls(tc.text, reg)
			if len(got) != 1 {
				t.Fatalf("应回捞 1 个，实际 %+v", got)
			}
			if got[0].Name != "exec" {
				t.Fatalf("应解析成 exec，实际 %q", got[0].Name)
			}
			if got[0].Args != tc.want {
				t.Fatalf("args 应与其它路径一致保留全部参数\n got: %s\nwant: %s", got[0].Args, tc.want)
			}
		})
	}
}

// 复现：pipe 推断 grep 手挑 pattern/path/limit 三个键，schema 里的 context 被静默丢弃
// （model 要的上下文行数没了，且文本形态的 limit/context 未经 schema 强转）。
// 与 exec 推断分支同一口径：整块交给 coercePipeArgs。
func TestTextCallGrepInferencePreservesContext(t *testing.T) {
	reg := tools.NewRegistry()
	text := `<|close|>tool<|sep|>fn_1<|tool|><|sep|>{"pattern":"needle","path":"src","limit":"20","context":"3"}`
	got := ParseTextToolCalls(text, reg)
	if len(got) != 1 {
		t.Fatalf("应回捞 1 个，实际 %+v", got)
	}
	if got[0].Name != "grep" {
		t.Fatalf("应解析成 grep，实际 %q", got[0].Name)
	}
	want := `{"context":3,"limit":20,"path":"src","pattern":"needle"}`
	if got[0].Args != want {
		t.Fatalf("grep 推断应保留 context 并按 schema 强转 limit/context\n got: %s\nwant: %s", got[0].Args, want)
	}
}
