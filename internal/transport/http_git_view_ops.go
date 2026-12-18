package transport

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Git Viewer 的暂存/远端/工作树页口：命令与输入校验照 crossh
// （git_stash.rs / git_remote.rs / git_worktree.rs），只重写传输层。

// ---------- DTO ----------

// gitViewStashDTO 是一条 stash：selector 形如 stash@{0}，是 apply/pop/drop 的唯一入参。
type gitViewStashDTO struct {
	Selector string `json:"selector"`
	ID       string `json:"id"`
	Date     string `json:"date"`
	Message  string `json:"message"`
}

// gitStashesDTO 是 GET /git/stashes 的回包。
type gitStashesDTO struct {
	Stashes []gitViewStashDTO `json:"stashes"`
}

// gitViewRemoteDTO 是一个远端：push URL 未单独配置时留空（fetch 与 push 同址只在 git 里有意义）。
type gitViewRemoteDTO struct {
	Name     string `json:"name"`
	FetchURL string `json:"fetchUrl,omitempty"`
	PushURL  string `json:"pushUrl,omitempty"`
}

// gitRemotesDTO 是 GET /git/remotes 的回包。
type gitRemotesDTO struct {
	Remotes []gitViewRemoteDTO `json:"remotes"`
}

// gitViewWorktreeDTO 是一个工作树：isMain 是 porcelain 第一块（主工作树，不可删除）。
type gitViewWorktreeDTO struct {
	Path           string `json:"path"`
	Head           string `json:"head"`
	Branch         string `json:"branch,omitempty"`
	Detached       bool   `json:"detached"`
	Bare           bool   `json:"bare"`
	Locked         bool   `json:"locked"`
	LockReason     string `json:"lockReason,omitempty"`
	Prunable       bool   `json:"prunable"`
	PrunableReason string `json:"prunableReason,omitempty"`
	IsMain         bool   `json:"isMain"`
}

// gitWorktreesDTO 是 GET /git/worktrees 的回包。
type gitWorktreesDTO struct {
	Worktrees []gitViewWorktreeDTO `json:"worktrees"`
}

// ---------- 暂存（stash） ----------

// validStashSelector 校验 stash 引用：只认 stash@{数字}（照 crossh validate_selector）。
// selector 会进 git 参数，`--version` 这类绝不能被当成引用。
func validStashSelector(selector string) bool {
	rest, ok := strings.CutPrefix(selector, "stash@{")
	if !ok {
		return false
	}
	rest, ok = strings.CutSuffix(rest, "}")
	if !ok || rest == "" {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return false
		}
	}
	return true
}

// collectGitStashes 列 stash：一行一条，%gd/%H/%ci/%gs 用 NUL 分隔。
func collectGitStashes(ctx context.Context, dir string) ([]gitViewStashDTO, error) {
	out, err := runGitView(ctx, dir, "stash", "list", "--format=%gd%x00%H%x00%ci%x00%gs")
	if err != nil {
		return []gitViewStashDTO{}, fmt.Errorf("读取 Stash 列表失败：%s", err.Error())
	}
	stashes := []gitViewStashDTO{}
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\x00")
		if len(f) < 4 {
			return []gitViewStashDTO{}, fmt.Errorf("Git Stash 列表格式无效")
		}
		selector, id := trimGitField(f[0]), trimGitField(f[1])
		if selector == "" || id == "" {
			return []gitViewStashDTO{}, fmt.Errorf("Git Stash 列表格式无效")
		}
		stashes = append(stashes, gitViewStashDTO{
			Selector: selector,
			ID:       id,
			Date:     trimGitField(f[2]),
			Message:  trimGitField(f[3]),
		})
	}
	return stashes, nil
}

// gitStashes 是 GET /api/threads/{id}/git/stashes：stash 列表。
func (s *Server) gitStashes(w http.ResponseWriter, r *http.Request) {
	dir, ok := s.gitViewReadDir(w, r)
	if !ok {
		return
	}
	stashes, err := collectGitStashes(r.Context(), dir)
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, gitStashesDTO{Stashes: stashes})
}

// gitStashReq 是 stash 操作请求体：action ∈ push|apply|pop|drop，apply/pop/drop 必须带 selector。
type gitStashReq struct {
	Action   string `json:"action"`
	Selector string `json:"selector"`
}

