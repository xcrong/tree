package engine

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/xcrong/tree/internal/apicontract"
)

// @ 文件补全索引的硬上限：遍历条目数、返回条数与缓存寿命都封顶——
// 补全是「每敲一个字就发一次」的高频只读口，node_modules 之类已被忽略表挡掉，
// 但 monorepo/生成产物仍可能几万文件，不能让一次补全把磁盘扫穿。
const (
	fileIndexMaxEntries   = 5000
	fileIndexDefaultLimit = 50
	fileIndexMaxLimit     = 200
	fileIndexTTL          = 15 * time.Second
	fileIndexMaxCached    = 32
)

// fileIndexSkipDirs 是遍历时整棵剪掉的目录（名字即判据，不看深度）。
// 隐藏目录（strings.HasPrefix(name, ".")）一并剪：.git 系、.venv、.cache 同类。
var fileIndexSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"dist":         true,
	"build":        true,
	".next":        true,
	"vendor":       true,
	".delta":       true,
	".agents":      true,
}

// fileIndexSkipExts 是写入 prompt 没有意义的二进制产物（图片一般走附件而非路径引用）。
// 用扩展名判而非读文件头：补全路径上逐文件 open 读魔数在大仓就是几千次 syscall。
var fileIndexSkipExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true, ".bmp": true,
	".pdf": true, ".zip": true, ".gz": true, ".tgz": true, ".tar": true, ".bz2": true, ".xz": true,
	".7z": true, ".rar": true, ".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true,
	".mp3": true, ".mp4": true, ".mov": true, ".wav": true, ".avi": true, ".wasm": true, ".so": true,
	".dylib": true, ".dll": true, ".exe": true, ".a": true, ".o": true, ".class": true, ".jar": true,
	".pyc": true, ".bin": true, ".db": true, ".sqlite": true, ".ds_store": true,
}

// fileIndexEntry 是一份按 cwd 缓存的整表索引：query 过滤在读取时做，
// 这样连打不同关键字只走内存，不重走磁盘。
type fileIndexEntry struct {
	at    time.Time
	files []string // 已按「浅层优先 + 路径字典序」排好，只读不可变
}

var (
	fileIndexMu    sync.Mutex
	fileIndexCache = map[string]*fileIndexEntry{}
)

// ListWorkspaceFiles 列 Thread 工作区内的文件相对路径（`/` 分隔），供输入框 @ 补全。
// 不存在回中文错（404 口径，与 ListCommands 同语义）；无 Workspace 回空列表——
// /commands 在空工作区上同样是空列表，补全失败只会让前端每次敲键多打一条失败日志。
func (e *Engine) ListWorkspaceFiles(threadID, query string, limit int) ([]string, error) {
	cwd, err := e.threadCWD(threadID)
	if err != nil {
		return nil, err
	}
	if cwd == "" {
		return nil, nil
	}
	return filterWorkspaceFiles(cachedWorkspaceFiles(cwd), query, clampFileLimit(limit)), nil
}

// threadCWD 取 Thread/SubThread 的首个工作区路径；无 Workspace 回 ("", nil)，
// Thread 不存在回中文错（400/404 由 statusFor 映射）。
func (e *Engine) threadCWD(threadID string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// 持锁内取完 Workspaces（DefaultCWD 只读切片），别把 *domain.Thread 带出锁外读。
	if t, ok := e.threads[threadID]; ok && t != nil {
		if cwd, err := t.DefaultCWD(); err == nil {
			return cwd, nil
		}
		return "", nil
	}
	if s, ok := e.subThreads[threadID]; ok && s != nil {
		if cwd, err := s.DefaultCWD(); err == nil {
			return cwd, nil
		}
		return "", nil
	}
	return "", fmt.Errorf("Thread %s 不存在%w", threadID, apicontract.ErrNotFound)
}

func clampFileLimit(limit int) int {
	if limit <= 0 {
		return fileIndexDefaultLimit
	}
	if limit > fileIndexMaxLimit {
		return fileIndexMaxLimit
	}
	return limit
}

