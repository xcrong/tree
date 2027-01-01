# Blood Tree（实验分支）

用 Blood（blood-lang，anomalyco/blood，pre-alpha 0.0.30）一门语言复刻 Tree，参照 Go+React 版分层组织、1:1 对齐核心逻辑/交互/体验。不合 main、不发版，不影响 Go/React 版。目标口径：功能上可替换 Go 版二进制日常使用（剩余差距见文末，如实列）。

**前端走 Wasm 路线**（Blood 官方 web example 形态：freestanding `wasm32-unknown-unknown` cdylib、零 import、JS 只做 host runtime）：渲染/交互逻辑/样式全在 Blood 里编译为 `web/app.wasm` 在浏览器跑，后端 Blood HTTP+kv 不变。内嵌 JS 字符串前端已删除，只剩页面壳里的 host shim（加载 Wasm、fetch、DOM 注入、事件转发、SSE、文件读取）。

## 文件组织（对照主版分层）

```
blood-tree/
  main.blood            入口：serve / run-agent / export / import / install-desktop
  domain/model.blood    Branch/Thread/Message/Comment/Inbox/Ask/Memory/Calendar/Profile/Attachment/Usage
  domain/store.blood    kv 分片 + 事件日志（硬上限）+ 附件落盘 + btw sidecar + 导出/导入
  domain/config.blood   供应商档案解析（env > 档案 > 旧设置 > env 文件）
  tools/tools.blood     exec/read/write/edit/ls/find/grep + Git + PTY 终端桥 + @ 文件
  tools/bbolt-bridge/   Go 小工具：Go 版 tree.db(bbolt)+thread.jsonl <-> tree-export-1 JSON
  engine/agent.blood    agent 循环 + SubThread + Super 四类工具 + ask_user + btw + 压缩
  engine/providers.blood chat/responses/anthropic 三协议流式 + 历史转换 + 用量解析
  engine/codemode.blood JS 片段执行（node/bun 子进程 + 文件桥回调工具）
  engine/mcp.blood      MCP Streamable HTTP 客户端（initialize/tools/list/tools/call）
  transport/http.blood  HTTP 路由 + SSE 事件流
  web/app.blood         Wasm 前端渲染（bt_render/bt_css 导出）
  web/app_event.blood   Wasm 前端事件逻辑（bt_event 导出）
  web/page.blood        页面壳 + host shim
  web/style.blood       样式（像素树语言，经 bt_css 注入）
  web/app.wasm          已构建的 Wasm 前端（scripts/build.sh 重建）
  desktop/              pkg/ui 原生桌面壳（启停服务 + 打开浏览器）
  scripts/build.sh      后端 + Wasm 一键构建
  scripts/install.sh    安装到 ~/.local/bin + 桌面入口
```

## 已复刻

- 侧栏/文档流/尾输入锚点（⌘↵ 发送、无发送按钮、贴底跟随、上翻不抢滚）、IME 守卫、草稿、steer、打断/暂停/继续
- 编辑器子集：`/new /branch /super /comments /inbox /git /term /settings /interrupt /archive /btw /compact /clear /help`、@ 文件补全、粘贴围栏、↑↓ 召回、markdown、批注结构化锚+抽屉、收件箱、归档级联、i18n 中英
- **多供应商档案**：chat / responses / anthropic 三协议（与主版一致），多档案、生效档案、Thread 级档案/模型/思考强度覆盖；effort 映射 chat `reasoning_effort`、responses `reasoning.effort`、anthropic `thinking.budget_tokens`（含 disabled）
- **codemode**：JS async 片段，`tools.*` 多次调用、text/console 输出、return/exit、store/load 按 Thread 持久化（成功提交、1MiB 上限）、searchTools/describeTool/ALL_TOOLS/api 发现面、codemode/ask_user 恒 reject、60s 看门狗
- **MCP 客户端**：Streamable HTTP（主版亦无 stdio），默认种子 Exa，设置页 JSON 配置，工具注册名 `mcp_<server>_<tool>`，列表缓存 10 分钟，`/api/mcp` 状态
- **btw 旁路提问**：只读工具面（read/ls/grep/find）、不进主历史、sidecar 落盘、追问重放、同 Thread 一轮冲突 409；`sub_btw` 工具
- **附件**：图片/文件上传（按钮+粘贴），落 `blood-tree-data/files/`，图片按三协议 image 块 base64 内嵌，文本附件内嵌正文
- **上下文压缩**：估算超阈值（默认 120k tokens，设置可调）自动摘要 + `/compact` 手动，摘要块追加流尾、原消息保留、后续请求只带摘要后消息
- **用量统计**：三协议 usage 解析落盘（硬上限 1000 条），顶栏与设置页显示输入/输出/调用数
- SubThread 三层锁死、同父 running ≤4、steer/interrupt、终态唤醒父轮次；Super Tree 四类工具齐备（无执行工具）；ask_user 暂停续跑；记忆/日历
- Git 视图；**PTY 交互终端**（python3 pty 桥，支持交互程序/Ctrl-C/尺寸，无 python3 时明确报错回退命令模式）
- **桌面壳**：`desktop/` pkg/ui 原生窗口（启停服务/打开浏览器）；`scripts/install.sh` 安装 + .desktop 入口 + 图标
- **自更新**：设置页一键拉 blood-tree 分支重建（后端+Wasm）替换二进制重启（需 blood 工具链与网络，缺失明确报错）
- **数据互通**：导出/导入 tree-export-1 JSON（UI 按钮 + CLI `export`/`import`）；`tools/bbolt-bridge` Go 工具双向转换 Go 版 tree.db+thread.jsonl（已实测往返）
- 存储 kv 分片，事件/收件箱/记忆/日历/用量全硬上限

