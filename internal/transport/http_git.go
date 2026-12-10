package transport

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// gitStatusDTO 是 GET /api/threads/{id}/git 的回包：选中会话工作区的 git 一眼状态。
// IsGit=false 表示非 git 仓（/tmp/tree、空目录、无 HEAD 等），前端直接隐藏该段，不抛错。
type gitStatusDTO struct {
	IsGit      bool   `json:"isGit"`
	Branch     string `json:"branch,omitempty"`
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

// gitCacheEntry 是 per-path 的短 TTL 缓存：git status 在大仓 100ms+，
// 底栏 5s 轮询 + 多端同看同一仓时不反复 fork。
type gitCacheEntry struct {
	at  time.Time
	dto gitStatusDTO
}

var (
	gitCacheMu  sync.Mutex
	gitCacheMap = map[string]gitCacheEntry{}
	gitCacheTTL = 3 * time.Second
)

func getGitCache(path string) (gitStatusDTO, bool) {
	gitCacheMu.Lock()
	defer gitCacheMu.Unlock()
	e, ok := gitCacheMap[path]
	if !ok {
		return gitStatusDTO{}, false
	}
	if time.Since(e.at) > gitCacheTTL {
		delete(gitCacheMap, path)
		return gitStatusDTO{}, false
	}
	return e.dto, true
}

func setGitCache(path string, dto gitStatusDTO) {
	gitCacheMu.Lock()
	defer gitCacheMu.Unlock()
	// 防无界增长：同仓多分支/多机 path 不同，超 256 项清掉最旧一半。
	if len(gitCacheMap) >= 256 {
		oldest := time.Now()
		for _, e := range gitCacheMap {
			if e.at.Before(oldest) {
				oldest = e.at
			}
		}
		for k, e := range gitCacheMap {
			if time.Since(e.at) > gitCacheTTL || e.at.Equal(oldest) {
				delete(gitCacheMap, k)
			}
			if len(gitCacheMap) < 128 {
				break
			}
		}
	}
	gitCacheMap[path] = gitCacheEntry{at: time.Now(), dto: dto}
}

// runGit 是 git 只读调用：固定 -C <dir> + 2s 超时，输出 trim 后返回。
// 调用方只传 status|rev-parse|diff|log 等只读子命令（写操作永不经此口）。
func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	full := append([]string{"-C", dir}, args...)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", full...)
	// 只读不需要 stdin，环境继承即可；输出合并不做，stderr 丢弃（unborn HEAD 等走 error 分支）。
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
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

// collectGitStatus 对 dir 跑只读 git 四连取一眼状态：非仓/无 git 二进制一律 IsGit=false（不 500）。
func collectGitStatus(ctx context.Context, dir string) gitStatusDTO {
	if _, err := exec.LookPath("git"); err != nil {
		return gitStatusDTO{IsGit: false}
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return gitStatusDTO{IsGit: false}
	}
	if _, err := runGit(ctx, dir, "rev-parse", "--git-dir"); err != nil {
		return gitStatusDTO{IsGit: false}
	}
	dto := gitStatusDTO{IsGit: true}
	if branch, err := runGit(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		dto.Branch = branch
	}
	if hash, err := runGit(ctx, dir, "rev-parse", "--short", "HEAD"); err == nil {
		dto.Hash = hash
		// detached HEAD 时 rev-parse --abbrev-ref 回 "HEAD"，用 hash 当 branch 展示。
		if dto.Branch == "" || dto.Branch == "HEAD" {
			dto.Branch = hash
		}
	}
	// 无提交的新仓：branch 有（如 main）但 hash 为空，照常展示 branch。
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
	dto.Dirty = dto.Staged+dto.Unstaged+dto.Untracked > 0
	return dto
}

// gitStatus 取选中会话工作区的 git 一眼状态：GET /api/threads/{id}/git。
// workdir 只从服务端 session 取（workspaces[0].Path），不信任 query/body 的 path，防目录穿越。
// 非仓回 {isGit:false}（200，前端隐藏该段）；thread 不存在 404；git 失败不 500。
func (s *Server) gitStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var dir string
	if t, ok := s.eng.GetThread(id); ok {
		if len(t.Workspaces) > 0 {
			dir = t.Workspaces[0].Path
		}
	} else if st, ok := s.eng.GetSubThread(id); ok {
		if len(st.Workspaces) > 0 {
			dir = st.Workspaces[0].Path
		}
	} else {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("Thread %s 不存在", id))
		return
	}
	if strings.TrimSpace(dir) == "" {
		writeJSON(w, http.StatusOK, gitStatusDTO{IsGit: false})
		return
	}
	if cached, ok := getGitCache(dir); ok {
		writeJSON(w, http.StatusOK, cached)
		return
	}
	dto := collectGitStatus(r.Context(), dir)
	setGitCache(dir, dto)
	writeJSON(w, http.StatusOK, dto)
}
