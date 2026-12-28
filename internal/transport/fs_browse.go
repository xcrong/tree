package transport

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 远端目录浏览（folder picker 口径）：只列/补/搜子目录，所有落盘路径统一解析软链后的真实绝对路径。
// 与 fs_pick.go（宿主机原生系统框）并列；原生框降级为前端弹窗里的备选按钮。

const (
	fsListDefault      = 200
	fsListMax          = 2000
	fsCompleteMax      = 50
	fsSearchEntryBound = 20000
	fsSearchResultMax  = 20
	fsSearchDeadline   = 2 * time.Second
)

// fsDirEntry 目录行：只列目录，isDir 恒 true（保留字段供前后端契约显式）。
type fsDirEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
}

// fsListResult GET /api/fs/list 回包：
//   - path：path 参数解析后的绝对路径（EvalSymlinks，软链已落到目标）；
//   - parent：上一级绝对路径，根目录时 ""；
//   - home：当前进程用户的家目录（同样解析软链）；
//   - entries：按名字大小写不敏感排序的直接子目录，hidden=1 才含点开头项；
//   - truncated：实际子目录数超过 limit，前端可加大 limit 点「更多」重拉。
type fsListResult struct {
	Path      string       `json:"path"`
	Parent    string       `json:"parent"`
	Home      string       `json:"home"`
	Entries   []fsDirEntry `json:"entries"`
	Truncated bool         `json:"truncated"`
}

// fsCompleteResult GET /api/fs/complete 回包（输入路径时的补全）：
//   - folder：沿 typed 路径向上找到的最近一个已存在目录（解析软链），entries 与 missing 均以它为基准；
//   - prefix：最后一个路径段的名字前缀（用于过滤 folder 的直接子目录；typed 以 / 结尾或整段存在时为 ""）；
//   - path：typed 展开 ~、相对路径转绝对后，把已存在的前缀换成解析路径再拼上 missing 的绝对路径；
//     即「新建 <path>」要创建的目录，也是 exists=true 时可直接使用的目录；
//   - exists：path 本身已是存在的目录（Enter 可直接进入/选用，无需新建）；
//   - missing：从 folder 到 path 还缺的各级段名（exists=true 时为空）；
//   - entries：folder 下名字以 prefix 开头（大小写不敏感）的直接子目录，最多 50 条；
//   - truncated：候选子目录超过 50 条。
type fsCompleteResult struct {
	Folder    string       `json:"folder"`
	Prefix    string       `json:"prefix"`
	Path      string       `json:"path"`
	Exists    bool         `json:"exists"`
	Missing   []string     `json:"missing"`
	Entries   []fsDirEntry `json:"entries"`
	Truncated bool         `json:"truncated"`
}

// fsMkdirResult POST /api/fs/mkdir 回包：创建（或原样复用）后的解析绝对路径。
type fsMkdirResult struct {
	Path string `json:"path"`
}

// fsSearchResult GET /api/fs/search 回包：最多 20 条目录，达到条目/时间上限或结果被截断时 partial=true。
type fsSearchResult struct {
	Entries []fsDirEntry `json:"entries"`
	Partial bool         `json:"partial"`
}

// fsHome 返回解析软链后的家目录；取不到家目录时回退 TempDir，永不空返。
func fsHome() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		return resolved
	}
	return filepath.Clean(home)
}

// expandFsPath 展开 ~ / ~/...，相对路径按当前工作目录转绝对并 Clean。
// trailing 记录输入是否以分隔符结尾（区分「进入目录列子项」与「补最后一段名字」）。
func expandFsPath(raw, home string) (string, bool) {
	raw = strings.TrimSpace(raw)
	trailing := strings.HasSuffix(raw, "/") || strings.HasSuffix(raw, string(os.PathSeparator))
	switch {
	case raw == "", raw == "~":
		raw = home
	case raw == "~/" || strings.HasPrefix(raw, "~/"):
		raw = filepath.Join(home, raw[2:])
	case !filepath.IsAbs(raw):
		cwd, err := os.Getwd()
		if err != nil || cwd == "" {
			cwd = home
		}
		raw = filepath.Join(cwd, raw)
	}
	return filepath.Clean(raw), trailing
}

// fsStatus 把 OS 错误映射成明确的中文文案与状态码：不存在 404 / 无权限 403 / 其它 400。
func fsStatus(err error) (int, string) {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return http.StatusNotFound, "不存在"
	case errors.Is(err, os.ErrPermission):
		return http.StatusForbidden, "无权限"
	default:
		return http.StatusBadRequest, "无法访问"
	}
}

