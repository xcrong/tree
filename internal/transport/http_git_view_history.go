package transport

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// Git Viewer 的历史/提交详情/分支页口：命令与解析照 crossh
// （git_history.rs / git_branch.rs），只重写传输层。

const (
	// gitHistoryDefaultLimit 是 GET /git/history 的默认条数。
	gitHistoryDefaultLimit = 200
	// gitHistoryMaxLimit 是上限：再大前端也画不动，只会白拉几十万条。
	gitHistoryMaxLimit = 500
)

// ---------- DTO ----------

// gitViewCommitDTO 是一条提交摘要：parents 用来画轨道（根提交为空数组，不是 null）。
type gitViewCommitDTO struct {
	ID      string   `json:"id"`
	ShortID string   `json:"shortId"`
	Author  string   `json:"author"`
	Date    string   `json:"date"`
	Subject string   `json:"subject"`
	Parents []string `json:"parents"`
}

// gitViewRefDTO 是引用装饰：kind ∈ branch|remote|tag|head，target 是提交 sha。
type gitViewRefDTO struct {
	Name    string `json:"name"`
	Target  string `json:"target"`
	Kind    string `json:"kind"`
	Current bool   `json:"current"`
}

// gitHistoryDTO 是 GET /git/history 的回包。
type gitHistoryDTO struct {
	Entries []gitViewCommitDTO `json:"entries"`
	Refs    []gitViewRefDTO    `json:"refs"`
}

// gitCommitFileDTO 是提交里的单个变更文件：二进制行 insertions/deletions 记 0、binary=true。
type gitCommitFileDTO struct {
	Path       string `json:"path"`
	OldPath    string `json:"oldPath,omitempty"`
	Insertions int    `json:"insertions"`
	Deletions  int    `json:"deletions"`
	Binary     bool   `json:"binary"`
}

// gitCommitDetailDTO 是 GET /git/commit/{rev} 的回包：摘要 + 完整正文 + 文件表。
type gitCommitDetailDTO struct {
	Summary gitViewCommitDTO   `json:"summary"`
	Body    string             `json:"body"`
	Files   []gitCommitFileDTO `json:"files"`
}

// gitViewBranchDTO 是一条本地分支：upstreamGone 表示上游引用已被删（track 回 [gone]）。
type gitViewBranchDTO struct {
	Name         string `json:"name"`
	Current      bool   `json:"current"`
	Upstream     string `json:"upstream,omitempty"`
	Ahead        int    `json:"ahead"`
	Behind       int    `json:"behind"`
	UpstreamGone bool   `json:"upstreamGone"`
	Subject      string `json:"subject"`
}

// gitBranchesDTO 是 GET /git/branches 的回包。
type gitBranchesDTO struct {
	Branches []gitViewBranchDTO `json:"branches"`
}

// ---------- 历史 ----------

// collectGitHistory 取提交列表：`--exclude=refs/stash --all` 覆盖所有引用 + HEAD
// （含游离提交）但排除 stash 的 WIP 提交，--topo-order 保证父子顺序稳定（前端按它画轨道）。
// 空仓（还没有任何提交）`--all` 正常成功、输出空串：无需显式传 HEAD，也不依赖本地化报错文案判空。
func collectGitHistory(ctx context.Context, dir string, limit int) ([]gitViewCommitDTO, error) {
	out, err := runGitView(ctx, dir,
		"log", "--exclude=refs/stash", "--all", "--topo-order", "--no-color", "--no-decorate", "--date=iso-strict",
		"--format=%x1e%H%x00%h%x00%an%x00%aI%x00%s%x00%P", "-n", strconv.Itoa(limit))
	if err != nil {
		return nil, fmt.Errorf("读取提交历史失败：%s", err.Error())
	}
	entries := []gitViewCommitDTO{}
	for i, rec := range strings.Split(out, "\x1e") {
		// 首段是格式开头的 \x1e 之前（空），跳过。
		if i == 0 || rec == "" {
			continue
		}
		f := strings.Split(rec, "\x00")
		if len(f) < 6 {
			continue
		}
		entries = append(entries, gitViewCommitDTO{
			ID:      trimGitField(f[0]),
			ShortID: trimGitField(f[1]),
			Author:  trimGitField(f[2]),
			Date:    trimGitField(f[3]),
			Subject: trimGitField(f[4]),
			Parents: gitParents(f[5]),
		})
	}
	return entries, nil
}

