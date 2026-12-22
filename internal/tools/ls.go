package tools

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/xcrong/tree/internal/domain"
	"golang.org/x/text/cases"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

const (
	lsDefaultLimit = 500
	lsMaxBytes     = 50 * 1024
)

// runLs 对齐 pi ls：大小写不敏感 localeCompare 排序，目录加 /，含 dotfiles，
// 500 条与 50KB 双限，stat 失败的条目跳过；路径走 resolveExisting 的候选变体探测。
func runLs(ws []domain.Workspace, cwdFn func() (string, error), p string, limit int) (Result, error) {
	cand, err := resolveExisting(ws, cwdFn, p)
	if err != nil {
		return Result{Output: err.Error(), IsErr: true}, err
	}
	abs := cand.absolutePath
	effectiveLimit := max(1, limit)

	st, err := os.Stat(abs)
	if err != nil {
		return Result{Output: err.Error(), IsErr: true}, err
	}
	if !st.IsDir() {
		msg := fmt.Sprintf("Not a directory: %s", abs)
		return Result{Output: msg, IsErr: true}, errors.New(msg)
	}
	f, err := os.Open(abs)
	if err != nil {
		msg := fmt.Sprintf("Cannot read directory: %v", err)
		return Result{Output: msg, IsErr: true}, errors.New(msg)
	}
	entries, readErr := f.Readdirnames(-1)
	f.Close()
	if readErr != nil {
		msg := fmt.Sprintf("Cannot read directory: %v", readErr)
		return Result{Output: msg, IsErr: true}, errors.New(msg)
	}

	// 对齐 JS a.toLowerCase().localeCompare(b.toLowerCase())：x/text/cases 全量小写映射 +
	// CLDR root 默认 strength(tertiary)/non-ignorable 排序；SliceStable 保留 collation 相等时的原始次序。
	lower := cases.Lower(language.Und)
	cmp := collate.New(language.Und)
	sort.SliceStable(entries, func(i, j int) bool {
		return cmp.Compare([]byte(lower.String(entries[i])), []byte(lower.String(entries[j]))) < 0
	})

	var results []string
	entryLimitReached := false
	for _, name := range entries {
		if len(results) >= effectiveLimit {
			entryLimitReached = true
			break
		}
		entryStat, err := os.Stat(filepath.Join(abs, name))
		if err != nil {
			continue
		}
		if entryStat.IsDir() {
			name += "/"
		}
		results = append(results, name)
	}
	if len(results) == 0 {
		return Result{Output: "(empty directory)"}, nil
	}

	tr := truncateHead(strings.Join(results, "\n"), math.MaxInt, lsMaxBytes)
	content := tr.content
	var notices []string
	if entryLimitReached {
		notices = append(notices, fmt.Sprintf("%d entries limit reached. Use limit=%d for more", effectiveLimit, effectiveLimit*2))
	}
	if tr.truncated {
		notices = append(notices, fmt.Sprintf("%s limit reached", formatSize(lsMaxBytes)))
	}
	if len(notices) > 0 {
		content += "\n\n[" + strings.Join(notices, ". ") + "]"
	}
	return Result{Output: content}, nil
}
