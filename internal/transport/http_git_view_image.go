package transport

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Git Viewer 的图片差异探测与只读字节端点：只在 diff 已判定为 binary 时才探测两侧，
// 纯文本 diff 路径零额外 git 调用。

const (
	// gitViewImageMaxBytes 限制单侧图片字节与展示大小：超过即当作该侧不可用，
	// 避免把大图塞进 JSON 元数据或 webview。
	gitViewImageMaxBytes = 8 << 20
	// gitImageSniffBytes 是 MIME 嗅探窗口：探测只需要开头这几个字节，不读整块内容。
	gitImageSniffBytes = 512
)

// gitImageSideDTO 描述差异一侧的可展示图片。
// Version 给前端拼 URL 做区分：内容变化（git blob oid / 磁盘 mtime+size）就换 URL，
// 否则同样的 src 浏览器不会重新请求，预览会停在旧图上。
type gitImageSideDTO struct {
	Mime    string `json:"mime"`
	Size    int64  `json:"size"`
	Version string `json:"version,omitempty"`
}

// gitImageDiffDTO 是图片差异的两侧元数据；缺失的一侧为 nil（新增/删除）。
type gitImageDiffDTO struct {
	Old *gitImageSideDTO `json:"old,omitempty"`
	New *gitImageSideDTO `json:"new,omitempty"`
}

// gitImageSource 是某一侧图片的读取来源：git blob 规格或工作树磁盘绝对路径，二选一。
type gitImageSource struct {
	blob string
	disk string
}

// sniffGitImageMIME 用前 ≤512 字节嗅探图片类型；只接受 image/*（SVG 是文本，走文本 diff）。
func sniffGitImageMIME(data []byte) string {
	if len(data) > 512 {
		data = data[:512]
	}
	ct := http.DetectContentType(data)
	ct = strings.TrimSpace(strings.SplitN(ct, ";", 2)[0])
	if strings.HasPrefix(ct, "image/") {
		return ct
	}
	return ""
}

// readGitBlobPrefix 只读 blob 开头 n 字节：探测 MIME 不需要整块内容，
// 避免每次 diff 轮询都把大二进制文件全量读进内存。
func readGitBlobPrefix(ctx context.Context, dir, spec string, n int) ([]byte, bool) {
	if n <= 0 {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, gitViewReadTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "cat-file", "blob", spec)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_LITERAL_PATHSPECS=1")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false
	}
	if err := cmd.Start(); err != nil {
		return nil, false
	}
	buf := make([]byte, n)
	read, _ := io.ReadFull(pipe, buf)
	// 先关读端再等退出：git 往大 blob 继续写时会因 SIGPIPE 提前结束，不必等它写完再丢弃。
	_ = pipe.Close()
	_ = cmd.Wait()
	if read == 0 {
		return nil, false
	}
	return buf[:read], true
}

// readDiskPrefix 读磁盘文件开头 ≤n 字节（调用方已做过 Lstat 普通文件校验）。
func readDiskPrefix(full string, n int) ([]byte, bool) {
	f, err := os.Open(full)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	buf := make([]byte, n)
	read, _ := io.ReadFull(f, buf)
	if read == 0 {
		return nil, false
	}
	return buf[:read], true
}

// diskImageVersion 用 mtime+大小给磁盘图片做版本标识。
func diskImageVersion(fi os.FileInfo) string {
	return fmt.Sprintf("%d-%d", fi.ModTime().UnixNano(), fi.Size())
}

