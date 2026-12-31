---
name: tool-usage
description: 工具使用统计：查 Tree 自己的工具调用统计（GET /api/stats/tools、/api/stats/tooluse 原始行、/api/stats/turns turn 记录），判读失败原因/耗时/输出量/模型差异，定位工具与提示词优化点
---

# 工具使用统计

每次工具**真实执行**（含 codemode 片段内的嵌套调用）都在状态库留一条元数据行，按需聚合出
「哪个工具在失败、慢在哪、输出吃了多少上下文」。它是给改工具/改提示词用的证据，不是用户功能
（没有 UI 面板，只有查询口 + 本文件）。

## 怎么查

前提：Tree 服务在跑（默认 `http://127.0.0.1:3417`，`--addr` / `--port` 可改）。
本机 curl 不带 Origin / Sec-Fetch 头，直接过来源圃栏，不需要 token。

```bash
curl -s 'http://127.0.0.1:3417/api/stats/tools?days=7'
```

`days` 默认 7，clamp 1..90。返回形状：

```json
{ "days": 7, "from": "2026-12-24",
  "tools": [{ "tool": "exec", "calls": 3925, "errs": 137, "errKinds": {"exec_nonzero": 122},
              "errMsgs": [{"msg": "cmd needs a string, missing (got keys: command)", "count": 34}],
              "durP50Ms": 45, "durP90Ms": 2093, "durMaxMs": 68484,
              "argsBytes": 120000, "outBytes": 10402000, "spilled": 11,
              "origins": {"top": 3052, "codemode": 873} }],
  "models": [{ "model": "m-weak", "calls": 900, "errs": 80, "errKinds": {"bad_args": 34},
              "errMsgs": [{"msg": "cmd needs a string, missing (got keys: command)", "count": 34}],
              "outBytes": 2000000 }],
  "daily": [{ "date": "2026-12-30", "tool": "exec", "calls": 120, "errs": 4 }],
  "threads": [{ "thread": "th_1037", "calls": 190, "errs": 17 }] }
```

现成配方（装没装 jq 都能先看原样 JSON）：

```bash
# 各工具量与失败率（按 calls 降序）
curl -s 'http://127.0.0.1:3417/api/stats/tools?days=7' | jq -r '.tools | sort_by(-.calls)[] | "\(.calls)\t\(.errs)\t\(.calls as $c | if $c>0 then (.errs/$c*100|floor) else 0 end)%\t\(.tool)"'
# 高频失败文案（跨工具，按次数降序）—— 优化点就在这里
curl -s 'http://127.0.0.1:3417/api/stats/tools?days=7' | jq -r '.tools[] | .tool as $t | .errMsgs[] | "\(.count)\t\($t)\t\(.msg)"' | sort -rn | head -20
# 谁最吃上下文（输出字节总量）
curl -s 'http://127.0.0.1:3417/api/stats/tools?days=7' | jq -r '.tools | sort_by(-.outBytes)[] | "\(.outBytes)\t\(.tool)"'
# 慢工具（p90 / max）
curl -s 'http://127.0.0.1:3417/api/stats/tools?days=7' | jq -r '.tools | sort_by(-.durP90Ms)[] | "\(.durP90Ms)\t\(.durMaxMs)\t\(.tool)"'
# 顶层 vs codemode 嵌套
curl -s 'http://127.0.0.1:3417/api/stats/tools?days=7' | jq -r '.tools[] | "\(.tool)\ttop=\(.origins.top)\tcodemode=\(.origins.codemode)"'
# 最费工具的 thread（回 thread.jsonl 看那段对话）
curl -s 'http://127.0.0.1:3417/api/stats/tools?days=7' | jq -r '.threads[] | "\(.calls)\t\(.errs)\t\(.thread)"'
# 哪个模型总失败/传错参（models 只来自原始行，超出 30 天保留窗无此维度；model="" 是无显式快照的旧行）
curl -s 'http://127.0.0.1:3417/api/stats/tools?days=30' | jq -r '.models[] | "\(.calls)\t\(.errs)\t\(.model)"'
```

## 原始行与 turn 记录查询

聚合定位到「哪个工具/模型」后，用原始行调出具体调用（新→旧分页，`limit` 默认 100、
硬上限 500，`offset` 硬上限 10000，`days` 硬上限 90）：

```bash
# 某模型最近的 bad_args 原始行；callId 回 thread.jsonl 按 ToolID 定位原文
# （codemode 嵌套行 callId 是片段内审计 id、parent 指外层 codemode 调用）
curl -s 'http://127.0.0.1:3417/api/stats/tooluse?model=m-weak&errKind=bad_args&days=30&limit=20'
# turn 记录：每轮终态一行（status/模型/供应商/Tree 版本/迭代数/usage/errKind），
# 按版本或模型切片对比改提示词前后的成功率靠它
curl -s 'http://127.0.0.1:3417/api/stats/turns?status=failed&days=30&limit=20'
curl -s 'http://127.0.0.1:3417/api/stats/turns?model=m-a&days=30&limit=100' | jq -r '.rows[] | "\(.status)\t\(.treeVersion)\t\(.iterations)\t\(.thread)"'
```

`tooluse` 过滤参数：`tool` / `errKind` / `model` / `thread`；`turns` 过滤参数：
`thread` / `model` / `status`。返回 `{rows, limit, offset, hasMore}`。

## 判读表：看到什么该往哪改

