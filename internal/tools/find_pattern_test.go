package tools

import (
	"testing"
)

// 跨平台验证 buildFindGlob 的 pure 语义：Windows 分支由 isWindows 显式驱动，
// 避免只在 GOOS=windows 才能校验盘符、UNC 与元字符搜索根。
func TestBuildFindGlobPOSIX(t *testing.T) {
	cases := []struct {
		name       string
		pattern    string
		searchPath string
		want       findGlobSpec
	}{
		{
			name: "relative direct path", pattern: "src/*.ts", searchPath: "/work/proj",
			want: findGlobSpec{pattern: `/work/proj/src/*.ts`, fullPath: true, ignoreCase: true},
		},
		{
			name: "relative recursive path", pattern: "**/src/*.ts", searchPath: "/work/proj",
			want: findGlobSpec{pattern: `/work/proj/**/src/*.ts`, fullPath: true, ignoreCase: true},
		},
		{
			name: "strip leading dot slash", pattern: "./src/*.ts", searchPath: "/work/proj",
			want: findGlobSpec{pattern: `/work/proj/src/*.ts`, fullPath: true, ignoreCase: true},
		},
		{
			// 仅相对路径模式显式传 --ignore-case；其余交给 fd smart case。
			name: "absolute path not prefixed", pattern: "/abs/src/*.ts", searchPath: "/work/proj",
			want: findGlobSpec{pattern: `/abs/src/*.ts`, fullPath: true, ignoreCase: false},
		},
		{
			name: "plain basename", pattern: "*.ts", searchPath: "/work/proj",
			want: findGlobSpec{pattern: `*.ts`, fullPath: false, ignoreCase: false},
		},
		{
			name: "smart case respects uppercase", pattern: "Src/*.ts", searchPath: "/work/proj",
			want: findGlobSpec{pattern: `/work/proj/Src/*.ts`, fullPath: true, ignoreCase: false},
		},
		{
			name: "root metacharacters and backslash stay POSIX escaped", pattern: "src/*.ts",
			searchPath: `/work/a[b]*?{c}\d`,
			want:       findGlobSpec{pattern: `/work/a\[b\]\*\?\{c\}\\d/src/*.ts`, fullPath: true, ignoreCase: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildFindGlob(tc.pattern, tc.searchPath, false)
			if got != tc.want {
				t.Fatalf("buildFindGlob(%q, %q, false) = %+v, want %+v", tc.pattern, tc.searchPath, got, tc.want)
			}
		})
	}
}

