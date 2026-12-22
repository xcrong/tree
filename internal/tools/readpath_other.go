//go:build !unix

package tools

import (
	"net/url"
	"regexp"
	"strings"
)

const readPathIsWindows = true

var windowsDriveRe = regexp.MustCompile(`^/(?:mnt/|cygdrive/)?([a-z])(?:/(.*))?$`)

// Git Bash / MSYS / Cygwin / WSL 的盘符路径转成原生 Windows 路径，供 Windows API 使用。
func normalizeWindowsShellPath(filePath string) string {
	if !strings.HasPrefix(filePath, "/") || strings.HasPrefix(filePath, "//") || strings.Contains(filePath, `\`) {
		return filePath
	}
	m := windowsDriveRe.FindStringSubmatch(filePath)
	if m == nil {
		return filePath
	}
	suffix := strings.ReplaceAll(m[2], "/", `\`)
	return strings.ToUpper(m[1]) + `:\` + suffix
}

func fileURLToOSPath(u *url.URL) (string, error) {
	path := strings.ReplaceAll(u.Path, "/", `\`)
	if u.Host == "" || u.Host == "localhost" {
		return path, nil
	}
	return `\\` + u.Host + path, nil
}
