# TreeAgent — Agent 工作规范

## 1. 怎么工作

- 主线程默认自己做：对齐、讨论、短活直接闭环；仅预估 >3min 大活、可后台并行（用户边聊边做且文件不冲突）、需多路并行或 reviewer 才派 SubThread。主线程像秘书一样先分诊，再决定自办还是拆单派出。
- 按可独立验收的交付物拆包，不按技术层拆：一单 = 一个能一两句话说清并可单独验收的功能/修复/问题（如“删除团队时退回余额”含后端+前端+测试算一单）；不要把多个互不依赖的功能塞进一单，也不要把同一功能拆成存储/API/前端/测试多单。同类 2-3 处算一次原子任务（如发版三件套 VERSION+version.go+changelogs），不硬拆多人；给足目标/背景/路径/范围/约束/验收/验证，不全先补齐。无无关改动时 commit/tag/push 可由同一执行者串行连续执行。派完即结束，不轮询、不重复派。
- 读可并行，写必串行；全部返回再综合，不提前下结论，不以点代面。先搜索/复用，不造轮子；看 GitHub 用 `gh`。
- 探索/重构优先 ast-grep：先 outline 缩范围，再 rules 精搜，批量改先 dry-run，搞不定回退 `rg`；验收查此链。
- 评审/reviewer：单个文件的个例不推导全局结论，必须交叉验证后再出 `verdict`。

## 2. 铁律（绝不违反）

- 三层锁死，不扩展、不套娃：`Branch → Thread → SubThread`；SubThread 不再开子，同父同时 running ≤4。
- SubThread 只能 `spawn` 创建，只给 `Title + Workspace 路径约束`，不给父全历史；终态只回 `Summary`（reviewer 的 approve/request_changes 结论写在 Summary 里），绝不自动合回。
- 共享同一份磁盘 checkout，不拷贝；Workspace 随 Branch 走，不单独改。
- 工具全自动放行，无路径沙箱：工具跑在启动用户 OS 权限上，仓外路径读写与仓内同口径（见 `internal/tools/exec.go` resolveFor 与系统提示词）；缺路径默认 `Workspaces[0]`，跨仓必须显式指，写在仓外要在回复里说明。
- 跑中消息用 steer 追加（下一迭代边界消费），硬停才用 Interrupt；SubThread 终态回调走父 Thread 的 WakeQueue 持久化队列（落盘 meta，父 turn 收尾逐条 pop 各起独立 turn），不走 steer；合回/Pull/Revert 一律显式。
- `internal/engine|domain|tools|providers|transport` 永不 import UI，前后端只经 `internal/transport`（HTTP 层 `http_*.go`）通信。
- 配置/模型/思考强度不猜：只认代码与 `[defaults]`，旧键忽略，不经 `spawn` 透传模型。
- 消息流是线性时间流：落盘的块必须留在它发生的位置（追加在当时流尾，不插进历史、不前移后移、不被后来的块挤走）。只有不落盘的临时块（如压缩进度 `compact_progress`）允许消失。位置错了就是误导，就是缺陷。
- 业务状态以后端 Go 为唯一数据真相：会影响「什么需要我处理」的判定或需跨端一致的状态（未读/已读、Thread/Branch 状态、队列等）一律落盘后端并经 SSE 同步；localStorage 只许存本机视图偏好（宽度、主题、语言、展开态等），不得存判定所需的业务状态。拿不准就放后端。
- 没有遇到 bug 就不要写测试； 遇到 bug ， 先写测试锁定 bug。

## 3. 改代码红线

- 用内置编辑，禁 `python`；禁 Worktree；单文件 <1000 行，超限按职责拆文件/拆包。
- 前端只用 MIT 核心依赖，禁 GPL/Proprietary、禁 TipTap Pro / BlockNote / Mantine。
- 前端用户可见文案一律走 i18n：`web/src/i18n`（组件用 `useT()`、回调/纯函数用 `t("中文原文")`，插值写 `{name}`，英文译文进 `web/src/i18n/en/<域>.ts`）；注释与 `log.*` 日志不翻译；`bun run lint` 里的 check-i18n 会拦截缺译文。
- 无明确允许禁 `commit/push/tag`（含 SubThread），改完保持未提交等确认。
- 测试只在出 bug 时补：先写最小复现捕获再修；禁装饰性/覆盖率式单测。
- commit 标题中文一句话 + body 说清改了什么/为什么，用户可见加 `Release-Note: 一句话`，禁 `Co-authored-by`。

## 4. 收工

- `gofmt` 全净、`go vet` + 定向 `go test` 全绿；前端在 `web/` 下 `bun run lint && bun run build`（`build`=`tsc --noEmit && vite build`，`lint`=oxlint 0 error）。
- 桌面壳 `desktop/` 是独立模块（Wails 3）：改它后 `cd desktop && gofmt -l *.go && go vet ./...`，构建/四端产物走 `scripts/build-desktop.sh`（`WAILS_EXP_USE_WAKE=1` 已内置；纯 Go 后端须 `CGO_ENABLED=0` + `-tags purego,release`）。
- 平时定向测试，禁默认全量；发版唯一入口是 release skill。