// gitStash 是 POST /api/threads/{id}/git/stash：push/apply/pop/drop。
func (s *Server) gitStash(w http.ResponseWriter, r *http.Request) {
	var req gitStashReq
	if !decodeBody(w, r, &req) {
		return
	}
	// 先判动作再看 selector：未知动作报「操作无效」而不是「引用无效」。
	switch req.Action {
	case "push", "apply", "pop", "drop":
	default:
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("Stash 操作无效"))
		return
	}
	// push 不需要 selector；其余三个都要，先按契约口径校验（非法引用一律 400）。
	if req.Action != "push" && !validStashSelector(req.Selector) {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("Stash 引用无效"))
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		var args []string
		switch req.Action {
		case "push":
			// 未跟踪文件一并带走：Git 视图里未跟踪文件也在改动列表里。
			args = []string{"stash", "push", "--include-untracked"}
		case "apply", "pop":
			// --index 保持原来暂存/未暂存的分界，否则取回后全落回工作区。
			args = []string{"stash", req.Action, "--index", req.Selector}
		case "drop":
			args = []string{"stash", "drop", req.Selector}
		default:
			return fmt.Errorf("Stash 操作无效")
		}
		_, err := runGitWrite(ctx, dir, args...)
		return gitWriteFail(err, "Stash 操作失败")
	})
}

// ---------- 远端 ----------

// parseGitRemotes 解析 `git remote -v`：同名远端合并 fetch/push 地址，各取第一次出现的。
// 行格式是 `<name>\t<url> (fetch|push)`：按 tab 拆名字与地址（地址里允许有空格），再剥末尾标记；
// 空行/坏行跳过，空输出即空列表（照 crossh parse_remotes）。
func parseGitRemotes(output string) []gitViewRemoteDTO {
	remotes := []gitViewRemoteDTO{}
	index := map[string]int{}
	for _, line := range strings.Split(output, "\n") {
		name, rest, ok := strings.Cut(strings.TrimRight(line, "\r"), "\t")
		if !ok || name == "" {
			continue
		}
		kind := ""
		switch {
		case strings.HasSuffix(rest, " (fetch)"):
			kind = "(fetch)"
			rest = strings.TrimSuffix(rest, " (fetch)")
		case strings.HasSuffix(rest, " (push)"):
			kind = "(push)"
			rest = strings.TrimSuffix(rest, " (push)")
		default:
			continue
		}
		url := rest
		if url == "" {
			continue
		}
		at, ok := index[name]
		if !ok {
			remotes = append(remotes, gitViewRemoteDTO{Name: name})
			at = len(remotes) - 1
			index[name] = at
		}
		if kind == "(fetch)" && remotes[at].FetchURL == "" {
			remotes[at].FetchURL = url
		}
		if kind == "(push)" && remotes[at].PushURL == "" {
			remotes[at].PushURL = url
		}
	}
	return remotes
}

// gitRemotes 是 GET /api/threads/{id}/git/remotes：远端列表。
func (s *Server) gitRemotes(w http.ResponseWriter, r *http.Request) {
	dir, ok := s.gitViewReadDir(w, r)
	if !ok {
		return
	}
	out, err := runGitView(r.Context(), dir, "remote", "-v")
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("读取远端失败：%s", err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, gitRemotesDTO{Remotes: parseGitRemotes(out)})
}

// validateRemoteName 校验远端名（照 crossh validate_remote）：只允许字母数字与 ._-/，
// 且不能以 - / . 开头、以 / . 结尾、含 // 或 ..——名字会进 git 参数，`--all` 之类必挡。
func validateRemoteName(name string) error {
	if name == "" || len(name) > 255 {
		return fmt.Errorf("远端名称无效")
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		ok := c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
			c == '.' || c == '_' || c == '-' || c == '/'
		if !ok {
			return fmt.Errorf("远端名称无效")
		}
	}
	if strings.HasPrefix(name, "-") || strings.HasPrefix(name, "/") || strings.HasPrefix(name, ".") ||
		strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") ||
		strings.Contains(name, "//") || strings.Contains(name, "..") {
		return fmt.Errorf("远端名称无效")
	}
	return nil
}