// gitParents 拆 %P 的空格分隔父提交：无父（根提交）回空数组而非 nil，前端不必判空。
func gitParents(raw string) []string {
	parents := strings.Fields(trimGitField(raw))
	if parents == nil {
		return []string{}
	}
	return parents
}

// collectGitRefs 取引用装饰：heads/remotes/tags 一次 for-each-ref，annotated tag 用剥离后的
// `%(*objectname)` 当 target（否则指向 tag 对象，前端在轨道上对不上提交）。
// detached HEAD 没有 current 引用，补一条 HEAD（kind=head）让前端仍能标出选中提交。
func collectGitRefs(ctx context.Context, dir string) ([]gitViewRefDTO, error) {
	out, err := runGitView(ctx, dir, "for-each-ref", "--sort=-committerdate",
		"--format=%(refname)%00%(refname:short)%00%(objectname)%00%(*objectname)%00%(HEAD)",
		"refs/heads", "refs/remotes", "refs/tags")
	if err != nil {
		return []gitViewRefDTO{}, fmt.Errorf("读取引用失败：%s", err.Error())
	}
	refs := []gitViewRefDTO{}
	hasCurrent := false
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\x00")
		if len(f) < 5 {
			continue
		}
		name := trimGitField(f[1])
		target := trimGitField(f[2])
		if peeled := trimGitField(f[3]); peeled != "" {
			target = peeled
		}
		if name == "" || target == "" {
			continue
		}
		kind := ""
		switch {
		case strings.HasPrefix(f[0], "refs/heads/"):
			kind = "branch"
		case strings.HasPrefix(f[0], "refs/remotes/"):
			kind = "remote"
		case strings.HasPrefix(f[0], "refs/tags/"):
			kind = "tag"
		default:
			continue
		}
		current := trimGitField(f[4]) == "*"
		hasCurrent = hasCurrent || current
		refs = append(refs, gitViewRefDTO{Name: name, Target: target, Kind: kind, Current: current})
	}
	if !hasCurrent {
		if head, err := runGitView(ctx, dir, "rev-parse", "HEAD"); err == nil && head != "" {
			refs = append(refs, gitViewRefDTO{Name: "HEAD", Target: head, Kind: "head", Current: true})
		}
	}
	return refs, nil
}

// gitHistory 是 GET /api/threads/{id}/git/history?limit=200：提交列表 + 引用装饰。
func (s *Server) gitHistory(w http.ResponseWriter, r *http.Request) {
	// limit 缺省/非法/负数按默认 200，上限 500（照 crossh）；显式 0 是「一条都不要」，
	// 照 crossh list_history(0) 回空 entries + 空 refs，不能退化成默认 200。
	limit := gitHistoryDefaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			limit = min(n, gitHistoryMaxLimit)
		}
	}
	dir, ok := s.gitViewReadDir(w, r)
	if !ok {
		return
	}
	// 0 条：连 git 都不必跑（log/for-each-ref 才是贵的），直接回空 DTO；
	// thread/工作区校验仍走上面，404/400 口径不变。
	if limit == 0 {
		writeJSON(w, http.StatusOK, gitHistoryDTO{Entries: []gitViewCommitDTO{}, Refs: []gitViewRefDTO{}})
		return
	}
	entries, err := collectGitHistory(r.Context(), dir, limit)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	refs, err := collectGitRefs(r.Context(), dir)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, gitHistoryDTO{Entries: entries, Refs: refs})
}

