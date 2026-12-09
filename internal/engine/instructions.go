package engine

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/xcrong/tree/internal/session"
)

// maxInstructionsBytes 是单份 AGENTS.md 注入系统提示的上限：
// 正常项目说明都在几 KB，64KiB 只是防病态大文件把上下文撑爆。
const maxInstructionsBytes = 64 << 10

// loadInstructions 读各 Workspace 根的 AGENTS.md，拼成系统提示文本。
// 只认 <Path>/AGENTS.md（不向上爬目录，避免读到仓库之外的说明）；
// 多 Workspace 同路径只读一份，缺文件静默跳过（无说明的仓照常跑）。
//
// 不读 AGENTS.md 时模型只能凭通用直觉做事，必然漂移项目硬约束
// （例：tree 自改 web 时把已废除的 composer 形态又写了回来），
// 故每 turn 在 buildReq 里注入为首条 system 消息。
// 每轮迭代读一次小文件（上限 32 轮、单文件几 KB 量级），
// 与 saveOneLocked 在锁内落盘同口径，不做缓存以保证说明改了即生效。
func loadInstructions(ws []session.Workspace) string {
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
		parts = append(parts, fmt.Sprintf("【项目说明：%s】\n%s", path, truncateRunes(text, maxInstructionsBytes)))
	}
	return strings.Join(parts, "\n\n")
}

// truncateRunes 按字节上限截断并在尾部标明，尽量不在 rune 中间切断。
func truncateRunes(s string, maxBytes int) string {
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
	return strings.TrimSpace(s[:n]) + "\n[AGENTS.md 超过注入上限，后半截断]"
}
