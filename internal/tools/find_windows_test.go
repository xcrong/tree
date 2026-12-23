//go:build windows

package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

var fdVersionRe = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// requireFindFD1051 确认 runFind 实际使用的 fd >=10.5.1（fd#2067 修复版），
// 否则明确 skip，避免旧版 PATH 下假失败。隔离 TREE_TOOLS_DIR 使 PATH 成为唯一来源。
func requireFindFD1051(t *testing.T) {
	t.Helper()
	t.Setenv("TREE_TOOLS_DIR", t.TempDir())
	for _, name := range []string{"fd", "fdfind"} {
		bin, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		out, err := exec.Command(bin, "--version").Output()
		if err != nil {
			continue
		}
		m := fdVersionRe.FindStringSubmatch(string(out))
		if m == nil {
			continue
		}
		major, _ := strconv.Atoi(m[1])
		minor, _ := strconv.Atoi(m[2])
		patch, _ := strconv.Atoi(m[3])
		if major > 10 || major == 10 && (minor > 5 || minor == 5 && patch >= 1) {
			// 置顶所选二进制所在目录，保证 ensureToolBinary 命中同一版本。
			t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
			return
		}
		t.Logf("found %s %s (< 10.5.1), keep looking", bin, m[0])
	}
	t.Skip("fd >= 10.5.1 required for Windows --full-path --glob tests (sharkdp/fd#2067); none found on PATH")
}

func findWindowsFixture(t *testing.T) (root, weirdDir string) {
	t.Helper()
	root = t.TempDir()
	weirdDir = "weird [dir]{x}" // Windows 文件名不允许 * 和 ?，只测合法的 glob 元字符
	files := []string{
		"root.ts",
		"src/a.ts",
		"src/nested/b.ts",
		"pkg/src/c.ts",
		filepath.Join(weirdDir, "src", "d.ts"),
	}
	for _, rel := range files {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, weirdDir
}

func runFindLines(t *testing.T, root, pattern, p string) []string {
	t.Helper()
	res, err := runFind(context.Background(), []domain.Workspace{{Path: root}},
		func() (string, error) { return root, nil }, pattern, p, findDefaultLimit)
	if err != nil || res.IsErr {
		t.Fatalf("runFind(%q, %q) failed: %v %+v", pattern, p, err, res)
	}
	if res.Output == "No files found matching pattern" {
		return nil
	}
	lines := strings.Split(strings.Split(res.Output, "\n\n")[0], "\n")
	for i, line := range lines {
		lines[i] = strings.ReplaceAll(line, `\`, "/")
	}
	sort.Strings(lines)
	return lines
}

func assertFindLines(t *testing.T, got, want []string) {
	t.Helper()
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRunFindWindowsPathGlobs(t *testing.T) {
	requireFindFD1051(t)
	root, weirdDir := findWindowsFixture(t)

	cases := []struct {
		name    string
		pattern string
		p       string
		want    []string
	}{
		{
			name: "basic relative direct path", pattern: "src/*.ts",
			want: []string{"src/a.ts"},
		},
		{
			name: "nested relative path", pattern: "**/src/*.ts",
			want: []string{"pkg/src/c.ts", "src/a.ts", weirdDir + "/src/d.ts"},
		},
		{
			name: "plain basename", pattern: "*.ts",
			want: []string{"pkg/src/c.ts", "root.ts", "src/a.ts", "src/nested/b.ts", weirdDir + "/src/d.ts"},
		},
		{
			name: "absolute drive slash glob", pattern: filepath.ToSlash(filepath.Join(root, "src", "*.ts")),
			want: []string{"src/a.ts"},
		},
		{
			name: "absolute drive backslash glob", pattern: filepath.Join(root, "src", "*.ts"),
			want: []string{"src/a.ts"},
		},
		{
			name: "root with metacharacters relative pattern", pattern: "src/*.ts", p: weirdDir,
			want: []string{"src/d.ts"},
		},
		{
			name:    "root with metacharacters absolute glob",
			pattern: escapeFindGlob(filepath.ToSlash(filepath.Join(root, weirdDir)), true) + "/src/*.ts", p: weirdDir,
			want: []string{"src/d.ts"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertFindLines(t, runFindLines(t, root, tc.pattern, tc.p), tc.want)
		})
	}
}
