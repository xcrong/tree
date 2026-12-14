package transport

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// gitStatusDTO 是 GET /api/threads/{id}/git 的回包：选中 Thread 工作区的 git 一眼状态。
// IsGit=false 表示非 git 仓（/tmp/tree、空目录、无 HEAD 等），前端直接隐藏该段，不抛错。
type gitStatusDTO struct {
	IsGit      bool   `json:"isGit"`
	Branch     string `json:"branch,omitempty"`
	Upstream   string `json:"upstream,omitempty"`
	Hash       string `json:"hash,omitempty"`
	Ahead      int    `json:"ahead,omitempty"`
	Behind     int    `json:"behind,omitempty"`
	Staged     int    `json:"staged,omitempty"`
	Unstaged   int    `json:"unstaged,omitempty"`
	Untracked  int    `json:"untracked,omitempty"`
	Insertions int    `json:"insertions,omitempty"`
	Deletions  int    `json:"deletions,omitempty"`
	Dirty      bool   `json:"dirty,omitempty"`
}

// gitPathState 是 per-path 的统一状态：短 TTL 缓存（git status 在大仓 100ms+，
// 底栏 5s 轮询 + 多端同看同一仓时不反复 fork）+ 后台 fetch 节拍 + 写槽。
type gitPathState struct {
	cacheAt  time.Time
	hasCache bool
	dto      gitStatusDTO
	fetchAt  time.Time
	writing  bool
}

const gitCacheTTL = 3 * time.Second

// gitStateMaxPaths 是 per-path 状态表上限，超出按活跃时间删最旧一半防无界增长。
const gitStateMaxPaths = 256

var (
	gitStateMu sync.Mutex
	gitStates  = map[string]*gitPathState{}
)

// gitStateFor 取（或建）path 状态，调用方须持有 gitStateMu。
func gitStateFor(path string) *gitPathState {
	st, ok := gitStates[path]
	if !ok {
		st = &gitPathState{}
		gitStates[path] = st
	}
	return st
}

// evictGitStatesLocked 超上限按活跃时间（缓存/抓取取晚者）删最旧一半，调用方须持有 gitStateMu。
func evictGitStatesLocked() {
	if len(gitStates) < gitStateMaxPaths {
		return
	}
	type kv struct {
		k  string
		at time.Time
	}
	items := make([]kv, 0, len(gitStates))
	for k, st := range gitStates {
		at := st.cacheAt
		if st.fetchAt.After(at) {
			at = st.fetchAt
		}
		items = append(items, kv{k, at})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].at.Before(items[j].at) })
	for _, it := range items[:len(items)/2] {
		delete(gitStates, it.k)
	}
}

func getGitCache(path string) (gitStatusDTO, bool) {
	gitStateMu.Lock()
	defer gitStateMu.Unlock()
	st, ok := gitStates[path]
	if !ok || !st.hasCache {
		return gitStatusDTO{}, false
	}
	if time.Since(st.cacheAt) > gitCacheTTL {
		st.hasCache = false
		return gitStatusDTO{}, false
	}
	return st.dto, true
}

func setGitCache(path string, dto gitStatusDTO) {
	gitStateMu.Lock()
	defer gitStateMu.Unlock()
	if _, ok := gitStates[path]; !ok {
		evictGitStatesLocked()
	}
	st := gitStateFor(path)
	st.cacheAt = time.Now()
	st.hasCache = true
	st.dto = dto
}