## 配置

设置页填供应商档案（推荐），或环境变量（优先）/同目录 `blood-tree.env`：

```sh
BLOOD_TREE_API_KEY=sk-...
BLOOD_TREE_BASE_URL=https://api.openai.com/v1
BLOOD_TREE_PROTOCOL=chat        # chat|responses|anthropic
BLOOD_TREE_MODEL=gpt-4o-mini
BLOOD_TREE_EFFORT=high          # 思考强度
BLOOD_TREE_WORKSPACE=.
BLOOD_TREE_PORT=8090
BLOOD_TREE_WASM=web/app.wasm    # Wasm 前端路径（默认 web/app.wasm 或同目录 app.wasm）
```

## 运行

```sh
export PATH="$HOME/workspace/tools/blood/bin:$PATH"
cd blood-tree
./scripts/build.sh /tmp/blood-tree-bin   # check+test+Wasm+后端
/tmp/blood-tree-bin                      # http://127.0.0.1:8090/
# 或安装：./scripts/install.sh && blood-tree
# 桌面壳：cd desktop && blood pkg lock && blood build -o /tmp/blood-tree-desktop
# 数据互通：blood-tree export > tree-export.json
#           (cd tools/bbolt-bridge && go build -o /tmp/bbolt-bridge .) && /tmp/bbolt-bridge export <Go版storeDir> > tree-export.json
```

后端二进制约 3.3MB，Wasm 前端约 289KB，桌面壳约 1.5MB。

## 实测

本地 mock 模型+MCP 服务端到端 19/19：chat/responses/anthropic 三协议 exec 工具链、用量记录、codemode（tools 回调+store）、MCP list/call、btw（不进主历史）、图片附件 image_url、压缩摘要块、PTY 交互输出、导出/导入、Wasm 页面与模块送达。bbolt-bridge 导入→导出往返实测通过。桌面壳与 Wasm 前端编译通过、Wasm 在 Node 里 render/event 实测通过。未做真机浏览器点击与桌面窗口视觉验证。

## 体验与坑

- Wasm ABI：`@export("bt_render")` 等须在 package.blood 声明 `ffi.symbols`；slice 参数 `[u8]`/`mut [u8]` 即 ptr+len，JS 经 `blood_alloc` 分配缓冲；零 import，host shim 不可避免（DOM/fetch/SSE 宿主能力），但逻辑/样式不在 JS 里。
- codemode 无内嵌 JS VM（主版 Sobek）：用 node/bun 子进程+文件桥，脚本能碰 fs（靠工具门控/工作目录约束），无 node/bun 明确报错。
- PTY 无 Blood 原语：python3 pty 桥 + 文件队列轮询（约 900ms tick），非真长连接；ANSI 在前端剥离显示（无完整终端模拟器）。
- MCP 自定义 headers 暂未注入（配置字段保留）；anthropic 非流式 tool_use input 对象未解析（流式正常）。
- kv 独占锁短重试；能力授权 caps/Grant 严格；字符串无 `+` 全插值；JS 模板字面量 `${}` 撞 Blood 插值（host shim 避开）。

## 与 Go 版剩余差距（如实）

- 编辑器 textarea 手写子集（无 ProseMirror 级选区/节点编辑）；Git 是 CLI 面板（无结构化 diff UI）；终端无完整 VT 模拟（ANSI 剥离）
- 无模型发现（/models 预填）、无重试/亲和头全套（仅 x-thread-id）、思考回传（reasoning_content/signature）未做
- 桌面壳是启停器+浏览器入口（无 Wails 托盘/内嵌 webview）；自更新需工具链重建（无预编译资产分发）；无多平台发版流水线
- 数据互通经中间 JSON+Go 桥工具（Blood 不能直读 bbolt），Go 专有大字段（Diff/WakeQueue/BgJobs）不迁移
- Blood pre-alpha 无兼容承诺，现阶段适合实验分支并行探路
