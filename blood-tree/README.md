# Blood Tree（实验分支）

用 Blood（blood-lang，anomalyco/blood，pre-alpha 0.0.30）一门语言复刻 Tree，纯 web 版，参照 Go+React 版分层组织、1:1 对齐核心逻辑/交互/体验。不合 main、不发版，不影响 Go/React 版。

## 文件组织（对照主版分层）

```
blood-tree/
  main.blood            入口：provide + serve（对照 cmd/tree）
  domain/model.blood    Branch/Thread/Message/Comment/State（internal/domain）
  domain/store.blood    kv 分片存储（对照 bbolt 分片口径）
  domain/config.blood   环境变量 / blood-tree.env 配置
  tools/tools.blood     exec/read/edit + @ 文件列表（internal/tools）
  engine/agent.blood    agent 循环 + Super Tree 调度工具（internal/engine）
  transport/http.blood  HTTP 路由（internal/transport）
  web/page.blood        页面骨架（侧栏/文档流/尾输入/批注抽屉）
  web/style.blood       样式（像素树语言）
  web/script.blood      前端脚本：手写 Tree 用到的编辑器子集
```

## 已复刻

- 侧栏：Super Tree 入口置顶、新建 Thread 主行动、新建 Branch、Branch/Thread 列表与计数
- 文档流：尾输入锚点（⌘↵ 发送、无发送按钮、发送贴底跟随、上翻看历史不抢滚）、IME 守卫、每 Thread 草稿
- 编辑器子集（手写，不求 ProseMirror 通用能力）：`/new /branch /super /comments /clear /help` 命令菜单、@ 文件补全（按 Branch 工作目录列文件）、大段粘贴自动围栏、↑↓ 历史召回、简易 markdown（代码块/行内码/加粗）
- 工具块：assistant 工具调用 chip + 可折叠工具结果块
- 批注：选中正文浮出「批注」、锚点高亮、右侧抽屉只显未解决、插入编辑框/已解决/删除；批注独立于消息流、不进模型上下文
- agent 循环：OpenAI 兼容 `/chat/completions`，工具最小集 exec/read/edit，最多 8 轮
- Super Tree 最小调度：tree_list / tree_create_branch / tree_create_thread / tree_send（无执行工具）
- 存储按 key 分片存官方 `kv` 包：`meta/next_id`、`branch/<id>`、`thread/<id>`、`msg/<thread>/<id>`、`comment/<id>`，重启保留（旧整份 JSON 自动迁移）

## 配置

环境变量优先，其次同目录 `blood-tree.env`（KEY=VALUE）：

```sh
BLOOD_TREE_API_KEY=sk-...          # 必填才有 agent 循环
BLOOD_TREE_BASE_URL=https://api.openai.com/v1
BLOOD_TREE_MODEL=gpt-4o-mini
BLOOD_TREE_WORKSPACE=.             # 工具默认工作目录（Branch path 优先）
BLOOD_TREE_PORT=8090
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

二进制约 2.7MB。已用本地 mock 模型服务实测：建 Branch/Thread、exec 工具调用全链路、@ 文件列表、批注增/解决、重启持久化。

## 体验与坑

- 能力授权（caps/Grant）严格；加 `tls` 直接依赖要删掉 http 传递的 tls Grant。
- HTTP client 默认 fail-closed：本地模型端点要 `ClientFetchConfig { allow_http: true, allow_private_ips: true }`。
- kv 每次操作 open/close；写后 `flush()` + `close()` 才稳，`close_quiet` 有丢数据风险；`delete` 同口径。
- 字符串无 `+`，全插值；原始字符串含 `$("#` 时要用 `r##"..."##` 双井号定界；嵌套命名空间引用兄弟层要写全 `blood_tree.domain.` 前缀。
- `Process.run` 非零退出走 fails，exec 工具靠 shell 尾加 `echo __BLOOD_EXIT__$?` 保输出。

## 与 Go 版差距

无 SubThread/steer/SSE 流式/设置页/Git 视图/终端；尾输入是 textarea 手写子集（无 ProseMirror 级选区/节点编辑）；Super Tree 只有四工具最小调度、无记忆/日历；批注锚点按摘录文本首处匹配（主版是结构化锚）。Blood pre-alpha 无兼容承诺，现阶段只适合实验分支并行探路。
