package prompt

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/xcrong/tree/internal/domain"
)

// MaxInstructionsBytes 是单份 AGENTS.md 注入系统提示的上限：
// 正常 Workspace 说明都在几 KB，64KiB 只是防病态大文件把上下文撑爆。
const MaxInstructionsBytes = 64 << 10

// LoadInstructions 读各 Workspace 根的 AGENTS.md，包成 <branch_context> 注入系统提示。
// 只认 <Path>/AGENTS.md（不向上爬目录，避免读到仓库之外的说明）；
// 多 Workspace 同路径只读一份，缺文件静默跳过（无说明的仓照常跑，底座 preamble/rules 照带）。
//
// 不读 AGENTS.md 时模型只能凭通用直觉做事，必然漂移 Workspace 硬约束
// （例：tree 自改 web 时把已废除的 composer 形态又写了回来），
// 故每 turn 在 buildReq 里注入为首条 system 消息。
// 每轮迭代读一次小文件（单文件几 KB 量级），
// 与 saveOneLocked 在锁内落盘同口径，不做缓存以保证说明改了即生效。
func LoadInstructions(ws []domain.Workspace) string {
	seen := map[string]bool{}
	var parts []string
	for _, w := range ws {
		if strings.TrimSpace(w.Path) == "" {
			continue
		}
		path := filepath.Join(w.Path, "AGENTS.md")
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		if seen[path] {
			continue
		}
		seen[path] = true
		data, err := os.ReadFile(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				slog.Warn("读 AGENTS.md 失败，跳过注入", "path", path)
			}
			continue
		}
		text := strings.TrimSpace(string(data))
		if text == "" {
			continue
		}
		parts = append(parts, fmt.Sprintf("<branch_context path=%q>\n%s\n</branch_context>", path, TruncateRunes(text, MaxInstructionsBytes)))
	}
	return strings.Join(parts, "\n\n")
}

// truncateRunesPlain 按字节上限纯截断（无标记），尽量不在 rune 中间切断；清单截断由各自标记 own。
func truncateRunesPlain(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		n = i
	}
	return strings.TrimSpace(s[:n])
}

// TruncateRunes 按字节上限截断并在尾部标明，尽量不在 rune 中间切断。
func TruncateRunes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return truncateRunesPlain(s, maxBytes) + "\n[AGENTS.md exceeded injection limit, latter half truncated]"
}
