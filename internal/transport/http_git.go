package transport

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	// gitReadTimeout 是只读小调用（rev-parse/status --porcelain 等）上限。
	gitReadTimeout = 2 * time.Second
	// gitWriteTimeout 是写操作（pull/push/fetch）上限：含网络往返。
	gitWriteTimeout = 60 * time.Second
)

// gitRunOptions 是统一 runner 的口径开关。
type gitRunOptions struct {
	timeout  time.Duration
	combined bool // true=合并 stderr 带回原因（写口）；false=只取 stdout，stderr 丢弃
	maxBytes int  // >0 时 stdout 按上限采集并置截断标记
	// raw=true 时 stdout 原样返回不 trim：diff 原文要原封不动喂回 git apply，
	// 末行行尾空白被剪掉会让上下文匹配失败。
	raw bool
	// stderrReason=true 时失败原因取 stderr 末 800 字（stdout 仍单独给，不被 stderr 污染）。
	stderrReason bool
}

// runGitCmd 是唯一 git runner：固定 -C <dir> + opts 超时/输出口径。
// combined 时输出上限不设、错误文本取末 800 字；maxBytes>0 且中途失败但已有输出时
// 按采集口径回已得文本不回错（大仓 diff 超时已扫出部分不整单丢）。
func runGitCmd(ctx context.Context, dir string, opts gitRunOptions, args ...string) (string, bool, error) {
	full := append([]string{"-C", dir}, args...)
	ctx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", full...)
	var buf bytes.Buffer
	var errBuf bytes.Buffer
	var capW *capWriter
	var outW io.Writer = &buf
	if opts.maxBytes > 0 {
		capW = &capWriter{limit: opts.maxBytes}
		outW = capW
	}
	cmd.Stdout = outW
	if opts.combined {
		// GIT_TERMINAL_PROMPT=0 阻止 https 凭证交互导致死等到超时；GIT_LITERAL_PATHSPECS=1
		// 让路径参数一律按字面处理，挡住 ':'/'*' 等 pathspec magic。stdin 不接（默认 /dev/null 语义）。
		// stderr 另收一份（失败时再与 stdout 合并）：写操作的真原因（push 被拒/分叉/缺 user.name）
		// 都在 stderr，只收 stdout 会退化成「exit status 1」。combined 只作失败原因，不参与 stdout 解析。
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_LITERAL_PATHSPECS=1")
		cmd.Stderr = &errBuf
	} else {
		// 只读口：GIT_OPTIONAL_LOCKS=0 不拿 index 锁（status 不回写索引），读写并发时
		// 不互相顶掉 index.lock（与 crossh 只读口同口径）。
		// stderrReason 时失败原因另收一份，stdout 保持干净；GIT_LITERAL_PATHSPECS=1 同上。
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_LITERAL_PATHSPECS=1")
		if opts.stderrReason {
			cmd.Stderr = &errBuf
		}
	}
	err := cmd.Run()
	out := buf.String()
	if capW != nil {
		out = capW.buf.String()
	}
	text := strings.TrimSpace(out)
	if opts.raw {
		text = out
	}
	truncated := capW != nil && capW.trunc
	if truncated {
		if idx := strings.LastIndexByte(text, '\n'); idx >= 0 {
			text = text[:idx]
		}
	}
	if err != nil {
		if opts.combined {
			// stdout 为空时原因通常全在 stderr（如 git pull 无 upstream）：两份合起来取末 800 字。
			msg := tailGitOutput(text + "\n" + errBuf.String())
			if msg == "" {
				msg = err.Error()
			}
			return "", false, fmt.Errorf("%s", msg)
		}
		if capW != nil && capW.buf.Len() > 0 {
			return text, truncated, nil
		}
		if msg := tailGitOutput(errBuf.String()); msg != "" {
			return "", false, fmt.Errorf("%s", msg)
		}
		return "", false, err
	}
	return text, truncated, nil
}

// runGit 是 git 只读调用：固定 -C <dir> + 2s 超时，输出 trim 后返回。
// 调用方只传 status|rev-parse|diff|log 等只读子命令（写操作永不经此口）。
func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	text, _, err := runGitCmd(ctx, dir, gitRunOptions{timeout: gitReadTimeout}, args...)
	return text, err
}

