package prompt

import (
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

func TestParseSlash(t *testing.T) {
	cases := []struct {
		in   string
		name string
		args string
		ok   bool
		why  string
	}{
		{in: "/audit", name: "audit", ok: true},
		{in: "  /audit  ", name: "audit", ok: true},
		{in: "/audit  foo bar ", name: "audit", args: "foo bar", ok: true},
		{in: "/compact soft", name: "compact", args: "soft", ok: true},
		{in: "/release\n说明", name: "release", args: "说明", ok: true},
		{in: "/home/xxxx/code/pipeline\n你好", why: "绝对路径开头不是斜杠命令"},
		{in: "/usr/bin/env python", why: "路径里的 / 后紧跟名字，不能当命令名"},
		{in: "/a//b", why: "名字后非空白"},
		{in: "/", why: "空名字"},
		{in: "/ 空白", why: "空名字"},
		{in: "//x", why: "空名字"},
		{in: "/新建", why: "非 ASCII 名字"},
		{in: "无斜杠", why: "不以 / 开头"},
	}
	for _, c := range cases {
		name, args, ok := ParseSlash(c.in)
		if ok != c.ok || name != c.name || args != c.args {
			t.Fatalf("ParseSlash(%q) = (%q, %q, %v), want (%q, %q, %v)  // %s", c.in, name, args, ok, c.name, c.args, c.ok, c.why)
		}
	}
}

// 用户消息以绝对路径开头时要原样发送，不能报 Unknown slash command /home。
func TestExpandSlashIgnoresAbsolutePath(t *testing.T) {
	ws := []domain.Workspace{{Path: t.TempDir()}}
	text := "/home/xxxx/code/pipeline\n你看，前端点击打开文件，绝对路径应该也检测"
	expanded, name, ok, err := ExpandSlash(ws, text)
	if err != nil || ok || expanded != "" || name != "" {
		t.Fatalf("ExpandSlash = (%q, %q, %v, %v), want 原样不展开", expanded, name, ok, err)
	}
}

func TestExpandSlashUnknownCommandStillErrors(t *testing.T) {
	ws := []domain.Workspace{{Path: t.TempDir()}}
	if _, _, _, err := ExpandSlash(ws, "/nope 参数"); err == nil {
		t.Fatal("未知斜杠命令应报错")
	}
}
