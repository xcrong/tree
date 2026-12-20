package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

func testThread(t *testing.T, kind domain.ThreadKind) *domain.Thread {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &domain.Thread{
		ID: "th_1", Kind: kind, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}},
	}
}

func testSubThread(t *testing.T, kind domain.ThreadKind) *domain.SubThread {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &domain.SubThread{
		ID: "th_2", ParentThreadID: "th_1", Kind: kind, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}},
	}
}

// 全工种四工具直跑（无审批门控），Thread与SubThread双口径。
func TestAllKindsAllTools(t *testing.T) {
	for _, k := range []domain.ThreadKind{domain.KindWorker, domain.KindScout, domain.KindReviewer} {
		th := testThread(t, k)
		r, err := Execute(context.Background(), th, "read", `{"path":"a.txt"}`)
		if err != nil || r.Output != "hello" {
			t.Fatalf("%s read 失败: %v %q", k, err, r.Output)
		}
		r, err = Execute(context.Background(), th, "list", `{"path":"."}`)
		if err != nil || !strings.Contains(r.Output, "a.txt") {
			t.Fatalf("%s list 失败: %v %q", k, err, r.Output)
		}
		r, err = Execute(context.Background(), th, "exec", `{"cmd":"echo hi"}`)
		if err != nil || !strings.Contains(r.Output, "hi") {
			t.Fatalf("%s exec 应直跑: %v %q", k, err, r.Output)
		}
		r, err = Execute(context.Background(), th, "write", `{"path":"sub/b.txt","content":"wrote"}`)
		if err != nil {
			t.Fatalf("%s write 应直跑: %v", k, err)
		}
		data, rerr := os.ReadFile(r.Output)
		if rerr != nil || string(data) != "wrote" {
			t.Fatalf("%s write 落盘错误: %v %q", k, rerr, data)
		}
		st := testSubThread(t, k)
		r, err = ExecuteSubThread(context.Background(), st, "read", `{"path":"a.txt"}`)
		if err != nil || r.Output != "hello" {
			t.Fatalf("SubThread %s read 失败: %v %q", k, err, r.Output)
		}
	}
}

