---
name: Release
description: 发版：从上个 tag 汇总 commit 定版本，写 changelogs/<版本>.md，打 tag 发 Release
---

# 发版

唯一入口。被加载后按以下步骤执行，第 5 步必须等用户明确点头才往下走。

## 1. 确认区间

- 上个 tag：`git describe --tags --abbrev=0`（无 tag 则从首个 commit 起）。
- 读区间内全部 commit（含标题与 body）：`git log <tag>..HEAD --format='%H %s%n%b'`。

## 2. 归纳变更

- 用户可见的（功能、修复、行为变化）逐条列出：优先取各 commit 的 `Release-Note:` 页脚，无页脚则从标题+body 提炼一句话。
- 纯内部的（重构、单测、CI、chore）不进正文，量大可合一句“内部整理”。

## 3. 定涨幅并改版本

- `major`：不兼容变化、架构/协议大改；`minor`：新功能；`patch`：修复、小改进。区间内取最高者。
- 当前版本读仓库根 `VERSION`。新版本同时改两处：根 `VERSION` + `internal/version.Version`（`internal/version/version_test.go` 会校验两处一致，只改一处测试变红）。

## 4. 写 `changelogs/<版本>.md`

- 文件名无 `v` 前缀，如 `changelogs/0.2.0.md`，由本步骤新建——禁止提前手写占位，内容以区间 commit 为准。
- 中文，结构按需取 `## 新增` / `## 修复`（无则省略），每条一句话；末尾一行版本与日期。
- 写完跑收工标准：`gofmt` 全净、`go vet ./...`、`go test ./internal/...`（含 1000 行红线守卫，红了先拆文件再发版）；前端改动过则在 `web/` 下跑 `bun run build`。

## 5. 预览并等确认（硬门）

- 向用户展示：新版本号、涨幅理由、`changelogs/<版本>.md` 全文。
- 无明确允许禁 `commit/push/tag`（AGENTS.md 第 8 节）：拿到明确点头后，才 commit（含 `VERSION`、`version.go`、`changelogs/<版本>.md`），打 `v<版本>` tag，push tag 触发 `release.yml`。
- `release.yml` 会优先用 `changelogs/<版本>.md` 当 Release 正文，缺文件才回退静态模板——所以第 4 步的文件必须随发版 commit 一起推上去。
