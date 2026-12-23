package prompt

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/domain"
	"github.com/xcrong/tree/internal/tools"
)

// 工作区命令超限时内置块在末尾被整体截断，模型看不到 /new、/compact 说明。
func TestLoadCommandsKeepsBuiltinOnOverflow(t *testing.T) {
	dir := t.TempDir()
	cmdDir := filepath.Join(dir, ".agents", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	desc := strings.Repeat("x", 400)
	for i := 0; i < 30; i++ {
		body := "---\ndescription: " + desc + "\n---\nbody\n"
		if err := os.WriteFile(filepath.Join(cmdDir, fmt.Sprintf("c%02d.md", i)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := LoadCommands([]domain.Workspace{{Path: dir}})
	if !strings.Contains(got, "exceeded injection limit") {
		t.Fatal("期望工作区清单触发截断标记")
	}
	for _, want := range []string{"[Builtin slash commands]", "Create a new Thread in the same Branch", "Compact current thread"} {
		if !strings.Contains(got, want) {
			t.Fatalf("超限后内置块丢失，缺 %q", want)
		}
	}
}

// InlineBudget=0 时 selectDeclarations 返回 nil，不应写出空的 declare const tools 块。
func TestCodemodeSectionNoEmptyToolsDeclare(t *testing.T) {
	got := CodemodeSection(CodemodeSectionOpts{
		Callable:     []tools.ToolDef{{Name: "read", ReadOnly: true}},
		InlineBudget: 0,
	})
	if strings.Contains(got, "declare const tools: {\n};") {
		t.Fatalf("无声明时不应输出空 declare 块: %q", got)
	}
	if !strings.Contains(got, "Reachable in JS: tools.read") {
		t.Fatalf("section 应列出可达工具名: %q", got)
	}
}

// SubThread 未下发 spawn 时，ToolsSection 不得给出 spawn 派发提示。
func TestToolsSectionSpawnHintMatchesSpawnIssued(t *testing.T) {
	without := ToolsSection([]string{"read", "edit"})
	if strings.Contains(without, "spawn") {
		t.Fatalf("未下发 spawn 时不应出现 spawn 提示: %q", without)
	}
	with := ToolsSection([]string{"read", "spawn"})
	if !strings.Contains(with, "spawn only for large work") {
		t.Fatalf("下发 spawn 时应给出派发提示: %q", with)
	}
}
