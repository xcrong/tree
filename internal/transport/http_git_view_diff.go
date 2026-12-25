package transport

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Git Viewer 的 diff 解析与单文件差异：把 git 的 -U3 统一 diff 原文翻成前端能直接渲染的行，
// 口径照 crossh（crates/crossh-core/src/git/diff.rs）。

// gitDiffLineDTO 是 diff 的一行。hunk 行 text 是 `@@ ... @@` 原文，hunkIndex 从 0 起，
// 所以三个行号字段用指针：0 是有意义的值（第一个 hunk/第一行），不能和「没有」一起省掉。
type gitDiffLineDTO struct {
	Kind      string `json:"kind"`
	HunkIndex *int   `json:"hunkIndex,omitempty"`
	OldLn     *int   `json:"oldLn,omitempty"`
	NewLn     *int   `json:"newLn,omitempty"`
	Text      string `json:"text"`
}

// gitFileDiffDTO 是单文件 diff 的回包：binary/tooLarge 都是 200 的正常结论，不 500。
type gitFileDiffDTO struct {
	Binary   bool             `json:"binary,omitempty"`
	TooLarge bool             `json:"tooLarge,omitempty"`
	Image    *gitImageDiffDTO `json:"image,omitempty"`
	Lines    []gitDiffLineDTO `json:"lines"`
}

