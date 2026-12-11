---
name: release
description: 发版：从上个 tag 汇总 commit 定版本，写 changelogs 打 tag 发 Release
---

读仓库 `AGENTS.md` 收工标准与 `.agents/skills/release/SKILL.md` 全文，按发版 skill 步骤执行（确认区间→归纳变更→定涨幅改版本→写 changelog→预览等确认→打 tag 推发布）。第 5 步必须等用户明确点头才往下走，无明确允许禁 commit/push/tag。

小发版默认主线程闭环：区间确认（git describe/log）与三件套改动可直接做，不为流程而派；只有长检查（全量 test、web build 卡住）才后台派 worker。仍守第5步硬门，无明确允许禁 commit/push/tag。