// probeGitImageBlob 只取大小、版本与嗅探前缀来判定图片侧，不读整块内容。
func probeGitImageBlob(ctx context.Context, dir, spec string) *gitImageSideDTO {
	sizeOut, _, err := runGitCmd(ctx, dir, gitRunOptions{timeout: gitViewReadTimeout},
		"cat-file", "-s", spec)
	if err != nil {
		return nil
	}
	size, err := strconv.ParseInt(strings.TrimSpace(sizeOut), 10, 64)
	if err != nil || size < 0 || size > gitViewImageMaxBytes {
		return nil
	}
	prefix, ok := readGitBlobPrefix(ctx, dir, spec, gitImageSniffBytes)
	if !ok {
		return nil
	}
	mime := sniffGitImageMIME(prefix)
	if mime == "" {
		return nil
	}
	version := ""
	if oid, err := runGitView(ctx, dir, "rev-parse", "--verify", "--quiet", spec); err == nil {
		version = strings.TrimSpace(oid)
	}
	if version == "" {
		version = strconv.FormatInt(size, 10)
	}
	return &gitImageSideDTO{Mime: mime, Size: size, Version: version}
}

// probeDiskImage 只 Lstat + 读前缀嗅探工作树图片侧，不读整块内容。
func probeDiskImage(full string) *gitImageSideDTO {
	fi, err := os.Lstat(full)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > gitViewImageMaxBytes {
		return nil
	}
	prefix, ok := readDiskPrefix(full, gitImageSniffBytes)
	if !ok {
		return nil
	}
	mime := sniffGitImageMIME(prefix)
	if mime == "" {
		return nil
	}
	return &gitImageSideDTO{Mime: mime, Size: fi.Size(), Version: diskImageVersion(fi)}
}

// readGitImageBlob 先查 blob 大小（超上限直接判不可用），再按上限原样读字节。
// 缺失/超限/读失败都当作该侧不存在。
func readGitImageBlob(ctx context.Context, dir, spec string) ([]byte, string, bool) {
	sizeOut, _, err := runGitCmd(ctx, dir, gitRunOptions{timeout: gitViewReadTimeout},
		"cat-file", "-s", spec)
	if err != nil {
		return nil, "", false
	}
	size, err := strconv.ParseInt(strings.TrimSpace(sizeOut), 10, 64)
	if err != nil || size < 0 || size > gitViewImageMaxBytes {
		return nil, "", false
	}
	data, truncated, err := runGitCmd(ctx, dir, gitRunOptions{
		timeout:  gitViewReadTimeout,
		maxBytes: gitViewImageMaxBytes,
		raw:      true,
	}, "cat-file", "blob", spec)
	if err != nil || truncated || len(data) > gitViewImageMaxBytes {
		return nil, "", false
	}
	mime := sniffGitImageMIME([]byte(data))
	if mime == "" {
		return nil, "", false
	}
	return []byte(data), mime, true
}

// readDiskImage 只读普通文件（不跟随 symlink），按大小上限读字节并嗅探图片类型。
func readDiskImage(full string) ([]byte, string, bool) {
	fi, err := os.Lstat(full)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > gitViewImageMaxBytes {
		return nil, "", false
	}
	data, err := os.ReadFile(full)
	if err != nil || len(data) > gitViewImageMaxBytes {
		return nil, "", false
	}
	mime := sniffGitImageMIME(data)
	if mime == "" {
		return nil, "", false
	}
	return data, mime, true
}

func (s gitImageSource) read(ctx context.Context, dir string) ([]byte, string, bool) {
	if s.blob != "" {
		return readGitImageBlob(ctx, dir, s.blob)
	}
	if s.disk != "" {
		return readDiskImage(s.disk)
	}
	return nil, "", false
}

// gitWorkImageSources 给工作区差异定两侧来源，与 gitDiffArgs 口径一致：
// staged=0 时 old=索引（untracked/conflict 无基线）、new=工作树磁盘文件；
// staged=1 时 old=HEAD、new=索引。重命名旧侧用 oldPath。
func gitWorkImageSources(dir, path, oldPath string, staged, untracked, conflict bool) (old, newSrc gitImageSource) {
	base := path
	if oldPath != "" {
		base = oldPath
	}
	if staged {
		return gitImageSource{blob: "HEAD:" + base}, gitImageSource{blob: ":" + path}
	}
	newSrc = gitImageSource{disk: filepath.Join(dir, filepath.FromSlash(path))}
	if untracked || conflict {
		return gitImageSource{}, newSrc
	}
	return gitImageSource{blob: ":" + base}, newSrc
}