| err_kind | 含义 | 典型改法 |
|---|---|---|
| `bad_args` | 参数形状/键名/必填不满足（模型不会用这个工具） | 改报错文案让它能自纠、改 schema 描述、必要时给示例 |
| `not_found` | 路径/线程不存在（模型猜路径） | 报错里给最接近的候选、提示先 ls/grep |
| `exec_nonzero` | 命令非零退出（含 `[error: fork/exec …]`） | 多半是任务本身失败，看 `errMsgs` 分辨「命令写错」还是「确实红了」 |
| `timeout` | 超时（exec / codemode 片段） | 调超时预算、拆任务、改 parallel/spawn 指引 |
| `denied` | explorer 只读拦截 / codemode 禁用 | 提示词里讲清工种能力边界 |
| `disabled` / `unknown_tool` | 用户在 [tools].disabled 关了它 / 模型编了工具名 | 前者是配置，后者是 schema 暴露问题 |
| `interrupted` | 用户中断/暂停/重启打断（未执行） | 不是工具质量指标，别混进失败率 |

其他信号：`outBytes` 高 → 截断粒度/分页；`spilled` 高 → 落盘频繁；`durP90`/`durMax` 高 → 慢点；
`origins.codemode` 占比高 → 优化重点在 codemode 侧的发现与用法而非工具本身。

## 坑（不看就会得出错结论）

1. **数据起点 = 本功能上线那次 commit 之后**。更早的调用没有行，别做历史同比。临时要看更早的，
   只能 grep `~/.local/share/tree/log/*.log` 里的 `"event":"tool_executed"`（会轮转，只适合一次性看）。
2. **codemode 嵌套调用占总调用量的大头（实测约 35%）**，它们带 `origin=codemode`，在
   `thread.jsonl` 里完全看不见（那里只有顶层 toolcall）。只看顶层会低估 read/grep/ast_outline 数倍。
3. **表里没有 args 与输出正文**：只有字节数与 `errMsgs`（错误首行 ≤200 字，家目录已换成 `~`）。
   要看某次调用的具体参数/输出 → 回 `~/.local/share/tree/threads/th_N/thread.jsonl`，
   但那是顶层视角且 `At` 只有秒级（拿不到耗时）。
4. **耗时口径**：`durMs` 含等 repo 锁（锁等待单列在原始行的 `lockMs`，聚合里没给）；
   后台 exec 的 `durMs` 只是受理耗时（原始行 `bg=true`），真实执行时长不在表里。
5. **保留策略与采集硬上限**（常量真源 `internal/domain/tool_usage.go` / `turn_usage.go`）：
   工具原始行留 30 天（`ToolUseRawKeepDays`），更早按整天折叠进 `tool_use_daily`；
   原始行总行数硬上限 30 万行（`ToolUseRawMaxRows`，写入路径超限删最旧，不折叠）；
   日聚合留 365 天（`ToolUseDailyKeepDays`）、键数硬上限 2 万（`ToolUseDailyMaxKeys`，超限删最旧日期）；
   turn 记录留 90 天（`TurnUseKeepDays`）、总行数硬上限 10 万行（`TurnUseMaxRows`，先到先删最旧）。
   日聚合只有 `n/errs/durSumMs/outBytes/errKinds` —— 超出 30 天就没有分位数、线程/模型维度与 `errMsgs`，
   原始行查询（`/api/stats/tooluse`）也只查未折叠的原始行。
6. **别直接开 `~/.local/share/tree/threads/tree.db`**：bbolt 独占 flock，服务在跑时只读打开也会卡到超时。
   走 HTTP；服务没跑就先让用户起服务。
7. `spilled` 只记工具自身的流式截断（`tools.Result.Spilled`）；`appendToolResult` 里
   `trimToolOutput` 的二次截断没回写该标记，实际截断次数比这个数略多。
8. `errs` 含 status 为 `err|interrupted|disabled` 的行，不只有执行失败；细分看 `errKinds`。

## 字段真源（改口径先改代码，再同步本文件）

- 行结构 / 日聚合 / 报告 / 原始行查询 / 采集上限常量：`internal/domain/tool_usage.go`
  （`ToolUse`、`ToolUseDaily`、`ToolUseReport`、`ToolUseRows`）；turn 记录：`internal/domain/turn_usage.go`
  （`TurnUse`、`TurnUseRows`），落行点在 `internal/engine/loop_turn.go:recordTurnUse`。
- 埋点与错误分类：`internal/engine/toolstats.go`（`classifyToolError`）+ 四个执行点
  `loop_tools.go:execWithRepoLock`、`codemode.go:runCodemode`、`codemode_dispatch.go:codDispatch`、
  `bgjobs.go:runBackgroundExec`、`spawn.go:runSpawnTool`；非执行路径的拒绝/打断记在
  `runTools`、`fillInterruptedToolCalls`、`codDispatch`。
- 查询口：`internal/transport/http_stats.go`（`/api/stats/tools`、`/api/stats/tooluse`、`/api/stats/turns`），
  路由在 `internal/transport/http.go` 的 `routes()`。
- 写入节流：缓冲 64 条或 2s 落盘（bbolt 每次提交都 fsync），`Sync` / `CloseStateStore` 兜底 flush；
  折叠按 6h 节流（`toolStatsRollupEvery`）。

## 优化分析的套路

1. 看量：calls 排序 → 谁最贵、谁根本没人用（0 调用等于占着 manifest 预算）。
2. 看失败：`errs/calls` + `errMsgs` → 高频错误文案对应的那条代码路径/提示词才是可落地的改动
   （例：exec 缺 `cmd` 36 次 → `stringArg` 报错回显实际键名；edit 参数形态错误 → 报错给出期望 JSON 形状）。
3. 看耗时与上下文成本：`durP90/durMax`、`outBytes` 总量。
4. 看来源：`origins.top` vs `codemode` 决定该优化工具本身还是优化 codemode 的用法。
5. 看单线程异常：`threads` top 10 → 回 `thread.jsonl` 看那段对话，找「为什么不必要地反复调同一工具」。