// parseAheadBehind 解析 `## main...origin/main [ahead 1, behind 2]` 首行。
func parseAheadBehind(head string) (ahead, behind int) {
	// 只看 [] 内：ahead N / behind N，各自独立出现。
	l := strings.Index(head, "[")
	r := strings.Index(head, "]")
	if l < 0 || r < 0 || r <= l {
		return 0, 0
	}
	inside := head[l+1 : r]
	for _, part := range strings.Split(inside, ",") {
		f := strings.Fields(strings.TrimSpace(part))
		if len(f) != 2 {
			continue
		}
		n := atoiNonNeg(f[1])
		// "ahead 0" 这种显式 0 与缺失无法区分，都按 0 处理（展示层只看 >0）。
		switch f[0] {
		case "ahead":
			ahead = n
		case "behind":
			behind = n
		}
	}
	return ahead, behind
}

// parseNumstat 累加 `git diff --numstat` 的增删行：`12\t3\tpath`，二进制行 `-\t-\tpath` 跳过。
func parseNumstat(out string) (ins, del int) {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 3 {
			continue
		}
		if f[0] == "-" || f[1] == "-" {
			continue
		}
		ins += atoiNonNeg(f[0])
		del += atoiNonNeg(f[1])
	}
	return ins, del
}

func atoiNonNeg(s string) int {
	n := 0
	if s == "" {
		return 0
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0
		}
		n = n*10 + int(s[i]-'0')
	}
	return n
}

// gitIsRepo 是「目录是不是 git 仓」的判定：无 git 二进制/目录不存在/非仓都回 false。

// capWriter 是带上限的 io.Writer：收满即丢弃后续（返回 nil 不打断 git），内存有界。
type capWriter struct {
	buf   bytes.Buffer
	limit int
	trunc bool
}

func (w *capWriter) Write(p []byte) (int, error) {
	if w.trunc {
		return len(p), nil
	}
	room := w.limit - w.buf.Len()
	if len(p) > room {
		w.buf.Write(p[:max(room, 0)])
		w.trunc = true
		return len(p), nil
	}
	w.buf.Write(p)
	return len(p), nil
}

// tailGitOutput 取 git 输出末 800 字（按 rune 防中文截断）：只为回前端看原因，不打日志。
func tailGitOutput(s string) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > 800 {
		r = r[len(r)-800:]
	}
	return strings.TrimSpace(string(r))
}

// gitWriteContext 让已开始的 git 写操作脱离浏览器连接的生命周期：写操作一旦进 git
// （pull/push/apply/commit/worktree…），用户刷新或关标签页只该中断只读请求，不能把写操作
// 半途杀掉——exec.CommandContext 的默认取消是 SIGKILL，残留 .git/index.lock 或半写索引会

// 让后续所有 GUI git 操作持续失败。与 engine 侧 startTurnLocked 用 context.WithoutCancel
// 保护已开始的写操作同口径；超时仍由 runGitCmd / runGitWriteInput 自己的 gitWriteTimeout 兜底。
// 只读口（status/diff/log…）不经过这里，保持跟随请求取消。
func gitWriteContext(ctx context.Context) context.Context {
	return context.WithoutCancel(ctx)
}

// runGitWrite 是 git 写调用：与只读 runGit 分开，写操作永不经只读口。
// git -C <dir> + 60s 超时（网络操作），合并 stderr 便于带回原因。
func runGitWrite(ctx context.Context, dir string, args ...string) (string, error) {
	text, _, err := runGitCmd(ctx, dir, gitRunOptions{timeout: gitWriteTimeout, combined: true}, args...)
	return text, err
}

// ---------- 只读/写调用入口 ----------

// runGitView 是 Git 视图只读调用：比 runGit 宽的超时，输出 trim 后返回（非 diff 文本用）。
// 失败原因取 git 的 stderr（stderrReason），前端能看到「fatal: bad object」这类真原因。
func runGitView(ctx context.Context, dir string, args ...string) (string, error) {
	out, _, err := runGitCmd(ctx, dir, gitRunOptions{timeout: gitViewReadTimeout, stderrReason: true}, args...)
	return out, err
}

// runGitViewRaw 是带输出上限、原样返回 stdout 的只读调用：diff 原文要原封不动解析
// （甚至喂回 git apply），trim 掉末行行尾空白会破坏上下文匹配。
func runGitViewRaw(ctx context.Context, dir string, maxBytes int, args ...string) (string, bool, error) {
	return runGitCmd(ctx, dir, gitRunOptions{
		timeout:      gitViewReadTimeout,
		maxBytes:     maxBytes,
		raw:          true,
		stderrReason: true,
	}, args...)
}