// splitDiffLines 按 \n 切行并丢掉末行空项（与 Rust str::lines 同口径），顺带吃掉落单的 \r。
func splitDiffLines(text string) []string {
	lines := strings.Split(text, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

// parseGitDiff 把 -U3 统一 diff 原文解析成行（照 crossh parse_diff 口径）：
// hunk 头带 0 起的 hunkIndex，行号按 old/new 两条游标推；二进制（"Binary files" 且无 @@）
// 回 binary=true、lines 空；只有元信息（纯重命名）回 lines 空；超 1 万行回 tooLarge。
func parseGitDiff(text string) gitFileDiffDTO {
	dto := gitFileDiffDTO{Lines: []gitDiffLineDTO{}}
	if strings.Contains(text, "Binary files") && !strings.Contains(text, "@@ ") {
		dto.Binary = true
		return dto
	}
	oldLn, newLn := 0, 0
	var currentHunk *int
	hunkCount := 0
	for _, line := range splitDiffLines(text) {
		if oldStart, newStart, ok := parseHunkHeader(line); ok {
			oldLn, newLn = oldStart, newStart
			idx := hunkCount
			hunkCount++
			currentHunk = &idx
			dto.Lines = append(dto.Lines, gitDiffLineDTO{Kind: "hunk", HunkIndex: &idx, Text: line})
		} else if len(dto.Lines) == 0 && (strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ")) {
			// 文件头只可能在第一个 hunk 之前出现：之后以 `---`/`+++` 开头的都是真实内容行。
			// 删除文件的 `+++ /dev/null` 也走这里，否则会被当成一条新增行渲染出来。
			continue
		} else if content, ok := strings.CutPrefix(line, "+"); ok {
			ln := newLn
			dto.Lines = append(dto.Lines, gitDiffLineDTO{Kind: "add", HunkIndex: currentHunk, NewLn: &ln, Text: content})
			newLn++
		} else if content, ok := strings.CutPrefix(line, "-"); ok {
			ln := oldLn
			dto.Lines = append(dto.Lines, gitDiffLineDTO{Kind: "del", HunkIndex: currentHunk, OldLn: &ln, Text: content})
			oldLn++
		} else if content, ok := strings.CutPrefix(line, " "); ok {
			oldRow, newRow := oldLn, newLn
			dto.Lines = append(dto.Lines, gitDiffLineDTO{
				Kind:      "ctx",
				HunkIndex: currentHunk,
				OldLn:     &oldRow,
				NewLn:     &newRow,
				Text:      content,
			})
			oldLn++
			newLn++
		}
		if len(dto.Lines) > gitViewDiffMaxLines {
			return gitFileDiffDTO{TooLarge: true, Lines: []gitDiffLineDTO{}}
		}
	}
	return dto
}

// parseHunkHeader 解析 `@@ -a,b +c,d @@` 的起始行号（照 crossh parse_hunk_header）：
// 只要 start，不要 count；缺逗号（单行 hunk）时整段就是 start。
func parseHunkHeader(line string) (oldStart, newStart int, ok bool) {
	rest, found := strings.CutPrefix(line, "@@ -")
	if !found {
		return 0, 0, false
	}
	oldSpec, rest, found := strings.Cut(rest, " ")
	if !found {
		return 0, 0, false
	}
	newSpec, found := strings.CutPrefix(rest, "+")
	if !found {
		return 0, 0, false
	}
	if i := strings.IndexByte(newSpec, ' '); i >= 0 {
		newSpec = newSpec[:i]
	}
	oldStart, ok = parseHunkCount(oldSpec)
	if !ok {
		return 0, 0, false
	}
	newStart, ok = parseHunkCount(newSpec)
	if !ok {
		return 0, 0, false
	}
	return oldStart, newStart, true
}

func parseHunkCount(spec string) (int, bool) {
	if i := strings.IndexByte(spec, ','); i >= 0 {
		spec = spec[:i]
	}
	n, err := strconv.Atoi(spec)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// selectHunkPatch 按 `@@ ` 行切出 header + 第 index 个 hunk（照 crossh select_hunk_patch）：
// 文件头不能少，缺了它 git apply 找不到目标文件；原文逐字节保留，行尾空白也得原样。
func selectHunkPatch(output string, index int) (string, bool) {
	if index < 0 {
		return "", false
	}
	var starts []int
	for i := 0; i < len(output); {
		if strings.HasPrefix(output[i:], "@@ ") {
			starts = append(starts, i)
		}
		next := strings.IndexByte(output[i:], '\n')
		if next < 0 {
			break
		}
		i += next + 1
	}
	if len(starts) == 0 || index >= len(starts) {
		return "", false
	}
	end := len(output)
	if index+1 < len(starts) {
		end = starts[index+1]
	}
	return output[:starts[0]] + output[starts[index]:end], true
}

// gitDiffArgs 拼文件级 diff 参数（照 crossh diff_args）：重命名要同时给源与目标路径，
// 否则 Git 会把新文件当作全新文件比较。
func gitDiffArgs(path, oldPath string, staged bool) []string {
	args := []string{"diff", "--no-color", "--no-ext-diff", "--unified=3"}
	if staged {
		args = append(args, "--cached")
	}
	args = append(args, "--")
	if oldPath != "" {
		args = append(args, oldPath)
	}
	return append(args, path)
}

// gitFilePathState 查单路径在 porcelain v2 里的记录类型：未跟踪/冲突文件没有可 diff 的基线，
// file-diff 与 hunk 都按它分流（与 crossh scan 的 ChangeStatus 口径一致）。
func gitFilePathState(ctx context.Context, dir, path string) (untracked, conflict bool) {
	out, _, err := runGitCmd(ctx, dir, gitRunOptions{timeout: gitViewReadTimeout, raw: true},
		"status", "--porcelain=v2", "-z", "--untracked-files=all", "--", path)
	if err != nil {
		return false, false
	}
	for _, rec := range strings.Split(out, "\x00") {
		if rec == "" {
			continue
		}
		switch rec[0] {
		case '?':
			return true, conflict
		case 'u':
			conflict = true
		}
	}
	return untracked, conflict
}

// sniffWindow 取二进制嗅探窗口（与 countUntrackedFileLines 同一窗口长度）：
// git 判定二进制看前若干 KB 有没有 NUL，这里用同一口径，免得分文件行数和 diff 视图打架。
func sniffWindow(data []byte) []byte {
	if len(data) > gitBinarySniffBytes {
		return data[:gitBinarySniffBytes]
	}
	return data
}

// untrackedFileDiff 把未跟踪文件整文件当新增行呈现（没有基线可 diff）：
// 非 UTF-8 或前 8KB 含 NUL（与 git 判二进制的口径一致）→ binary；
// 超 2MiB 或超 1 万行 → tooLarge；超限都是 200 结论，不 500。
func untrackedFileDiff(dir, rel string) gitFileDiffDTO {
	full := filepath.Join(dir, filepath.FromSlash(rel))
	fi, err := os.Lstat(full)
	if err != nil || !fi.Mode().IsRegular() {
		return gitFileDiffDTO{Lines: []gitDiffLineDTO{}}
	}
	// 先按图片上限分流：较大的图片不应被 2MiB 文本门挡成 tooLarge 而丢掉预览。
	if fi.Size() > gitViewImageMaxBytes {
		return gitFileDiffDTO{TooLarge: true, Lines: []gitDiffLineDTO{}}
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return gitFileDiffDTO{Lines: []gitDiffLineDTO{}}
	}
	if mime := sniffGitImageMIME(data); mime != "" {
		return gitFileDiffDTO{
			Binary: true,
			Image: &gitImageDiffDTO{New: &gitImageSideDTO{
				Mime:    mime,
				Size:    int64(len(data)),
				Version: diskImageVersion(fi),
			}},
			Lines: []gitDiffLineDTO{},
		}
	}
	if fi.Size() > gitViewDiffMaxBytes {
		return gitFileDiffDTO{TooLarge: true, Lines: []gitDiffLineDTO{}}
	}
	if !utf8.Valid(data) || bytes.IndexByte(sniffWindow(data), 0) >= 0 {
		return gitFileDiffDTO{Binary: true, Lines: []gitDiffLineDTO{}}
	}
	rows := splitDiffLines(string(data))
	if len(rows) > gitViewDiffMaxLines {
		return gitFileDiffDTO{TooLarge: true, Lines: []gitDiffLineDTO{}}
	}
	lines := make([]gitDiffLineDTO, 0, len(rows))
	for i, row := range rows {
		ln := i + 1
		lines = append(lines, gitDiffLineDTO{Kind: "add", NewLn: &ln, Text: row})
	}
	return gitFileDiffDTO{Lines: lines}
}
