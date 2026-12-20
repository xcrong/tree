package transport

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Git Viewer（crossh 风格 Git 视图）的改动/差异/写操作口。
// 命令口径与输入校验照 crossh（crates/crossh-core/src/git/*.rs），只重写传输层。
// 与底栏 /git、/git/pull、/git/push 并存：底栏只看一眼状态，这里看完整六页。

const (
	// gitViewReadTimeout 比只读 runGit 的 2s 宽：Git 视图的 status --untracked-files=all、
	// diff、log 在大仓要扫全树，2s 会把正常请求误杀成失败。
	gitViewReadTimeout = 10 * time.Second
	// gitViewDiffMaxBytes / gitViewDiffMaxLines 是单文件 diff 上限（照 crossh）：
	// 生成物/锁文件这类超大 diff 只回 tooLarge，不把回包和前端渲染撑爆。
	gitViewDiffMaxBytes = 2 << 20
	gitViewDiffMaxLines = 10000
)

// ---------- DTO ----------

// gitViewChangeDTO 是改动列表的一条：staged=true 是索引侧（相对 HEAD），false 是工作区侧
// （相对索引）。同一个文件两侧都变就给两条（与 crossh scan 一致，前端按侧分块渲染）。
type gitViewChangeDTO struct {
	Path       string `json:"path"`
	OldPath    string `json:"oldPath,omitempty"`
	Status     string `json:"status"`
	Staged     bool   `json:"staged"`
	Insertions int    `json:"insertions"`
	Deletions  int    `json:"deletions"`
}

// gitChangesDTO 是 GET /git/changes 的回包。isGit=false 表示工作区路径为空或非 git 仓（200，前端隐藏视图）。
type gitChangesDTO struct {
	IsGit      bool               `json:"isGit"`
	Branch     string             `json:"branch,omitempty"`
	Hash       string             `json:"hash,omitempty"`
	Ahead      int                `json:"ahead,omitempty"`
	Behind     int                `json:"behind,omitempty"`
	Insertions int                `json:"insertions,omitempty"`
	Deletions  int                `json:"deletions,omitempty"`
	Changes    []gitViewChangeDTO `json:"changes"`
	Truncated  bool               `json:"truncated,omitempty"`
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

// ---------- 改动扫描 ----------

// gitNumstatRecord 是一条 numstat 记录：增删原文（二进制是 "-"）+ 目标路径 + 重命名源路径。
type gitNumstatRecord struct {
	added, deleted string
	path           string
	oldPath        string
}

// walkGitNumstat 遍历 `--numstat -z` 输出：重命名在 -z 下编码成「空路径记录 + 源 + 目标」
// 三个 NUL 段（照 crossh numstat）。不做 UTF-8 转换，非 UTF-8 文件名不会因 lossy 展示合流。
func walkGitNumstat(out string, fn func(rec gitNumstatRecord)) {
	records := strings.Split(out, "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if rec == "" {
			continue
		}
		added, rest, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		deleted, path, ok := strings.Cut(rest, "\t")
		if !ok {
			continue
		}
		cur := gitNumstatRecord{added: added, deleted: deleted, path: path}
		if path == "" {
			if i+2 >= len(records) {
				continue
			}
			cur.oldPath = records[i+1]
			cur.path = records[i+2]
			i += 2
		}
		fn(cur)
	}
}

// gitNumstatCounts 取 path → (新增, 删除)：已跟踪文件的增删行只在这里有，
// 二进制/失败一律记 (0,0)（atoiNonNeg 对 "-" 回 0）。
func gitNumstatCounts(ctx context.Context, dir string, args ...string) map[string][2]int {
	counts := map[string][2]int{}
	out, truncated, err := runGitViewRaw(ctx, dir, gitUntrackedMaxBytes, args...)
	if err != nil && out == "" {
		return counts
	}
	// 调用方都带 -z：截断同样按完整 NUL 记录收尾（否则半截路径会成为一条假文件的行数）。
	out = dropPartialNulRecord(out, truncated)
	walkGitNumstat(out, func(rec gitNumstatRecord) {
		// 截断后可能只剩重命名记录的前半段（路径还没读出来）：路径为空的行数不计，
		// 不然会被算进改动总数里。
		if rec.path == "" {
			return
		}
		counts[rec.path] = [2]int{atoiNonNeg(rec.added), atoiNonNeg(rec.deleted)}
	})
	return counts
}