// validateRemoteURL 校验远端地址（照 crossh validate_remote_url）：
// 挡掉控制字符与选项注入，并拦截能在 fetch 时执行任意命令的 remote helper（ext:: / fd::）
// 与 --upload-pack / --receive-pack / --exec= 子串绕法。
func validateRemoteURL(url string) error {
	if url == "" || len(url) > 2048 {
		return fmt.Errorf("远端地址无效")
	}
	if strings.HasPrefix(url, "-") || hasControlChar(url) {
		return fmt.Errorf("远端地址无效")
	}
	lower := strings.ToLower(strings.TrimLeft(url, " \t"))
	if strings.HasPrefix(lower, "ext::") || strings.HasPrefix(lower, "fd::") {
		return fmt.Errorf("远端地址无效")
	}
	if strings.Contains(lower, "--upload-pack") ||
		strings.Contains(lower, "--receive-pack") ||
		strings.Contains(lower, "--exec=") {
		return fmt.Errorf("远端地址无效")
	}
	return nil
}

// gitRemoteReq 是远端操作请求体：action ∈ add|remove|fetch|fetchAll。
type gitRemoteReq struct {
	Action string `json:"action"`
	Name   string `json:"name"`
	URL    string `json:"url"`
}

// gitRemote 是 POST /api/threads/{id}/git/remote：add/remove/fetch/fetchAll。
func (s *Server) gitRemote(w http.ResponseWriter, r *http.Request) {
	var req gitRemoteReq
	if !decodeBody(w, r, &req) {
		return
	}
	name, url := strings.TrimSpace(req.Name), strings.TrimSpace(req.URL)
	switch req.Action {
	case "add":
		if err := validateRemoteName(name); err != nil {
			writeErr(w, r, http.StatusBadRequest, err)
			return
		}
		if err := validateRemoteURL(url); err != nil {
			writeErr(w, r, http.StatusBadRequest, err)
			return
		}
	case "remove", "fetch":
		if err := validateRemoteName(name); err != nil {
			writeErr(w, r, http.StatusBadRequest, err)
			return
		}
	case "fetchAll":
	default:
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("远端操作无效"))
		return
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		var args []string
		switch req.Action {
		case "add":
			args = []string{"remote", "add", name, url}
		case "remove":
			args = []string{"remote", "remove", name}
		case "fetch":
			// --prune：远端已删的分支本地也随之消失，否则分支列表永远清不掉。
			args = []string{"fetch", "--prune", name}
		case "fetchAll":
			args = []string{"fetch", "--prune", "--all"}
		}
		_, err := runGitWrite(ctx, dir, args...)
		return gitWriteFail(err, "远端操作失败")
	})
}

// ---------- 工作树 ----------

// parseWorktrees 解析 `git worktree list --porcelain`：空行分块，缺 worktree/HEAD 的残块丢弃
// （照 crossh parse_worktrees）；第一块 accepted 记为主工作树。
func parseWorktrees(output string) []gitViewWorktreeDTO {
	entries := []gitViewWorktreeDTO{}
	var cur gitViewWorktreeDTO
	hasCur := false
	lines := append(strings.Split(output, "\n"), "")
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if line == "" {
			if hasCur && cur.Path != "" && cur.Head != "" {
				cur.IsMain = len(entries) == 0
				if full, ok := strings.CutPrefix(cur.Branch, "refs/heads/"); ok {
					cur.Branch = full
				}
				entries = append(entries, cur)
			}
			cur = gitViewWorktreeDTO{}
			hasCur = false
			continue
		}
		hasCur = true
		switch {
		case strings.HasPrefix(line, "worktree "):
			cur.Path = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
		case strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimSpace(strings.TrimPrefix(line, "branch "))
		case line == "detached":
			cur.Detached = true
		case line == "bare":
			cur.Bare = true
		case line == "locked":
			cur.Locked = true
		case strings.HasPrefix(line, "locked "):
			cur.Locked = true
			cur.LockReason = strings.TrimPrefix(line, "locked ")
		case line == "prunable":
			cur.Prunable = true
		case strings.HasPrefix(line, "prunable "):
			cur.Prunable = true
			cur.PrunableReason = strings.TrimPrefix(line, "prunable ")
		}
	}
	return entries
}