// gitCommitImageSources 给提交差异定两侧来源：与 gitCommitDiff 的 `-m --first-parent`
// 一致，old 取第一父提交（根提交取不到即无），new 取提交本身。重命名旧侧用 oldPath。
func gitCommitImageSources(rev, path, oldPath string) (old, newSrc gitImageSource) {
	base := path
	if oldPath != "" {
		base = oldPath
	}
	return gitImageSource{blob: rev + "^1:" + base}, gitImageSource{blob: rev + ":" + path}
}

// probe 只探测该侧能否作为图片展示（元数据），整块字节只在图片端点被请求时才读。
func (s gitImageSource) probe(ctx context.Context, dir string) *gitImageSideDTO {
	switch {
	case s.blob != "":
		return probeGitImageBlob(ctx, dir, s.blob)
	case s.disk != "":
		return probeDiskImage(s.disk)
	default:
		return nil
	}
}

// probeGitImageDiff 探测两侧图片元数据；两侧都不可用时回 nil（保持「二进制文件」提示）。
func probeGitImageDiff(ctx context.Context, dir string, old, newSrc gitImageSource) *gitImageDiffDTO {
	dto := &gitImageDiffDTO{
		Old: old.probe(ctx, dir),
		New: newSrc.probe(ctx, dir),
	}
	if dto.Old == nil && dto.New == nil {
		return nil
	}
	return dto
}

// parseImageSide 校验 side 查询参数，只接受 old/new。
func parseImageSide(raw string) (string, error) {
	if raw != "old" && raw != "new" {
		return "", fmt.Errorf("图片侧参数无效，必须为 old 或 new")
	}
	return raw, nil
}

// writeGitImageBytes 回读单侧图片字节：禁缓存、禁 MIME 嗅探覆盖，避免浏览器把图片当脚本执行。
func writeGitImageBytes(w http.ResponseWriter, data []byte, mime string) {
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// gitFileImage 是 GET /api/threads/{id}/git/file-image?path=&staged=&oldPath=&side=：
// 按工作区差异口径只读回传一侧图片字节。
func (s *Server) gitFileImage(w http.ResponseWriter, r *http.Request) {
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
	side, err := parseImageSide(q.Get("side"))
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	staged := q.Get("staged") == "1"
	dir, ok := s.gitViewReadDir(w, r)
	if !ok {
		return
	}
	untracked, conflict := gitFilePathState(r.Context(), dir, path)
	old, newSrc := gitWorkImageSources(dir, path, oldPath, staged, untracked, conflict)
	src := newSrc
	if side == "old" {
		src = old
	}
	data, mime, ok := src.read(r.Context(), dir)
	if !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("图片不存在或不是受支持的图片"))
		return
	}
	writeGitImageBytes(w, data, mime)
}

// gitCommitImage 是 GET /api/threads/{id}/git/commit/{rev}/image?path=&oldPath=&side=：
// 按提交相对第一父提交的差异口径只读回传一侧图片字节。
func (s *Server) gitCommitImage(w http.ResponseWriter, r *http.Request) {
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
	side, err := parseImageSide(q.Get("side"))
	if err != nil {
		writeErr(w, r, http.StatusBadRequest, err)
		return
	}
	dir, ok := s.gitViewReadDir(w, r)
	if !ok {
		return
	}
	old, newSrc := gitCommitImageSources(rev, path, oldPath)
	src := newSrc
	if side == "old" {
		src = old
	}
	data, mime, ok := src.read(r.Context(), dir)
	if !ok {
		writeErr(w, r, http.StatusNotFound, fmt.Errorf("图片不存在或不是受支持的图片"))
		return
	}
	writeGitImageBytes(w, data, mime)
}