// untrackedFileInsertions 读未跟踪文件计新增行数：与 countUntrackedFileLines 同口径
// （前 8KB 含 NUL 算二进制、末行无换行算 1 行），但按总预算截断，
// 免得上万未跟踪文件把接口拖死；读失败/非普通文件一律 0。
func untrackedFileInsertions(dir, rel string, budget int) (lines, read int) {
	if budget <= 0 {
		return 0, 0
	}
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if fi, err := os.Lstat(full); err != nil || !fi.Mode().IsRegular() {
		return 0, 0
	}
	f, err := os.Open(full)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	return countUntrackedFileLines(f, budget)
}

// changeStatusGlyph 把 porcelain 的 X/Y 单字符映射成状态字形（照 crossh ChangeStatus::glyph）：
// A/D/R|C/U 之外（含 T 类型变更）都按 M 展示。
func changeStatusGlyph(status byte) string {
	switch status {
	case 'A':
		return "A"
	case 'D':
		return "D"
	case 'R', 'C':
		return "R"
	case 'U':
		return "!"
	default:
		return "M"
	}
}

// changeRank 是组内排序权重（照 crossh）：冲突/新增优先于修改，未跟踪垫底。
func changeRank(status string) int {
	switch status {
	case "!":
		return 0
	case "A", "R":
		return 1
	case "D":
		return 2
	case "M":
		return 3
	default:
		return 4
	}
}

// shortOID 取 porcelain `# branch.oid` 的短 hash：只有够 7 位的十六进制才算数，
// `(initial)` 这种无提交占位直接丢（空仓没有 commit 可展示）。
func shortOID(oid string) string {
	if len(oid) < 7 {
		return ""
	}
	for i := 0; i < len(oid); i++ {
		if !isHexDigit(oid[i]) {
			return ""
		}
	}
	return oid[:7]
}

// parsePorcelainAB 解析 `# branch.ab +2 -3`：只在有 upstream 时出现。
func parsePorcelainAB(value string) (ahead, behind int) {
	for _, part := range strings.Fields(value) {
		switch {
		case strings.HasPrefix(part, "+"):
			ahead = atoiNonNeg(part[1:])
		case strings.HasPrefix(part, "-"):
			behind = atoiNonNeg(part[1:])
		}
	}
	return ahead, behind
}

