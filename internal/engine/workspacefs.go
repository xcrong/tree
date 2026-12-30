package engine

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/xcrong/tree/internal/apicontract"
)

// 工作区只读文件浏览的硬边界：文本预览上限 1 MiB，目录列表默认 500 上限 2000。
const (
	workspaceTextMax     = 1 << 20
	workspaceDirDefault  = 500
	workspaceDirMaxLimit = 2000
)

// 预览为图片的扩展名（SVG 是文本，按 text 走源码/渲染，不当位图打开）。
var workspaceImageExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true,
	".ico": true, ".avif": true, ".tif": true, ".tiff": true,
}

// cleanWorkspaceRelPath 归一相对工作区根的路径：空=根，"/" 分隔；
// 拒绝绝对路径、NUL/控制字符、`.` 与 `..` 段、空段（连续/尾部斜杠由调用方先规整）。
func cleanWorkspaceRelPath(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if strings.ContainsRune(raw, 0) || filepath.IsAbs(raw) || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return "", fmt.Errorf("工作区路径无效：%s", raw)
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("工作区路径无效：%s", raw)
		}
	}
	raw = strings.TrimSuffix(raw, "/")
	if raw == "" {
		return "", nil
	}
	segs := strings.Split(raw, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("工作区路径无效：%s", raw)
		}
	}
	return strings.Join(segs, "/"), nil
}