func TestBuildFindGlobWindows(t *testing.T) {
	cases := []struct {
		name       string
		pattern    string
		searchPath string
		want       findGlobSpec
	}{
		{
			name: "drive letter relative direct path", pattern: "src/*.ts", searchPath: `C:\work\proj`,
			want: findGlobSpec{pattern: `C:/work/proj/src/*.ts`, fullPath: true, ignoreCase: true},
		},
		{
			name: "drive letter recursive path", pattern: "**/src/*.ts", searchPath: `C:\work\proj`,
			want: findGlobSpec{pattern: `C:/work/proj/**/src/*.ts`, fullPath: true, ignoreCase: true},
		},
		{
			name: "native backslash separator and dot prefix", pattern: `.\src\**\*.ts`, searchPath: `C:\work\proj`,
			want: findGlobSpec{pattern: `C:/work/proj/src/**/*.ts`, fullPath: true, ignoreCase: true},
		},
		{
			name: "single leading backslash avoids double slash", pattern: `\src\*.ts`, searchPath: `C:\work\proj`,
			want: findGlobSpec{pattern: `C:/work/proj/src/*.ts`, fullPath: true, ignoreCase: true},
		},
		{
			// 绝对路径与普通 basename 不显式传 --ignore-case，沿用 fd smart case。
			name: "drive letter absolute slash glob", pattern: "C:/work/proj/src/*.ts", searchPath: `C:\work\proj`,
			want: findGlobSpec{pattern: `C:/work/proj/src/*.ts`, fullPath: true, ignoreCase: false},
		},
		{
			name: "drive letter absolute backslash glob", pattern: `C:\work\proj\src\*.ts`, searchPath: `C:\work\proj`,
			want: findGlobSpec{pattern: `C:/work/proj/src/*.ts`, fullPath: true, ignoreCase: false},
		},
		{
			name: "drive letter absolute uppercase keeps smart case", pattern: "C:/Work/Proj/Src/*.ts", searchPath: `C:\work\proj`,
			want: findGlobSpec{pattern: `C:/Work/Proj/Src/*.ts`, fullPath: true, ignoreCase: false},
		},
		{
			name: "UNC absolute slash glob", pattern: "//server/share/proj/src/*.ts", searchPath: `\\server\share\proj`,
			want: findGlobSpec{pattern: `//server/share/proj/src/*.ts`, fullPath: true, ignoreCase: false},
		},
		{
			name: "UNC absolute backslash glob", pattern: `\\server\share\proj\src\*.ts`, searchPath: `\\server\share\proj`,
			want: findGlobSpec{pattern: `//server/share/proj/src/*.ts`, fullPath: true, ignoreCase: false},
		},
		{
			name: "UNC relative pattern", pattern: "src/*.ts", searchPath: `\\server\share\proj`,
			want: findGlobSpec{pattern: `//server/share/proj/src/*.ts`, fullPath: true, ignoreCase: true},
		},
		{
			name:    "root metacharacters use character classes on Windows",
			pattern: "src/*.ts", searchPath: `C:\work\my [dir]*?{x}\proj`,
			want: findGlobSpec{pattern: `C:/work/my [[]dir[]][*][?][{]x[}]/proj/src/*.ts`, fullPath: true, ignoreCase: true},
		},
		{
			name: "trailing separator on root", pattern: "src/*.ts", searchPath: `C:\work\proj\`,
			want: findGlobSpec{pattern: `C:/work/proj/src/*.ts`, fullPath: true, ignoreCase: true},
		},
		{
			name: "drive root as search path", pattern: "src/*.ts", searchPath: `C:\`,
			want: findGlobSpec{pattern: `C:/src/*.ts`, fullPath: true, ignoreCase: true},
		},
		{
			name: "UNC root as search path", pattern: "src/*.ts", searchPath: `\\server\share\`,
			want: findGlobSpec{pattern: `//server/share/src/*.ts`, fullPath: true, ignoreCase: true},
		},
		{
			name: "drive relative pattern is not absolute", pattern: "C:src/*.ts", searchPath: `C:\work\proj`,
			want: findGlobSpec{pattern: `C:/work/proj/C:src/*.ts`, fullPath: true, ignoreCase: false},
		},
		{
			name: "plain basename", pattern: "*.ts", searchPath: `C:\work\proj`,
			want: findGlobSpec{pattern: `*.ts`, fullPath: false, ignoreCase: false},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildFindGlob(tc.pattern, tc.searchPath, true)
			if got != tc.want {
				t.Fatalf("buildFindGlob(%q, %q, true) = %+v, want %+v", tc.pattern, tc.searchPath, got, tc.want)
			}
		})
	}
}

func TestIsAbsFindGlob(t *testing.T) {
	posix := map[string]bool{
		"/abs/src/*.ts": true,
		"src/*.ts":      false,
		`C:/src/*.ts`:   false,
		`.\src\*.ts`:    false,
	}
	for in, want := range posix {
		if got := isAbsFindGlob(in, false); got != want {
			t.Errorf("isAbsFindGlob(%q, false) = %v, want %v", in, got, want)
		}
	}
	win := map[string]bool{
		"C:/src/*.ts":         true,
		"c:/src/*.ts":         true,
		"//server/share/*.ts": true,
		"src/*.ts":            false,
		"C:src/*.ts":          false,
		"/src/*.ts":           false,
		`\\server\share\*.ts`: false, // 调用方已归一为 / 后再判定
	}
	for in, want := range win {
		if got := isAbsFindGlob(in, true); got != want {
			t.Errorf("isAbsFindGlob(%q, true) = %v, want %v", in, got, want)
		}
	}
}
