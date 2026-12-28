---
name: release
description: 发版：从上个 tag 汇总 commit 定版本，写 changelogs/<YYYY>/<MM>/<版本>.md，打 tag 发 Release
---

# 发版

唯一入口。被加载后按以下步骤执行，第 5 步必须等用户明确点头才往下走。

## 1. 确认区间

- 上个 tag：`git describe --tags --abbrev=0`（无 tag 则从首个 commit 起）。
- 读区间内全部 commit（含标题与 body）：`git log <tag>..HEAD --reverse --format='%H %s%n%b'` 全量读取，禁止 `head`/`tail` 截断、禁止只看 `--oneline`、只看标题或只看区间首尾（截断易漏区间头部最老的提交）。
- 逐条核对每个 commit 的标题+body+`Release-Note:` 页脚；merge commit 跳过。

## 2. 归纳变更

- 以 commit SHA 为单位列取舍清单（纳入正文/不纳入正文及理由），区间内每个 SHA 都要有交代，避免漏掉头部提交。
- 用户可见的（功能、修复、行为变化）逐条列出：优先取各 commit 的 `Release-Note:` 页脚，只有无 `Release-Note:` 时才从标题+body 提炼一句话。
- 纯内部的（重构、单测、CI、chore）不进正文，量大可合一句“内部整理”。

## 3. 定版本并改版本

- 版本形态 `YYYY.MM.DD.N`（构建时间版本，如 `2026.12.24.1`）：`YYYY.MM.DD` 取发版当天本地日期，`N` 是当天第几版，从 1 起，同日再发递增。不回补旧日期：较早日期的 tag 比当前版本旧，`releases/latest` 却按创建时间选中它，新装机的人会拿到旧构建。
- 比较口径：`cmd/tree/updater.go` 的 `compareVersion` 按点分整数逐段比（第四段已支持），四段日期版本天然可排序；tag 带 `v` 前缀（`v2026.12.24.1`），比较时自动剔 `v`。
- 当前版本读仓库根 `VERSION`。新版本同时改三处：根 `VERSION` + `internal/version.Version` + `desktop/wails.yaml` 的 `project.version`（四段当日序号写成 `+N`，如 `2026.12.24+8`；`internal/version/version_test.go` 校验三处一致，只改一处测试变红）。
- `VERSION` + `internal/version/version.go` + `desktop/wails.yaml` + `changelogs/<YYYY>/<MM>/<版本>.md` 为一次原子任务，允许一个执行者一次做完，不硬拆三人。

## 4. 写 `changelogs/<YYYY>/<MM>/<版本>.md`

- changelogs 按年/月两级组织，路径 `changelogs/<YYYY>/<MM>/<版本>.md`，年月取版本号前两段（如 `2026.12.24.1` → `changelogs/2026/12/2026.12.24.1.md`），文件名无 `v` 前缀，目录不存在则新建；由本步骤新建——禁止提前手写占位，内容以区间 commit 为准。旧 semver 版（`0.x`）存档在 `changelogs/0.x/`，不参与本流程。
- 中文，结构按需取 `## 新增` / `## 修复`（无则省略），每条一句话；末尾一行版本与日期（骨架见 `changelogs/TEMPLATE.md`）。
- 写正文前逐条与上一版比对（前版号取 `git describe --tags --abbrev=0` 剔 `v`，再按同样规则拼出 `changelogs/<YYYY>/<MM>/<前版>.md`，跳月/跳年就在前一个目录）：上一版已有的条目不得复制到本版（补丁包同样），只写本区间新增的差异。
- 写完跑收工标准：`gofmt` 全净、`go vet ./...`、`go test ./internal/...`（含 1000 行红线守卫，红了先拆文件再发版——为过守卫做的修复各自独立 commit，不混入发版 commit）；前端改动过则在 `web/` 下跑 `bun run lint && bun run build`（0 error 才过，warn 渐进清零）。

## 5. 预览并等确认（硬门）

- 向用户展示：新版本号（日期 + 当日序号）、`changelogs/<YYYY>/<MM>/<版本>.md` 全文。
- 无明确允许禁 `commit/push/tag`（AGENTS.md §3 改代码红线）：拿到明确点头后才往下走。动手前先用 `git status` / `git diff` 核对改动范围，无关改动先还原、不裹挟。
- commit 分两次：前置修复（如第 4 步的拆文件）各自独立 commit；发版 commit 只含发版件（`VERSION`、`version.go`、`desktop/wails.yaml`、`changelogs/<YYYY>/<MM>/<版本>.md`）。
- 无无关改动时，commit/tag/push 可在同一执行者连续执行（前置 commit 与发版 commit 串行），不必拆多人；先推 tag 再推分支。
- 打 annotated tag：`git tag -a v<版本> -m "发版 <版本>"`；push tag 即触发 `release.yml`（commit 对象随 tag 上去、按 tag 检出构建，只推 tag 也能成功），顺手再推分支、保持远端整洁。
- `release.yml` 会优先用 `changelogs/<YYYY>/<MM>/<版本>.md`（失败回退根目录 `changelogs/<版本>.md`）当 Release 正文，缺文件才回退静态模板——所以第 4 步的文件必须随发版 commit 一起推上去。
