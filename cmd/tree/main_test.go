package main

import (
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/providers"
)

// TestOpenBrowserCmdReapsChild 锁托盘 zombie 缺陷：菜单「打开 UI」反复拉起短命子进程，
// 只 Start 不 Wait 会让子进程退出后一直留在进程表。
func TestOpenBrowserCmdReapsChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("用 sh 构造短命子进程，仅测 Unix")
	}
	done := make(chan error, 1)
	cmd := exec.Command("sh", "-c", "exit 0")
	if err := openBrowserCmd(cmd, func(err error) { done <- err }); err != nil {
		t.Fatalf("start 失败: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("子进程正常退出却报 Wait 错误: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("子进程退出后未被 Wait 回收（会残留 zombie）")
	}
}

// TestBrowserOpenCommand 守 issue #8：Windows 不得再走 rundll32 url.dll,FileOpenProtocol
// （新版 Windows 该入口不存在，弹 RunDLL 错误框且浏览器打不开），改 cmd /c start。
func TestBrowserOpenCommand(t *testing.T) {
	url := "http://127.0.0.1:3417"
	if name, args := browserOpenCommand("darwin", url); name != "open" || len(args) != 1 || args[0] != url {
		t.Fatalf("darwin 应为 open <url>，实际 %q %v", name, args)
	}
	name, args := browserOpenCommand("windows", url)
	if name != "cmd" || len(args) != 4 || args[0] != "/c" || args[1] != "start" || args[3] != url {
		t.Fatalf("windows 应为 cmd /c start \"\" <url>，实际 %q %v", name, args)
	}
	if name, args := browserOpenCommand("linux", url); name != "xdg-open" || len(args) != 1 || args[0] != url {
		t.Fatalf("linux 应为 xdg-open <url>，实际 %q %v", name, args)
	}
}

// TestInitialProviderDegradesWithoutUsableProvider 守 issue #6：无可用供应商不得阻塞启动。
// 空列表与构建失败都应降级为 nil provider + 空 current（引擎发消息时报无 provider），
// 让服务照常起来、用户进设置页补配；健康配置则正常选中构建。
func TestInitialProviderDegradesWithoutUsableProvider(t *testing.T) {
	if p, id, model := initialProvider(nil, ""); p != nil || id != "" || model != "" {
		t.Fatalf("空列表应降级 nil/空/空，实际 p=%v id=%q model=%q", p, id, model)
	}
	broken := []providers.CustomProvider{{
		ID: "a", Kind: providers.KindChat, BaseURL: "http://x", Model: "m1",
		ModelProfiles: []providers.ModelProfile{{ID: "m1"}},
	}}
	if p, id, model := initialProvider(broken, "a"); p != nil || id != "" || model != "" {
		t.Fatalf("构建失败应降级 nil/空/空，实际 p=%v id=%q model=%q", p, id, model)
	}
	ok := []providers.CustomProvider{{
		ID: "a", Kind: providers.KindChat, BaseURL: "http://x", APIKey: "k", Model: "m1",
		ModelProfiles: []providers.ModelProfile{{ID: "m1"}},
	}}
	if p, id, model := initialProvider(ok, "a"); p == nil || id != "a" || model != "m1" {
		t.Fatalf("健康配置应正常构建，实际 p=%v id=%q model=%q", p, id, model)
	}
}

// TestKindDefaultsByThreadKindPreservesThinkingEffort 守冷启动回归：
// 曾手写循环只拷 Provider/Model、漏 ThinkingEffort，重启后新 spawn 的
// SubThread 思考强度回落父 Thread 值（设置页仍显示 xhigh，引擎为空静默漂移）。
func TestKindDefaultsByThreadKindPreservesThinkingEffort(t *testing.T) {
	in := map[string]providers.ProviderRef{
		"worker":   {Provider: "a", Model: "wm", ThinkingEffort: "xhigh"},
		"explorer": {Provider: "b", Model: "sm", ThinkingEffort: ""},
		"reviewer": {Provider: "a", Model: "rm", ThinkingEffort: "low"},
	}
	want := map[domain.ThreadKind]providers.ProviderRef{
		domain.KindWorker:   {Provider: "a", Model: "wm", ThinkingEffort: "xhigh"},
		domain.KindExplorer: {Provider: "b", Model: "sm", ThinkingEffort: ""},
		domain.KindReviewer: {Provider: "a", Model: "rm", ThinkingEffort: "low"},
	}
	got := providers.KindDefaultsByThreadKind(in)
	if len(got) != len(want) {
		t.Fatalf("len(got)=%d want %d: got=%v", len(got), len(want), got)
	}
	for k, w := range want {
		if g := got[k]; g != w {
			t.Errorf("kind %s: got %+v want %+v", k, g, w)
		}
	}
	if n := len(providers.KindDefaultsByThreadKind(nil)); n != 0 {
		t.Errorf("KindDefaultsByThreadKind(nil) len=%d want 0", n)
	}
}
