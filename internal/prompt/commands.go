package prompt

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/xcrong/tree/internal/session"
)

// MaxCommandManifestBytes 是 commands 清单注入上限：与 skills 同口径，
// 只披露 name/description，一行一条，超了截断标明。
const MaxCommandManifestBytes = 8 << 10

// MaxCommandsPerWorkspace 单 Workspace 最多披露的命令数，防 ls 炸街。
const MaxCommandsPerWorkspace = 50

// Command 是单个斜杠命令：Name 不带前导 /，File 为源文件绝对路径。
type Command struct {
	Name        string
	Description string
	File        string
}

// 内置斜杠命令：不读 .md，由输入框直接执行（/new 同 Branch 新建会话，/compact 手动压缩）。
// 与模板命令区分：ExpandSlash 见这两个名字直接报错，不展开成提示词。
var builtinCommands = []Command{
	{Name: "new", Description: "Create a new Thread in the same Branch"},
	{Name: "compact", Description: "Compact current thread: default snapshot hard-cut, soft via LLM summary"},
}

// ParseSlash 解析用户首段文本是否为斜杠调用：
// trim 后以 / 开头，名字为 [A-Za-z0-9_-]+，后跟空白/换行/结尾；
// args 为名字后 trim 剩余（可空）。不满足回 ok=false，不报错。
func ParseSlash(text string) (name, args string, ok bool) {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "/") || len(t) < 2 {
		return "", "", false
	}
	rest := t[1:]
	i := 0
	for i < len(rest) {
		c := rest[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			i++
			continue
		}
		break
	}
	if i == 0 {
		return "", "", false
	}
	name = rest[:i]
	args = strings.TrimSpace(rest[i:])
	return name, args, true
}

// stripCommandFrontmatter 去掉正文头部 --- YAML 块，展开时只留正文。
func stripCommandFrontmatter(data string) string {
	text := strings.TrimSpace(data)
	if !strings.HasPrefix(text, "---") {
		return strings.TrimSpace(data)
	}
	rest := text[len("---"):]
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return strings.TrimSpace(data)
	}
	return strings.TrimSpace(rest[idx+len("\n---"):])
}

// ResolveCommand 按 Workspace 顺序找 <Path>/.agents/commands/<name>.md，首个命中为准。
// 返回正文（去 frontmatter）、源文件绝对路径；找不到回 ok=false。
func ResolveCommand(ws []session.Workspace, name string) (body, file string, ok bool) {
	name = strings.TrimSpace(name)
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.HasPrefix(name, ".") {
		return "", "", false
	}
	for _, w := range ws {
		if strings.TrimSpace(w.Path) == "" {
			continue
		}
		p := filepath.Join(w.Path, ".agents", "commands", name+".md")
		data, err := os.ReadFile(p)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				slog.Warn("读斜杠命令失败，跳过", "path", p)
			}
			continue
		}
		if strings.TrimSpace(string(data)) == "" {
			continue
		}
		if abs, aerr := filepath.Abs(p); aerr == nil {
			p = abs
		}
		return stripCommandFrontmatter(string(data)), p, true
	}
	return "", "", false
}

// ExpandSlash 若 text 为斜杠调用则展开成完整提示词：正文 + args（有参时包 <args>）。
// 非斜杠回 ok=false；是斜杠但命令不存在回 err（调用方转 400）。
func ExpandSlash(ws []session.Workspace, text string) (expanded, cmdName string, ok bool, err error) {
	name, args, isSlash := ParseSlash(text)
	if !isSlash {
		return "", "", false, nil
	}
	// 内置命令由输入框直接执行，不展开成提示词，避免与同名 .md 模板混淆。
	if name == "new" || name == "compact" {
		return "", "", false, fmt.Errorf("/%s is a builtin command, run it via the input built-in action, not expanded as a prompt", name)
	}
	body, _, found := ResolveCommand(ws, name)
	if !found {
		avail := ListCommands(ws)
		names := make([]string, 0, len(avail))
		for _, c := range avail {
			names = append(names, "/"+c.Name)
		}
		hint := "No slash commands available"
		if len(names) > 0 {
			hint = "Available: " + strings.Join(names, " ")
		}
		return "", "", false, fmt.Errorf("Unknown slash command /%s (%s)", name, hint)
	}
	if args != "" {
		return body + "\n\n<args>\n" + args + "\n</args>", name, true, nil
	}
	return body, name, true, nil
}

