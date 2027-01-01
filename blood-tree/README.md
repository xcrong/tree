# Blood Tree（实验分支）

用 Blood（blood-lang，anomalyco/blood，pre-alpha 0.0.30）一门语言复刻 Tree，纯 web 版，参照 Go+React 版分层组织、1:1 对齐核心逻辑/交互/体验。不合 main、不发版，不影响 Go/React 版。目标口径：功能上可替换 Go 版二进制日常使用（差距清单见文末，如实列）。

## 文件组织（对照主版分层）

```
blood-tree/
  main.blood            入口：provide + serve / run-agent 子进程 / --version（对照 cmd/tree）
  domain/model.blood    Branch/Thread/SubThread/Message/Comment/Inbox/Ask/Memory/Calendar/Settings
  domain/store.blood    kv 分片存储 + 事件日志（硬上限）+ 归档级联（对照 bbolt 分片口径）
  domain/config.blood   env > 设置页落盘 > blood-tree.env 配置
  tools/tools.blood     exec/read/write/edit/ls/find/grep + Git/终端 + @ 文件列表
  engine/agent.blood    agent 循环（流式）+ SubThread 委派 + Super 四类工具 + ask_user + 日历唤醒
  transport/http.blood  HTTP 路由 + SSE 事件流（internal/transport）
  web/page.blood        页面骨架（侧栏/文档流/尾输入/批注抽屉/收件箱/Git/终端/设置）
  web/style.blood       样式（像素树语言）
  web/script.blood      前端脚本：编辑器子集 + SSE 实时 + i18n 中英
```

## 已复刻

- 侧栏：Super Tree 入口置顶、收件箱（未读徽标）、新建 Thread 主行动、新建 Branch（可填路径）、Branch/Thread/SubThread 列表与状态标、重命名/归档/删除、显示已归档开关
- 文档流：尾输入锚点（⌘↵ 发送、无发送按钮、发送贴底跟随、上翻看历史不抢滚）、IME 守卫、每 Thread 草稿、跑中发送 = steer（下一迭代边界消费）、打断/暂停/继续按钮
- 编辑器子集（手写，不求 ProseMirror 通用能力）：`/new /branch /super /comments /inbox /git /term /settings /interrupt /archive /clear /help` 命令菜单、@ 文件补全、大段粘贴自动围栏、↑↓ 历史召回、markdown（代码块/行内码/加粗/标题/列表/链接）
- 流式：模型 `stream=true` 逐 delta 解析，content 碎片经 kv 事件日志（硬上限 500）以 SSE（`/api/events?since=`）推前端实时生长；非 SSE 网关回退整包解析
- agent 循环：OpenAI 兼容 `/chat/completions`，工具 exec/read/write/edit/ls/find/grep/spawn/sub_list/sub_steer/sub_interrupt/ask_user，最多 16 轮；异步自进程 `run-agent <id>` 执行，HTTP 不阻塞
- SubThread：三层锁死（子不再开子）、同父 running ≤4、steer/interrupt 语义、终态报告进父 Thread 并唤醒父轮次（WakeQueue 等效）
- Super Tree 四类工具齐备（无执行工具）：调度 tree_list/create_branch/create_thread/send/rename/archive/delete（删须 ask_user 确认后 confirm=yes）/interrupt/pause/resume/sub_steer/sub_interrupt/set_model；观察 tree_read/search/inbox/stats；自己的 memory_save/search/forget（上限 200，注入上下文）+ calendar_add/list/cancel（上限 100，到期进收件箱并唤醒 Super）；请示 ask_user（暂停等回答，回答后以 tool 结果续跑）
- 批注：结构化锚（msg_id + 原文偏移 [start,end) + excerpt 校验）、选中正文浮出「批注」、锚点高亮、右侧抽屉只显未解决、插入编辑框/已解决/删除；独立于消息流、不进模型上下文
- 收件箱：done/failed/interrupted/paused/needs_user/calendar 事件落盘（硬上限 200），未读徽标、点击跳转并已读、全部已读
- 归档：Branch 归档级联整棵子树、取消只恢复 Branch 自身；Thread 归档级联 SubThread（对照主版口径）
- 设置页：供应商 Base URL/API Key（落盘 kv、回显打码、留空不改）/模型/语言，env 优先；记忆与日历列表；版本与更新检查（查 GitHub 最新 release，不自替换，提示拉分支重 build）
- Git 视图：status/diff/log/branch/pull/push/commit（按 Branch 工作目录）
- 终端：命令执行 + cd 记账持久 cwd（非 PTY，全屏程序不支持）
- i18n：中英切换（设置页/侧栏按钮），业务状态在后端、localStorage 只存语言与草稿等视图偏好
- 存储按 key 分片存官方 `kv` 包：`meta/*`、`branch/<id>`、`thread/<id>`、`msg/<thread>/<id>`、`comment/<id>`、`memory/<id>`、`cal/<id>`、`inbox/<id>`、`ask/<id>`、`settings`、`event/<seq>`，重启保留（旧整份 JSON 自动迁移）；多进程并发撞 kv 独占锁时短重试不丢写