// collectGitChanges 扫一次工作区：porcelain v2 逐条出行（未跟踪文件不折叠），
// numstat 两侧补增删行数，未跟踪文件直接读文件计行（一次读，不另起 git 进程）。
func collectGitChanges(ctx context.Context, dir string) (gitChangesDTO, error) {
	if !gitIsRepo(ctx, dir) {
		return gitChangesDTO{Changes: []gitViewChangeDTO{}}, nil
	}
	// --untracked-files=all 逐个列出未跟踪文件（不折叠成 `dir/`），-z 让路径不被引号/转义。
	out, truncated, err := runGitCmd(ctx, dir,
		gitRunOptions{timeout: gitViewReadTimeout, maxBytes: gitUntrackedMaxBytes, raw: true},
		"status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return gitChangesDTO{}, fmt.Errorf("读取工作区状态失败：%s", err.Error())
	}
	out = dropPartialNulRecord(out, truncated)
	stagedCounts := gitNumstatCounts(ctx, dir, "diff", "--cached", "--numstat", "-z")
	workingCounts := gitNumstatCounts(ctx, dir, "diff", "--numstat", "-z")

	changes := make([]gitViewChangeDTO, 0, 16)
	branch, oid := "", ""
	ahead, behind := 0, 0
	untrackedInsertions := 0
	budget := gitUntrackedMaxBytes
	records := strings.Split(out, "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if rec == "" {
			continue
		}
		switch rec[0] {
		case '#':
			switch {
			case strings.HasPrefix(rec, "# branch.head "):
				name := strings.TrimPrefix(rec, "# branch.head ")
				if name != "(detached)" {
					branch = name
				}
			case strings.HasPrefix(rec, "# branch.oid "):
				oid = strings.TrimPrefix(rec, "# branch.oid ")
			case strings.HasPrefix(rec, "# branch.ab "):
				ahead, behind = parsePorcelainAB(strings.TrimPrefix(rec, "# branch.ab "))
			}
		case '1', '2':
			// `1 XY sub mH mI mW hH hI path` / `2 XY sub mH mI mW hH hI Xscore path`：
			// 只有 '2' 带重命名分数，源路径是记录后的下一个 NUL 段。
			fieldCount := 8
			if rec[0] == '2' {
				fieldCount = 9
			}
			prefix, path, ok := splitFields(rec, ' ', fieldCount)
			if !ok {
				continue
			}
			oldPath := ""
			if rec[0] == '2' {
				// -z 下重命名记录的源路径是下一个 NUL 段；截断后缺段就丢掉这条残缺记录，
				// 免得 OldPath 为空的重命名混进列表。
				if i+1 >= len(records) || records[i+1] == "" {
					continue
				}
				oldPath = records[i+1]
				i++
			}
			parts := strings.Fields(prefix)
			if len(parts) < 2 {
				continue
			}
			xy := parts[1]
			indexStatus, worktreeStatus := byte('.'), byte('.')
			if len(xy) > 0 {
				indexStatus = xy[0]
			}
			if len(xy) > 1 {
				worktreeStatus = xy[1]
			}
			if indexStatus != '.' {
				changes = append(changes, gitViewChange(path, oldPath, indexStatus, true, stagedCounts))
			}
			if worktreeStatus != '.' {
				// 工作区侧的源路径只在索引侧也是重命名时才有意义（照 crossh）。
				workOrig := ""
				if indexStatus == 'R' || indexStatus == 'C' {
					workOrig = oldPath
				}
				changes = append(changes, gitViewChange(path, workOrig, worktreeStatus, false, workingCounts))
			}
		case 'u':
			// 冲突记录：`u XY sub m1 m2 m3 mW h1 h2 h3 path`，10 个空格字段后才是路径。
			if _, path, ok := splitFields(rec, ' ', 10); ok {
				changes = append(changes, gitViewChangeDTO{Path: path, Status: "!"})
			}
		case '?':
			if _, path, ok := splitFields(rec, ' ', 1); ok {
				lines, read := untrackedFileInsertions(dir, path, budget)
				untrackedInsertions += lines
				budget -= read
				changes = append(changes, gitViewChangeDTO{Path: path, Status: "?", Insertions: lines})
			}
		}
	}
	// 排序：已暂存在前，再按状态权重，最后按路径字典序（照 crossh）。
	sort.SliceStable(changes, func(i, j int) bool {
		a, b := changes[i], changes[j]
		if a.Staged != b.Staged {
			return a.Staged
		}
		if ra, rb := changeRank(a.Status), changeRank(b.Status); ra != rb {
			return ra < rb
		}
		return a.Path < b.Path
	})
	// 行数摘要：两侧 numstat 求和 + 未跟踪文件新增行（冲突文件无行数，口径与底栏一致）。
	insertions, deletions := untrackedInsertions, 0
	for _, c := range stagedCounts {
		insertions += c[0]
		deletions += c[1]
	}
	for _, c := range workingCounts {
		insertions += c[0]
		deletions += c[1]
	}
	hash := shortOID(oid)
	// detached 时 branch.head 是 `(detached)`：与底栏同口径，用短 hash 顶 branch 展示。
	if branch == "" && hash != "" {
		branch = hash
	}
	return gitChangesDTO{
		IsGit:      true,
		Branch:     branch,
		Hash:       hash,
		Ahead:      ahead,
		Behind:     behind,
		Insertions: insertions,
		Deletions:  deletions,
		Changes:    changes,
		Truncated:  truncated,
	}, nil
}

// gitViewChange 造一条带 numstat 行数的改动：查表用原始字节路径（与 -z 输出同源）。
func gitViewChange(path, oldPath string, status byte, staged bool, counts map[string][2]int) gitViewChangeDTO {
	c := counts[path]
	return gitViewChangeDTO{
		Path:       path,
		OldPath:    oldPath,
		Status:     changeStatusGlyph(status),
		Staged:     staged,
		Insertions: c[0],
		Deletions:  c[1],
	}
}