// parseCommitDetail 拆 `git show -s --format=...%x00%B`：前六段是摘要字段，
// 第七段起都算正文（%B 里可以有换行），所以只能切前 6 个 NUL。
func parseCommitDetail(out string) (gitViewCommitDTO, string, error) {
	f := strings.SplitN(out, "\x00", 7)
	if len(f) < 7 {
		return gitViewCommitDTO{}, "", fmt.Errorf("Git 提交详情格式无效")
	}
	summary := gitViewCommitDTO{
		ID:      trimGitField(f[0]),
		ShortID: trimGitField(f[1]),
		Author:  trimGitField(f[2]),
		Date:    trimGitField(f[3]),
		Subject: trimGitField(f[4]),
		Parents: gitParents(f[5]),
	}
	// 提交主题允许为空（git commit --allow-empty-message），只校验提交 ID。
	if summary.ID == "" {
		return gitViewCommitDTO{}, "", fmt.Errorf("Git 提交详情格式无效")
	}
	return summary, trimGitField(f[6]), nil
}

// parseCommitFiles 解析 `git show --numstat -z`：重命名是空路径后接源/目标两段；
// 二进制行形如 `-\t-\tpath`（增删记 0，binary=true）。
func parseCommitFiles(out string) []gitCommitFileDTO {
	files := []gitCommitFileDTO{}
	walkGitNumstat(out, func(rec gitNumstatRecord) {
		binary := rec.added == "-" || rec.deleted == "-"
		files = append(files, gitCommitFileDTO{
			Path:       rec.path,
			OldPath:    rec.oldPath,
			Insertions: atoiNonNeg(rec.added),
			Deletions:  atoiNonNeg(rec.deleted),
			Binary:     binary,
		})
	})
	return files
}

// gitCommitDetail 是 GET /api/threads/{id}/git/commit/{rev}：摘要 + 正文 + 文件表。
func (s *Server) gitCommitDetail(w http.ResponseWriter, r *http.Request) {
	rev := r.PathValue("rev")
	if err := validateRev(rev); err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	dir, ok := s.gitViewReadDir(w, r)
	if !ok {
		return
	}
	meta, err := runGitView(r.Context(), dir, "show", "-s", "--no-color", "--no-decorate",
		"--date=iso-strict", "--format=%H%x00%h%x00%an%x00%aI%x00%s%x00%P%x00%B", rev, "--")
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("读取提交详情失败：%s", err.Error()))
		return
	}
	summary, body, err := parseCommitDetail(meta)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	numstat, err := runGitView(r.Context(), dir, "show", "--no-color", "--no-ext-diff", "--format=",
		"--numstat", "--find-renames", "--find-copies", "-z", rev, "--")
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("读取提交文件表失败：%s", err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, gitCommitDetailDTO{Summary: summary, Body: body, Files: parseCommitFiles(numstat)})
}

// gitCommitDiff 是 GET /api/threads/{id}/git/commit/{rev}/diff?path=&oldPath=：提交内单文件差异。
// 用 `-m --first-parent` 取相对第一父提交的补丁：plain `git show <merge> -- <path>` 对合并
// 提交默认无输出，而文件表却列得出文件；非合并提交下与普通 show 等价。
func (s *Server) gitCommitDiff(w http.ResponseWriter, r *http.Request) {
	rev := r.PathValue("rev")
	if err := validateRev(rev); err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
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
	dir, ok := s.gitViewReadDir(w, r)
	if !ok {
		return
	}
	// 重命名需同时给源与目标路径，和工作区 diff 同口径。
	paths := []string{path}
	if oldPath != "" {
		paths = append([]string{oldPath}, path)
	}
	args := append([]string{"show", "-m", "--first-parent", "--no-color", "--no-ext-diff", "--format=", "--unified=3",
		"--find-renames", "--find-copies", rev, "--"}, paths...)
	out, truncated, err := runGitViewRaw(r.Context(), dir, gitViewDiffMaxBytes, args...)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("读取差异失败：%s", err.Error()))
		return
	}
	if truncated {
		writeJSON(w, http.StatusOK, gitFileDiffDTO{TooLarge: true, Lines: []gitDiffLineDTO{}})
		return
	}
	// 取不到内容（如纯模式变更）：回空行列表，不算错。
	dto := parseGitDiff(out)
	if dto.Binary {
		old, newSrc := gitCommitImageSources(rev, path, oldPath)
		dto.Image = probeGitImageDiff(r.Context(), dir, old, newSrc)
	}
	writeJSON(w, http.StatusOK, dto)
}

// ---------- 分支 ----------

