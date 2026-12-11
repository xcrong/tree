package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcrong/tree/internal/prompt"
	"github.com/xcrong/tree/internal/session"
	"github.com/xcrong/tree/internal/tools"
	"github.com/xcrong/tree/internal/transport"
)

func writeSkill(t *testing.T, wsDir, dirname, body string) {
	t.Helper()
	dir := filepath.Join(wsDir, ".agents", "skills", dirname)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestBuildReqInjectsSkillsManifest 有 skill 无 AGENTS.md 时也要注入 system，
// 且只披露清单（name/desc/路径），不直接注入正文。
func TestBuildReqInjectsSkillsManifest(t *testing.T) {
	dir := t.TempDir()
	writeSkill(t, dir, "release", "---\nname: Release\ndescription: 发版流程\n---\n\n# 发版\n正文含独特标记 UNIQUE_SKILL_BODY_123\n")

	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "g", []session.Workspace{{Path: dir}})
	req := e.buildReq(th.ID)
	if req == nil {
		t.Fatal("buildReq 返回 nil")
	}
	if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
		t.Fatalf("首条消息应为注入的 system，实际 %+v", req.Messages)
	}
	text := req.Messages[0].Blocks[0].Text
	if !strings.Contains(text, "Release") || !strings.Contains(text, "发版流程") {
		t.Fatalf("system 缺 skill 清单：%q", text)
	}
	if !strings.Contains(text, filepath.Join(dir, ".agents", "skills", "release", "SKILL.md")) &&
		!strings.Contains(text, ".agents/skills/release/SKILL.md") {
		t.Fatalf("清单应带 SKILL.md 路径供按需读取：%q", text)
	}
	if strings.Contains(text, "UNIQUE_SKILL_BODY_123") {
		t.Fatalf("清单不应注入 SKILL.md 全文：%q", text)
	}
}

// TestBuildReqMergesAgentsAndSkills AGENTS.md 与 skills 共存时合一条 system，两者都要在。
func TestBuildReqMergesAgentsAndSkills(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("无独立 composer"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, dir, "release", "---\nname: Release\ndescription: 发版流程\n---\n\nbody\n")

	e := New(&stubText{text: "ok"}, transport.NewEventBus(), tools.NewRegistry())
	th := e.CreateThread(context.Background(), "g", []session.Workspace{{Path: dir}})
	req := e.buildReq(th.ID)
	if req == nil || len(req.Messages) == 0 || req.Messages[0].Role != "system" {
		t.Fatalf("首条应为 system，实际 %+v", req)
	}
	text := req.Messages[0].Blocks[0].Text
	if !strings.Contains(text, "无独立 composer") || !strings.Contains(text, "Release") {
		t.Fatalf("system 应同时含 AGENTS.md 与 skills 清单：%q", text)
	}
	n := 0
	for _, m := range req.Messages {
		if m.Role == "system" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("应合一条 system，实际 %d 条", n)
	}
}

// TestLoadSkillsDedupAndFallback 同路径重复 Workspace 去重；无 frontmatter 用目录名回退；缺 SKILL.md 的目录忽略。
func TestLoadSkillsDedupAndFallback(t *testing.T) {
	dir := t.TempDir()
	writeSkill(t, dir, "release", "---\nname: Release\ndescription: 发版\n---\nbody\n")
	writeSkill(t, dir, "plain", "没有 frontmatter 的正文\n")
	// 有目录无 SKILL.md，应忽略不炸。
	if err := os.MkdirAll(filepath.Join(dir, ".agents", "skills", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	got := prompt.LoadSkills([]session.Workspace{{Path: dir}, {Path: dir}})
	if n := strings.Count(got, "Release"); n != 1 {
		t.Fatalf("重复 Workspace 应去重，Release 出现 %d 次：%q", n, got)
	}
	if !strings.Contains(got, "plain") {
		t.Fatalf("无 frontmatter 时应以目录名回退：%q", got)
	}
	if strings.Contains(got, "empty") {
		t.Fatalf("缺 SKILL.md 的目录不应披露：%q", got)
	}
}