// Scope 新口径（用户拍板，对齐 pi）：工具跑在启动用户 OS 权限上，不做路径沙箱。
// read/write/list/edit/grep/exec 内外皆允许，以 OS 权限为准，不设路径禁区。
func TestPathNoRestriction(t *testing.T) {
	th := testThread(t, domain.KindWorker)
	ctx := context.Background()
	// 读仓外允许：另起目录落盘，跨仓读应成功。
	crossDir := t.TempDir()
	crossFile := filepath.Join(crossDir, "cross.txt")
	if err := os.WriteFile(crossFile, []byte("cross"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r, err := Execute(ctx, th, "read", `{"path":`+quoteJSON(crossFile)+`}`); err != nil || r.Output != "cross" {
		t.Fatalf("跨仓读应允许: %v %q", err, r.Output)
	}
	if r, err := Execute(ctx, th, "list", `{"path":`+quoteJSON(crossDir)+`}`); err != nil || !strings.Contains(r.Output, "cross.txt") {
		t.Fatalf("跨仓 list 应允许: %v %q", err, r.Output)
	}
	// 写 /tmp 允许（t.TempDir 即 os.TempDir 之下）。
	tmpWrite := filepath.Join(t.TempDir(), "tree-tmp-allow.txt")
	if _, err := Execute(ctx, th, "write", `{"path":`+quoteJSON(tmpWrite)+`,"content":"x"}`); err != nil {
		t.Fatalf("写 /tmp 应允许: %v", err)
	}
	// 写仓外允许：另起目录（与 Workspace 无交集）写应成功并落盘。
	outsideDir := t.TempDir()
	outsideWrite := filepath.Join(outsideDir, "tree-outside-allow.txt")
	if r, err := Execute(ctx, th, "write", `{"path":`+quoteJSON(outsideWrite)+`,"content":"x"}`); err != nil || r.IsErr {
		t.Fatalf("仓外写应允许: %v %q", err, r.Output)
	}
	if data, err := os.ReadFile(outsideWrite); err != nil || string(data) != "x" {
		t.Fatalf("仓外写应落盘: %v %q", err, data)
	}
	// 仓外 edit 允许。
	if _, err := Execute(ctx, th, "edit", `{"path":`+quoteJSON(outsideWrite)+`,"oldString":"x","newString":"y"}`); err != nil {
		t.Fatalf("仓外 edit 应允许: %v", err)
	}
	if data, err := os.ReadFile(outsideWrite); err != nil || string(data) != "y" {
		t.Fatalf("仓外 edit 应落盘: %v %q", err, data)
	}
	st := testSubThread(t, domain.KindWorker)
	if r, err := ExecuteSubThread(ctx, st, "read", `{"path":`+quoteJSON(crossFile)+`}`); err != nil || r.Output != "cross" {
		t.Fatalf("SubThread跨仓读应允许: %v %q", err, r.Output)
	}
	subOutside := filepath.Join(t.TempDir(), "sub-outside.txt")
	if _, err := ExecuteSubThread(ctx, st, "write", `{"path":`+quoteJSON(subOutside)+`,"content":"y"}`); err != nil {
		t.Fatalf("SubThread仓外写应允许: %v", err)
	}
}

func quoteJSON(s string) string {
	bs, _ := json.Marshal(s)
	return string(bs)
}

// TestEditTool 覆盖 edit 最小行为：单匹配成功改盘且回小 diff、0匹配报错、
// 多匹配默认拒绝（须补上下文或开 replaceAll）、replaceAll 全换成功、
// 空 oldString 报错、文件不存在报错（提示用 write 新建）。
func TestEditTool(t *testing.T) {
	ctx := context.Background()
	newThreadWith := func(content string) (*domain.Thread, string) {
		t.Helper()
		dir := t.TempDir()
		p := filepath.Join(dir, "f.txt")
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return &domain.Thread{
			ID: "th_1", Kind: domain.KindWorker, Status: domain.StatusRunning,
			Workspaces: []domain.Workspace{{Path: dir}},
		}, p
	}
	call := func(th *domain.Thread, oldString, newString, extra string) (Result, error) {
		t.Helper()
		args := `{"path":"f.txt","oldString":` + quoteJSON(oldString) + `,"newString":` + quoteJSON(newString) + extra + `}`
		return Execute(ctx, th, "edit", args)
	}
	readBack := func(p string) string {
		t.Helper()
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	// 单匹配成功：落盘 + 首行计数 + 小 diff 前缀。
	th, p := newThreadWith("a\nb\nc\nd\ne\nf\ng\n")
	r, err := call(th, "b", "B", "")
	if err != nil {
		t.Fatalf("单匹配 edit 应成功: %v", err)
	}
	if readBack(p) != "a\nB\nc\nd\ne\nf\ng\n" {
		t.Fatalf("落盘错误: %q", readBack(p))
	}
	if !strings.HasPrefix(r.Output, "edit "+p+" (1 spot(s))\n") {
		t.Fatalf("首行应为 edit abs (1处)：%q", r.Output)
	}
	for _, want := range []string{"- b\n", "+ B\n", "  a\n", "  c\n"} {
		if !strings.Contains(r.Output, want) {
			t.Fatalf("diff 缺 %q：%q", want, r.Output)
		}
	}

	// 0匹配报错。
	th, _ = newThreadWith("hello\n")
	if r, err := call(th, "zzz", "y", ""); err == nil || !strings.Contains(err.Error(), "oldString not found") {
		t.Fatalf("0匹配应报未找到 oldString: %v %q", err, r.Output)
	}

	// 多匹配无 replaceAll 报错。
	th, _ = newThreadWith("x\nx\n")
	if r, err := call(th, "x", "y", ""); err == nil || !strings.Contains(err.Error(), "Matched 2 spots") || !strings.Contains(err.Error(), "replaceAll") {
		t.Fatalf("多匹配应报匹配数+replaceAll: %v %q", err, r.Output)
	}

	// 有 replaceAll 全换成功。
	th, p = newThreadWith("x\nx\n")
	r, err = call(th, "x", "y", `,"replaceAll":true`)
	if err != nil {
		t.Fatalf("replaceAll 应成功: %v", err)
	}
	if readBack(p) != "y\ny\n" {
		t.Fatalf("全换落盘错误: %q", readBack(p))
	}
	if !strings.Contains(r.Output, "(2 spot(s))") {
		t.Fatalf("全换首行应记 2处：%q", r.Output)
	}

	// 空 oldString 报错。
	th, _ = newThreadWith("hello\n")
	if r, err := call(th, "", "y", ""); err == nil || !strings.Contains(err.Error(), "oldString") {
		t.Fatalf("空 oldString 应报错: %v %q", err, r.Output)
	}

	// 文件不存在报错，提示用 write 新建。
	th, _ = newThreadWith("hello\n")
	if r, err := Execute(ctx, th, "edit", `{"path":"nope.txt","oldString":"a","newString":"b"}`); err == nil || !strings.Contains(err.Error(), "write") {
		t.Fatalf("不存在文件应提示用 write 新建: %v %q", err, r.Output)
	}
}

// TestReadPagination 覆盖 read 分页：小文件行为不变、大文件 limit 截断、
// offset 为 1-based；越界回空+提示不报错、负数钳 1、非 number 报错、上限 2000 钳制、64KB 兜底。
func TestReadPagination(t *testing.T) {
	ctx := context.Background()
	newBigThread := func(n int) *domain.Thread {
		t.Helper()
		dir := t.TempDir()
		var sb strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&sb, "line%02d\n", i)
		}
		if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(sb.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return &domain.Thread{
			ID: "th_1", Kind: domain.KindWorker, Status: domain.StatusRunning,
			Workspaces: []domain.Workspace{{Path: dir}},
		}
	}

	// 小文件不传 offset/limit：原样返回，无截断标记。
	th := newBigThread(20)
	raw, _ := os.ReadFile(filepath.Join(th.Workspaces[0].Path, "big.txt"))
	r, err := Execute(ctx, th, "read", `{"path":"big.txt"}`)
	if err != nil || r.Output != string(raw) {
		t.Fatalf("小文件应原样返回: %v %q", err, r.Output)
	}
	if strings.Contains(r.Output, "[Truncated") {
		t.Fatalf("小文件不应带截断标记: %q", r.Output)
	}

	// 大文件 limit=10：只回 10 行 + 截断提示。
	r, err = Execute(ctx, th, "read", `{"path":"big.txt","offset":1,"limit":10}`)
	if err != nil {
		t.Fatalf("分页 read 应成功: %v", err)
	}
	if !strings.Contains(r.Output, "Truncated") {
		t.Fatalf("缺截断提示: %q", r.Output)
	}
	if !strings.Contains(r.Output, "line09") || strings.Contains(r.Output, "line10") {
		t.Fatalf("应只示 1-10 行: %q", r.Output)
	}

	// 中段分页。
	r, err = Execute(ctx, th, "read", `{"path":"big.txt","offset":6,"limit":5}`)
	if err != nil {
		t.Fatalf("中段分页应成功: %v", err)
	}
	if !strings.Contains(r.Output, "Truncated") {
		t.Fatalf("中段缺截断提示: %q", r.Output)
	}
	if !strings.Contains(r.Output, "line05") || !strings.Contains(r.Output, "line09") {
		t.Fatalf("中段应含 line05-line09 行: %q", r.Output)
	}
	if strings.Contains(r.Output, "line04") || strings.Contains(r.Output, "line10") {
		t.Fatalf("中段不应含界外行: %q", r.Output)
	}

	// offset 越界：回空 + 提示，不报错。
	r, err = Execute(ctx, th, "read", `{"path":"big.txt","offset":100,"limit":10}`)
	if err != nil || r.IsErr {
		t.Fatalf("越界 offset 不应报错: %v %q", err, r.Output)
	}
	if !strings.Contains(r.Output, "Truncated") {
		t.Fatalf("越界应回空+提示: %q", r.Output)
	}

	// 负数钳 1：offset=-5 视同 1。
	r, err = Execute(ctx, th, "read", `{"path":"big.txt","offset":-5,"limit":5}`)
	if err != nil || !strings.Contains(r.Output, "line00") {
		t.Fatalf("负 offset 应钳 1: %v %q", err, r.Output)
	}

	// 到场非 number 报错。
	if r, err := Execute(ctx, th, "read", `{"path":"big.txt","offset":"bad"}`); err == nil || !strings.Contains(err.Error(), "needs a number") {
		t.Fatalf("offset 非 number 应报错: %v %q", err, r.Output)
	}
	if r, err := Execute(ctx, th, "read", `{"path":"big.txt","limit":true}`); err == nil || !strings.Contains(err.Error(), "needs a number") {
		t.Fatalf("limit 非 number 应报错: %v %q", err, r.Output)
	}

	// 上限 2000 钳制（与回主上下文的 ToolOutputMaxLines 一致）：6000 行取 limit=10000 只示 2000。
	thBig := newBigThread(6000)
	r, err = Execute(ctx, thBig, "read", `{"path":"big.txt","offset":1,"limit":10000}`)
	if err != nil {
		t.Fatalf("大 limit 应钳制不断言错: %v", err)
	}
	if !strings.Contains(r.Output, "[Truncated: 6000 lines total, showing 1-2000]") {
		t.Fatalf("上限应钳 2000: %q", r.Output[len(r.Output)-200:])
	}

	// 64KB 兜底：超大单行截一次。
	dir := t.TempDir()
	huge := strings.Repeat("x", 70000)
	if err := os.WriteFile(filepath.Join(dir, "huge.txt"), []byte(huge), 0o644); err != nil {
		t.Fatal(err)
	}
	thHuge := &domain.Thread{
		ID: "th_1", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir}},
	}
	r, err = Execute(ctx, thHuge, "read", `{"path":"huge.txt"}`)
	if err != nil {
		t.Fatalf("超大单行应成功: %v", err)
	}
	if !strings.Contains(r.Output, "over 64KB") {
		t.Fatalf("超大单行应 64KB 兜底: 长度 %d", len(r.Output))
	}
	if len(r.Output) > 64<<10+100 {
		t.Fatalf("兜底后仍超限: %d", len(r.Output))
	}
}

