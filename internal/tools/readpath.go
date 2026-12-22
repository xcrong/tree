package tools

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/xcrong/tree/internal/domain"
	"golang.org/x/text/unicode/norm"
)

const (
	readDefaultMaxLines = 2000
	readDefaultMaxBytes = 50 * 1024
)

type readCandidate struct {
	spelling     string
	absolutePath string
}

var (
	unicodeSpaceRe = regexp.MustCompile("[\u00A0\u2000-\u200A\u202F\u205F\u3000]")
	macAMPMRe      = regexp.MustCompile(`(?i) (AM|PM)\.`)
)

// baseCWDFor 取 Thread/SubThread 的锚定 cwd；主口径是 cwdFn，失败才退首个 Workspace。
func baseCWDFor(ws []domain.Workspace, cwdFn func() (string, error)) (string, error) {
	cwd, err := cwdFn()
	if err != nil {
		if len(ws) > 0 && ws[0].Path != "" {
			return ws[0].Path, nil
		}
		return "", err
	}
	return cwd, nil
}

// findReadCandidate 在给定拼写及其变体里依次探测，只把 ENOENT 视作「换个拼法再试」，
// 其他错误（ENOTDIR/权限等）立即返回；找不到时报告原拼写的首个缺失错误。
func findReadCandidate(ws []domain.Workspace, cwdFn func() (string, error), p string) (readCandidate, error) {
	baseDir, err := baseCWDFor(ws, cwdFn)
	if err != nil {
		return readCandidate{}, err
	}
	candidates, err := readCandidates(p, baseDir)
	if err != nil {
		return readCandidate{}, err
	}
	var firstAbsence error
	for _, c := range candidates {
		_, err := os.Lstat(c.absolutePath)
		if err == nil {
			return c, nil
		}
		if !errors.Is(err, syscall.ENOENT) {
			return readCandidate{}, err
		}
		if firstAbsence == nil {
			firstAbsence = err
		}
	}
	return candidates[0], firstAbsence
}

// resolveExisting 按 pi 的 findExisting/localEntry 语义在候选变体里找第一个存在的路径：
// 全缺回 Path not found（报原拼写的绝对位置），探测出非 ENOENT 的错回 Could not check（lookupFailure 口径）。
func resolveExisting(ws []domain.Workspace, cwdFn func() (string, error), p string) (readCandidate, error) {
	if p == "" {
		p = "."
	}
	baseDir, err := baseCWDFor(ws, cwdFn)
	if err != nil {
		return readCandidate{}, err
	}
	candidates, err := readCandidates(p, baseDir)
	if err != nil {
		return readCandidate{}, err
	}
	for _, c := range candidates {
		_, lerr := os.Lstat(c.absolutePath)
		if lerr == nil {
			return c, nil
		}
		if !errors.Is(lerr, syscall.ENOENT) {
			return c, fmt.Errorf("Could not check %s: %v", c.absolutePath, lerr)
		}
	}
	return candidates[0], fmt.Errorf("Path not found: %s", candidates[0].absolutePath)
}

// readCandidates 生成按优先级排列的 (拼写, 绝对位置) 候选，按位置去重；首个永远是入参原样。
// 只变给定路径的拼写，不变 baseDir/home；file:// 的解码路径按名逐段变体后再写回 URL。
func readCandidates(filePath, baseDir string) ([]readCandidate, error) {
	candidates := make([]readCandidate, 0, 12)
	seen := make(map[string]bool)
	for _, spelling := range spellings(filePath) {
		abs, err := resolveReadPath(spelling, baseDir)
		if err != nil {
			return nil, err
		}
		if seen[abs] {
			continue
		}
		seen[abs] = true
		candidates = append(candidates, readCandidate{spelling: spelling, absolutePath: abs})
	}
	return candidates, nil
}

func spellings(filePath string) []string {
	if strings.HasPrefix(filePath, "file://") {
		return append([]string{filePath}, urlForms(filePath)...)
	}
	return forms(filePath)
}

// urlForms 把 file:// URL 解码路径的每一种变体逐段重新百分号编码写回 URL；
// 保留 host 与盘符，编码的 / 仍属于段名，畸形 URL 不产生变体。
func urlForms(href string) []string {
	u, err := url.Parse(href)
	if err != nil || u.Scheme != "file" {
		return nil
	}
	rawPath := u.EscapedPath()
	names := strings.Split(rawPath, "/")
	variantsByName := make([][]string, len(names))
	for i, name := range names {
		decoded, derr := url.PathUnescape(name)
		if derr != nil {
			return nil
		}
		variantsByName[i] = forms(decoded)
	}
	changed := make([]string, 0, len(variantsByName[0])-1)
	seen := make(map[string]bool)
	for form := 1; form < len(variantsByName[0]); form++ {
		same := true
		for _, vs := range variantsByName {
			if form >= len(vs) || vs[form] != vs[0] {
				same = false
				break
			}
		}
		if same {
			continue
		}
		decodedSegments := make([]string, len(variantsByName))
		encodedSegments := make([]string, len(variantsByName))
		for i, vs := range variantsByName {
			decodedSegments[i] = vs[form]
			encodedSegments[i] = strings.ReplaceAll(jsEncodeURIComponent(vs[form]), "%3A", ":")
		}
		varied := *u
		varied.Path = strings.Join(decodedSegments, "/")
		varied.RawPath = strings.Join(encodedSegments, "/")
		s := varied.String()
		if !seen[s] {
			seen[s] = true
			changed = append(changed, s)
		}
	}
	return changed
}

func jsEncodeURIComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0xF])
		}
	}
	return b.String()
}

func forms(path string) []string {
	return append(variants(path), variants(unicodeSpaceRe.ReplaceAllString(path, " "))...)
}

// variants 覆盖 macOS 截图名常见的窄不换行空格、NFD 分解与弯引号；NFD 只用于查找，不写回。
func variants(filePath string) []string {
	decomposed := norm.NFD.String(filePath)
	return []string{
		filePath,
		macAMPMRe.ReplaceAllString(filePath, "\u202F${1}."),
		decomposed,
		strings.ReplaceAll(filePath, "'", "\u2019"),
		strings.ReplaceAll(decomposed, "'", "\u2019"),
	}
}

func resolveReadPath(input, baseDir string) (string, error) {
	normalized, err := normalizeReadPath(input)
	if err != nil {
		return "", err
	}
	base, err := normalizeReadPath(baseDir)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(normalized) {
		return filepath.Clean(normalized), nil
	}
	if base == "" {
		base = "."
	}
	return filepath.Clean(filepath.Join(base, normalized)), nil
}

func normalizeReadPath(input string) (string, error) {
	s := normalizeWindowsShellPath(input)
	home, herr := os.UserHomeDir()
	if herr == nil {
		if s == "~" {
			return home, nil
		}
		if strings.HasPrefix(s, "~/") || readPathIsWindows && strings.HasPrefix(s, `~\`) {
			return filepath.Join(home, s[2:]), nil
		}
	}
	if strings.HasPrefix(s, "file://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("invalid file URL %q: %w", s, err)
		}
		return fileURLToOSPath(u)
	}
	return s, nil
}