// gitWorktrees 是 GET /api/threads/{id}/git/worktrees：工作树列表。
func (s *Server) gitWorktrees(w http.ResponseWriter, r *http.Request) {
	dir, ok := s.gitViewReadDir(w, r)
	if !ok {
		return
	}
	out, err := runGitView(r.Context(), dir, "worktree", "list", "--porcelain")
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("读取工作树失败：%s", err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, gitWorktreesDTO{Worktrees: parseWorktrees(out)})
}

// validateWorktreePath 校验工作树路径（照 crossh validate_worktree_path）：
// 必填、≤4096、不以 - 开头、无控制字符——路径进 git 参数，`--` 与选项样式的值必挡。
// 只挡恶形不入参；是否在受管范围内由 resolveManagedWorktreePath 判。
func validateWorktreePath(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" || len(trimmed) > 4096 || trimmed == "--" || strings.HasPrefix(trimmed, "-") ||
		hasControlChar(trimmed) {
		return "", fmt.Errorf("工作树路径无效")
	}
	return trimmed, nil
}

// resolveManagedWorktreePath 是工作树受管边界：add/remove 共用同一口径——
// 工作树路径必须落在该 Thread 的 workspace 根之内，且不能位于 .git 目录下。
// 相对路径按 workspace 根解释；绝对路径同样必须已在根内。路径可能尚不存在（add 是新建），
// 所以沿目录向下找最深的存在祖先先 EvalSymlinks，再拼回剩余部分判断：
// 不能经软链目录（workspace/link-out/wt）逃出工作区。workspace 本身先归一到真实路径
// （macOS /var 到 /private/var），与 worktreePathsEqual 的比法同源。
func resolveManagedWorktreePath(workspace, path string) (string, error) {
	base, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		base = filepath.Clean(workspace)
	}
	candidate := path
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(base, candidate)
	}
	candidate = filepath.Clean(candidate)
	real := candidate
	probe := candidate
	for {
		if resolved, rerr := filepath.EvalSymlinks(probe); rerr == nil {
			if probe == candidate {
				real = resolved
			} else if rest, rerr := filepath.Rel(probe, candidate); rerr == nil {
				real = filepath.Join(resolved, rest)
			}
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	rel, err := filepath.Rel(base, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("工作树路径超出当前工作区范围：只允许工作区 %s 内的路径（且不能位于 .git 目录下）", base)
	}
	if rel == "." {
		return "", fmt.Errorf("工作树路径不能是工作区根目录本身：只允许工作区 %s 内的子目录", base)
	}
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.EqualFold(seg, ".git") {
			return "", fmt.Errorf("工作树路径不能位于 .git 目录下：只允许工作区 %s 内的普通目录", base)
		}
	}
	return real, nil
}

// worktreePathsEqual 比两个工作树路径：macOS 上 /var 是到 /private/var 的符号链接，
// 临时目录与 porcelain 输出常分处两边，所以先按原串/清理后比，再退回解析符号链接比。
func worktreePathsEqual(a, b string) bool {
	if a == b || filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		return false
	}
	return ra == rb
}

// worktreeDirty 判该工作树有未提交改动：`git status --porcelain` 有任何非空白输出即脏。
func worktreeDirty(ctx context.Context, path string) (bool, error) {
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		return false, fmt.Errorf("工作树路径不存在")
	}
	out, err := runGitView(ctx, path, "status", "--porcelain")
	if err != nil {
		return false, fmt.Errorf("读取工作树状态失败：%s", err.Error())
	}
	return out != "", nil
}

// gitWorktreeReq 是工作树操作请求体：action ∈ add|remove|prune|lock|unlock。
type gitWorktreeReq struct {
	Action string `json:"action"`
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Reason string `json:"reason"`
	Force  bool   `json:"force"`
}