// ---------- 只读接口 ----------

// gitViewReadDir 是 Git 视图只读接口的前置：thread 不存在 404，工作区为空/非 git 仓 400。
func (s *Server) gitViewReadDir(w http.ResponseWriter, r *http.Request) (string, bool) {
	dir, err := s.resolveThreadWorkdir(r.PathValue("id"))
	if err != nil {
		writeErr(w, r, http.StatusNotFound, err)
		return "", false
	}
	if strings.TrimSpace(dir) == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("工作区路径为空"))
		return "", false
	}
	if !gitIsRepo(r.Context(), dir) {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("当前工作区不是 git 仓库"))
		return "", false
	}
	return dir, true
}

// gitChanges 是 GET /api/threads/{id}/git/changes：改动列表 + 分支/行数摘要。
// 工作区路径为空/非 git 仓回 {isGit:false}（200，前端隐藏视图），不 500。
func (s *Server) gitChanges(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir, err := s.resolveThreadWorkdir(id)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, err)
		return
	}
	if strings.TrimSpace(dir) == "" {
		writeJSON(w, http.StatusOK, gitChangesDTO{Changes: []gitViewChangeDTO{}})
		return
	}
	dto, err := collectGitChanges(r.Context(), dir)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// gitFileDiff 是 GET /api/threads/{id}/git/file-diff?path=&staged=0|1&oldPath=：单文件差异行。
func (s *Server) gitFileDiff(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	path := q.Get("path")
	if err := validateRepoRelPath(path); err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	oldPath := q.Get("oldPath")
	if oldPath != "" {
		if err := validateRepoRelPath(oldPath); err != nil {
			writeErr(w, r, http.StatusBadRequest, err)
			return
		}
	}
	staged := q.Get("staged") == "1"
	dir, ok := s.gitViewReadDir(w, r)
	if !ok {
		return
	}
	// 未跟踪文件没有可比基线：整文件当新增行（前端只在 staged=0 时请求这一支）。
	// 冲突文件的 git diff 是 @@@ 开头的组合 diff，统一 diff 解析器读不了；磁盘上就是带
	// <<<<<<< 标记的当前内容，整文件当行展示，冲突行另有解决按钮。
	untracked, conflict := gitFilePathState(r.Context(), dir, path)
	if conflict || (untracked && !staged) {
		writeJSON(w, http.StatusOK, untrackedFileDiff(dir, path))
		return
	}
	out, truncated, err := runGitViewRaw(r.Context(), dir, gitViewDiffMaxBytes, gitDiffArgs(path, oldPath, staged)...)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("读取差异失败：%s", err.Error()))
		return
	}
	if truncated {
		writeJSON(w, http.StatusOK, gitFileDiffDTO{TooLarge: true, Lines: []gitDiffLineDTO{}})
		return
	}
	writeJSON(w, http.StatusOK, parseGitDiff(out))
}

// ---------- 写接口 ----------

// gitViewWrite 是 Git 视图写接口的统一骨架：定位工作区（thread 不存在 404、空/非仓 400）
// → 抢写槽（409）→ 执行 fn（失败 400 带中文原因）→ 清底栏一眼状态缓存 → {ok:true}。
// 写槽粒度 per-workdir，成败都要释放（defer）。
func (s *Server) gitViewWrite(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, dir string) error) {
	dir, err := s.resolveThreadWorkdir(r.PathValue("id"))
	if err != nil {
		writeErr(w, r, http.StatusNotFound, err)
		return
	}
	if strings.TrimSpace(dir) == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("工作区路径为空，无法执行 git 操作"))
		return
	}
	if !gitIsRepo(r.Context(), dir) {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("当前工作区不是 git 仓库，无法执行 git 操作"))
		return
	}
	if !tryAcquireGitWrite(dir) {
		writeErr(w, r, http.StatusConflict, fmt.Errorf("%s", gitWriteBusyMessage(dir)))
		return
	}
	defer releaseGitWrite(dir)
	// 写操作已开始：fn 拿到的 ctx 与请求取消解耦（见 gitWriteContext）；
	// 上面的只读预检（gitIsRepo）仍用 r.Context，用户切走就该停。
	err = fn(gitWriteContext(r.Context()), dir)
	// 失败也可能已经动了索引（如 apply 部分成功），一律清缓存让下一次读重新采集。
	clearGitCache(dir)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// gitPathsReq 是 stage/unstage/discard 共用的请求体：一批仓内相对路径。
