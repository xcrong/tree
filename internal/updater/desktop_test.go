package updater

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// 归档条目越界校验：zip-slip / tar-slip、绝对路径、盘符、反斜杠穿越都要拒。
func TestSafeArchivePath(t *testing.T) {
	dest := t.TempDir()
	for _, name := range []string{
		"../escape",
		"TreeAgent.app/../../escape",
		"/etc/passwd",
		`..\escape`,
		"C:/windows/system32",
		"TreeAgent.app/\x00evil",
		"",
	} {
		if got, err := safeArchivePath(dest, name); err == nil {
			t.Errorf("safeArchivePath(%q) 应拒绝，实际 %q", name, got)
		}
	}
	for _, name := range []string{"TreeAgent", "TreeAgent.app/Contents/MacOS/TreeAgent"} {
		got, err := safeArchivePath(dest, name)
		if err != nil {
			t.Errorf("safeArchivePath(%q) 不应拒绝: %v", name, err)
		}
		if !strings.HasPrefix(got, dest+string(filepath.Separator)) {
			t.Errorf("safeArchivePath(%q)=%q 越出 %q", name, got, dest)
		}
	}
}

// 桌面资产匹配：only TreeAgent-<goos>-<goarch>.zip|.tar.gz，大小写/_ 归一，未命中带平台中文错。
func TestMatchDesktopAsset(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "tree-darwin-arm64", BrowserDownloadURL: "https://github.com/x", Size: 10},
		{Name: "TREEAGENT_DARWIN_ARM64.ZIP", BrowserDownloadURL: "https://github.com/x", Size: 20},
		{Name: "TreeAgent-linux-amd64.tar.gz", BrowserDownloadURL: "https://github.com/x", Size: 30},
		{Name: "TreeAgent-windows-amd64.zip", BrowserDownloadURL: "https://github.com/x", Size: 40},
		{Name: "TreeAgent-darwin-arm64.zip", BrowserDownloadURL: "https://github.com/x", Size: 0},
	}
	for _, c := range []struct {
		goos, goarch, want string
	}{
		{"darwin", "arm64", "TREEAGENT_DARWIN_ARM64.ZIP"},
		{"linux", "amd64", "TreeAgent-linux-amd64.tar.gz"},
		{"windows", "amd64", "TreeAgent-windows-amd64.zip"},
	} {
		got, err := matchDesktopAsset(assets, c.goos, c.goarch)
		if err != nil || got.Name != c.want {
			t.Errorf("matchDesktopAsset(%s,%s)=%q, %v; want %q", c.goos, c.goarch, got.Name, err, c.want)
		}
	}
	_, err := matchDesktopAsset(assets, runtime.GOOS, "loong64")
	if err == nil || !strings.Contains(err.Error(), runtime.GOOS) || !strings.Contains(err.Error(), "loong64") {
		t.Errorf("未命中应回含平台的中文错，实际 %v", err)
	}
}
