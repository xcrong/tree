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

// MaxSkillManifestBytes 是 skills 清单注入系统提示的上限：
// 清单只含 name + description（一行一条），正常几十个 skill 也就几 KB，
// 8KiB 防病态仓库把上下文撑爆，超了截断并标明。
const MaxSkillManifestBytes = 8 << 10

// MaxSkillsPerWorkspace 单 Workspace 最多披露的 skill 数，防 ls 炸街。
// 超了按名字排序取前 N 个并标明。
const MaxSkillsPerWorkspace = 50

// ParseSkillFrontmatter 从 SKILL.md 头部 --- YAML 块里提取 name/description。
// 只做最小解析（name: / description: 行，大小写敏感，值去首尾引号与空格），
// 不引入 yaml 依赖；无 frontmatter 时返回空，由调用方用目录名回退。
func ParseSkillFrontmatter(data []byte) (name, description string) {
	text := strings.TrimSpace(string(data))
	if !strings.HasPrefix(text, "---") {
		return "", ""
	}
	rest := text[len("---"):]
	// 找结尾 --- 行：支持 \n--- 与 \r\n---。
	end := -1
	if i := strings.Index(rest, "\n---"); i >= 0 {
		end = i
	}
	if end < 0 {
		return "", ""
	}
	front := rest[:end]
	for _, line := range strings.Split(front, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "name":
			if name == "" {
				name = unquoteSkillValue(val)
			}
		case "description":
			if description == "" {
				description = unquoteSkillValue(val)
			}
		}
	}
	return name, description
}

func unquoteSkillValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
	}
	return strings.TrimSpace(v)
}

// LoadSkills 扫各 Workspace 根的 .agents/skills/*/SKILL.md，只拼清单进系统提示。
// 渐进式披露：清单只含 name + description + 文件绝对路径，全文由模型按需读文件，
// 不直接注入正文（省 token，也避免单个大 SKILL 撑爆上下文）。
//
// 只认 <Path>/.agents/skills/<skill>/SKILL.md（不向上爬、不递归）；
// 多 Workspace 同路径去重，同文件只披露一次；缺目录/缺文件静默跳过。
func LoadSkills(ws []session.Workspace) string {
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
		block := skillBlockForWorkspace(wsPath, seenFile)
		if block != "" {
			blocks = append(blocks, block)
		}
	}
	out := strings.Join(blocks, "\n\n")
	if len(out) > MaxSkillManifestBytes {
		out = strings.TrimSpace(TruncateRunes(out, MaxSkillManifestBytes)) + "\n[Skills manifest exceeded injection limit, latter half truncated]"
	}
	return out
}

func skillBlockForWorkspace(wsPath string, seenFile map[string]bool) string {
	skillsDir := filepath.Join(wsPath, ".agents", "skills")
	entries, err := os.ReadDir(skillsDir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("读 skills 目录失败，跳过注入", "path", skillsDir)
		}
		return ""
	}
	type item struct {
		name, desc, file string
	}
	var items []item
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirName := e.Name()
		if dirName == "" || strings.HasPrefix(dirName, ".") {
			continue
		}
		file := filepath.Join(skillsDir, dirName, "SKILL.md")
		if abs, err := filepath.Abs(file); err == nil {
			file = abs
		}
		if seenFile[file] {
			continue
		}
		seenFile[file] = true
		data, err := os.ReadFile(file)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				slog.Warn("读 SKILL.md 失败，跳过该 skill", "path", file)
			}
			continue
		}
		if len(strings.TrimSpace(string(data))) == 0 {
			continue
		}
		name, desc := ParseSkillFrontmatter(data)
		if name == "" {
			name = dirName
		}
		items = append(items, item{name: name, desc: desc, file: file})
	}
	if len(items) == 0 {
		return ""
	}
	sort.Slice(items, func(i, j int) bool { return items[i].name < items[j].name })
	truncated := false
	if len(items) > MaxSkillsPerWorkspace {
		items = items[:MaxSkillsPerWorkspace]
		truncated = true
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[Available Skills: %s]\n", wsPath)
	for _, it := range items {
		if it.desc != "" {
			fmt.Fprintf(&b, "- %s: %s (read %s and follow the steps)\n", it.name, it.desc, it.file)
		} else {
			fmt.Fprintf(&b, "- %s (read %s and follow the steps)\n", it.name, it.file)
		}
	}
	b.WriteString("Load skills on demand: when relevant, read the corresponding SKILL.md fully before executing, do not guess.")
	if truncated {
		fmt.Fprintf(&b, "\n[This repo has more than %d skills, showing first %d]", MaxSkillsPerWorkspace, MaxSkillsPerWorkspace)
	}
	return strings.TrimSpace(b.String())
}

// CombineSystemPrompt 把 AGENTS.md 正文与 skills 清单拼成一条 system 文本。
// 合一条 system：三协议转换层对多条 system 的合并口径不一（anthropic 单抽 system 字段），
// 合一条最稳；旧断言“首条 system 含 AGENTS.md”不受影响。
func CombineSystemPrompt(instructions, skills string) string {
	instructions = strings.TrimSpace(instructions)
	skills = strings.TrimSpace(skills)
	switch {
	case instructions != "" && skills != "":
		return instructions + "\n\n" + skills
	case instructions != "":
		return instructions
	default:
		return skills
	}
}