type gitPathsReq struct {
	Paths []string `json:"paths"`
}

// decodeGitPaths 解 {paths} 并逐条校验：路径会进 `-- <paths...>`，越界/带控制字符的一律拒。
func decodeGitPaths(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	var req gitPathsReq
	if !decodeBody(w, r, &req) {
		return nil, false
	}
	for _, p := range req.Paths {
		if err := validateRepoRelPath(p); err != nil {
			writeErr(w, r, http.StatusBadRequest, err)
			return nil, false
		}
	}
	return req.Paths, true
}

// gitStage 暂存：POST /git/stage {paths} → git add -A -- <paths...>（空列表是空操作）。
func (s *Server) gitStage(w http.ResponseWriter, r *http.Request) {
	paths, ok := decodeGitPaths(w, r)
	if !ok {
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		if len(paths) == 0 {
			return nil
		}
		_, err := runGitWrite(ctx, dir, append([]string{"add", "-A", "--"}, paths...)...)
		return gitWriteFail(err, "暂存失败")
	})
}

// gitUnstage 取消暂存：POST /git/unstage {paths}。
// 有 HEAD 走 restore --staged，无 HEAD（新仓还没有基线）退回 git rm --cached。
func (s *Server) gitUnstage(w http.ResponseWriter, r *http.Request) {
	paths, ok := decodeGitPaths(w, r)
	if !ok {
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		if len(paths) == 0 {
			return nil
		}
		args := []string{"rm", "--cached", "-r", "--"}
		if _, herr := runGit(ctx, dir, "rev-parse", "--verify", "HEAD"); herr == nil {
			args = []string{"restore", "--staged", "--"}
		}
		_, err := runGitWrite(ctx, dir, append(args, paths...)...)
		return gitWriteFail(err, "取消暂存失败")
	})
}

// gitDiscard 丢弃工作区修改：POST /git/discard {paths}（索引里的内容不动）。
// 混合批次（已跟踪 + 未跟踪）下批量 restore 会因未跟踪路径整体失败，因此逐路径处理：
// 先 restore --worktree，失败回退 clean -f -d 删未跟踪文件，都失败回 restore 的原错误。
func (s *Server) gitDiscard(w http.ResponseWriter, r *http.Request) {
	paths, ok := decodeGitPaths(w, r)
	if !ok {
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		for _, p := range paths {
			_, restoreErr := runGitWrite(ctx, dir, "restore", "--worktree", "--", p)
			if restoreErr == nil {
				continue
			}
			// 未合并路径 restore 必然失败，clean 也删不掉（已跟踪），直接给明确提示。
			if unmerged, lerr := runGitView(ctx, dir, "ls-files", "-u", "--", p); lerr == nil && unmerged != "" {
				return fmt.Errorf("冲突文件不支持直接丢弃，请先解决冲突")
			}
			if _, cleanErr := runGitWrite(ctx, dir, "clean", "-f", "-d", "--", p); cleanErr != nil {
				return gitWriteFail(restoreErr, "丢弃修改失败")
			}
			// clean 不带 -x 不会删被忽略的文件；仍存在就如实报错，不再手工 os.RemoveAll：
			// 那会跳过校验删掉 .git、被忽略文件，或跟随软链删掉仓外文件。
			if _, statErr := os.Lstat(filepath.Join(dir, filepath.FromSlash(p))); statErr == nil {
				return fmt.Errorf("丢弃修改失败：无法删除 %s", p)
			}
		}
		return nil
	})
}

// gitHunkReq 是 Hunk 级暂存/取消暂存的请求体：staged 选哪一侧的 diff，index 是 0 起的 hunk 序号。
type gitHunkReq struct {
	Path   string `json:"path"`
	Orig   string `json:"orig"`
	Staged bool   `json:"staged"`
	Index  int    `json:"index"`
}