// parseTrackCount 从 `[ahead 2, behind 3]` 里取某个计数（照 crossh tracking_count）：
// 找不到标记回 0，数字后面紧跟 `,`/`]`/空格 或串尾。
func parseTrackCount(value, marker string) int {
	_, rest, ok := strings.Cut(value, marker)
	if !ok {
		return 0
	}
	if i := strings.IndexAny(rest, ",] "); i >= 0 {
		rest = rest[:i]
	}
	return atoiNonNeg(rest)
}

// parseTracking 解析 %(upstream:track)：`[gone]` 是上游已删，其余按 ahead/behind 取数。
func parseTracking(value string) (ahead, behind int, gone bool) {
	value = strings.TrimSpace(value)
	if value == "[gone]" {
		return 0, 0, true
	}
	return parseTrackCount(value, "ahead "), parseTrackCount(value, "behind "), false
}

// collectGitBranches 列本地分支：current 在前，其余按名字小写字典序（照 crossh）。
// %(HEAD) 是 `*`/空格，-z 输出下末字段后面紧跟换行，所以按 5 段一组切而不是按行切。
func collectGitBranches(ctx context.Context, dir string) ([]gitViewBranchDTO, error) {
	out, err := runGitView(ctx, dir, "for-each-ref", "--sort=-committerdate",
		"--format=%(HEAD)%00%(refname:short)%00%(upstream:short)%00%(upstream:track)%00%(subject)%00",
		"refs/heads")
	if err != nil {
		return []gitViewBranchDTO{}, fmt.Errorf("读取分支失败：%s", err.Error())
	}
	fields := strings.Split(out, "\x00")
	branches := []gitViewBranchDTO{}
	for i := 0; i+5 <= len(fields); i += 5 {
		name := trimGitField(fields[i+1])
		if name == "" {
			continue
		}
		ahead, behind, gone := parseTracking(fields[i+3])
		branch := gitViewBranchDTO{
			Name:         name,
			Current:      trimGitField(fields[i]) == "*",
			Ahead:        ahead,
			Behind:       behind,
			UpstreamGone: gone,
			Subject:      trimGitField(fields[i+4]),
		}
		if fields[i+2] != "" {
			branch.Upstream = trimGitField(fields[i+2])
		}
		branches = append(branches, branch)
	}
	sort.SliceStable(branches, func(a, b int) bool {
		if branches[a].Current != branches[b].Current {
			return branches[a].Current
		}
		return strings.ToLower(branches[a].Name) < strings.ToLower(branches[b].Name)
	})
	return branches, nil
}

// gitBranches 是 GET /api/threads/{id}/git/branches：本地分支列表。
func (s *Server) gitBranches(w http.ResponseWriter, r *http.Request) {
	dir, ok := s.gitViewReadDir(w, r)
	if !ok {
		return
	}
	branches, err := collectGitBranches(r.Context(), dir)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, gitBranchesDTO{Branches: branches})
}

// gitSwitchReq 是切换分支请求体。
type gitSwitchReq struct {
	Branch string `json:"branch"`
}

// validateBranchName 校验并 trim 分支名：空/超长/以 - 开头/check-ref-format 不过都算无效。
// 以 - 开头必须自己挡：分支名会进 git 参数，`--version` 这类会被当成选项。
func validateBranchName(ctx context.Context, dir, name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > 255 || strings.HasPrefix(trimmed, "-") || hasControlChar(trimmed) {
		return "", fmt.Errorf("分支名无效")
	}
	if _, err := runGitView(ctx, dir, "check-ref-format", "--branch", trimmed); err != nil {
		return "", fmt.Errorf("分支名无效")
	}
	return trimmed, nil
}

// gitSwitch 切换本地分支：POST /git/switch {branch}。
// 先 check-ref-format 校验再 switch（照 crossh switch_branch），不合法直接 400。
func (s *Server) gitSwitch(w http.ResponseWriter, r *http.Request) {
	var req gitSwitchReq
	if !decodeBody(w, r, &req) {
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		name, err := validateBranchName(ctx, dir, req.Branch)
		if err != nil {
			return err
		}
		_, err = runGitWrite(ctx, dir, "switch", "--quiet", "--", name)
		return gitWriteFail(err, "切换分支失败")
	})
}
