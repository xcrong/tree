---
name: commit
description: 提交：将当前未提交改动按规范写中文信息并 commit（仅提交不推送）
---

看 `git status --short` 与 `git diff`（改动大就分批看），归纳改了什么/为什么。按仓库 `AGENTS.md` 第 3 节写 commit 信息：标题中文一句话 + body 说清改了什么/为什么，用户可见的加 `Release-Note: 一句话`，禁 `Co-authored-by`。调用本命令即视为明确允许 commit：先把完整信息贴出来，再直接 `git commit`（只提交，绝不 push/tag）。`<args>` 里若带了额外说明，按其调整归纳口径。