## 配置

设置页可填（落盘），或环境变量（优先）/同目录 `blood-tree.env`：

```sh
BLOOD_TREE_API_KEY=sk-...          # 必填才有 agent 循环（或设置页填）
BLOOD_TREE_BASE_URL=https://api.openai.com/v1
BLOOD_TREE_MODEL=gpt-4o-mini
BLOOD_TREE_WORKSPACE=.             # 工具默认工作目录（Branch path 优先）
BLOOD_TREE_PORT=8090
BLOOD_TREE_EXE=/path/to/blood-tree # 异步 agent 子进程用的自二进制（默认 /proc 父进程探测）
BLOOD_TREE_SYNC=1                  # 强制同步跑 agent（调试）
```

未配置密钥时发消息会回一条配置提示，不硬编码任何密钥。

## 运行

```sh
export PATH="$HOME/workspace/tools/blood/bin:$PATH"  # 按实际安装位置
cd blood-tree
blood check && blood test
blood build -o /tmp/blood-tree-bin && /tmp/blood-tree-bin
# 打开 http://127.0.0.1:8090/
```

二进制约 2.9MB。已用本地 mock 模型服务（SSE）端到端实测 19 项：exec 工具链、SSE delta、spawn 子线程+父唤醒、ask_user 暂停/续跑、Super 记忆/日历、结构化批注锚、Git status、终端 pwd/cd、设置打码、打断、归档级联；另测 steer、重启持久化、更新检查（取到 v2027.01.01.10）、日历到期唤醒、前端 JS 语法。未做真机浏览器点击验证。

## 体验与坑

- 能力授权（caps/Grant）严格；加 `tls` 直接依赖要删掉 http 传递的 tls Grant。
- HTTP client 默认 fail-closed：本地模型端点要 `ClientFetchConfig { allow_http: true, allow_private_ips: true }`。
- kv 每次操作 open/close 且独占锁；异步 agent 子进程与服务并发时靠短重试（60×5ms）不丢写；写后 `flush()` + `close()` 才稳，`close_quiet` 有丢数据风险。
- 字符串无 `+`，全插值；原始字符串含 `$("#` 时要用 `r##"..."##` 双井号定界；JS 模板字面量 `${}` 会撞 Blood 插值，前端脚本一律不用；嵌套命名空间引用兄弟层要写全 `blood_tree.domain.` 前缀。
- `Process.run` 非零退出走 fails，exec 工具靠 shell 尾加 `echo __BLOOD_EXIT__$?` 保输出。
- `std.sys.Env.arg(0)` 是第一个参数（不是程序名）。
- SSE 服务端是事件日志帧 + 客户端去重重连（Response 不能长连接流式），增量延迟约重连周期量级，非真长连接。

## 与 Go 版剩余差距（如实）

- 供应商：只有 OpenAI 兼容 chat 一种（主版有 responses/anthropic、多供应商/模型档案/思考强度）；无 codemode/MCP/btw/附件图片/上下文压缩/用量统计
- 终端非 PTY（无全屏 TUI、Ctrl-C 信号语义）；Git 视图是 CLI 输出面板（无主版结构化 diff/push-pull UI）
- 编辑器是 textarea 手写子集（无 ProseMirror 级选区/节点编辑、批注锚渲染仍按摘录文本定位到对应消息）
- 无桌面壳/托盘、自更新替换、安装脚本与多平台发版流水线；更新检查只报不换
- 数据不与 Go 版互通（kv 分片 vs bbolt，各自独立）；Blood pre-alpha 无兼容承诺，现阶段只适合实验分支并行探路