// TestListDirSuffix 覆盖 list 目录标记：目录带 /，文件不带，保持一行一个。
func TestListDirSuffix(t *testing.T) {
	th := testThread(t, domain.KindWorker)
	r, err := Execute(context.Background(), th, "list", `{"path":"."}`)
	if err != nil {
		t.Fatalf("list 应成功: %v", err)
	}
	if !strings.Contains(r.Output, "sub/\n") {
		t.Fatalf("目录应带/后缀: %q", r.Output)
	}
	if strings.Contains(r.Output, "sub\n") && !strings.Contains(r.Output, "sub/\n") {
		t.Fatalf("目录缺/后缀: %q", r.Output)
	}
	if !strings.Contains(r.Output, "a.txt\n") {
		t.Fatalf("文件应原样一行一个: %q", r.Output)
	}
	if strings.Contains(r.Output, "a.txt/\n") {
		t.Fatalf("文件不应带/: %q", r.Output)
	}
}

// TestGrepTool 覆盖 grep 最小行为：纯读只读可用、跨仓跟读、非法正则 IsErr、
// limit 截断提示、跳过 .git/node_modules/二进制、越界文件跳过不炸批。
func TestGrepTool(t *testing.T) {
	ctx := context.Background()
	newGrepThread := func() (*domain.Thread, string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello foo\nsecond foo line\nnope\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return &domain.Thread{
			ID: "th_1", Kind: domain.KindWorker, Status: domain.StatusRunning,
			Workspaces: []domain.Workspace{{Path: dir}},
		}, dir
	}

	// 基本匹配：path:行:文本，命中两条。
	th, dir := newGrepThread()
	r, err := Execute(ctx, th, "grep", `{"pattern":"foo"}`)
	if err != nil || r.IsErr {
		t.Fatalf("grep 应成功: %v %q", err, r.Output)
	}
	if !strings.Contains(r.Output, "a.txt:1:hello foo") || !strings.Contains(r.Output, "a.txt:2:second foo line") {
		t.Fatalf("缺命中行: %q", r.Output)
	}
	if strings.Contains(r.Output, "nope") {
		t.Fatalf("不应含非命中行: %q", r.Output)
	}

	// 只读 Workspace 纯读可用，Thread/SubThread 双口径。
	ro := &domain.Thread{
		ID: "th_1", Kind: domain.KindScout, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir, ReadOnly: true}},
	}
	if r, err := Execute(ctx, ro, "grep", `{"pattern":"foo"}`); err != nil || !strings.Contains(r.Output, "a.txt:1:") {
		t.Fatalf("只读 grep 应成功: %v %q", err, r.Output)
	}
	roSub := &domain.SubThread{
		ID: "th_2", ParentThreadID: "th_1", Kind: domain.KindScout, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir, ReadOnly: true}},
	}
	if r, err := ExecuteSubThread(ctx, roSub, "grep", `{"pattern":"foo"}`); err != nil || !strings.Contains(r.Output, "a.txt:1:") {
		t.Fatalf("只读 SubThread grep 应成功: %v %q", err, r.Output)
	}

	// 跨仓 path 允许（纯读全放开）：仓外文件命中应回。
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("foo outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r, err := Execute(ctx, th, "grep", `{"pattern":"foo","path":`+quoteJSON(outside)+`}`); err != nil || r.IsErr || !strings.Contains(r.Output, "outside.txt:1:foo outside") {
		t.Fatalf("跨仓 grep 应允许: %v %q", err, r.Output)
	}

	// 非法正则直接 IsErr。
	if r, err := Execute(ctx, th, "grep", `{"pattern":"[bad"}`); err == nil || !r.IsErr {
		t.Fatalf("非法正则应 IsErr: %v %q", err, r.Output)
	}

	// limit 截断提示：60 条取 10 条。
	manyDir := t.TempDir()
	var sb strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&sb, "hit %d\n", i)
	}
	if err := os.WriteFile(filepath.Join(manyDir, "m.txt"), []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	manyTh := &domain.Thread{
		ID: "th_1", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: manyDir}},
	}
	r, err = Execute(ctx, manyTh, "grep", `{"pattern":"hit","limit":10}`)
	if err != nil || r.IsErr {
		t.Fatalf("limit grep 应成功: %v %q", err, r.Output)
	}
	if got := strings.Count(r.Output, "m.txt:"); got != 10 {
		t.Fatalf("应示 10 条，实 %d: %q", got, r.Output)
	}
	if !strings.Contains(r.Output, "Truncated") || !strings.Contains(r.Output, "first 10") {
		t.Fatalf("缺截断提示: %q", r.Output)
	}

	// 跳过 .git/node_modules/二进制：命中只来自普通文件。
	skipDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(skipDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(skipDir, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skipDir, ".git", "x.txt"), []byte("skipme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skipDir, "node_modules", "y.txt"), []byte("skipme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skipDir, "bin.dat"), []byte{'a', 0, 'b', '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skipDir, "ok.txt"), []byte("skipme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skipTh := &domain.Thread{
		ID: "th_1", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: skipDir}},
	}
	r, err = Execute(ctx, skipTh, "grep", `{"pattern":"skipme"}`)
	if err != nil || r.IsErr {
		t.Fatalf("跳过 grep 应成功: %v %q", err, r.Output)
	}
	if !strings.Contains(r.Output, "ok.txt:1:skipme") {
		t.Fatalf("普通文件应命中: %q", r.Output)
	}
	if strings.Contains(r.Output, ".git") || strings.Contains(r.Output, "node_modules") || strings.Contains(r.Output, "bin.dat") {
		t.Fatalf("应跳过 .git/node_modules/二进制: %q", r.Output)
	}

	// 纯读全放开：软链指到仓外也跟读，仓内外命中都回。
	linkDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(linkDir, "in.txt"), []byte("inner hit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(t.TempDir(), "out.txt")
	if err := os.WriteFile(outFile, []byte("outer hit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(outFile, filepath.Join(linkDir, "link.txt"))
	linkTh := &domain.Thread{
		ID: "th_1", Kind: domain.KindWorker, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: linkDir}},
	}
	r, err = Execute(ctx, linkTh, "grep", `{"pattern":"hit"}`)
	if err != nil || r.IsErr {
		t.Fatalf("软链跨仓应跟读不炸批: %v %q", err, r.Output)
	}
	if !strings.Contains(r.Output, "in.txt:1:inner hit") {
		t.Fatalf("仓内命中应回: %q", r.Output)
	}
	if !strings.Contains(r.Output, "link.txt:1:outer hit") {
		t.Fatalf("仓外软链命中应跟读: %q", r.Output)
	}
}