// gitHunk 按 Hunk 暂存/取消暂存：POST /git/hunk。
// 取对应侧该文件的 diff 原文，切出 header + 第 index 个 hunk，走 git apply --cached --recount
// （staged=true 时加 --reverse 把已暂存的 hunk 反向退回工作区），patch 从 stdin 喂进去。
func (s *Server) gitHunk(w http.ResponseWriter, r *http.Request) {
	var req gitHunkReq
	if !decodeBody(w, r, &req) {
		return
	}
	if err := validateRepoRelPath(req.Path); err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	if req.Orig != "" {
		if err := validateRepoRelPath(req.Orig); err != nil {
			writeErr(w, r, http.StatusBadRequest, err)
			return
		}
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		untracked, conflict := gitFilePathState(ctx, dir, req.Path)
		if untracked || conflict {
			return fmt.Errorf("未跟踪文件和冲突文件暂不支持 Hunk 操作")
		}
		if req.Staged && req.Orig != "" {
			// 已暂存重命名的 --cached diff 头带 rename from/to：反向 apply 会把整条重命名
			// 一起回滚（索引里新旧路径错位），这种文件只能整文件取消暂存。
			return fmt.Errorf("重命名文件不支持按 Hunk 取消暂存")
		}
		out, truncated, err := runGitViewRaw(ctx, dir, gitViewDiffMaxBytes, gitDiffArgs(req.Path, req.Orig, req.Staged)...)
		if err != nil {
			return fmt.Errorf("读取差异失败：%s", err.Error())
		}
		if truncated {
			return fmt.Errorf("差异内容超过 %d 字节，无法按 Hunk 操作", gitViewDiffMaxBytes)
		}
		patch, ok := selectHunkPatch(out, req.Index)
		if !ok {
			return fmt.Errorf("找不到第 %d 个 Diff Hunk", req.Index+1)
		}
		args := []string{"apply", "--cached", "--recount"}
		if req.Staged {
			args = append(args, "--reverse")
		}
		return gitWriteFail(runGitWriteInput(ctx, dir, patch, args...), "Hunk 操作失败")
	})
}

// gitConflictReq 是冲突解决请求体：resolution ∈ ours|theirs|mark。
type gitConflictReq struct {
	Path       string `json:"path"`
	Resolution string `json:"resolution"`
}

// gitConflict 解决冲突：POST /git/conflict。
// ours/theirs 先 checkout 对应版本，三种模式最后都 git add（mark 只把带冲突标记的内容标为已解决）。
func (s *Server) gitConflict(w http.ResponseWriter, r *http.Request) {
	var req gitConflictReq
	if !decodeBody(w, r, &req) {
		return
	}
	// 空路径与 "." 都不是可解决的冲突路径（照 crossh）。
	if req.Path == "." || validateRepoRelPath(req.Path) != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("冲突路径无效"))
		return
	}
	side := ""
	switch req.Resolution {
	case "ours":
		side = "--ours"
	case "theirs":
		side = "--theirs"
	case "mark":
	default:
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("冲突解决方式无效"))
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		if side != "" {
			if _, err := runGitWrite(ctx, dir, "checkout", side, "--", req.Path); err != nil {
				return gitWriteFail(err, "解决冲突失败")
			}
		}
		if _, err := runGitWrite(ctx, dir, "add", "--", req.Path); err != nil {
			return gitWriteFail(err, "解决冲突失败")
		}
		return nil
	})
}

// gitCommitReq 是提交请求体。
type gitCommitReq struct {
	Message string `json:"message"`
}

// gitCommit 提交暂存区：POST /git/commit {message}。message trim 后为空直接 400。
func (s *Server) gitCommit(w http.ResponseWriter, r *http.Request) {
	var req gitCommitReq
	if !decodeBody(w, r, &req) {
		return
	}
	msg := strings.TrimSpace(req.Message)
	if msg == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("提交信息不能为空"))
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		_, err := runGitWrite(ctx, dir, "commit", "-m", msg)
		return gitWriteFail(err, "提交失败")
	})
}