// clearGitCache 删掉该 path 的短 TTL 缓存：写后状态已变，下一读必须重新采集。
func clearGitCache(path string) {
	gitStateMu.Lock()
	defer gitStateMu.Unlock()
	if st, ok := gitStates[path]; ok {
		st.hasCache = false
	}
}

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
	var capW *capWriter
	var outW io.Writer = &buf
	if opts.maxBytes > 0 {
		capW = &capWriter{limit: opts.maxBytes}
		outW = capW
	}
	cmd.Stdout = outW
	if opts.combined {
		// GIT_TERMINAL_PROMPT=0 阻止 https 凭证交互导致死等到超时；stdin 不接（默认 /dev/null 语义）。
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		cmd.Stderr = outW
	}
	err := cmd.Run()
	raw := buf.String()
	if capW != nil {
		raw = capW.buf.String()
	}
	text := strings.TrimSpace(raw)
	truncated := capW != nil && capW.trunc
	if truncated {
		if idx := strings.LastIndexByte(text, '\n'); idx >= 0 {
			text = text[:idx]
		}
	}
	if err != nil {
		if opts.combined {
			msg := tailGitOutput(text)
			if msg == "" {
				msg = err.Error()
			}
			return "", false, fmt.Errorf("%s", msg)
		}
		if capW != nil && capW.buf.Len() > 0 {
			return text, truncated, nil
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

// gitRepoHead 是 status/diff 共用的前置采集：LookPath + Stat + rev-parse 三连，
// 顺带取 branch/hash/upstream 原值（detached 回退由各调用方按原口径处理）。
// isGit=false 表示非仓/无 git 二进制/目录不存在（调用方回各自 IsGit=false 口径）。
func gitRepoHead(ctx context.Context, dir string) (isGit bool, branch, hash, upstream string) {
	if _, err := exec.LookPath("git"); err != nil {
		return false, "", "", ""
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return false, "", "", ""
	}
	if _, err := runGit(ctx, dir, "rev-parse", "--git-dir"); err != nil {
		return false, "", "", ""
	}
	if b, err := runGit(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		branch = b
	}
	if h, err := runGit(ctx, dir, "rev-parse", "--short", "HEAD"); err == nil {
		hash = h
	}
	if u, err := runGit(ctx, dir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err == nil {
		upstream = u
	}
	return true, branch, hash, upstream
}

// 未追踪新增行数有界口径：底栏 5s 轮询 + 3s 缓存下枚举/读文件不能无界（大仓可有上万未追踪）。
// 按 ls-files --others 排序确定性取前 1000 个文件、累计读满 8 MiB 即停并截断，
// 与 2s read 超时同向兜底：超限只少算新增行数，不拖死接口。
const (
	gitUntrackedMaxFiles = 1000
	gitUntrackedMaxBytes = 8 << 20
	// 二进制嗅探窗口：与 git 判定一致，前若干 KB 含 NUL 即二进制。
	gitBinarySniffBytes = 8000
)

// untrackedLines 枚举 dir 下未追踪文件并累加文本行数（删除恒 0）。
// status 参数不变（Untracked 仍按折叠口径计数），这里另用 ls-files --others 逐文件展开，
// -z 输出免路径引号/空格/中文转义坑，且尊重 .gitignore；已 git add 的文件不在其列，
// 与 --cached numstat 天然不重。读文件数行而非逐个 fork diff --no-index：
// 后者每文件一次进程 + 退出码 1 的口径绕行，在 2s 超时内更容易雪崩。
func untrackedLines(ctx context.Context, dir string) int {
	out, _, err := runGitCmd(ctx, dir, gitRunOptions{timeout: gitReadTimeout, maxBytes: gitUntrackedMaxBytes}, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil && out == "" {
		return 0
	}
	paths := strings.Split(out, "\x00")
	sort.Strings(paths)
	total := 0
	budget := gitUntrackedMaxBytes
	done := 0
	for _, rel := range paths {
		if done >= gitUntrackedMaxFiles || budget <= 0 {
			break
		}
		if rel == "" {
			continue
		}
		done++
		full := filepath.Join(dir, rel)
		// 非普通文件（FIFO/设备/软链）直接跳过：Open FIFO 可能阻塞到 2s 超时外。
		if fi, err := os.Lstat(full); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		f, err := os.Open(full)
		if err != nil {
			continue
		}
		n, read := countUntrackedFileLines(f, budget)
		f.Close()
		total += n
		budget -= read
	}
	return total
}

// countUntrackedFileLines 数单个文件文本行数（与 parseNumstat 口径对齐）：
// 二进制（含 NUL 于嗅探窗口）/空文件回 0；末行无换行符算 1 行；
// 至多读 budget 字节（扫描窗口与行数口径同源，超界按已读字节算截断行数）。
func countUntrackedFileLines(f *os.File, budget int) (lines, read int) {
	// 预算按文件大小计账（二进制不读也能扣完），避免巨型二进制把后续文本全饿死。
	if fi, err := f.Stat(); err == nil {
		if fi.Size() <= int64(budget) {
			read = int(fi.Size())
		} else {
			read = budget
		}
	}
	buf := make([]byte, 32<<10)
	var last byte
	var got bool
	consumed := 0
	for consumed < budget {
		want := min(len(buf), budget-consumed)
		n, err := f.Read(buf[:want])
		if n > 0 {
			chunk := buf[:n]
			if !got && consumed == 0 {
				window := chunk
				if len(window) > gitBinarySniffBytes {
					window = window[:gitBinarySniffBytes]
				}
				if bytes.IndexByte(window, 0) >= 0 {
					return 0, read
				}
			}
			lines += bytes.Count(chunk, []byte("\n"))
			last = chunk[n-1]
			got = true
			consumed += n
		}
		if err != nil {
			break
		}
	}
	if read == 0 {
		read = consumed
	}
	if got && last != '\n' {
		lines++
	}
	return lines, read
}

// collectGitStatus 对 dir 跑只读 git 四连取一眼状态：非仓/无 git 二进制一律 IsGit=false（不 500）。
func collectGitStatus(ctx context.Context, dir string) gitStatusDTO {
	isGit, branch, hash, upstream := gitRepoHead(ctx, dir)
	if !isGit {
		return gitStatusDTO{IsGit: false}
	}
	dto := gitStatusDTO{IsGit: true}
	dto.Branch = branch
	if hash != "" {
		dto.Hash = hash
		// detached HEAD 时 rev-parse --abbrev-ref 回 "HEAD"，用 hash 当 branch 展示。
		if dto.Branch == "" || dto.Branch == "HEAD" {
			dto.Branch = hash
		}
	}
	// 无提交的新仓：branch 有（如 main）但 hash 为空，照常展示 branch。
	// upstream 取不到（未设/ detached）就留空，不影响其他字段。
	dto.Upstream = upstream
	statusOut, err := runGit(ctx, dir, "status", "--porcelain=v1", "-b", "--untracked-files=normal")
	if err == nil {
		lines := strings.Split(statusOut, "\n")
		if len(lines) > 0 {
			dto.Ahead, dto.Behind = parseAheadBehind(lines[0])
		}
		for _, line := range lines[1:] {
			if len(line) < 2 {
				continue
			}
			x, y := line[0], line[1]
			if x == '?' && y == '?' {
				dto.Untracked++
				continue
			}
			if x != ' ' && x != '?' {
				dto.Staged++
			}
			if y != ' ' && y != '?' {
				dto.Unstaged++
			}
		}
	}
	// numstat 求和（未暂存 + 已暂存）：任一失败不影响已解析的 branch/status，只少增删行。
	if out, err := runGit(ctx, dir, "diff", "--numstat"); err == nil {
		ins, del := parseNumstat(out)
		dto.Insertions += ins
		dto.Deletions += del
	}
	if out, err := runGit(ctx, dir, "diff", "--cached", "--numstat"); err == nil {
		ins, del := parseNumstat(out)
		dto.Insertions += ins
		dto.Deletions += del
	}
	// 未追踪文件不在任一 numstat 里（git diff 只看已跟踪），单独展开逐文件补新增行数。
	dto.Insertions += untrackedLines(ctx, dir)
	dto.Dirty = dto.Staged+dto.Unstaged+dto.Untracked > 0
	return dto
}

// resolveThreadWorkdir 按 id 找 Thread/SubThread，取 workspaces[0].Path。
// 找不到回 404 文案错；存在但 workspaces 为空时 dir 为空串，由调用方各自处理。
func (s *Server) resolveThreadWorkdir(id string) (string, error) {
	if t, ok := s.eng.GetThread(id); ok {
		if len(t.Workspaces) > 0 {
			return t.Workspaces[0].Path, nil
		}
		return "", nil
	}
	if st, ok := s.eng.GetSubThread(id); ok {
		if len(st.Workspaces) > 0 {
			return st.Workspaces[0].Path, nil
		}
		return "", nil
	}
	return "", fmt.Errorf("Thread %s 不存在", id)
}

// gitFetchEvery 是后台 fetch 节拍：ahead/behind 只跟本地 remote-tracking ref 比，
// 不 fetch 就永远停在旧值，底栏 pull 按钮会在「远端其实有新提交」时一直藏死。
// per-workdir 最多 5min 一次，首个请求即放行（新开 Thread 不用等节拍）。
const gitFetchEvery = 5 * time.Minute

// maybeBackgroundFetch 在读状态的路上顺带触发一次后台 fetch（fire-and-forget）：
// 抢不到写槽（pull/push 正在跑）就跳过等下一轮；成功清状态缓存，让下一次 GET 重新采集出
// 真实的 behind；失败只留 debug 日志（私有仓凭证缺失、无 remote 等静默退化）。
func maybeBackgroundFetch(dir string) {
	gitStateMu.Lock()
	if _, ok := gitStates[dir]; !ok {
		evictGitStatesLocked()
	}
	st := gitStateFor(dir)
	if !st.fetchAt.IsZero() && time.Since(st.fetchAt) < gitFetchEvery {
		gitStateMu.Unlock()
		return
	}
	st.fetchAt = time.Now()
	gitStateMu.Unlock()
	go func() {
		if !tryAcquireGitWrite(dir) {
			// 抢不到写槽（pull/push 在跑）：抹掉时间戳让下个 tick 立刻重试，不白等 5min。
			gitStateMu.Lock()
			if cur, ok := gitStates[dir]; ok {
				cur.fetchAt = time.Time{}
			}
			gitStateMu.Unlock()
			return
		}
		defer releaseGitWrite(dir)
		if _, err := runGitWrite(context.Background(), dir, "fetch", "--prune", "--all"); err != nil {
			slog.Debug("后台 git fetch 失败", "dir", dir, "err", err)
			return
		}
		clearGitCache(dir)
	}()
}

// gitStatus 取选中 Thread 工作区的 git 一眼状态：GET /api/threads/{id}/git。
// workdir 只从服务端 Thread 取（workspaces[0].Path），不信任 query/body 的 path，防目录穿越。
// 非仓回 {isGit:false}（200，前端隐藏该段）；thread 不存在 404；git 失败不 500。
func (s *Server) gitStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir, err := s.resolveThreadWorkdir(id)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, err)
		return
	}
	if strings.TrimSpace(dir) == "" {
		writeJSON(w, http.StatusOK, gitStatusDTO{IsGit: false})
		return
	}
	// 先推一次节流的后台 fetch：本轮仍回缓存/旧值，十几秒后的下一轮才见真实 behind。
	maybeBackgroundFetch(dir)
	if cached, ok := getGitCache(dir); ok {
		writeJSON(w, http.StatusOK, cached)
		return
	}
	dto := collectGitStatus(r.Context(), dir)
	setGitCache(dir, dto)
	writeJSON(w, http.StatusOK, dto)
}

// gitDiffDTO 是 GET /api/threads/{id}/git/diff 的回包：选中 Thread 工作区的未提交改动。
// Unstaged/Staged 是 -U3 统一 diff 原文（前端按文件切块渲染），Untracked 只有路径
// （未跟踪文件不进 git diff）；Truncated=true 表示任一侧按行截断。
type gitDiffDTO struct {
	IsGit     bool     `json:"isGit"`
	Branch    string   `json:"branch,omitempty"`
	Hash      string   `json:"hash,omitempty"`
	Unstaged  string   `json:"unstaged,omitempty"`
	Staged    string   `json:"staged,omitempty"`
	Untracked []string `json:"untracked,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

// gitDiffMaxBytes 是单侧 diff 文本上限：超出即截断并置 truncated，
// 防生成物/锁文件这类超大改动把回包和前端渲染撑爆。
const gitDiffMaxBytes = 512 << 10

// gitDiffTimeout 比只读 runGit 的 2s 宽：大仓首次 diff 要扫全树，2s 会误杀。
const gitDiffTimeout = 10 * time.Second

// gitDiffUntrackedMax 是未跟踪路径列表上限（只影响展示，超出置 truncated）。
const gitDiffUntrackedMax = 500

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

// runGitCapture 是带输出上限的只读 git 采集（diff 用，超时与 runGit 分开）。
// 返回 (文本, 是否截断, err)；截断后按最后整行切，避免前端解析出半行假 @@ 头。
func runGitCapture(ctx context.Context, dir string, args ...string) (string, bool, error) {
	return runGitCmd(ctx, dir, gitRunOptions{timeout: gitDiffTimeout, maxBytes: gitDiffMaxBytes}, args...)
}

// parseUntracked 从 `git status --porcelain=v1 -z` 的输出里取未跟踪路径（?? 开头记录）。
// -z 下路径不转义，空格/中文原样保留；超过 limit 条即截断。
func parseUntracked(out string, limit int) ([]string, bool) {
	paths := make([]string, 0, 16)
	for _, rec := range strings.Split(out, "\x00") {
		if len(rec) < 4 || rec[0] != '?' || rec[1] != '?' || rec[2] != ' ' {
			continue
		}
		if len(paths) >= limit {
			return paths, true
		}
		paths = append(paths, rec[3:])
	}
	return paths, false
}

// collectGitDiff 对 dir 跑只读 git 采集：非仓/无 git 二进制一律 IsGit=false（不 500）。
// diff 失败（如 unborn HEAD）不致命，该侧留空，未跟踪列表仍照常回。
func collectGitDiff(ctx context.Context, dir string) gitDiffDTO {
	dto := gitDiffDTO{}
	isGit, branch, hash, _ := gitRepoHead(ctx, dir)
	if !isGit {
		return dto
	}
	dto.IsGit = true
	dto.Hash = hash
	dto.Branch = branch
	// detached HEAD 回 "HEAD"，用 hash 当 branch 展示（与底栏一眼状态同口径）。
	if dto.Branch == "HEAD" && dto.Hash != "" {
		dto.Branch = dto.Hash
	}
	unstaged, ut, err := runGitCapture(ctx, dir, "diff", "--no-color", "--no-ext-diff", "--patch")
	if err == nil {
		dto.Unstaged = unstaged
	}
	staged, st, err := runGitCapture(ctx, dir, "diff", "--cached", "--no-color", "--no-ext-diff", "--patch")
	if err == nil {
		dto.Staged = staged
	}
	untracked, unt := []string(nil), false
	if out, err := runGit(ctx, dir, "status", "--porcelain=v1", "-z", "--untracked-files=normal"); err == nil {
		untracked, unt = parseUntracked(out, gitDiffUntrackedMax)
	}
	dto.Untracked = untracked
	dto.Truncated = ut || st || unt
	return dto
}

// gitDiff 取选中 Thread 工作区的未提交改动：GET /api/threads/{id}/git/diff。
// 只读，不写缓存（改动随工具调用实时变，前端只在打开该 Tab 时拉 + 手动刷新）。
func (s *Server) gitDiff(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir, err := s.resolveThreadWorkdir(id)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, err)
		return
	}
	if strings.TrimSpace(dir) == "" {
		writeJSON(w, http.StatusOK, gitDiffDTO{IsGit: false})
		return
	}
	writeJSON(w, http.StatusOK, collectGitDiff(r.Context(), dir))
}

// gitActionDTO 是 pull/push 写操作的回包：ok + 简短中文 + 拉取后的最新一眼状态。
type gitActionDTO struct {
	OK      bool          `json:"ok"`
	Message string        `json:"message"`
	Git     *gitStatusDTO `json:"git,omitempty"`
}

// git 写互斥：粒度 per-workdir（gitPathState.writing），防连点/多端并发 pull/push 互踩。
// tryAcquireGitWrite 抢占 dir 写槽：已有人在跑立刻回 false（调用方回 409），不阻塞。
func tryAcquireGitWrite(dir string) bool {
	gitStateMu.Lock()
	defer gitStateMu.Unlock()
	st := gitStateFor(dir)
	if st.writing {
		return false
	}
	st.writing = true
	return true
}

// releaseGitWrite 释放 dir 写槽：成败都要调（defer）。
func releaseGitWrite(dir string) {
	gitStateMu.Lock()
	defer gitStateMu.Unlock()
	if st, ok := gitStates[dir]; ok {
		st.writing = false
	}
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

// runGitWrite 是 git 写调用：与只读 runGit 分开，写操作永不经只读口。
// git -C <dir> + 60s 超时（网络操作），合并 stderr 便于带回原因。
func runGitWrite(ctx context.Context, dir string, args ...string) (string, error) {
	text, _, err := runGitCmd(ctx, dir, gitRunOptions{timeout: gitWriteTimeout, combined: true}, args...)
	return text, err
}

// detached 判 DTO 的 detached HEAD：collect 已把 branch 回退成 hash（相等即 detached），
// hash 缺失时 branch 原值 "HEAD" 亦为 detached（与旧二次 rev-parse 口径一致）。
func (d gitStatusDTO) detached() bool {
	return d.Branch == "HEAD" || (d.Hash != "" && d.Branch == d.Hash)
}

// gitWriteAction 是 pull/push 共用骨架：定位 workdir → 一眼状态预检（非仓/detached/
// push 无 upstream）→ per-path 写锁 → 执行 → 清缓存回最新状态。kind 为 "pull"|"push"。
func (s *Server) gitWriteAction(w http.ResponseWriter, r *http.Request, kind string) {
	id := r.PathValue("id")
	dir, err := s.resolveThreadWorkdir(id)
	if err != nil {
		writeErr(w, r, http.StatusNotFound, err)
		return
	}
	verb, failVerb, okMsg := "拉取", "拉取失败", "已拉取（快进）"
	args := []string{"pull", "--ff-only"}
	if kind == "push" {
		verb, failVerb, okMsg = "推送", "推送失败", "已推送"
		args = []string{"push"}
	}
	if strings.TrimSpace(dir) == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("工作区路径为空，无法%s", verb))
		return
	}
	st := collectGitStatus(r.Context(), dir)
	if !st.IsGit {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("当前工作区不是 git 仓库，无法%s", verb))
		return
	}
	if st.detached() {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("当前处于 detached HEAD，无法%s", verb))
		return
	}
	// push 只看 DTO 已收集的 upstream（collect 与旧二次 rev-parse 同命令）：未设时目标不明，
	// 直接 400 指回终端设 -u，不替用户猜；检查须在抢写锁之前（与旧序一致）。
	if kind == "push" && st.Upstream == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("当前分支未设置 upstream，请先在终端 git push -u origin <分支>"))
		return
	}
	if !tryAcquireGitWrite(dir) {
		writeErr(w, r, http.StatusConflict, fmt.Errorf("该工作区上一次 git 操作仍在进行，请稍后再试"))
		return
	}
	defer releaseGitWrite(dir)
	if _, err := runGitWrite(r.Context(), dir, args...); err != nil {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("%s：%s", failVerb, err.Error()))
		return
	}
	clearGitCache(dir)
	fresh := collectGitStatus(r.Context(), dir)
	setGitCache(dir, fresh)
	writeJSON(w, http.StatusOK, gitActionDTO{OK: true, Message: okMsg, Git: &fresh})
}

// gitPull 拉取快进：POST /api/threads/{id}/git/pull，只做 pull --ff-only（绝不产生 merge commit）。
func (s *Server) gitPull(w http.ResponseWriter, r *http.Request) {
	s.gitWriteAction(w, r, "pull")
}

// gitPush 推送：POST /api/threads/{id}/git/push，只做 push（绝不 --force/--force-with-lease）。
func (s *Server) gitPush(w http.ResponseWriter, r *http.Request) {
	s.gitWriteAction(w, r, "push")
}