// cachedWorkspaceFiles 取 cwd 的索引：命中原样返回（切片只读，不拷贝），
// 未命中/过期才走磁盘；遍历失败（目录不存在/无权限）缓存空表，避免每次敲键重试。
func cachedWorkspaceFiles(cwd string) []string {
	now := time.Now()
	fileIndexMu.Lock()
	if ent, ok := fileIndexCache[cwd]; ok && now.Sub(ent.at) < fileIndexTTL {
		files := ent.files
		fileIndexMu.Unlock()
		return files
	}
	fileIndexMu.Unlock()

	// 遍历在锁外做：一次 walk 能到几十毫秒，不阻塞其它 Thread 的补全命中。
	files := walkWorkspaceFiles(cwd)

	fileIndexMu.Lock()
	fileIndexCache[cwd] = &fileIndexEntry{at: now, files: files}
	evictFileIndexLocked()
	fileIndexMu.Unlock()
	return files
}

// evictFileIndexLocked 超上限按入表时间删最旧一半（与 transport 的 git 状态表同口径），
// 调用方须持有 fileIndexMu。
func evictFileIndexLocked() {
	if len(fileIndexCache) <= fileIndexMaxCached {
		return
	}
	type kv struct {
		k  string
		at time.Time
	}
	items := make([]kv, 0, len(fileIndexCache))
	for k, ent := range fileIndexCache {
		items = append(items, kv{k, ent.at})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].at.Before(items[j].at) })
	for _, it := range items[:len(items)/2] {
		delete(fileIndexCache, it.k)
	}
}

// walkWorkspaceFiles 从 cwd 起遍历出一份相对路径表（`/` 分隔、浅层优先）。
// 安全边界：base 先 EvalSymlinks 归一到真实目录，条目里的符号链接整条跳过
// （WalkDir 本就不 follow，这里连链接名也不收），故返回路径恒在工作区内。
func walkWorkspaceFiles(cwd string) []string {
	base, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return []string{}
	}
	fi, err := os.Stat(base)
	if err != nil || !fi.IsDir() {
		return []string{}
	}
	files := make([]string, 0, 256)
	visited := 0
	_ = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// 单个条目读不动（权限/竞态删除）不该让整份索引空掉：目录剪掉，文件跳过。
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			if path == base {
				return filepath.SkipAll
			}
			return nil
		}
		if visited++; visited > fileIndexMaxEntries {
			return filepath.SkipAll
		}
		name := d.Name()
		if d.IsDir() {
			if path == base {
				return nil
			}
			if fileIndexSkipDirs[name] || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		if fileIndexSkipExts[strings.ToLower(filepath.Ext(name))] {
			return nil
		}
		// 无扩展名的可执行文件是编译产物（如仓库根的 tree 二进制），与二进制同类跳过；
		// 只在无扩展名时才多花一次 stat 取权限位，正常源码文件零额外开销。
		if !strings.Contains(name, ".") {
			if info, ierr := d.Info(); ierr == nil && info.Mode()&0o111 != 0 {
				return nil
			}
		}
		rel, rerr := filepath.Rel(base, path)
		if rerr != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	sortFileIndex(files)
	return files
}

// sortFileIndex 定默认候选序：浅层优先（根目录文件比深埋的更容易被引用），
// 同层按路径字典序——完全确定，不依赖 ReadDir 顺序，也不额外 stat 取 mtime。
func sortFileIndex(files []string) {
	sort.Slice(files, func(i, j int) bool {
		di, dj := strings.Count(files[i], "/"), strings.Count(files[j], "/")
		if di != dj {
			return di < dj
		}
		return files[i] < files[j]
	})
}

// filterWorkspaceFiles 按 query 过滤已排序索引：空 query 直接取前 limit 条（默认候选）；
// 非空为大小写不敏感子串匹配，basename 命中的整档优先于只在目录段命中的，同档短路径在前。
func filterWorkspaceFiles(all []string, query string, limit int) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	if limit <= 0 {
		limit = fileIndexDefaultLimit
	}
	if q == "" {
		if len(all) <= limit {
			return all
		}
		return all[:limit]
	}
	baseHits := make([]string, 0, 64)
	pathHits := make([]string, 0, 64)
	for _, p := range all {
		lp := strings.ToLower(p)
		if !strings.Contains(lp, q) {
			continue
		}
		base := lp
		if i := strings.LastIndex(lp, "/"); i >= 0 {
			base = lp[i+1:]
		}
		if strings.Contains(base, q) {
			baseHits = append(baseHits, p)
		} else {
			pathHits = append(pathHits, p)
		}
	}
	sortByLenThenPath(baseHits)
	sortByLenThenPath(pathHits)
	out := append(baseHits, pathHits...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func sortByLenThenPath(files []string) {
	sort.Slice(files, func(i, j int) bool {
		if len(files[i]) != len(files[j]) {
			return len(files[i]) < len(files[j])
		}
		return files[i] < files[j]
	})
}
