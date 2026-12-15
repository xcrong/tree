package prompt

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/textutil"
)

// manifestItem 是清单扫描的统一行项（skills/commands 共用骨架）。
type manifestItem struct {
	name, desc, file string
}

// uniqueWorkspacePaths 去重各 Workspace 根路径（Abs 后比较，跳空），保首次出现序。
func uniqueWorkspacePaths(ws []domain.Workspace) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range ws {
		if strings.TrimSpace(w.Path) == "" {
			continue
		}
		p := w.Path
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// scanManifestBlocks 逐 Workspace 调 scan 回调拼块（seenFile 跨 Workspace 去重）。
func scanManifestBlocks(ws []domain.Workspace, scan func(wsPath string, seenFile map[string]bool) string) string {
	seenFile := map[string]bool{}
	var blocks []string
	for _, wsPath := range uniqueWorkspacePaths(ws) {
		if block := scan(wsPath, seenFile); block != "" {
			blocks = append(blocks, block)
		}
	}
	return strings.Join(blocks, "\n\n")
}

// sortLimitManifestItems 按 name 排序并截到 max，回是否被截断。
func sortLimitManifestItems(items []manifestItem, max int) ([]manifestItem, bool) {
	sort.Slice(items, func(i, j int) bool { return items[i].name < items[j].name })
	if len(items) > max {
		return items[:max], true
	}
	return items, false
}

// buildManifestBlock 拼单 Workspace 清单块：header 行 + 各 line + footer（+截断注记）。
func buildManifestBlock(header string, items []manifestItem, line func(manifestItem) string, footer string, truncated bool, truncatedNote string) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", header)
	for _, it := range items {
		b.WriteString(line(it))
	}
	b.WriteString(footer)
	if truncated {
		fmt.Fprintf(&b, "\n%s", truncatedNote)
	}
	return strings.TrimSpace(b.String())
}

// truncateManifest 超字节上限时纯截断并只加本域一条 marker（无 AGENTS.md 标记）。
func truncateManifest(out string, maxBytes int, marker string) string {
	if len(out) > maxBytes {
		out = textutil.TruncBytesPlain(out, maxBytes) + "\n" + marker
	}
	return out
}
