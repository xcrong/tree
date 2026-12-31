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
	for _, k := range []domain.ThreadKind{domain.KindWorker, domain.KindExplorer, domain.KindReviewer} {
		th := testThread(t, k)
		r, err := Execute(context.Background(), th, "read", `{"path":"a.txt"}`)
		if err != nil || r.Output != "hello" {
			t.Fatalf("%s read 失败: %v %q", k, err, r.Output)
		}
		r, err = Execute(context.Background(), th, "ls", `{"path":"."}`)
		if err != nil || !strings.Contains(r.Output, "a.txt") {
			t.Fatalf("%s ls 失败: %v %q", k, err, r.Output)
		}
		r, err = Execute(context.Background(), th, "exec", `{"cmd":"echo hi"}`)
		if err != nil || !strings.Contains(r.Output, "hi") {
			t.Fatalf("%s exec 应直跑: %v %q", k, err, r.Output)
		}
		r, err = Execute(context.Background(), th, "write", `{"path":"sub/b.txt","content":"wrote"}`)
		if err != nil || !strings.HasPrefix(r.Output, "Successfully wrote to sub/b.txt") {
			t.Fatalf("%s write 应直跑: %v %q", k, err, r.Output)
		}
		data, rerr := os.ReadFile(filepath.Join(th.Workspaces[0].Path, "sub", "b.txt"))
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
// read/write/ls/edit/grep/exec 内外皆允许，以 OS 权限为准，不设路径禁区。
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
	if r, err := Execute(ctx, th, "ls", `{"path":`+quoteJSON(crossDir)+`}`); err != nil || !strings.Contains(r.Output, "cross.txt") {
		t.Fatalf("跨仓 ls 应允许: %v %q", err, r.Output)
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
	if _, err := Execute(ctx, th, "edit", `{"path":`+quoteJSON(outsideWrite)+`,"edits":[{"oldText":"x","newText":"y"}]}`); err != nil {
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

// TestEditTool 覆盖 pi 的 edit 契约：edits[] 多处对原文唯一/不重叠匹配、
// 成功文案与 diff/patch 输出、0 匹配/重复/重叠/空 edits/不存在文件报错逐字对齐。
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
	call := func(th *domain.Thread, editsJSON string) (Result, error) {
		t.Helper()
		return Execute(ctx, th, "edit", `{"path":"f.txt","edits":`+editsJSON+`}`)
	}
	readBack := func(p string) string {
		t.Helper()
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	// 单匹配成功：落盘 + pi 文案 + 展示 diff 与 unified patch。
	th, p := newThreadWith("a\nb\nc\nd\ne\nf\ng\n")
	r, err := call(th, `[{"oldText":"b","newText":"B"}]`)
	if err != nil {
		t.Fatalf("单匹配 edit 应成功: %v", err)
	}
	if readBack(p) != "a\nB\nc\nd\ne\nf\ng\n" {
		t.Fatalf("落盘错误: %q", readBack(p))
	}
	wantOut := "Successfully replaced 1 block(s) in f.txt.\nDiff:\n 1 a\n-2 b\n+2 B\n 3 c\n 4 d\n 5 e\n 6 f\n   ...\n" +
		"Patch:\n--- f.txt\n+++ f.txt\n@@ -1,6 +1,6 @@\n a\n-b\n+B\n c\n d\n e\n f\n" +
		"First changed line: 2\n"
	if r.Output != wantOut {
		t.Fatalf("输出与 pi 不符:\n got %q\nwant %q", r.Output, wantOut)
	}

	// 多处不重叠替换：均对原文匹配。
	th, p = newThreadWith("line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\n")
	r, err = call(th, `[{"oldText":"line7","newText":"L7"},{"oldText":"line2","newText":"L2"}]`)
	if err != nil {
		t.Fatalf("多处不重叠替换应成功: %v", err)
	}
	if readBack(p) != "line1\nL2\nline3\nline4\nline5\nline6\nL7\nline8\n" {
		t.Fatalf("多处落盘错误: %q", readBack(p))
	}
	if !strings.HasPrefix(r.Output, "Successfully replaced 2 block(s) in f.txt.\nDiff:\n 1 line1\n-2 line2\n+2 L2\n") ||
		!strings.Contains(r.Output, "-7 line7\n+7 L7\n") {
		t.Fatalf("多处 diff 不符: %q", r.Output)
	}

	// 重叠/嵌套拒绝。
	th, p = newThreadWith("abcdefghij\n")
	for _, editsJSON := range []string{`[{"oldText":"abcdef","newText":"X"},{"oldText":"defgh","newText":"Y"}]`,
		`[{"oldText":"abcdef","newText":"X"},{"oldText":"bcd","newText":"Y"}]`,
		`[{"oldText":"abc","newText":"X"},{"oldText":"abc","newText":"Y"}]`} {
		_, err := call(th, editsJSON)
		if err == nil || err.Error() != "edits[0] and edits[1] overlap in f.txt. Merge them into one edit or target disjoint regions." {
			t.Fatalf("重叠应报错: %v (%s)", err, editsJSON)
		}
	}
	if readBack(p) != "abcdefghij\n" {
		t.Fatalf("报错不应改盘: %q", readBack(p))
	}

	// oldText 重复 / 不存在。
	th, _ = newThreadWith("x\nx\n")
	_, err = call(th, `[{"oldText":"x","newText":"y"}]`)
	if err == nil || err.Error() != "Found 2 occurrences of the text in f.txt. The text must be unique. Please provide more context to make it unique." {
		t.Fatalf("重复报错不符: %v", err)
	}
	_, err = call(th, `[{"oldText":"zzz","newText":"y"}]`)
	wantNotFound := "Could not find the exact text in f.txt. The old text must match exactly including all whitespace and newlines." + editNotFoundHint
	if err == nil || err.Error() != wantNotFound {
		t.Fatalf("未找到报错不符: %v", err)
	}
	_, err = call(th, `[{"oldText":"zzz","newText":"y"},{"oldText":"x\nx\n","newText":"y"}]`)
	wantMultiNotFound := "Could not find edits[0] in f.txt. The oldText must match exactly including all whitespace and newlines." + editNotFoundHint
	if err == nil || err.Error() != wantMultiNotFound {
		t.Fatalf("多处未找到报错不符: %v", err)
	}

	// 空 edits / 空 oldText / 无变化。
	_, err = call(th, `[]`)
	if err == nil || err.Error() != editInvalidInput {
		t.Fatalf("空 edits 报错不符: %v", err)
	}
	_, err = call(th, `[{"oldText":"","newText":"y"}]`)
	if err == nil || err.Error() != "oldText must not be empty in f.txt."+editEmptyOldTextHint {
		t.Fatalf("空 oldText 报错不符: %v", err)
	}
	_, err = call(th, `[{"oldText":"x\nx\n","newText":"x\nx\n"}]`)
	if err == nil || err.Error() != "No changes made to f.txt. The replacement produced identical content. This might indicate an issue with special characters or the text not existing as expected." {
		t.Fatalf("无变化报错不符: %v", err)
	}

	// 文件不存在。
	thNoFile, _ := newThreadWith("hello\n")
	_, err = Execute(ctx, thNoFile, "edit", `{"path":"nope.txt","edits":[{"oldText":"a","newText":"b"}]}`)
	if err == nil || err.Error() != "Could not edit file: nope.txt. Error code: ENOENT." {
		t.Fatalf("不存在文件报错不符: %v", err)
	}
}

// TestReadPagination 对齐 pi 的 read 口径：2000 行/50KB 截断、limit 区间语义（含非整数/负 limit
// 的整文件切片路径）、offset 越界报错、续读文案逐字一致、路径变体探测。
func TestReadPagination(t *testing.T) {
	ctx := context.Background()
	newThreadWithFiles := func(files map[string]string) *domain.Thread {
		t.Helper()
		dir := t.TempDir()
		for name, content := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return &domain.Thread{
			ID: "th_1", Kind: domain.KindWorker, Status: domain.StatusRunning,
			Workspaces: []domain.Workspace{{Path: dir}},
		}
	}
	assertRead := func(th *domain.Thread, args, want string) {
		t.Helper()
		r, err := Execute(ctx, th, "read", args)
		if err != nil || r.IsErr || r.Output != want {
			t.Fatalf("read %s: err=%v IsErr=%v\n got %q\nwant %q", args, err, r.IsErr, r.Output, want)
		}
	}
	assertErr := func(th *domain.Thread, args, wantErr string) {
		t.Helper()
		r, err := Execute(ctx, th, "read", args)
		if err == nil || !r.IsErr || err.Error() != wantErr {
			t.Fatalf("read %s: err=%v IsErr=%v Output=%q, want err %q", args, err, r.IsErr, r.Output, wantErr)
		}
	}

	var lines20 []string
	for i := 0; i < 20; i++ {
		lines20 = append(lines20, fmt.Sprintf("line%02d", i))
	}
	normal := strings.Join(lines20, "\n") + "\n"
	th := newThreadWithFiles(map[string]string{"big.txt": normal})

	// 小文件原样返回（含尾换行）；无尾换行文件不补 \n。
	assertRead(th, `{"path":"big.txt"}`, normal)
	thNoEOL := newThreadWithFiles(map[string]string{"noeol.txt": "a\nb\nc"})
	assertRead(thNoEOL, `{"path":"noeol.txt"}`, "a\nb\nc")
	// 空文件与纯 \n 文件按 split("\n").length 计总行数。
	thEmpty := newThreadWithFiles(map[string]string{"empty.txt": "", "nl.txt": "\n"})
	assertRead(thEmpty, `{"path":"empty.txt"}`, "")
	assertRead(thEmpty, `{"path":"nl.txt"}`, "\n")
	assertErr(thEmpty, `{"path":"empty.txt","offset":2}`, "Offset 2 is beyond end of file (1 lines total)")

	// 用户 limit 提前结束：提示按 pi 口径逐字对齐。
	assertRead(th, `{"path":"big.txt","offset":1,"limit":10}`,
		strings.Join(lines20[:10], "\n")+"\n\n[11 more lines in file. Use offset=11 to continue.]")
	assertRead(th, `{"path":"big.txt","offset":6,"limit":5}`,
		strings.Join(lines20[5:10], "\n")+"\n\n[11 more lines in file. Use offset=11 to continue.]")
	assertRead(th, `{"path":"big.txt","offset":-5,"limit":5}`,
		strings.Join(lines20[:5], "\n")+"\n\n[16 more lines in file. Use offset=6 to continue.]")
	assertRead(th, `{"path":"big.txt","limit":0}`, "\n\n[21 more lines in file. Use offset=1 to continue.]")

	// 非整数/负 limit 走整文件切片路径（Array.slice 的负 end 从末尾回数）。
	assertRead(th, `{"path":"big.txt","limit":-1}`,
		strings.Join(lines20, "\n")+"\n\n[22 more lines in file. Use offset=0 to continue.]")
	assertRead(th, `{"path":"big.txt","limit":2.5}`,
		strings.Join(lines20[:2], "\n")+"\n\n[18.5 more lines in file. Use offset=3.5 to continue.]")
	assertRead(th, `{"path":"big.txt","offset":2.5,"limit":3}`,
		strings.Join(lines20[1:4], "\n")+"\n\n[16.5 more lines in file. Use offset=5.5 to continue.]")

	// offset 越界改为报错；总行数含尾部空行。
	assertErr(th, `{"path":"big.txt","offset":100,"limit":10}`, "Offset 100 is beyond end of file (21 lines total)")
	assertRead(th, `{"path":"big.txt","offset":21}`, "")

	// 参数类型严格校验。
	if r, err := Execute(ctx, th, "read", `{"path":"big.txt","offset":"bad"}`); err == nil || !strings.Contains(err.Error(), "needs a number") {
		t.Fatalf("offset 非 number 应报错: %v %q", err, r.Output)
	}
	if r, err := Execute(ctx, th, "read", `{"path":"big.txt","limit":true}`); err == nil || !strings.Contains(err.Error(), "needs a number") {
		t.Fatalf("limit 非 number 应报错: %v %q", err, r.Output)
	}

	// 2000 行上限由截断层兜底（limit 本身不钳制）。
	var big6000 strings.Builder
	for i := 0; i < 6000; i++ {
		fmt.Fprintf(&big6000, "line%02d\n", i)
	}
	thBig := newThreadWithFiles(map[string]string{"big.txt": big6000.String()})
	r, err := Execute(ctx, thBig, "read", `{"path":"big.txt","offset":1,"limit":10000}`)
	if err != nil || r.IsErr {
		t.Fatalf("大 limit 不应报错: %v", err)
	}
	var wantLines []string
	for i := 0; i < 2000; i++ {
		wantLines = append(wantLines, fmt.Sprintf("line%02d", i))
	}
	if want := strings.Join(wantLines, "\n") + "\n\n[Showing lines 1-2000 of 6001. Use offset=2001 to continue.]"; r.Output != want {
		t.Fatalf("2000 行上限文案不符:\n got %q\nwant %q", r.Output[len(r.Output)-140:], want[len(want)-140:])
	}

	// 50KB 字节上限：正文先截到 50KB，提示另加。
	wide := make([]string, 150)
	for i := range wide {
		wide[i] = fmt.Sprintf("line%02d %s", i, strings.Repeat("z", 400))
	}
	thWide := newThreadWithFiles(map[string]string{"wide.txt": strings.Join(wide, "\n") + "\n"})
	r, err = Execute(ctx, thWide, "read", `{"path":"wide.txt"}`)
	if err != nil || r.IsErr {
		t.Fatalf("宽行读取不应报错: %v", err)
	}
	var wantWide []string
	for i := 0; i < 125; i++ {
		wantWide = append(wantWide, wide[i])
	}
	if want := strings.Join(wantWide, "\n") + "\n\n[Showing lines 1-125 of 151 (50.0KB limit). Use offset=126 to continue.]"; r.Output != want {
		t.Fatalf("字节截断文案不符 (got len %d, want len %d)", len(r.Output), len(want))
	}

	// 单行超 50KB：提示用 sed/exec 兜底，size 按 formatSize 口径。
	thHuge := newThreadWithFiles(map[string]string{"huge.txt": strings.Repeat("x", 60000)})
	assertRead(thHuge, `{"path":"huge.txt"}`,
		"[Line 1 is 58.6KB, exceeds 50.0KB limit. Use exec: sed -n '1p' huge.txt | head -c 51200]")

	// 路径变体：Unicode 空格输入归一到普通空格查找、NFD 查找、file:// URL 解码；ENOTDIR 立即返回不再变体。
	thPath := newThreadWithFiles(map[string]string{
		"a b.txt":      "plain content",
		"a\u202Fb.txt": "narrow",
		"café.txt":     "nfc",
	})
	assertRead(thPath, `{"path":"a\u202Fb.txt"}`, "narrow")
	assertRead(thPath, `{"path":"a\u3000b.txt"}`, "plain content")
	assertRead(thPath, `{"path":"a\u00A0b.txt"}`, "plain content")
	// NFD 拼写只有归一化不敏感的 FS（macOS APFS/HFS+）才能命中 NFC 实体文件；
	// Linux 是字节精确匹配，NFD 变体本身不存在就按缺失返回，故先探一次再断言。
	if _, err := os.Lstat(filepath.Join(thPath.Workspaces[0].Path, "cafe\u0301.txt")); err == nil {
		assertRead(thPath, `{"path":"cafe\u0301.txt"}`, "nfc")
	}
	assertRead(thPath, `{"path":`+quoteJSON("file://"+filepath.Join(thPath.Workspaces[0].Path, "a b.txt"))+`}`, "plain content")
	if r, err := Execute(ctx, thPath, "read", `{"path":"a b.txt/sub"}`); err == nil || !r.IsErr || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("ENOTDIR 应立即报错: %v %q", err, r.Output)
	}
}

// TestLsDirSuffix 覆盖 ls 目录标记：目录带 /、文件不带，一行一个且大小写不敏感排序。
func TestLsDirSuffix(t *testing.T) {
	th := testThread(t, domain.KindWorker)
	r, err := Execute(context.Background(), th, "ls", `{"path":"."}`)
	if err != nil {
		t.Fatalf("ls 应成功: %v", err)
	}
	if r.Output != "a.txt\nsub/" {
		t.Fatalf("ls 输出应为 a.txt\nsub/，实际 %q", r.Output)
	}
}

// TestGrepTool 覆盖 grep（ripgrep 语义）最小行为：纯读可用、跨仓跟读、非法正则 IsErr、
// limit 截断通知、respects .gitignore、二进制跳过、符号链接不跟随（rg 默认不加 --follow）。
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

	// 基本匹配：path:行: 文本（冒号后一个空格，pi 口径），命中两条。
	th, dir := newGrepThread()
	r, err := Execute(ctx, th, "grep", `{"pattern":"foo"}`)
	if err != nil || r.IsErr {
		t.Fatalf("grep 应成功: %v %q", err, r.Output)
	}
	if !strings.Contains(r.Output, "a.txt:1: hello foo") || !strings.Contains(r.Output, "a.txt:2: second foo line") {
		t.Fatalf("缺命中行: %q", r.Output)
	}
	if strings.Contains(r.Output, "nope") {
		t.Fatalf("不应含非命中行: %q", r.Output)
	}

	// 只读 Workspace 纯读可用，Thread/SubThread 双口径。
	ro := &domain.Thread{
		ID: "th_1", Kind: domain.KindExplorer, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir, ReadOnly: true}},
	}
	if r, err := Execute(ctx, ro, "grep", `{"pattern":"foo"}`); err != nil || !strings.Contains(r.Output, "a.txt:1:") {
		t.Fatalf("只读 grep 应成功: %v %q", err, r.Output)
	}
	roSub := &domain.SubThread{
		ID: "th_2", ParentThreadID: "th_1", Kind: domain.KindExplorer, Status: domain.StatusRunning,
		Workspaces: []domain.Workspace{{Path: dir, ReadOnly: true}},
	}
	if r, err := ExecuteSubThread(ctx, roSub, "grep", `{"pattern":"foo"}`); err != nil || !strings.Contains(r.Output, "a.txt:1:") {
		t.Fatalf("只读 SubThread grep 应成功: %v %q", err, r.Output)
	}

	// 跨仓 path 允许（纯读全放开）：单文件搜索给 basename。
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("foo outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r, err := Execute(ctx, th, "grep", `{"pattern":"foo","path":`+quoteJSON(outside)+`}`); err != nil || r.IsErr || !strings.Contains(r.Output, "outside.txt:1: foo outside") {
		t.Fatalf("跨仓 grep 应允许: %v %q", err, r.Output)
	}

	// 非法正则：rg 非 0/1 退出，错误原文回传。
	if r, err := Execute(ctx, th, "grep", `{"pattern":"[bad"}`); err == nil || !r.IsErr {
		t.Fatalf("非法正则应 IsErr: %v %q", err, r.Output)
	}

	// limit 截断通知：60 条取 10 条。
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
	if !strings.Contains(r.Output, "10 matches limit reached. Use limit=20 for more, or refine pattern") {
		t.Fatalf("缺截断通知: %q", r.Output)
	}

	// respects .gitignore：被 .gitignore 排除的目录不搜；二进制文件跳过。
	skipDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(skipDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(skipDir, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skipDir, ".gitignore"), []byte("node_modules/\n.git/\n"), 0o644); err != nil {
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
	if !strings.Contains(r.Output, "ok.txt:1: skipme") {
		t.Fatalf("普通文件应命中: %q", r.Output)
	}
	if strings.Contains(r.Output, ".git") || strings.Contains(r.Output, "node_modules") || strings.Contains(r.Output, "bin.dat") {
		t.Fatalf("应跳过 .git/node_modules/二进制: %q", r.Output)
	}

	// 符号链接 rg 默认不跟随（pi 不传 --follow）：仓内命中回，链到仓外的文件不搜。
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
		t.Fatalf("软链不跟随不应报错: %v %q", err, r.Output)
	}
	if !strings.Contains(r.Output, "in.txt:1: inner hit") {
		t.Fatalf("仓内命中应回: %q", r.Output)
	}
	if strings.Contains(r.Output, "link.txt") {
		t.Fatalf("rg 默认不跟随符号链接，不应命中: %q", r.Output)
	}
}
