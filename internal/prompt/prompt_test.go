package prompt

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
)

func writeLongManifestFiles(t *testing.T, dir string) {
	t.Helper()
	longDesc := strings.Repeat("x", 400)
	for i := 0; i < 30; i++ {
		skillDir := filepath.Join(dir, ".agents", "skills", fmt.Sprintf("s%02d", i))
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: s" + fmt.Sprint(i) + "\ndescription: " + longDesc + "\n---\nbody\n"
		if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmdDir := filepath.Join(dir, ".agents", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		body := "---\ndescription: " + longDesc + "\n---\nbody\n"
		if err := os.WriteFile(filepath.Join(cmdDir, fmt.Sprintf("c%02d.md", i)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestManifestTruncationSingleMarker(t *testing.T) {
	dir := t.TempDir()
	writeLongManifestFiles(t, dir)
	ws := []domain.Workspace{{Path: dir}}
	skills := LoadSkills(ws)
	if len(skills) <= MaxSkillManifestBytes {
		t.Fatalf("skills 前置应超限，len=%d", len(skills))
	}
	if strings.Contains(skills, "AGENTS.md exceeded") {
		t.Fatalf("skills 不应含 AGENTS.md 标记: %q", skills[len(skills)-200:])
	}
	if n := strings.Count(skills, "exceeded injection limit"); n != 1 {
		t.Fatalf("skills exceeded 标记应只一条，实际 %d", n)
	}
	cmds := LoadCommands(ws)
	if len(cmds) <= MaxCommandManifestBytes {
		t.Fatalf("commands 前置应超限，len=%d", len(cmds))
	}
	if strings.Contains(cmds, "AGENTS.md exceeded") {
		t.Fatalf("commands 不应含 AGENTS.md 标记: %q", cmds[len(cmds)-200:])
	}
	if n := strings.Count(cmds, "exceeded injection limit"); n != 1 {
		t.Fatalf("commands exceeded 标记应只一条，实际 %d", n)
	}
}
