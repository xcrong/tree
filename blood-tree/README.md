# Blood Tree（实验分支）

用 Blood（blood-lang，anomalyco/blood，pre-alpha 0.0.30）一门语言实现 Tree 最小版，验证可行性。不合 main、不发版，不影响 Go/React 版。

## 实现

- 后端：Blood `http` 包手动 `http.App` 路由，监听 127.0.0.1:8090
- 存储：官方 `kv` 包（纯 Blood LSM KV），整份状态 JSON 存 key `state`，目录 `blood-tree-data/`，重启后数据保留（已实测）
- 前端：后端内嵌静态 HTML/JS 页（Blood ui 库是原生窗口/GPU 路线，浏览器文档流场景先用静态页验证一门语言全栈；ui.web 未深入）
- API：`GET /` 页面；`GET /api/state`；`POST /api/branches {name}`；`POST /api/threads {branch_id,title}`；`POST /api/messages {thread_id,text}`

## 运行

```sh
# 装 Blood（官方 install.sh，可指定 --root 到持久目录）
export PATH="$HOME/workspace/tools/blood/bin:$PATH"  # 按实际安装位置
cd blood-tree
blood check && blood test
blood build -o /tmp/blood-tree-bin && /tmp/blood-tree-bin
# 打开 http://127.0.0.1:8090/
```

二进制约 1.3MB。首次 `blood run` 编译较慢（>8s 才监听），build 后启动即时。

## 体验与坑

- 能力授权（caps/Grant）很严格：加 http 要逐项批准 Clock/Fs/Net/Process/Random/Scheduler 及传递 Grant，`blood pkg add` 会打印要粘贴的行。
- 语法与主流语言差异大（`let` 无 mut、needs/fails 效应、linear 类型、catch 臂），靠 SKILL.md 与编译器诊断迭代，诊断质量不错。
- `http.Response.html` 要 `html.Html` 类型，字符串页用 `Response.text(...).with_content_type(...)`。
- kv 的 `KvDb` 是 linear，每次操作 open/close；整份状态 JSON 是实验简化，正式版应按 key 分片。
- lint 会警告 silent catch，本实验为快速验证保留。

## 与 Go 版差距

只有 Branch/Thread/Message 增查骨架：无 agent 循环、无模型供应商、无 SubThread/steer、无文档流编辑器（ProseMirror 无 Blood 等价物）、无 SSE/批注/Super Tree。结论：后端+KV+简单前端一门语言可跑通；Tree 的核心体验仍绑 TS 生态，Blood 又是 pre-alpha 无兼容承诺，现阶段只适合实验分支。