// ListCommands 列各 Workspace 的可用命令（去重、按名排序，供 /api 与错误提示用）。
func ListCommands(ws []session.Workspace) []Command {
	seenWS := map[string]bool{}
	seenName := map[string]bool{}
	var out []Command
	for _, w := range ws {
		if strings.TrimSpace(w.Path) == "" {
			continue
		}
		wsPath := w.Path
		if abs, err := filepath.Abs(wsPath); err == nil {
			wsPath = abs
		}
		if seenWS[wsPath] {
			continue
		}
		seenWS[wsPath] = true
		for _, c := range commandsInWorkspace(wsPath) {
			if seenName[c.Name] {
				continue
			}
			seenName[c.Name] = true
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return append(out, builtinCommands...)
}

func commandsInWorkspace(wsPath string) []Command {
	dir := filepath.Join(wsPath, ".agents", "commands")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("读 commands 目录失败，跳过注入", "path", dir)
		}
		return nil
	}
	var out []Command
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		fn := e.Name()
		if !strings.HasSuffix(fn, ".md") {
			continue
		}
		name := strings.TrimSuffix(fn, ".md")
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		file := filepath.Join(dir, fn)
		if abs, aerr := filepath.Abs(file); aerr == nil {
			file = abs
		}
		desc := ""
		if data, rerr := os.ReadFile(file); rerr == nil {
			_, desc = ParseSkillFrontmatter(data)
		}
		out = append(out, Command{Name: name, Description: desc, File: file})
	}
	return out
}

// LoadCommands 扫各 Workspace 根的 .agents/commands/*.md，只拼清单进系统提示。
// 全文不注入：用户以 /name 开头即由后端展开成全文，模型按展开后提示执行。
func LoadCommands(ws []session.Workspace) string {
	seenWS := map[string]bool{}
	seenFile := map[string]bool{}
	var blocks []string
	for _, w := range ws {
		if strings.TrimSpace(w.Path) == "" {
			continue
		}
		wsPath := w.Path
		if abs, err := filepath.Abs(wsPath); err == nil {
			wsPath = abs
		}
		if seenWS[wsPath] {
			continue
		}
		seenWS[wsPath] = true
		block := commandBlockForWorkspace(wsPath, seenFile)
		if block != "" {
			blocks = append(blocks, block)
		}
	}
	out := strings.Join(blocks, "\n\n")
	// 内置命令末尾追加：不读 .md，由输入框直接执行，不走提示词展开。
	var b strings.Builder
	b.WriteString("[Builtin slash commands]\n")
	for _, c := range builtinCommands {
		fmt.Fprintf(&b, "- /%s: %s\n", c.Name, c.Description)
	}
	b.WriteString("/new and /compact are executed directly by the input built-in actions (new thread / manual compact), never expanded as prompts.")
	builtinBlock := strings.TrimSpace(b.String())
	if out == "" {
		out = builtinBlock
	} else {
		out += "\n\n" + builtinBlock
	}
	if len(out) > MaxCommandManifestBytes {
		out = strings.TrimSpace(TruncateRunes(out, MaxCommandManifestBytes)) + "\n[Commands manifest exceeded injection limit, latter half truncated]"
	}
	return out
}

func commandBlockForWorkspace(wsPath string, seenFile map[string]bool) string {
	dir := filepath.Join(wsPath, ".agents", "commands")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("读 commands 目录失败，跳过注入", "path", dir)
		}
		return ""
	}
	type item struct {
		name, desc, file string
	}
	var items []item
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		fn := e.Name()
		if !strings.HasSuffix(fn, ".md") {
			continue
		}
		name := strings.TrimSuffix(fn, ".md")
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		file := filepath.Join(dir, fn)
		if abs, aerr := filepath.Abs(file); aerr == nil {
			file = abs
		}
		if seenFile[file] {
			continue
		}
		seenFile[file] = true
		data, rerr := os.ReadFile(file)
		if rerr != nil {
			if !errors.Is(rerr, os.ErrNotExist) {
				slog.Warn("读命令文件失败，跳过", "path", file)
			}
			continue
		}
		if strings.TrimSpace(string(data)) == "" {
			continue
		}
		_, desc := ParseSkillFrontmatter(data)
		items = append(items, item{name: name, desc: desc, file: file})
	}
	if len(items) == 0 {
		return ""
	}
	sort.Slice(items, func(i, j int) bool { return items[i].name < items[j].name })
	truncated := false
	if len(items) > MaxCommandsPerWorkspace {
		items = items[:MaxCommandsPerWorkspace]
		truncated = true
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Available slash commands: %s]\n", wsPath)
	for _, it := range items {
		if it.desc != "" {
			fmt.Fprintf(&b, "- /%s: %s\n", it.name, it.desc)
		} else {
			fmt.Fprintf(&b, "- /%s\n", it.name)
		}
	}
	b.WriteString("A user message starting with /name invokes the corresponding command; the backend has expanded it into full text, follow the expanded prompt.")
	if truncated {
		fmt.Fprintf(&b, "\n[This repo has more than %d commands, showing first %d]", MaxCommandsPerWorkspace, MaxCommandsPerWorkspace)
	}
	return strings.TrimSpace(b.String())
}
