---
name: audit
description: 审计：开只读审计 Thread 扫重复实现、死代码、越层 import（只报告不改码）
---

先读仓库 `AGENTS.md` 第 2、3 节定审计基准：`internal/engine|domain|tools|providers|transport` 永不 import UI、前后端只经 `transport/http` 通信；单文件 <1000 行；测试只在出 bug 时补。`<args>` 是可选范围（如 `internal/transport`、包名或自上个 tag 的区间），为空则全仓（`cmd/` + `internal/`；`web/` 仅其 import 边界）。

主 Thread 只派一个只读 **scout** SubThread（`spawn` 一次、派完不轮询、不重复派；同父 running 已满 4 个则先回报用户等空位），给足目标/背景/路径/范围/约束/验收/验证，不带父 Thread 全历史。审计任务简报要点：

- **只读铁律**：禁 `edit/write/commit/push/tag/restructure`，禁再 `spawn` 子 Thread；只许读与只读命令（`read/grep/list`、短命令 `git status/diff/log/describe`、`go list`、`go vet`、ast-grep 只读查询）。发现只报告，不顺手修、不顺手重构。
- **越层 import**：以 `go list` 的实际 import 图为准逐包核对，不凭文件名猜；标出与 `AGENTS.md` 第 2 节不符的每条边（谁 import 了谁、行号），以及图外新出现的跨层边。`internal/transport/http` 是唯一合法缝，不得把其他包的反向依赖算违规。
- **重复实现**：按 `AGENTS.md` 第 1 节先 ast-grep outline 缩范围、再 rules 精搜、回退 `rg`；同一逻辑在两处及以上实现时，两边 `file:line` 都要给出并读上下文核对语义，指出哪边应为正统范例、哪边应删除/收敛。单个文件的个例不推导全局结论（第 1 节评审红线）。
- **死代码**：未引用函数/导出/文件、不可达分支、被绕过的旧路径；导出符号零引用必须交叉验证（接口实现、注册表、反射、测试、构建标签），证据不足只列「疑似」不列「确认」，每条给出检索范围与依据。
- **附带项**：行数 ≥1000 的文件单列一行（`file:行数`），不展开分析。

scout 终态只回结论，不要的过程流水：按类别分组的表格，每条含「严重度 / 证据 `file:line` / 为什么违规 / 建议的收敛方式（结构化进类型或包、机械化进门禁或测试、保留为正统范例）/ 置信度（确认|疑似）」；无发现的类别明确写「未发现」，不留空白。

scout 返回后主 Thread 必须复核：抽查其引用的 `file:line` 与 import 边是否属实（只读复核，不自己改码），剔除误报，汇总成最终清单给用户；修复与不修复由用户决定，无明确允许禁改码/commit。疑似项与确认项分开呈现，建议的修复批次按原子任务（同类 2–3 处一组）列出，供后续决定是否派 worker 执行。