// fsDirError 统一目录访问错误文案：带上用户看到的绝对路径，便于判断是路径错还是权限问题。
func fsDirError(p string, err error) error {
	_, reason := fsStatus(err)
	return fmt.Errorf("目录%s：%s（%v）", reason, p, err)
}

// resolveExistingDir 把 raw 解析成存在且可访问的目录绝对路径（EvalSymlinks）。
// 返回 HTTP 状态码与中文错误；非目录单独报「不是目录」400。
func resolveExistingDir(raw, home string) (string, int, error) {
	p, _ := expandFsPath(raw, home)
	fi, err := os.Stat(p)
	if err != nil {
		status, _ := fsStatus(err)
		return "", status, fsDirError(p, err)
	}
	if !fi.IsDir() {
		return "", http.StatusBadRequest, fmt.Errorf("不是目录：%s", p)
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		status, _ := fsStatus(err)
		return "", status, fsDirError(p, err)
	}
	return resolved, http.StatusOK, nil
}

// sortFsEntries 目录行按名字大小写不敏感排序，同小写名再按原名稳定打破平局。
func sortFsEntries(entries []fsDirEntry) {
	sort.Slice(entries, func(i, j int) bool {
		li, lj := strings.ToLower(entries[i].Name), strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		return entries[i].Name < entries[j].Name
	})
}

// listFsDirs 列 dir 的直接子目录（软链指向目录的按目标解析后列入，断链/非目录跳过）。
// hidden=false 跳过点开头项；limit 上限截断并回 truncated。
func listFsDirs(dir string, hidden bool, limit int) ([]fsDirEntry, bool, error) {
	items, err := os.ReadDir(dir)
	if err != nil {
		return nil, false, fsDirError(dir, err)
	}
	entries := make([]fsDirEntry, 0, len(items))
	for _, item := range items {
		name := item.Name()
		if !hidden && strings.HasPrefix(name, ".") {
			continue
		}
		p := filepath.Join(dir, name)
		if !item.IsDir() {
			// 软链到目录按解析后的真实路径列入；其它文件/断链不列。
			if item.Type()&os.ModeSymlink == 0 {
				continue
			}
			fi, serr := os.Stat(p)
			if serr != nil || !fi.IsDir() {
				continue
			}
			resolved, rerr := filepath.EvalSymlinks(p)
			if rerr != nil {
				continue
			}
			p = resolved
		}
		entries = append(entries, fsDirEntry{Name: name, Path: p, IsDir: true})
	}
	sortFsEntries(entries)
	truncated := len(entries) > limit
	if truncated {
		entries = entries[:limit]
	}
	return entries, truncated, nil
}

// fsList GET /api/fs/list?path=&hidden=&limit=：只列子目录（folder picker 口径）。
func (s *Server) fsList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	home := fsHome()
	abs, status, err := resolveExistingDir(q.Get("path"), home)
	if err != nil {
		writeErr(w, r, status, err)
		return
	}
	limit := fsListDefault
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, perr := strconv.Atoi(raw)
		if perr != nil || n <= 0 {
			limit = fsListDefault
		} else if n > fsListMax {
			limit = fsListMax
		} else {
			limit = n
		}
	}
	entries, truncated, err := listFsDirs(abs, q.Get("hidden") == "1", limit)
	if err != nil {
		status, _ = fsStatus(err)
		writeErr(w, r, status, err)
		return
	}
	parent := filepath.Dir(abs)
	if parent == abs {
		parent = ""
	}
	writeJSON(w, http.StatusOK, fsListResult{
		Path:      abs,
		Parent:    parent,
		Home:      home,
		Entries:   entries,
		Truncated: truncated,
	})
}

