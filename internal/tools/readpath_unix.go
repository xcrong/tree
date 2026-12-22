//go:build unix

package tools

import (
	"fmt"
	"net/url"
)

const readPathIsWindows = false

// unix 下不把 /mnt/c 或 /c 当 Windows 盘符：这些是合法的 unix 路径。
func normalizeWindowsShellPath(filePath string) string { return filePath }

func fileURLToOSPath(u *url.URL) (string, error) {
	if u.Host != "" && u.Host != "localhost" {
		return "", fmt.Errorf("invalid file URL host %q", u.Host)
	}
	return u.Path, nil
}
