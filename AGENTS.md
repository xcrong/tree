# TreeAgent — Agent 工作规范

## 1. 怎么工作

- 不提前下结论，不以点代面。先搜索/复用，不造轮子；看 GitHub 用 `gh`。
- 批量改先 dry-run，验收查 ast-grep 链。
- 评审/reviewer：单个文件的个例不推导全局结论，必须交叉验证后再出 `verdict`。
- 无无关改动时 commit/tag/push 可由同一执行者串行连续执行。

## 2. 铁律（绝不违反）

- 三层锁死，不扩展、不套娃：`Branch → Thread → SubThread`；SubThread 不再开子，同父同时 running ≤4。
- 共享同一份磁盘 checkout，不拷贝；Workspace 随 Branch 走，不单独改。
- 跑中消息用 steer 追加（下一迭代边界消费），硬停才用 Interrupt；SubThread 终态回调走父 Thread 的 WakeQueue 持久化队列（落盘 meta，父 turn 收尾逐条 pop 各起独立 turn），不走 steer；合回/Pull/Revert 一律显式。
- `internal/engine|domain|tools|providers|transport` 永不 import UI，前后端只经 `internal/transport`（HTTP 层 `http_*.go`）通信。
- 配置/模型/思考强度不猜：只认代码与 `[defaults]`，旧键忽略。
- 消息流是线性时间流：落盘的块必须留在它发生的位置（追加在当时流尾，不插进历史、不前移后移、不被后来的块挤走）。只有不落盘的临时块（如压缩进度 `compact_progress`）允许消失。位置错了就是误导，就是缺陷。
- 业务状态以后端 Go 为唯一数据真相：会影响「什么需要我处理」的判定或需跨端一致的状态（未读/已读、Thread/Branch 状态、队列等）一律落盘后端并经 SSE 同步；localStorage 只许存本机视图偏好（宽度、主题、语言、展开态等），不得存判定所需的业务状态。拿不准就放后端。

## 3. 改代码红线

- 单文件 <1000 行，超限按职责拆文件/拆包。
- 前端只用 MIT 核心依赖，禁 GPL/Proprietary、禁 TipTap Pro / BlockNote / Mantine。
- 前端用户可见文案一律走 i18n：`web/src/i18n`（组件用 `useT()`、回调/纯函数用 `t("中文原文")`，插值写 `{name}`，英文译文进 `web/src/i18n/en/<域>.ts`）；注释与 `log.*` 日志不翻译；`bun run lint` 里的 check-i18n 会拦截缺译文。
- commit 标题中文一句话 + body 说清改了什么/为什么，用户可见加 `Release-Note: 一句话`，禁 `Co-authored-by`。

## 4. 收工

- `gofmt` 全净、`go vet` + 定向 `go test` 全绿；前端在 `web/` 下 `bun run lint && bun run build`（`build`=`tsc --noEmit && vite build`，`lint`=oxlint 0 error）。
- 推 main 前跑 `scripts/pre-push.sh`（与 CI 同口径的本地门禁，可 `--skip-web` 等跳无关段；git hook 已挂：`core.hooksPath=web/.husky/_`，`web/.husky/pre-push` 直接 exec 本脚本，别再往 `.git/hooks` 里 ln -s）。
- 桌面壳 `desktop/` 是独立模块（Wails 3）：改它后 `cd desktop && gofmt -l *.go && go vet ./...`，构建/四端产物走 `scripts/build-desktop.sh`（`WAILS_EXP_USE_WAKE=1` 已内置；纯 Go 后端须 `CGO_ENABLED=0` + `-tags purego,release`）。
- 发版唯一入口是 release skill。

## 5. 测试时序（防抖动）

- 禁止 `sleep` 猜时序：等状态一律事件等待（channel 信号）或带超时上限的轮询（`waitFor`/`waitThread`）；只有负向断言（「不应发生」）可用观察窗，且须注释写明。
- 断言不变量/最终状态，不对瞬时中间态下断言（如队列此刻有几条）；中间态必须断言时先用信号把时序钉死。
- 抓到抖动先问一句：这个时序在生产环境会不会也错？有些抖动是产品竞态的预告，只改测试不改产品等于掩盖。
- CI 失败自动重跑一次：重跑绿标记 flaky 放行（summary 留名），不无声消失；被标记的测试须登记加固。夜间 flaky-hunt 多轮 -race 主动抓偶发。
- 本地 pre-push 不重跑掩盖：本地红当场看全量输出修。
- 假时钟登记：engine 现无 clock 抽象（`time.Now()` 直调约 36 处），全量注入成本高、暂缓；新代码涉及超时/保留期判定优先收敛到单点函数，为将来注入留口。
