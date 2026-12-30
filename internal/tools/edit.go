package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/filewrite"
)

const editInvalidInput = `Edit tool input is invalid. Expected {"path":"…","edits":[{"oldText":"<exact text to replace>","newText":"<replacement>"}]}; edits must contain at least one replacement.`

// parseEditArgs 对齐 pi 的 prepareEditArguments + validateEditInput：
// edits 支持数组、JSON 字符串（数组或单对象）、单对象，以及旧版顶层 oldText/newText。
func parseEditArgs(args map[string]any) (string, []textEdit, error) {
	p, err := stringArg(args, "path", true)
	if err != nil {
		return "", nil, err
	}
	var edits []textEdit
	rawEdits := args["edits"]
	switch v := rawEdits.(type) {
	case nil:
	case string:
		var parsed any
		if err := json.Unmarshal([]byte(v), &parsed); err == nil {
			edits, err = parseEditsValue(parsed)
			if err != nil {
				return "", nil, err
			}
		}
	case []any:
		edits, err = parseEditsValue(v)
		if err != nil {
			return "", nil, err
		}
	case map[string]any:
		if edit, ok := parseSingleEdit(v); ok {
			edits = []textEdit{edit}
		}
	}
	oldText, hasOld := args["oldText"].(string)
	newText, hasNew := args["newText"].(string)
	if hasOld && hasNew {
		edits = append(edits, textEdit{oldText: oldText, newText: newText})
	}
	if len(edits) == 0 {
		return "", nil, fmt.Errorf(editInvalidInput)
	}
	return p, edits, nil
}

func parseEditsValue(v any) ([]textEdit, error) {
	switch x := v.(type) {
	case []any:
		out := make([]textEdit, 0, len(x))
		for _, item := range x {
			obj, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf(editInvalidInput)
			}
			edit, ok := parseSingleEdit(obj)
			if !ok {
				return nil, fmt.Errorf(editInvalidInput)
			}
			out = append(out, edit)
		}
		return out, nil
	case map[string]any:
		if edit, ok := parseSingleEdit(x); ok {
			return []textEdit{edit}, nil
		}
	}
	return nil, fmt.Errorf(editInvalidInput)
}

func parseSingleEdit(obj map[string]any) (textEdit, bool) {
	oldText, okOld := obj["oldText"].(string)
	newText, okNew := obj["newText"].(string)
	if !okOld || !okNew {
		return textEdit{}, false
	}
	return textEdit{oldText: oldText, newText: newText}, true
}

func accessErrorText(err error) string {
	if err == nil {
		return ""
	}
	if code := errnoCode(err); code != "" {
		return "Error code: " + code
	}
	return err.Error()
}

func errnoCode(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.ENOENT:
			return "ENOENT"
		case syscall.EACCES:
			return "EACCES"
		case syscall.EPERM:
			return "EPERM"
		case syscall.ENOTDIR:
			return "ENOTDIR"
		case syscall.EISDIR:
			return "EISDIR"
		case syscall.ELOOP:
			return "ELOOP"
		case syscall.ENAMETOOLONG:
			return "ENAMETOOLONG"
		case syscall.ENOSPC:
			return "ENOSPC"
		case syscall.EROFS:
			return "EROFS"
		}
	}
	if os.IsNotExist(err) {
		return "ENOENT"
	}
	if os.IsPermission(err) {
		return "EACCES"
	}
	return ""
}

func checkReadWriteAccess(abs string) error {
	return checkFileAccess(abs)
}

