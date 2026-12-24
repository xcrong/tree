// Package guard 是发版红线守卫：单文件 <1000 行（wc -l 口径）。
//
// 只查手写源码（.go/.ts/.tsx/.css），bun.lock、构建产物、testdata 自动跳过。
// 超限即 go test 变红，release.yml 同步拦住发版（先立规矩，后拆文件）。
package guard

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// maxLines 是红线：单文件须 <1000 行（wc -l 口径），到 1000 即超限。
const maxLines = 1000

var codeExts = map[string]bool{
	".go":  true,
	".ts":  true,
	".tsx": true,
	".css": true,
}

// skipDir 命中任一路径段即整棵跳过：版本库元数据、本地工作区、依赖与构建产物。
var skipDirs = map[string]bool{
	".git":         true,
	".delta":       true,
	"node_modules": true,
	"dist":         true,
	".vite":        true,
	// cf CLI 生成的类型（cf workers types）与构建输出（cf build），非手写源码。
	".cloudflare": true,
}

func TestFileLineLimit(t *testing.T) {
	root := "../../"
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("仓库根未找到 go.mod（root=%s）: %v", root, err)
	}
	type violation struct {
		path  string
		lines int
	}
	var bad []violation
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // 单个路径读失败不拦发版，交由构建步骤暴露
		}
		rel, _ := filepath.Rel(root, path)
		if rel == "." {
			return nil
		}
		// 目录剪枝：任一段命中 skipDirs 即跳过整棵。
		if info.IsDir() {
			if skipDirs[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		// testdata 整棵跳过（单测回放用的 .sse.jsonl 等夹具）。
		if strings.Contains(filepath.ToSlash(rel), "/testdata/") {
			return nil
		}
		// 只查手写源码扩展；bun.lock/go.sum/二进制等天然不在范围内。
		if !codeExts[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		if strings.EqualFold(info.Name(), "bun.lock") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		// wc -l 口径：只数 '\n' 字节数（与 `wc -l` 一致，缺尾换行少算一行也认）。
		n := bytes.Count(data, []byte{'\n'})
		if n >= maxLines {
			bad = append(bad, violation{path: rel, lines: n})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历仓库失败: %v", err)
	}
	if len(bad) == 0 {
		return
	}
	sort.Slice(bad, func(i, j int) bool { return bad[i].path < bad[j].path })
	var sb strings.Builder
	sb.WriteString("单文件 <1000 行红线未通过（wc -l 口径），请按职责拆文件/拆包后再发版：\n")
	for _, v := range bad {
		sb.WriteString("  " + v.path + " (" + itoa(v.lines) + " 行)\n")
	}
	t.Fatal(sb.String())
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
