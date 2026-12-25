package transport

import (
	"context"
	"fmt"
	"net/http"
	"os"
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
		dto := untrackedFileDiff(dir, path)
		if dto.Binary && dto.Image == nil {
			old, newSrc := gitWorkImageSources(dir, path, "", staged, untracked, conflict)
			dto.Image = probeGitImageDiff(r.Context(), dir, old, newSrc)
		}
		writeJSON(w, http.StatusOK, dto)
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
	dto := parseGitDiff(out)
	if dto.Binary {
		old, newSrc := gitWorkImageSources(dir, path, oldPath, staged, untracked, conflict)
		dto.Image = probeGitImageDiff(r.Context(), dir, old, newSrc)
	}
	writeJSON(w, http.StatusOK, dto)
}