// findEditFile 对齐 pi findFile(candidates, access(R_OK|W_OK), "local")：
// paths 的其它拼法只按 ENOENT 继续，首个存在者再查读写权限；所有错误文案报入参/命中的拼写。
func findEditFile(ws []domain.Workspace, cwdFn func() (string, error), p string) (readCandidate, []readCandidate, error) {
	baseDir, err := baseCWDFor(ws, cwdFn)
	if err != nil {
		return readCandidate{}, nil, err
	}
	candidates, err := readCandidates(p, baseDir)
	if err != nil {
		return readCandidate{}, nil, err
	}
	if len(candidates) == 1 {
		c := candidates[0]
		if err := checkReadWriteAccess(c.absolutePath); err != nil {
			return readCandidate{}, candidates, fmt.Errorf("Could not edit file: %s. %s.", c.spelling, accessErrorText(err))
		}
		return c, candidates, nil
	}
	var firstAbsence error
	for _, c := range candidates {
		_, lerr := os.Lstat(c.absolutePath)
		if lerr == nil {
			if err := checkReadWriteAccess(c.absolutePath); err != nil {
				return readCandidate{}, candidates, fmt.Errorf("Could not edit file: %s. %s.", c.spelling, accessErrorText(err))
			}
			return c, candidates, nil
		}
		if !errors.Is(lerr, syscall.ENOENT) {
			return readCandidate{}, candidates, fmt.Errorf("Could not edit file: %s. %s.", c.spelling, accessErrorText(lerr))
		}
		if firstAbsence == nil {
			firstAbsence = lerr
		}
	}
	return readCandidate{}, candidates, fmt.Errorf("Could not edit file: %s. %s.", candidates[0].spelling, accessErrorText(firstAbsence))
}

// runEdit 对齐 pi edit.ts：候选路径排队、BOM 分离、LF 归一化、原文多处唯一/不重叠匹配、
// 先算 diff/patch 再落盘，未触及行保留原行尾。
func runEdit(ctx context.Context, ws []domain.Workspace, cwdFn func() (string, error), p string, edits []textEdit) (Result, error) {
	if err := aborted(ctx); err != nil {
		return Result{IsErr: true}, err
	}
	// 队列按全部候选位置登记，查找在锁内完成，保持与后续 write 的先后顺序。
	_, candidates, err := findEditFile(ws, cwdFn, p)
	if err != nil {
		return Result{IsErr: true}, err
	}
	paths := make([]string, 0, len(candidates))
	for _, c := range candidates {
		paths = append(paths, c.absolutePath)
	}
	var out Result
	err = withFileMutationQueues(paths, func() error {
		if err := aborted(ctx); err != nil {
			return err
		}
		found, _, err := findEditFile(ws, cwdFn, p)
		if err != nil {
			return err
		}
		shown := found.spelling
		raw, err := os.ReadFile(found.absolutePath)
		if err != nil {
			return fmt.Errorf("Could not edit file: %s. %s.", shown, accessErrorText(err))
		}
		if err := aborted(ctx); err != nil {
			return err
		}
		bom, content := splitBom(string(raw))
		normalized := normalizeToLF(content)
		applied, err := applyEditsToNormalizedContent(normalized, edits, shown)
		if err != nil {
			return err
		}
		ediff := generateEditDiff(shown, applied.baseContent, applied.newContent, applied.replacements, editDefaultContextLines)
		if err := aborted(ctx); err != nil {
			return err
		}
		finalContent := bom + applied.newContent
		if content != normalized {
			finalContent = bom + applyReplacementsToOriginal(content, applied.replacements)
		}
		// 原子写（tmp+fsync+rename）写穿 symlink 并保留原权限位，对齐 os.WriteFile 的可见语义。
		if err := filewrite.WriteAtomicMode(found.absolutePath, []byte(finalContent), 0o644, 0o755); err != nil {
			return fmt.Errorf("Could not edit file: %s. %s.", shown, accessErrorText(err))
		}
		if err := aborted(ctx); err != nil {
			return err
		}
		out = Result{Output: formatEditOutput(len(edits), shown, ediff)}
		return nil
	})
	if err != nil {
		return Result{IsErr: true}, err
	}
	return out, nil
}

// formatEditOutput 把 pi 的 content 文本与 EditToolDetails（diff/patch/firstChangedLine）
// 按文本段落落入 tree 的单一 Output。
func formatEditOutput(n int, shown string, ediff editDiffResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Successfully replaced %d block(s) in %s.\nDiff:\n%s\nPatch:\n%s", n, shown, ediff.diff, ediff.patch)
	if ediff.firstChangedLine > 0 {
		fmt.Fprintf(&b, "First changed line: %d\n", ediff.firstChangedLine)
	}
	return b.String()
}