// fsComplete GET /api/fs/complete?path=<typed>：输入路径时的目录补全与「新建」判定。
func (s *Server) fsComplete(w http.ResponseWriter, r *http.Request) {
	home := fsHome()
	p, trailing := expandFsPath(r.URL.Query().Get("path"), home)
	// 从输入路径逐级向上找最近的已存在目录；途中的文件/断链自然被跳过，
	// 这样「文件挡路」也能在 missing 中体现，交 mkdir 报明确错。
	cur := p
	var missing []string
	var folder string
	for {
		fi, err := os.Stat(cur)
		if err == nil && fi.IsDir() {
			folder, _, err = resolveExistingDir(cur, home)
			if err != nil {
				status, _ := fsStatus(err)
				writeErr(w, r, status, err)
				return
			}
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			writeErr(w, r, http.StatusNotFound, fsDirError(p, os.ErrNotExist))
			return
		}
		missing = append([]string{filepath.Base(cur)}, missing...)
		cur = parent
	}
	exists := len(missing) == 0
	prefix := ""
	if !exists && !trailing {
		prefix = missing[len(missing)-1]
	}
	target := folder
	if !exists {
		target = filepath.Join(append([]string{folder}, missing...)...)
	}
	hidden := strings.HasPrefix(prefix, ".")
	all, truncated, err := listFsDirs(folder, hidden, fsCompleteMax+1)
	if err != nil {
		status, _ := fsStatus(err)
		writeErr(w, r, status, err)
		return
	}
	lower := strings.ToLower(prefix)
	entries := make([]fsDirEntry, 0, len(all))
	for _, e := range all {
		if lower == "" || strings.HasPrefix(strings.ToLower(e.Name), lower) {
			entries = append(entries, e)
		}
	}
	if truncated || len(entries) > fsCompleteMax {
		truncated = true
		if len(entries) > fsCompleteMax {
			entries = entries[:fsCompleteMax]
		}
	}
	if missing == nil {
		missing = []string{}
	}
	writeJSON(w, http.StatusOK, fsCompleteResult{
		Folder:    folder,
		Prefix:    prefix,
		Path:      target,
		Exists:    exists,
		Missing:   missing,
		Entries:   entries,
		Truncated: truncated,
	})
}

// fsMkdir POST /api/fs/mkdir {"path":"..."}：MkdirAll 建缺失各级目录，已存在则原样返回解析路径。
func (s *Server) fsMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	raw := strings.TrimSpace(req.Path)
	if raw == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("目录路径不能为空"))
		return
	}
	p, _ := expandFsPath(raw, fsHome())
	if err := os.MkdirAll(p, 0o755); err != nil {
		status, _ := fsStatus(err)
		if errors.Is(err, os.ErrExist) || strings.Contains(err.Error(), "not a directory") {
			status = http.StatusBadRequest
		}
		writeErr(w, r, status, fmt.Errorf("创建目录失败：%s：%v", p, err))
		return
	}
	resolved, status, err := resolveExistingDir(p, fsHome())
	if err != nil {
		writeErr(w, r, status, err)
		return
	}
	writeJSON(w, http.StatusOK, fsMkdirResult{Path: resolved})
}

var errFsWalkStop = errors.New("fs walk stop")

type fsSearchHit struct {
	entry fsDirEntry
	score int // 0=前缀命中，1=子串命中
}

// fsSearch GET /api/fs/search?path=<base>&q=<query>：在 base 下有界搜目录。
// 名字大小写不敏感，前缀命中优先；跳过隐藏目录与软链（WalkDir 默认不跟随）；
// 最多访问 20000 条目、2s deadline、最多回 20 条，触发任一上限回 partial=true。
func (s *Server) fsSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	needle := strings.TrimSpace(q.Get("q"))
	if needle == "" {
		writeJSON(w, http.StatusOK, fsSearchResult{Entries: []fsDirEntry{}})
		return
	}
	base, status, err := resolveExistingDir(q.Get("path"), fsHome())
	if err != nil {
		writeErr(w, r, status, err)
		return
	}
	deadline := time.Now().Add(fsSearchDeadline)
	lower := strings.ToLower(needle)
	var hits []fsSearchHit
	visited := 0
	partial := false
	_ = filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			// 单个不可读子树不拦整次搜索。
			return nil
		}
		if time.Now().After(deadline) {
			partial = true
			return errFsWalkStop
		}
		visited++
		if visited > fsSearchEntryBound {
			partial = true
			return errFsWalkStop
		}
		if path == base {
			return nil
		}
		name := d.Name()
		if d.IsDir() && strings.HasPrefix(name, ".") {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			// 文件与软链都不跟随不列入。
			return nil
		}
		idx := strings.Index(strings.ToLower(name), lower)
		if idx < 0 {
			return nil
		}
		score := 1
		if idx == 0 {
			score = 0
		}
		hits = append(hits, fsSearchHit{entry: fsDirEntry{Name: name, Path: path, IsDir: true}, score: score})
		return nil
	})
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score < hits[j].score
		}
		li, lj := strings.ToLower(hits[i].entry.Name), strings.ToLower(hits[j].entry.Name)
		if li != lj {
			return li < lj
		}
		return hits[i].entry.Name < hits[j].entry.Name
	})
	if len(hits) > fsSearchResultMax {
		partial = true
		hits = hits[:fsSearchResultMax]
	}
	entries := make([]fsDirEntry, 0, len(hits))
	for _, h := range hits {
		entries = append(entries, h.entry)
	}
	writeJSON(w, http.StatusOK, fsSearchResult{Entries: entries, Partial: partial})
}
