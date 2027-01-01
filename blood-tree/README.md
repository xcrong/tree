# Blood Tree（实验分支）

用 Blood（blood-lang，anomalyco/blood，pre-alpha 0.0.30）一门语言复刻 Tree 核心体验，纯 web 版。不合 main、不发版，不影响 Go/React 版。

## 已复刻

- 侧栏：Super Tree 入口置顶、新建 Thread 主行动、新建 Branch、Branch/Thread 列表
- 文档流消息区：尾输入锚点（⌘↵ 发送、无发送按钮、发送后贴底跟随）
- 建 Branch/Thread、发消息
- agent 循环：OpenAI 兼容 `/chat/completions`，工具最小集 exec/read/edit，最多 8 轮
- Super Tree 最小调度：tree_list / tree_create_branch / tree_create_thread / tree_send（无执行工具）
- 存储按 key 分片存官方 `kv` 包：`meta/next_id`、`branch/<id>`、`thread/<id>`、`msg/<thread>/<id>`，重启保留（旧整份 JSON 自动迁移）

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

二进制约 2.9MB。已用本地 mock 模型服务实测：普通 Thread exec 工具调用、Super Tree tree_list 调度、重启持久化。

## 体验与坑

- 能力授权（caps/Grant）严格；加 `tls` 直接依赖要删掉 http 传递的 tls Grant。
- HTTP client 默认 fail-closed：本地模型端点要 `ClientFetchConfig { allow_http: true, allow_private_ips: true }`。
- kv 每次操作 open/close；写后 `flush()` + `close()` 才稳，`close_quiet` 有丢数据风险。
- 字符串无 `+`，全插值；插值内不能转义引号；所有权 clone 要显式。
- `Process.run` 非零退出走 fails，exec 工具靠 shell 尾加 `echo __BLOOD_EXIT__$?` 保输出。

## 与 Go 版差距

无 SubThread/steer/批注/SSE 流式/文档流编辑器（ProseMirror 无 Blood 等价物，尾输入是 textarea）、Super Tree 只有四工具最小调度、无记忆/日历。Blood pre-alpha 无兼容承诺，现阶段只适合实验分支并行探路。