// gitWorktree 是 POST /api/threads/{id}/git/worktree：工作树增删/清理/加解锁。
func (s *Server) gitWorktree(w http.ResponseWriter, r *http.Request) {
	var req gitWorktreeReq
	if !decodeBody(w, r, &req) {
		return
	}
	action := req.Action
	// 先判动作再校验其余字段：未知动作报「操作无效」而不是「路径无效」。
	switch action {
	case "add", "remove", "prune", "lock", "unlock":
	default:
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("工作树操作无效"))
		return
	}
	if action != "prune" {
		path, err := validateWorktreePath(req.Path)
		if err != nil {
			writeErr(w, r, http.StatusBadRequest, err)
			return
		}
		req.Path = path
	}
	if action == "lock" {
		reason := strings.TrimSpace(req.Reason)
		if hasControlChar(reason) {
			writeErr(w, r, http.StatusBadRequest, fmt.Errorf("锁定原因无效"))
			return
		}
		req.Reason = reason
	}
	s.gitViewWrite(w, r, func(ctx context.Context, dir string) error {
		switch action {
		case "add":
			// 新建与删除同一受管口径：只能在工作区根内（且不在 .git 下）建工作树，
			// 不能凭参数在工作区外任意可写目录落盘。
			managed, err := resolveManagedWorktreePath(dir, req.Path)
			if err != nil {
				return err
			}
			return addWorktree(ctx, dir, managed, req.Branch)
		case "remove":
			if _, err := resolveManagedWorktreePath(dir, req.Path); err != nil {
				return err
			}
			return removeWorktree(ctx, dir, req.Path, req.Force)
		case "prune":
			_, err := runGitWrite(ctx, dir, "worktree", "prune")
			return gitWriteFail(err, "清理工作树失败")
		case "lock":
			args := []string{"worktree", "lock"}
			if req.Reason != "" {
				args = append(args, "--reason", req.Reason)
			}
			_, err := runGitWrite(ctx, dir, append(args, "--", req.Path)...)
			return gitWriteFail(err, "锁定工作树失败")
		default: // unlock
			_, err := runGitWrite(ctx, dir, "worktree", "unlock", "--", req.Path)
			return gitWriteFail(err, "解锁工作树失败")
		}
	})
}

// addWorktree 新建工作树：branch 空沿用当前 HEAD，已存在的分支直接检出，不存在的用 -b 新建。
func addWorktree(ctx context.Context, dir, path, branch string) error {
	name := strings.TrimSpace(branch)
	args := []string{"worktree", "add"}
	switch {
	case name == "":
		args = append(args, path)
	default:
		checked, err := validateBranchName(ctx, dir, name)
		if err != nil {
			return err
		}
		if _, err := runGitView(ctx, dir, "show-ref", "--verify", "refs/heads/"+checked); err == nil {
			args = append(args, path, checked)
		} else {
			args = append(args, "-b", checked, path)
		}
	}
	_, err := runGitWrite(ctx, dir, args...)
	return gitWriteFail(err, "新建工作树失败")
}

// removeWorktree 删除工作树：主工作树、列表外路径、工作区外路径一律拒（防越界删任意目录），
// 脏工作树要 force 二次确认（照 crossh remove_worktree）。调用方已先过 resolveManagedWorktreePath。
func removeWorktree(ctx context.Context, dir, path string, force bool) error {
	out, err := runGitView(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return fmt.Errorf("读取工作树失败：%s", err.Error())
	}
	entries := parseWorktrees(out)
	if len(entries) > 0 && worktreePathsEqual(entries[0].Path, path) {
		return fmt.Errorf("主工作树不可删除")
	}
	// 只允许删 git 自己登记过的工作树：前端传的路径不能变成任意目录删除。
	known := false
	for _, entry := range entries {
		if worktreePathsEqual(entry.Path, path) {
			known = true
			break
		}
	}
	if !known {
		return fmt.Errorf("工作树路径无效")
	}
	dirty, derr := worktreeDirty(ctx, path)
	if derr != nil {
		// 目录已不在（prunable）：非强制时把原因透给用户，强制时交给 git 自己收尾。
		if !force {
			return derr
		}
	} else if dirty && !force {
		// 此文案被 web/src/components/git/WorktreesPage.tsx 精确匹配（触发强制删除二次确认），
		// 改一个字确认条就不再弹；要改得两边一起改。
		return fmt.Errorf("工作树有未提交改动，需二次确认后强制删除")
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	_, err = runGitWrite(ctx, dir, append(args, "--", path)...)
	return gitWriteFail(err, "删除工作树失败")
}