// runGitWriteInput 是带 stdin 的 git 写调用：`git apply` 的 patch 只能从标准输入喂进去。
// 超时/合并 stderr 与 runGitWrite 同口径（写口 60s，失败原因取输出末 800 字）。
func runGitWriteInput(ctx context.Context, dir, stdin string, args ...string) error {
	full := append([]string{"-C", dir}, args...)
	ctx, cancel := context.WithTimeout(ctx, gitWriteTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	// GIT_TERMINAL_PROMPT=0 与写口一致：无 TTY 时不因凭证交互挂到超时；GIT_LITERAL_PATHSPECS=1 挡住 pathspec magic。
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_LITERAL_PATHSPECS=1")
	if err := cmd.Run(); err != nil {
		msg := tailGitOutput(out.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}

// gitWriteFail 给写命令的失败原因加中文动作前缀（runGitWrite 的 err 已是 stderr 末 800 字）。
func gitWriteFail(err error, action string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s：%s", action, err.Error())
}

// ---------- 输入校验 ----------

// hasControlChar 判文本里有没有 ASCII 控制字符：控制字符能注入参数行或截断显示，
// 一律按无效输入拒掉（照 crossh 各处 is_ascii_control 校验）。
func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// validateRepoRelPath 校验前端传来的仓内相对路径：必填、无控制字符、不越出工作区根。
// workdir 一律服务端取，但 path 仍要挡住 `../` 与绝对路径——读未跟踪文件会直接落到磁盘上。
func validateRepoRelPath(p string) error {
	// "." 代表整仓范围：restore/clean -- . 会把所有改动一起处理，单文件语义下拒掉。
	if t := strings.TrimSpace(p); t == "" || t == "." || hasControlChar(p) {
		return fmt.Errorf("文件路径无效")
	}
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) {
		return fmt.Errorf("文件路径无效")
	}
	for _, seg := range strings.Split(p, "/") {
		// .git 组件（含大小写变体，防大小写不敏感文件系统）永远不是工作区文件，一律拒掉。
		if seg == ".." || strings.EqualFold(seg, ".git") {
			return fmt.Errorf("文件路径无效")
		}
	}
	return nil
}

// validateRev 校验提交 ID：非空、≤64 位、全十六进制（照 crossh validate_revision）。
// rev 会直接进 git 参数，绝不能让 `--upload-pack=...` 之类的东西进命令行。
func validateRev(rev string) error {
	if rev == "" || len(rev) > 64 {
		return fmt.Errorf("提交 ID 无效")
	}
	for i := 0; i < len(rev); i++ {
		if !isHexDigit(rev[i]) {
			return fmt.Errorf("提交 ID 无效")
		}
	}
	return nil
}

func isHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// ---------- 通用解析 ----------

// trimGitField 去掉 -z 记录字段两端的换行（`-z` 下记录之间还夹着行尾 \n）。
func trimGitField(s string) string {
	return strings.Trim(s, "\r\n")
}

// dropPartialNulRecord 在 -z 输出被截断时退到最后一个完整 NUL 记录：runGitCmd 的截断按
// \n 找末行，而 -z 输出以 NUL 分隔、中间没有换行，等于没切——截断点落在半截 path 上时，
// 那段残路径会被当成真实路径进列表（前端还拿它去 diff）。宁可丢掉这条尾记录。
func dropPartialNulRecord(out string, truncated bool) string {
	if !truncated {
		return out
	}
	idx := strings.LastIndexByte(out, 0)
	if idx < 0 {
		return ""
	}
	// 保留到该 NUL 为止（尾部的空串段 Split 后本就跳过）。
	return out[:idx+1]
}

// splitFields 从第 nth 个分隔符后拆记录（照 crossh）：路径本身含分隔符时仍正确，只切前 N 个。
func splitFields(record string, sep byte, nth int) (prefix, rest string, ok bool) {
	seen := 0
	for i := 0; i < len(record); i++ {
		if record[i] != sep {
			continue
		}
		seen++
		if seen == nth {
			return record[:i], record[i+1:], true
		}
	}
	return "", "", false
}