// withinWorkspaceRoot 判 real 是否落在 base 内（base、real 均已 EvalSymlinks 或按解析前缀拼好）。
func withinWorkspaceRoot(base, real string) bool {
	rel, err := filepath.Rel(base, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

// workspaceTarget 是一次路径解析的结果：full 为软链解析后的真实绝对路径；
// root 为包含它的边界根（相对路径=工作区根，绝对路径=命中的用户家目录/临时目录）；
// label 为回传给前端的路径（相对模式是相对根的 "/" 路径，绝对模式是归一后的绝对路径）。
type workspaceTarget struct {
	full  string
	root  string
	label string
	abs   bool
}

// workspacePathDeniedError 表示绝对路径落在用户家目录与临时目录之外（系统路径不开放）。
type workspacePathDeniedError struct{ path string }

func (e *workspacePathDeniedError) Error() string {
	return fmt.Sprintf("绝对路径仅允许用户家目录或临时目录：%s", e.path)
}

// resolveSymlinkPrefix 沿最深存在的祖先解析软链，把不存在的尾段按字面拼回；
// 目标本身可以不存在（由调用方按 os.Stat 判 404/missing）。
func resolveSymlinkPrefix(candidate string) string {
	probe := candidate
	for {
		resolved, err := filepath.EvalSymlinks(probe)
		if err == nil {
			if probe == candidate {
				return resolved
			}
			rest, rerr := filepath.Rel(probe, candidate)
			if rerr != nil {
				return resolved
			}
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return candidate
		}
		probe = parent
	}
}

// workspaceAbsRoots 列绝对路径允许访问的根：用户家目录与临时目录（/tmp 与 os.TempDir，系统路径不开放）；
// 原始形态与软链解析后的形态都收（macOS 的 /tmp 指向 /private/tmp）。
func workspaceAbsRoots() []string {
	roots := make([]string, 0, 8)
	add := func(p string) {
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		for _, cand := range []string{clean, resolveSymlinkPrefix(clean)} {
			dup := false
			for _, r := range roots {
				if r == cand {
					dup = true
					break
				}
			}
			if !dup {
				roots = append(roots, cand)
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		add(home)
	}
	add(os.TempDir())
	add("/tmp")
	return roots
}

// absWorkspaceRoot 返回包含 real 的允许根（real 已软链解析）；不在任何允许根内回 false。
func absWorkspaceRoot(real string) (string, bool) {
	for _, root := range workspaceAbsRoots() {
		if withinWorkspaceRoot(root, real) {
			return root, true
		}
	}
	return "", false
}

// withinTargetBoundary 判 real（已软链解析）是否仍在目标的边界内：
// 相对模式=工作区根，绝对模式=任一家目录/临时目录允许根。
func withinTargetBoundary(t workspaceTarget, real string) bool {
	if t.abs {
		_, ok := absWorkspaceRoot(real)
		return ok
	}
	return withinWorkspaceRoot(t.root, real)
}

// workspacePathCharsInvalid 判路径含 NUL 或控制字符（相对/绝对路径统一拒绝）。
func workspacePathCharsInvalid(raw string) bool {
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// resolveWorkspacePath 把路径解析成边界根内的真实路径：
// 相对路径落在 Thread 工作区真实根内（Thread 不存在/未绑定工作区回中文 404 语义错）；
// 绝对路径只允许用户家目录与临时目录内（系统路径回 denied 语义错）。
// 软链沿最深存在祖先解析，解析后仍须落在边界根内；目标本身可以不存在（由调用方按 os.Stat 报 404）。
func (e *Engine) resolveWorkspacePath(threadID, rawPath string) (workspaceTarget, error) {
	if filepath.IsAbs(rawPath) {
		if _, err := e.threadCWD(threadID); err != nil {
			return workspaceTarget{}, err
		}
		if workspacePathCharsInvalid(rawPath) {
			return workspaceTarget{}, fmt.Errorf("工作区路径无效：%s", rawPath)
		}
		clean := filepath.Clean(rawPath)
		full := resolveSymlinkPrefix(clean)
		root, ok := absWorkspaceRoot(full)
		if !ok {
			return workspaceTarget{}, &workspacePathDeniedError{path: rawPath}
		}
		return workspaceTarget{full: full, root: root, label: filepath.ToSlash(clean), abs: true}, nil
	}
	cwd, err := e.threadCWD(threadID)
	if err != nil {
		return workspaceTarget{}, err
	}
	if cwd == "" {
		return workspaceTarget{}, fmt.Errorf("Thread %s 未绑定工作区%w", threadID, apicontract.ErrNotFound)
	}
	rel, err := cleanWorkspaceRelPath(rawPath)
	if err != nil {
		return workspaceTarget{}, err
	}
	base, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		if os.IsNotExist(err) {
			return workspaceTarget{}, fmt.Errorf("工作区目录不存在：%s%w", cwd, apicontract.ErrNotFound)
		}
		return workspaceTarget{}, fmt.Errorf("无法访问工作区目录 %s：%v", cwd, err)
	}
	real := resolveSymlinkPrefix(filepath.Join(base, filepath.FromSlash(rel)))
	if !withinWorkspaceRoot(base, real) {
		return workspaceTarget{}, fmt.Errorf("路径超出当前工作区范围：%s", rawPath)
	}
	return workspaceTarget{full: real, root: base, label: workspaceRelOf(base, real)}, nil
}

// workspaceRelOf 把根内绝对路径转成相对工作区根的 "/" 分隔路径（根返回 ""）。
func workspaceRelOf(base, full string) string {
	rel, err := filepath.Rel(base, full)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

// workspaceJoinRel 拼父目录路径与条目名：相对模式得相对工作区根的 "/" 路径，绝对模式得绝对路径。
func workspaceJoinRel(dirRel, name string) string {
	if dirRel == "" {
		return name
	}
	return dirRel + "/" + name
}

// workspaceParentLabel 算目录的上一级回传路径；根或上一级越出允许根时回 ""。
func workspaceParentLabel(t workspaceTarget) string {
	if t.abs {
		parent := filepath.ToSlash(filepath.Dir(filepath.FromSlash(t.label)))
		if parent == t.label {
			return ""
		}
		if _, ok := absWorkspaceRoot(resolveSymlinkPrefix(filepath.FromSlash(parent))); !ok {
			return ""
		}
		return parent
	}
	if idx := strings.LastIndex(t.label, "/"); idx >= 0 {
		return t.label[:idx]
	}
	return ""
}

// workspacePathErr 把条目访问错误映射成中文业务错（不存在 404，其余 400）。
func workspacePathErr(what, rel string, err error) error {
	if os.IsNotExist(err) {
		return fmt.Errorf("%s不存在：%s%w", what, rel, apicontract.ErrNotFound)
	}
	if os.IsPermission(err) {
		return fmt.Errorf("无权限访问%s：%s", what, rel)
	}
	return fmt.Errorf("无法访问%s %s：%v", what, rel, err)
}

// ListWorkspaceDir 列 Thread 工作区（或允许的绝对路径）的一个目录（只读）：目录在前文件在后、按名大小写不敏感排序；
// 隐藏项（. 开头）默认不列；limit 默认 500 上限 2000，超出 truncated=true。
func (e *Engine) ListWorkspaceDir(threadID, relPath string, hidden bool, limit int) (apicontract.WorkspaceDir, error) {
	target, err := e.resolveWorkspacePath(threadID, relPath)
	if err != nil {
		return apicontract.WorkspaceDir{}, err
	}
	label := target.label
	fi, err := os.Stat(target.full)
	if err != nil {
		return apicontract.WorkspaceDir{}, workspacePathErr("目录", label, err)
	}
	if !fi.IsDir() {
		return apicontract.WorkspaceDir{}, fmt.Errorf("不是目录：%s", label)
	}
	items, err := os.ReadDir(target.full)
	if err != nil {
		return apicontract.WorkspaceDir{}, workspacePathErr("目录", label, err)
	}
	entries := make([]apicontract.WorkspaceEntry, 0, len(items))
	for _, item := range items {
		name := item.Name()
		isHidden := strings.HasPrefix(name, ".")
		if isHidden && !hidden {
			continue
		}
		p := filepath.Join(target.full, name)
		isDir := false
		var size int64
		if item.Type()&os.ModeSymlink != 0 {
			// 软链按解析后的真实目标判类型；断链或指向允许根之外的条目直接跳过，避免列出点不进去的项。
			resolved, terr := filepath.EvalSymlinks(p)
			if terr != nil || !withinTargetBoundary(target, resolved) {
				continue
			}
			tfi, serr := os.Stat(resolved)
			if serr != nil {
				continue
			}
			isDir = tfi.IsDir()
			if !isDir {
				size = tfi.Size()
			}
		} else {
			info, ierr := item.Info()
			if ierr != nil {
				continue
			}
			isDir = item.IsDir()
			if !isDir {
				size = info.Size()
			}
		}
		entries = append(entries, apicontract.WorkspaceEntry{
			Name:   name,
			Path:   workspaceJoinRel(label, name),
			IsDir:  isDir,
			Size:   size,
			Hidden: isHidden,
		})
	}
	sortWorkspaceEntries(entries)
	if limit <= 0 {
		limit = workspaceDirDefault
	}
	if limit > workspaceDirMaxLimit {
		limit = workspaceDirMaxLimit
	}
	truncated := len(entries) > limit
	if truncated {
		entries = entries[:limit]
	}
	parent := workspaceParentLabel(target)
	return apicontract.WorkspaceDir{
		Path:      label,
		Parent:    parent,
		Entries:   entries,
		Truncated: truncated,
	}, nil
}

// sortWorkspaceEntries 目录在前、文件在后，各自按名大小写不敏感排序（同小写名按原名打破平局）。
func sortWorkspaceEntries(entries []apicontract.WorkspaceEntry) {
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		la, lb := strings.ToLower(a.Name), strings.ToLower(b.Name)
		if la != lb {
			return la < lb
		}
		return a.Name < b.Name
	})
}

// ReadWorkspaceFile 只读工作区（或允许的绝对路径）内一个文件：>1 MiB 回 too_large，图片扩展名回 image，
// 非 UTF-8 或含 NUL 回 binary，其余回 text 全文；目录/不存在回中文错。
func (e *Engine) ReadWorkspaceFile(threadID, relPath string) (apicontract.WorkspaceFile, error) {
	target, err := e.resolveWorkspacePath(threadID, relPath)
	if err != nil {
		return apicontract.WorkspaceFile{}, err
	}
	label := target.label
	fi, err := os.Stat(target.full)
	if err != nil {
		return apicontract.WorkspaceFile{}, workspacePathErr("文件", label, err)
	}
	if fi.IsDir() {
		return apicontract.WorkspaceFile{}, fmt.Errorf("是目录，不能作为文件读取：%s", label)
	}
	if !fi.Mode().IsRegular() {
		return apicontract.WorkspaceFile{}, fmt.Errorf("不是普通文件：%s", label)
	}
	out := apicontract.WorkspaceFile{Path: label, Size: fi.Size()}
	if fi.Size() > workspaceTextMax {
		out.Kind = "too_large"
		return out, nil
	}
	if workspaceImageExts[strings.ToLower(filepath.Ext(target.full))] {
		out.Kind = "image"
		return out, nil
	}
	f, err := os.Open(target.full)
	if err != nil {
		return apicontract.WorkspaceFile{}, workspacePathErr("文件", label, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, workspaceTextMax+1))
	if err != nil {
		return apicontract.WorkspaceFile{}, fmt.Errorf("读取文件失败 %s：%v", label, err)
	}
	if int64(len(data)) > workspaceTextMax {
		out.Kind = "too_large"
		out.Size = int64(len(data))
		return out, nil
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		out.Kind = "binary"
		return out, nil
	}
	out.Kind = "text"
	out.Text = string(data)
	return out, nil
}

// ResolveWorkspaceFile 给 file-raw 端点解析出工作区（或允许的绝对路径）内真实文件路径（同一套安全边界）。
func (e *Engine) ResolveWorkspaceFile(threadID, relPath string) (string, error) {
	target, err := e.resolveWorkspacePath(threadID, relPath)
	if err != nil {
		return "", err
	}
	label := target.label
	fi, err := os.Stat(target.full)
	if err != nil {
		return "", workspacePathErr("文件", label, err)
	}
	if fi.IsDir() {
		return "", fmt.Errorf("是目录，不能作为文件读取：%s", label)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("不是普通文件：%s", label)
	}
	return target.full, nil
}

// StatWorkspacePath 判工作区相对路径或允许的绝对路径是什么：
// file|dir|missing（不存在不算错，回 kind=missing）|denied（系统路径等不在允许根内，不算错）。
// 绝对路径仅允许用户家目录或临时目录；供前端点路径 chip 时决定开文件 Tab、开目录浏览还是提示/退化。
func (e *Engine) StatWorkspacePath(threadID, relPath string) (apicontract.WorkspacePathInfo, error) {
	target, err := e.resolveWorkspacePath(threadID, relPath)
	if err != nil {
		var denied *workspacePathDeniedError
		if errors.As(err, &denied) {
			return apicontract.WorkspacePathInfo{Path: relPath, Kind: "denied"}, nil
		}
		return apicontract.WorkspacePathInfo{}, err
	}
	label := target.label
	fi, err := os.Stat(target.full)
	if err != nil {
		if os.IsNotExist(err) {
			return apicontract.WorkspacePathInfo{Path: label, Kind: "missing"}, nil
		}
		return apicontract.WorkspacePathInfo{}, workspacePathErr("路径", label, err)
	}
	if fi.IsDir() {
		return apicontract.WorkspacePathInfo{Path: label, Kind: "dir"}, nil
	}
	return apicontract.WorkspacePathInfo{Path: label, Kind: "file"}, nil
}

// StatWorkspacePaths 批量判存在性（一条消息里所有路径 chip 一次探完），按输入顺序去重回；
// 单条越界/非法直接省略该项（不让一条坏路径拖垮整批；前端对省略的保持可点）。
func (e *Engine) StatWorkspacePaths(threadID string, relPaths []string) (apicontract.WorkspacePathBatch, error) {
	items := make([]apicontract.WorkspacePathInfo, 0, len(relPaths))
	seen := make(map[string]struct{}, len(relPaths))
	for _, p := range relPaths {
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		info, err := e.StatWorkspacePath(threadID, p)
		if err != nil {
			continue
		}
		items = append(items, info)
	}
	return apicontract.WorkspacePathBatch{Items: items}, nil
}
