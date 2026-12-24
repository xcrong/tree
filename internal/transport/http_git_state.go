package transport

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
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
	// writeKind 记录写槽持有者（空=无人持槽）：用户写操作抢不到槽时据此区分
	// 「后台 fetch 在跑」与「另一次用户操作在跑」，不改写前者文案为后者。
	writeKind gitWriteKind
}

// gitWriteKind 是写槽持有者类型（见 gitPathState.writeKind）。
type gitWriteKind string

const (
	gitWriteNone    gitWriteKind = ""
	gitWriteUserOp  gitWriteKind = "userOp"  // 用户触发的 pull/push/暂存/提交/切分支等
	gitWriteBgFetch gitWriteKind = "bgFetch" // 后台节流 fetch（读状态时顺带触发）
)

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
		if st.writing {
			// 写槽在用的条目不能淘汰：releaseGitWrite 找不到条目会静默 no-op，写槽就漏了。
			continue
		}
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

// 是 status 与 Git View 各只读口共用的前置守卫。
func gitIsRepo(ctx context.Context, dir string) bool {
	if _, err := exec.LookPath("git"); err != nil {
		return false
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return false
	}
	_, err := runGit(ctx, dir, "rev-parse", "--git-dir")
	return err == nil
}

// gitRepoHead 是 status/diff 共用的前置采集：LookPath + Stat + rev-parse 三连，
// 顺带取 branch/hash/upstream 原值（detached 回退由各调用方按原口径处理）。
// isGit=false 表示非仓/无 git 二进制/目录不存在（调用方回各自 IsGit=false 口径）。
func gitRepoHead(ctx context.Context, dir string) (isGit bool, branch, hash, upstream string) {
	if !gitIsRepo(ctx, dir) {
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
	if t, ok := s.eng.GetThreadMeta(id); ok {
		if len(t.Workspaces) > 0 {
			return t.Workspaces[0].Path, nil
		}
		return "", nil
	}
	if st, ok := s.eng.GetSubThreadMeta(id); ok {
		if len(st.Workspaces) > 0 {
			return st.Workspaces[0].Path, nil
		}
		return "", nil
	}
	return "", fmt.Errorf("Thread %s 不存在%w", id, apicontract.ErrNotFound)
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
		if !tryAcquireGitWriteKind(dir, gitWriteBgFetch) {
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

// detached 判 DTO 的 detached HEAD：collect 已把 branch 回退成 hash（相等即 detached），
// hash 缺失时 branch 原值 "HEAD" 亦为 detached（与旧二次 rev-parse 口径一致）。
func (d gitStatusDTO) detached() bool {
	return d.Branch == "HEAD" || (d.Hash != "" && d.Branch == d.Hash)
}
