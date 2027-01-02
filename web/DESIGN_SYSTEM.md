# tree Web 设计系统（DESIGN_SYSTEM）

> 范围：`web/src/styles/tokens.css`（色卡唯一真相）+ `web/src/styles/reset.css` / `vendor.css`（层叠的底层，§8）+ `web/src/styles.css`（基座，无类选择器）+ `web/src/components/{primitives,shellClasses,streamClasses,git/gitUi}` 等 Tailwind 工具类常量（全部类名，按域归属，§8）。
> 只描述现状，不新增样式；数值以 `tokens.css` 为准，类名以各域工具类常量为准（键名沿用旧 CSS Module 驼峰键）；样式组织规矩见 §8。

## 1. 设计语言（一句话）

**纸 + 墨 + 苔，树蓝点睛**——浅色是纸面（`#fafafa` 底），深色是墨绿黑（`#0e1310` 底，非纯黑），主行动色沿用树蓝（浅 `#2563d9`／深提亮 `#6b9bff`），苔绿（`#4c7a57`／`#82b28d`）只作状态点缀；像素树资产（叶三点绿 + 木两阶 + 抖动噪点）是「树」的唯一图形语言。2026-12-30 修订外溢边界：像素语言可进入空状态大场景、加载、徽标、分隔线（草地线）与选中态地块（行底草线），让第一印象有特色；但正文排版、代码、表单控件仍不像素化，保持文档流的阅读质感。

为什么不用三件套默认：BlockNote/Mantine 已退场（`package.json`／`bun.lock` 均无 `@blocknote/*`、`@mantine/*`，禁止重新引入）；当前栈是 `React + TipTap（仅尾输入一处实例）+ react-markdown/remark-gfm/remark-math+rehype-katex（历史只读渲染，含 KaTeX 数学公式）`，样式以 `var(--tree-*)` token 为唯一真相：2027-01-01 起渐进迁移 Base UI（行为层：Dialog/Popover/抽屉/按钮/输入，MIT）+ Tailwind CSS v4（工具类，`@theme inline` 把 `--tree-*` 映射为主题，见 `styles/tailwind.css`，不引 preflight）；新原语在 `components/primitives.tsx`，旧 `*.module.css` 已于 2027-01-01 全部迁完删除（9 个、2039 行清零），不装任何 GPL/Proprietary 扩展。

## 2. Token 表（浅 → 深两列）

定义位置：`web/src/styles/tokens.css`。浅色是 `:root` 默认；深色两处同值：`html[data-theme="dark"]` 显式 + 无 `data-theme` 时 `prefers-color-scheme: dark` 回落块。

### 2.1 颜色：底／面／分隔

| Token | 浅 | 深 |
|---|---|---|
| `--tree-bg-base` | `#fafafa` | `#0e1310` |
| `--tree-bg-panel` | `#fff` | `#151b17` |
| `--tree-bg-hover` | `#f2f5ff` | `#1d2620` |
| `--tree-bg-active` | `#eef3ff` | `#18263e` |
| `--tree-border` | `#e5e5e5` | `#2b352e` |

### 2.2 颜色：文

| Token | 浅 | 深 |
|---|---|---|
| `--tree-text-primary` | `#1a1a1a` | `#e6ebe6` |
| `--tree-text-secondary` | `#444` | `#b7c1b7` |
| `--tree-text-dim` | `#5f5f5f`（AA：白底 6.39:1） | `#a8b3a8` |
| `--tree-text-faint` | `#6b6b6b`（AA：白底 5.33:1） | `#9aa59a` |

### 2.3 颜色：行动／点缀

| Token | 浅 | 深 |
|---|---|---|
| `--tree-accent` | `#2563d9` 树蓝 | `#6b9bff`（提亮保对比） |
| `--tree-accent-soft-bg` | `#eef3ff` | `#16233d` |
| `--tree-accent-soft-border` | `#c7d8ff` | `#2f4d84` |
| `--tree-accent-press-bg` | `#e2e8ff` | `#24365c` |
| `--tree-moss` | `#4c7a57` | `#82b28d` |
| `--tree-user-bg` | `#e6efff` | `#1b2c52` |
| `--tree-user-border` | `#b9d1ff` | `#35558f` |

### 2.3.1 颜色：像素树资产（叶咬合 `--tree-moss`，两模式不共用）

| Token | 浅 | 深 |
|---|---|---|
| `--tree-px-leaf-hi` | `#7aa87f` | `#a3cca9` |
| `--tree-px-leaf`（值 `var(--tree-moss)` 真引用） | `#4c7a57` | `#82b28d` |
| `--tree-px-leaf-lo` | `#35563d` | `#5f8a6a` |
| `--tree-px-wood-hi` | `#8a6d4a` | `#b08b5f` |
| `--tree-px-wood` | `#6b5238` | `#8a6b46` |
| `--tree-px-wood-lo` | `#4a3a28` | `#5f4a31` |
| `--tree-px-grass-hi` | `#6f9a72` | `#a3cca9` |
| `--tree-px-grass`（值 `var(--tree-moss)` 真引用） | `#4c7a57` | `#82b28d` |
| `--tree-px-grass-lo` | `#35563d` | `#5f8a6a` |
| `--tree-px-dirt-hi` | `#8a6d4a` | `#b08b5f` |
| `--tree-px-dirt` | `#6b5238` | `#8a6b46` |
| `--tree-px-dirt-lo` | `#553f2a` | `#6d5435` |

`--tree-px-leaf`／`--tree-px-grass` 在 `tokens.css` 里以 `var(--tree-moss)` 真引用同模式 `--tree-moss`（值恒等，不是复制色值）；grass／dirt 两组由侧栏 `.branch-icon` 内的 `GrassBlock` 消费（色走该组 token）。

### 2.4 颜色：状态

| Token | 浅 | 深 |
|---|---|---|
| `--tree-status-ok` ／ `-bg` | `#157030` ／ `#e6f4ea` | `#3fb950` ／ `#122b1c` |
| `--tree-status-danger` ／ `-bg` | `#d1242f` ／ `#fdecea` | `#e5534b` ／ `#3d2222` |
| `--tree-status-warn` | `#e6a700` | `#d9a400` |
| `--tree-status-pending` | `#8a8a8a` | `#6b746b` |
| `--tree-status-waiting` ／ `-bg` | `#6d28c9` ／ `#f1eafd` | `#c4a7f5` ／ `#2c2145` |
| `--tree-mask` | `rgba(0,0,0,0.35)` | `rgba(0,0,0,0.6)` |

### 2.5 颜色：代码／终端（终端恒暗面，两模式不切换）

| Token | 浅 | 深 |
|---|---|---|
| `--tree-code-block-bg` | `#f6f8fa` | `#1b211d` |
| `--tree-code-inline-bg` | `#f0f0f0` | `#242c26` |
| `--tree-badge-bg` | `#f0f0f0` | `#242c26` |
| `--tree-input-disabled-bg` | `#f5f5f5` | `#1a201c` |
| `--tree-term-bg` ／ `-fg` ／ `-border` | `#0d1117` ／ `#e6edf3` ／ `#30363d`（两模式共用） | 同左 |
| `--tree-term-cmd` ／ `-prompt` ／ `-dim` | `#79c0ff` ／ `#3fb950` ／ `#8b949e`（两模式共用） | 同左 |

#### 2.5.1 颜色：代码高亮语义角色（`components/codeHighlight.ts` 的 Shiki 主题逐 scope 引用）

八色均对各自 `--tree-code-block-bg` 过 AA（浅 ≥ 4.7:1，深 ≥ 5.3:1）；未命中角色时回落 `--tree-text-primary`。

| Token | 浅 | 深 | 角色（scope 归组） |
|---|---|---|---|
| `--tree-code-comment` | `#616a75` | `#8b968b` | comment |
| `--tree-code-punctuation` | `#57606a` | `#a8b3a8` | punctuation / keyword.operator / brace / tag 标记 / separator |
| `--tree-code-keyword` | `#2563d9` | `#6b9bff` | keyword / storage / variable.language / entity.name.tag |
| `--tree-code-function` | `#7c3aed` | `#d2a8ff` | entity.name.function / support.function / 泛型函数调用 |
| `--tree-code-variable` | `#8a5f00` | `#e3b341` | variable / 参数 / 对象字面量键 / 属性名 / 特性名 |
| `--tree-code-string` | `#157030` | `#7ec699` | string / regexp / 字符串定界符 |
| `--tree-code-number` | `#b45309` | `#ffa657` | constant.numeric / constant.language / 字符转义 |
| `--tree-code-type` | `#0f766e` | `#4ec9b0` | entity.name.type / class / namespace / support.type / class |

深色列八个值在 `tokens.css` 里以 `--tree-code-dark-*` 作唯一一份定义：深色主题把 `--tree-code-*` alias 到它，
终端恒暗面（`streamClasses` 的 `terminal`）同样重绑到它——浅色主题下工具结果（edit diff／read／write／codemode）
落在 `#0d1117` 上仍拿到深底语法色，不会把浅底档的深色字印在暗底上。
工具结果的代码正文没有围栏的 `language-*`，语言按 `components/codeLanguage.ts` 的后缀表从文件路径推（只映射内置语法，推不出即纯文本）。

### 2.6 字体／间距／圆角／阴影／动效（两模式共用，不随主题变）

| 类别 | Token → 值 |
|---|---|
| 字体 | `--tree-font-sans` 系统栈（含 PingFang／YaHei）；`--tree-font-mono` 等宽栈 |
| 字号 | `--tree-font-2xs 11px` ／ `--tree-font-xs 12px` ／ `--tree-font-sm 13px` ／ `--tree-font-md 14px` ／ `--tree-font-lg 17px` ／ `--tree-font-xl 24px` |
| 间距 | `--tree-space-1..6` → `4／8／12／16／24／32px` |
| 圆角 | `--tree-radius-sm／md／lg／xl` → `4／6／8／12px` |
| 阴影 | `--tree-shadow-sm`（卡片/主按钮）／`--tree-shadow-md`／`--tree-shadow-lg`（深色切大透明度黑） |
| 动效 | `--tree-duration 120ms` ／ `--tree-ease ease` ／ `--tree-grow`（像素小树分层生长节拍，`@keyframes px-*` 在 `styles/tailwind.css`） |
| 焦点／选中 | `--tree-focus-ring`（2px accent 实色环，不透明） ／ `--tree-selection-bg` |

旧兼容别名（`--bg／--panel／--border／--text／--dim／--accent／--s1..s5／--set-*`）已全部删除，全仓零引用，新代码只用 `--tree-*` 语义 token。

2026-12-31 整批打磨：方角按钮/行/徽标收敛到 `--tree-radius-sm/md`（tab 只留上圆角，代码块内层与吸顶头等功能性 0 保留）；裸值圆角仅剩 `50%`（圆点）／`999px`（pill）／`2px`（msg-nav bar）。间距尺度外裸值仍有存量（如 `gap: 6px`），后续分批收敛。

## 3. 组件规范

### 3.1 Button 三态（`set-*` 命名空间外也只有这三套）

| 类 | 用法 |
|---|---|
| `.btn-primary` | 主行动（新建／确认）。底 `var(--tree-accent)`，字取 `var(--tree-bg-panel)` 反白；hover 只降亮度 |
| `.btn-ghost` | 次行动（取消／切 tab）。幽灵边框，hover 上淡蓝底 + accent 边 |
| `.btn-danger` ／ `.armed` | 危险两段：首点 `.armed`（实心红底反白字），再点才执行；hover 上红底红字 |
| `:disabled` | 三态统一 `opacity .45 + not-allowed`；`focus-visible` 统一 2px accent 环 |

### 3.2 TreeRow（侧栏行）

`.tree-row`（hover 上 `--tree-bg-hover`）／ `.active`（accent 边 + `--tree-bg-active` 底）／ `.is-archived`（`opacity .65`，归档态）。
行内：`.chev`（无子节点加 `.hidden` 占位保对齐，展开加 `.open` 转 90°）＋ `.tree-node`（按钮本体，hover／focus-within／确认态右内边距留给操作层）＋ `.node-title`（13px／行高 20px 单行省略，Branch 标题加粗分层；行统一 `min-h-7` 28px，计数 `.child-count` 与等你／工种徽标同为定高居中盒、基线对齐）＋ `.node-actions`（默认 `opacity:0; visibility:hidden`，hover／focus-within／确认态才显形；隐藏态退出 Tab 序，内放 `.icon-btn`，危险项加 `.danger`）。
状态位 `.dot`：16×16 居中容器，只负责对齐（**不设背景色、不画形状**），内部嵌 `ThreadIcon`（`Status → PixelTree` 死映射，**树的形态即状态**）：`running` sapling + 生长动画（活着正在长）／`succeeded` oak `fruit`（挂果）／`failed` oak `bare`（光秃）／`pending` sprout 苗／`cancelled` sprout + `opacity .5`／`interrupted` sprout + `opacity .5`（被重启打断待续跑）／`archived` oak bare + `opacity .4`；未知值兜底 pending。`scale` 按 kind 挑（oak 1.0／sapling 1.4／sprout 1.8），三种树显示高度都落在 14~16px。`.dot` 有两种契约：侧栏／SubThread 卡为容器型（`role="img"`＋`aria-label={status}`，内嵌 `ThreadIcon` 出图，`.status-*` 后缀只作语义钩子、不供色）；唯一例外是 `.done-line` 的 6px 供色点（`.done-line .dot.status-succeeded／failed／pending` 以状态色填底），该处不嵌图标。语义仍由外层 span 的 `role="img"` + `aria-label` 承担，SVG 一律 `aria-hidden`。**状态方块 `StatusBlock` 退到底栏专用**（backend 心跳），侧栏不再用色块。

- Branch图标 `.branch-icon`：同为容器，内嵌 `PixelBlock.GrassBlock` 草方块地块（12×9、`scale 1.2`，顶面 2 行草 + 侧面土三档噪点，色走 `--tree-px-grass*`／`--tree-px-dirt*`），CSS 不再手画文件夹。

### 3.3 Card 家族（中央流共用 `.card` 基座：panel 底＋border＋8px 圆角）

| 类 | 用法 |
|---|---|
| `.card` ＋ `.card-title` | 通用卡；标题 12px 加粗 dim 色 |
| `.dispatch-card` | SubThread 首条父指令卡：`card`＋左侧 3px accent 边＋中性 `--tree-bg-base` 底（不再用淡蓝底，避免与用户发言色带撞色） |
| `.subthread`（button） | SubThread 卡可点整行：hover 上 hover 底＋accent 边；内 `.subthread-text` 单行省略、`.subthread-kind` dim 色、`.subthread-chev` 右箭头 `›` |
| `.done-line`（button） | 终态行：同 subthread hover 规则，内 `.done-text` 占满省略 |
| `.ask-card` | ask_user 问题卡：文档流原位卡（问题＋选项钮列＋可选自由输入行），待答态加 `.ask-card-live` 左侧 3px `--tree-status-waiting` 边＋「等你决策」紫徽标；已答选中项 `.ask-option-picked` 紫底留档，作废/中断只留状态行。表单控件不像素化。侧栏「等你」徽标与收件箱「等你决策」分组同走 waiting 紫（needsUser 优先于 paused、失败红优先于紫） |

### 3.4 toolrun ＋ terminal

`.toolrun`（panel 底卡，失败加 `.failed` 使摘要变红）→ `.toolrun-head`（整行可点按钮，hover 上 hover 底）内 `.toolrun-chev`＋`.toolrun-summary`（mono 单行省略）＋`.toolrun-count`（右对齐 badge 底计数）。
`.toolrun-body` 内每个工具回合一张 `.terminal`（**恒暗面**，只走 `--tree-term-*`）：`.terminal-cmd`（`$` 符走 `.prompt` 绿，名走 `-cmd` 蓝，参数摘要走 `.cmd-args` dim 11px）→ 组内二级折叠用 `button.terminal-toggle`（复用排版，清按钮默认样式，hover 下划线）→ 全参数 `.cmd-args-full`（头部按工具取主键做人话摘要、次要字段缀后，不整贴原始 JSON；展开全量仅头部未显全且输出未含时补原文，如 `exec` 长命令、`edit`/`write` 失败；`write` 成功正文直显 `content` 原文）→ 输出 `.terminal-out`（`pre-wrap`，限高 320px 内滚）。失败整框 `.terminal.err`（红边）。

### 3.5 reasoning details

`details.reasoning-block`（panel 卡）＋ `summary.reasoning-head`（12px dim，可点）＋ `.reasoning-body`（12px secondary 色，`pre-wrap`，限高 320px 内滚）。流式中的思考增量走 `.live-ticker`＋`.live-ticker-text`（`LiveMarkdown` 内单行 ticker：`nowrap`＋省略号截断、mono 12px faint 色、无框），正文走 `.live-md`。思考块结束（provider `reasoning_done` / `reasoning_summary_done` 带全量文本）即把 ticker 换成全量 `.reasoning-block`，正文继续流；整个 assistant 落盘后仍由历史块替换兜底。

### 3.6 Dialog ／ Settings（`set-*` 命名空间）

`.dialog-mask`（fixed 遮罩 `var(--tree-mask)`）＋ `.dialog`（panel 底 10px 圆角，限宽 560px；设置页加 `.settings-dialog` 放宽到 860px）。
设置页一律 `set-*` 前缀：`.set-wrap` 容器／`.set-head`＋`.set-title`／`.set-section`（顶部分隔线，首节免线）／`.set-card` 供应商卡（`.set-card-head`＋`.set-id`＋`.set-badge-ok`／`.set-kind`／`.set-meta`）／`.set-models` 虚线顶部分隔＋`summary.set-models-sum`＋`.set-picklist` 可点选列表（`.set-pickrow`，默认行 `.is-default` 上 ok 底；行内 `button.set-pickname` mono 省略，hover 变 accent；checkbox 用 `accent-color: var(--tree-accent)`）／`.set-drawer` 内联抽屉（accent 边）／`.set-form`＋`.set-field`＋`label.set-label`＋`.set-input`（focus 时 accent 边＋focus-ring，disabled 上 disabled 底）＋`.set-hint`／`.set-tabs`＋`.set-tab`（pill，激活态 `.is-active` 淡蓝底 accent 字）／`.set-kindrow`（三列 `72px 1fr 1fr`）／`.set-error` 红字／`.set-saved` 绿字。窄屏（≤560px）抽屉全宽、kindrow／grid2 单列。2026-12-31 手动编辑整批：供应商表单即时校验（失焦/点保存后字段旁红字 + `aria-invalid`，页脚报剩余处数，Ctrl/⌘+Enter 保存）、密钥显隐与页签已填点、档案复制/上下移/高级区折叠、思考档位点选提默认、token 数可写 `128k`/`1m`；供应商列表可搜索、可复制整份、保存/删除/同步后一行成功反馈；设置导航与默认模型页有未保存脏点，默认模型无改动时保存禁用并可还原，换模型同步思考档位。打开设置默认落「通用」tab，尚无任何供应商时落「供应商」（显式 initialTab 入口优先，如引导条跳设置）。

设置布局 `set-delta-*`：`.set-delta-layout` 为左右两栏——左导航 `.set-delta-side` 宽 210px（顶部搜索 `.set-delta-search`、分组导航 `.set-delta-nav`／`.set-delta-group`／`.set-delta-item`（激活 `.is-active`）、底部 `.set-delta-foot` 放全宽关闭钮 `.set-delta-footbtn`），右主区 `.set-delta-main` 独立滚动。导航顺序：通用／供应商／默认模型／工具／MCP／归档／软件更新／关于。归档页（`settings/ArchiveSection.tsx`，归档面板自侧栏移来）：搜索 `ui.setInput` 按 Thread 标题/id 与 Branch 标题过滤，按 Branch 分组（保持 `branches` 顺序，未知 `branchId` 进兜底组，组内 `groupKids` 嵌套 SubThread）；类族 `.arch-list`／`.arch-group-head`（折叠箭头 `.arch-chev.open` 旋转 90°）／`.arch-children`（与 `.tree-children` 同口径的缩进＋引导线）／`.arch-row`（`.arch-dot` 状态树＋`.arch-title` 省略＋`.arch-parent` 父提示＋工种 `ui.badge`＋`ui.btn ui.isGhost` 取消归档钮）。≤720px 时布局折叠为单列：侧栏全宽、底边框分隔，主区在下。

焦点环：统一 2px accent 实色环；输入类走 `--tree-focus-ring`（`box-shadow: 0 0 0 2px var(--tree-accent)`），按钮类走 2px outline；底栏 `.ctx-tree-btn:focus-visible`、`.inflight-badge:focus-visible` 为 2px inset outline（`outline-offset: -2px`，见 §3.7）。

### 3.7 StatusBar（统一底栏，全宽沉底）

`footer.statusbar` 全宽（`grid-column: 1 / -1`），左信息右操作：左侧 `.status-left` 放后端状态方块（空闲只留方块不占文案，running/失败等才显文字，文字走 `.status-backend` 定宽 8em 槽位＋省略号，全文在 `title`——瞬时文案宽度若随内容变会把右侧停止钮／路径／git／容量树整排推着左右跳）＋ `.status-path` 当前Thread工作区路径（等宽小字、超长省略、悬停看全路径；点路径走 `button` 点击复制（路径常驻不消失，成功在路径旁短显「已复制」、失败显「复制失败，点击重试」后 1800ms 收起））＋ `.status-item.dim` 的 usage；右侧 `.status-right` 放 provider／model 组合 `select`（文案 `provider / model`，默认项 `provider / （默认）`）＋主题图标按钮＋设置齿轮（同尺寸 `.status-icon-btn` 28px 盒装 16px SVG：主题 ☀太阳／月亮／显示器循环浅色／深色／跟随系统，设置齿轮 SVG）。
`.status-dot`：16×16 居中容器（同 `.dot`，不设 background），内嵌 `StatusBlock`。`dotCls` 四值仍在组件内映射到七态——`ok→succeeded`／`busy→running`／`err→failed`／`off→pending`（只做展示映射，不改取值逻辑）；`.status-dot.ok／busy／err／off` 保留为语义钩子。

上下文容量树 `ContextTree`（`StatusBar.tsx`，类族 `ctx-*`）：底栏小树 `.ctx-tree`（`.ctx-tree-wrap` / `.ctx-tree-btn` / `.ctx-tree-svg` 及 `.ctx-tree-body／hi／lo／trunk*／ground／outline*`，叶色走 `--tree-px-leaf*`、地走 `--tree-px-grass`）＋百分数字 `.ctx-tree-pct`；悬停／聚焦展开 `.ctx-panel`（320px 面板：`.ctx-panel-top／bottom／line(.strong/.warn)` 与容量条 `.ctx-bars／ctx-bar-row／label／track／fill／num`）。分级染色：`.ctx-tree.warn`／`.danger` 只染叶面（body／hi／lo 及叶 outline 改状态色），树干与地面不染；`.unknown` 时整树 SVG 降透明（`opacity .45`）、百分比数字降为 `--tree-text-faint`。焦点例外：`.ctx-tree-btn:focus-visible` 为 1px inset outline。

### 3.8 PixelTree 像素树资产族（`.pixel-tree`）

`PixelTree.tsx` 出图：`kind` = `sprout` 苗（8×8）／`sapling` 小树（10×11）／`oak` 橡树（16×16），`state` = `normal`／`fruit`（冠上点 `--tree-status-warn` 挂果，果点 2×2 格，16px 下扫视可辨）／`bare`（叶子全剥、只留冠底两行残枝）。另有 `scale`（每格放大倍数）、`growth`（开生长动画）。错峰不走本组件 prop：小树林由 `TreeCursor` wrapper 以运行时内联 `--tree-delay` 逐棵递增。

- 着色：叶 3 阶绿 + 抖动噪点（`hash(x,y,seed)` 确定性）+ 左上受光 + 四邻敞口压暗轮廓；干按每行最左/最右列分亮暗（伪圆柱）。全部取 `--tree-px-*`，组件内禁裸 hex。
- 生长节拍：`.px-stem`（树干，9%）＋ `.px-b0..4`（冠 5 带，自下而上 19/34/49/64/79%），**只动 opacity、整树不缩放**。品牌位靠 `.brand-mark .tree-cursor * { animation: none }` 压成静态。
- 用法：流式光标 = `sapling` `scale=2` `growth`；空态小树林 = 混排（见下条）；静态展示（Logo／卡片／行图标）一律 `growth=false`。
- `seed` 可覆盖 kind 自带抖动种子：同 kind 多棵并排时必须换种子，否则叶子噪点完全一致、读起来是复制粘贴。
- 空态小树林（`.tree-grove`）：一轮 12 棵循环铺 33 棵，苗 : 小树 : 橡树 ≈ 5 : 4 : 3 穿插；`scale` 按各自格数挑，落点高度锁在 16~22px（橡树冠最宽、小树最高、苗最小且不高于橡树）；`--tree-delay` 逐棵 0.2s 递增；底部 `::after` 一条 2px `--tree-px-grass` 地平线（`bottom:-2px`，落在树脚之下不盖树干）。单行不换行、超宽 `overflow` 截断。
- 小尺寸策略：≤16px 的流式光标／行图标优先 `sapling`／`sprout`（细节少、糊不掉）；`oak` 在 16px 靠轮廓压暗仍读得出（侧栏行状态树即 `oak` `scale=1.0`），品牌位与空态放到 19~24px 让树冠舒展。
- `fruit`／`bare` 现由 `ThreadIcon` 消费（侧栏行状态树：`succeeded` 挂果，`failed`／`archived` 光秃）。
- 品牌行底部 2px 草色地线（像素分隔）、流标题下同款地线、无 Thread 空态整行小树林——像素语言按 §1 边界进入品牌/分隔/空态。品牌位（`.brand-mark`）= `PixelTree` `oak` `scale=1.5` **静态**（`growth` 默认关）；`TreeCursor` 只属于流式光标，不进品牌位，所以 CSS 不再需要通配压制动画。

### 3.9 现行类目补登（msg-nav／compact／codemode／slash）

- 批注：标题行「批注 N」入口（N=未解决数，无未解决不显示）开右侧抽屉（`CommentsDrawer`，fixed 贴右全高、遮罩/Esc 关闭），只显未解决批注（引用片段+正文+时间），点击定位原文高亮，抽屉内可编辑/已解决/删除；边注栏（CommentsRail）与抽屉同口径只显未解决且锚在当前分页/DOM 的卡片（已解决/锚不在当前页的不堆叠进视口，点源文高亮设 active 后单卡显形可重新打开；引线只画 active 一条）。段恒渲染不卸载，离屏裁剪走 `.seg` 的 `content-visibility:auto` + `contain-intrinsic-size:auto 240px`（旧段窗口化卸载已退役，长历史靠数据分页只加载最近 15 轮、向上滚动懒加载）。
- `.msg-nav`（右侧用户消息目录）两态：默认态为 28px 窄轨只露小横条（`.msg-nav-item`＋`.msg-nav-bar`，激活项横条 accent 色加宽）；hover／`:focus-within` 展开为 220–280px 面板（panel 底＋边框＋14px 圆角＋大影环），此时才显 `.msg-nav-label` 文字、激活项标签走 accent。≤1100px 整体隐藏（`@media (max-width: 1100px)`）。常态贴容器右缘（`right-0`，横条贴齐右缘；≥1500px 面板开时按 `--panel-track` 让位），细轨自身滚动条隐藏（styles.css `.msg-nav`），焦点环内缩；可用竖向带按流尾余量（尾输入块高 + 块底留白）留白（带 = 视口顶..视口底-余量，与滚动无关，目录不随滚动移动、也不压尾输入）；当前项按阅读线（滚区视口上 1/3）判定，跳转落点同口径。
- compact 两套：流式 `.compact-progress`（`.live-plain` 内，淡蓝底／边：`.compact-head`＋6px accent `.compact-dot`＋`.compact-body`）；历史 `.compact-history`（虚线边卡：`.compact-history-head`（`.compact-history-dot／summary／chev`）＋`.compact-history-body／snapshot／path`）。
- `codemode-*` 专区（toolrun 内 codemode 工具展开正文，code 与 output 上下分区、容器复用 terminal 暗面 token）：`.codemode-code-wrap`（边框暗面）＋顶部 `.codemode-label`（js 角标）＋`.codemode-code`（term-fg 等宽 12px，限高 240px 内滚）。
- `slash-*` 菜单（尾输入 `/ ` 命令）：`.slash-popover` 定位容器（锚编辑行，默认上方；空间不足且下方更宽时 `.is-below` 翻到编辑行下方，悬停条随之到菜单下方，菜单限高由 `TailInput` 按所在侧可用空间量测下发；落位在打开瞬间定死、整段会话不翻转（仅限高跟随），关面板才解除）＋`.slash-hover-tip` 悬停提示＋`.slash-menu` 菜单面；`.slash-item`（文字 `var(--tree-text-primary)`，`.is-active` 淡蓝底，内 `code` 等宽、`.slash-desc` dim 省略）；未补全残影 `.slash-inline-ghost`（`-suffix`／`-desc`）。

## 4. 页面规范（三段式）

`.app { grid-template-columns: 260px 1fr; grid-template-rows: 1fr 36px; height: 100vh }`：

- **侧栏 260px**（`.sidebar`，只占首行 `grid-row: 1`；右缘 9px 拖拽把手改宽 180–480px，落盘 `tree.sidebarWidth`，双击回 260）：自上而下 = 顶部 `.brand-row`（Logo 静态小树＋`tree` 字标（22px）＋右侧设置齿轮／搜索／收起，DeepSeek 式；搜索按标题过滤已加载 Branch／Thread，`Esc` 关；收起只留 48px 图标轨，点 Logo 展开）→ `.sidebar-new`（竖排两钮按频率排：上幽灵风 `.new-branch-btn` 新建 Branch，走 BranchDialog 标题＋目录选择，空目录即临时Thread；下全宽按钮 `.new-dialog-btn` 新建 Thread，与 `.btn-primary` 同口径主行动样式——accent 底、反白字、`--tree-radius-md` 圆角、SVG plus 图标，2026-12-30 由旧灰底方角次要样式有意改为此、旧选择作废；2026-12-31 两钮换位，高频的 Thread 放下方贴近鼠标常停的树区，低频 Branch 退上方）→ `.tree` 森林文件树（**侧栏唯一的 `flex:1` 滚动区**；顶部 `.branches-head` Branches 汇总行可整体折叠（视图偏好落 `tree.branchesCollapsed`，搜索时强制展开），汇总行与每个 Branch 行右侧带状态计数 `.status-counts`（绿点=运行中顶层 Thread 数、黄点=等你决策数，数据来自 `GET /api/dash` 全量聚合，Branch 折叠也看得见谁在跑）；Branch 根节点：折叠箭头＋草方块 `GrassBlock`＋标题＋状态计数＋Thread 计数，hover 出 `+` 在此Branch建 Thread，空Branch 行内给新建入口；多Branch并存、节点独立开合（展开 A 不收起 B、不碰主视图选中），首次展开懒加载该Branch；其下 `.tree-children` 挂 Thread→SubThread，子级每层左缩 16px、引导竖线对准父级 chevron 中心；Thread 行无 `+` 开子入口，开子只走 agent 的 spawn 工具调用，历史展示卡保留；归档面板已搬去设置「归档」页，侧栏不再有归档分区）→ 固定底部 dock `.sidebar-dock`（`flex-shrink:0`、顶部 1px 分隔线、限高 62% 自滚动不挤死树区）：① 收件箱 chip（`.inbox-chip` 两档：纯完成未读 accent 软底、含失败才 danger 红；未读点同口径；`.inbox-popover` 向上开——`bottom: calc(100% + space-1)`＋`popover-up-in`，贴着 chip 上沿、不挤树的高度），② Super Tree dash card `.dash-card` 沉底（accent 软底＋顶部草线；头 `.dash-head` 点进总管对话，橡树 `scale 2.8`、`.super-name` 17px／`.super-sub` 12px，状态点等你紫／失败红／未读 accent／running 苔绿呼吸；三格大数字 `.dash-stats` 运行中苔绿／等你决策 waiting 紫（有待答时格底 waiting 软底）／收件箱 accent 点开 popover；运行中列表只列顶层 Thread（SubThread 折进父标 `+N子`、带运行时长、点标题跳转，上限 6 行），等你决策列表点跳转（上限 4 行）；底部 `.dash-today` 今日完成/失败/用量。数据 `GET /api/dash` 后端全量聚合，SSE 驱动防抖刷新＋30s 兜底轮询）。收起态（`.app.collapsed`）只留 48px `.sidebar-rail` 图标轨，自上而下＝Logo、新建、收件箱（`.rail-inbox-count` 角标）、设置齿轮（更新红点）、运行红点，Super Tree 图标钮（`.rail-super-slot` `margin-top:auto` 沉底、`.rail-super.rail-super` 36px 盒内 `scale 2` 树）永远在左下角。空库（无 Branch）侧栏与中央同时给空态引导新建 Branch。
- **中央单文档**（`.main`）：顶部 `.main-tabs` 主视图切换（Thread＝对话单文档／Git＝crossh 风格 Git 视图，页签带 `+n −m` 徽标／终端＝Thread工作区 PTY shell，走 xterm.js）→ 内容区。Thread 视图：`.scroll` 滚动区 → `.stream`（`max-width: 860px`，全宽左对齐无气泡）。块顺序：`h1.stream-title` → `.user-quote` 引用（左 3px 竖线）→ `.md-body` markdown（`pre` 走 code 块底，行内 `code` 走 inline 底，`a` 走 accent）→ `.toolrun`／`.reasoning-block`／`.subthread`／`.dispatch-card`／`.done-line` → 流式 `.live-plain`（去卡片化缀尾，工作期间恒在场 `.tree-grove` 一整行小树林，不随正文到达切换，上限一行、逐棵冒头）＋ `.grove-motto` 格言轮播 → 尾部 `.tail-input`（流最后一个可编辑段落，无边框无底色非 composer 卡，`min-height 96px＋padding-bottom 40vh` 吃掉剩余空间）。Git 视图（`components/git/gitUi.ts`，`.gv` 占满主视图剩余高度，不套 `.scroll`）：顶部 `.gv-tabs` 六个子页（更改／历史／分支／暂存／远端／工作树）→ `.gv-body` 当前子页（更改与历史为左列表右详情双栏，栏宽可拖拽 260–720px、默认 420px；<900px 单列且详情带返回钮）→ 底部 `.gv-status`（分支／短 hash／计数／`+n −m` + 拉取·推送·刷新·折行图标钮）。行配色全用 `--tree-*` token，加删行文字复用 `.git-add`/`.git-del`。终端视图：`.terminal-area`（占满内容区，恒暗面）＋ `.terminal-pane`（xterm 宿主 + 退出态「重开」）；切到别的 Tab 只隐藏、连接与 shell 保活。终端 WS 只接受本机 + 同源升级（跨站 `Sec-Fetch-Site`、异 `Origin`、非 loopback 远端一律 403）。
- **统一底栏 36px**（`.statusbar`，`grid-column: 1 / -1` 全宽沉底，左 `.status-left` 状态、右 `.status-right` 配置）。

四态：**空态**（`.stream-empty`／`.empty` 14px、`.set-empty`，dim 色占位文案）；**离线**（StatusBar 下拉只留 `—` 占位且 `disabled`，backend 显示离线文案）；**运行中**（流尾 `.live-plain`＋`.tree-cursor`，backend 非空闲态显示）；**归档态**（行 `.is-archived` 降透明，状态方块 archived 空心框压暗）。

## 5. 双模式规则

1. 三态切换：`document.documentElement.dataset.theme = light／dark`，跟随系统则**删属性**（`StatusBar.tsx` `applyTheme`）。
2. 持久化：`localStorage` key 为 `tree.theme`（`THEME_KEY`），非法值回落 `system`；写失败只影响下次，不拦本次切换。
3. 无值回落：无 `data-theme` 时 `tokens.css` 底部 `prefers-color-scheme: dark` 块接管，无需 JS 监听系统变化。
4. 首屏防闪：`main.tsx` 在首帧渲染前同步调 `initTheme()`（读缓存即设 `dataset`），import 顺序固定 `vendor.css`（层序声明）→ `tokens.css` → `styles.css`（基座；全部类为 Tailwind 工具类/域常量，由组件 import）。
5. 终端恒暗面：`.terminal` 的底／文／边框只用 `--tree-term-*`，深浅两模式色值相同；内嵌代码高亮的 `--tree-code-*` 在该作用域重绑到 `--tree-code-dark-*`（同一份深底档值），同样两模式同值，截图断言时不做双份快照。
6. AA 对照：正文 primary 两模式对比均 ＞10:1；`.btn-primary` 反白字取面板色；浅色 `--tree-text-dim` `#5f5f5f`（白底 6.39:1）与 `--tree-text-faint` `#6b6b6b`（5.33:1）已达 AA，`--tree-accent` `#2563d9` 在淡蓝软底上 ≥4.5:1，`--tree-status-ok` `#157030` 在 `#e6f4ea` 上 ≥4.5:1；`prefers-reduced-motion` 下全局关动效。

## 6. 用量示例与校验

```tsx
// main.tsx：顺序不可换（vendor 层序先、tokens 先、styles.css 基座后）；组件样式一律 Tailwind 工具类/域常量
import "./styles/vendor.css";
import "./styles/tokens.css";
import "./styles.css";
```

```css
/* 新增组件：只许 var(--tree-*)，禁裸 hex、禁自建色值 */
.my-box {
  background: var(--tree-bg-panel);
  border: 1px solid var(--tree-border);
  border-radius: var(--tree-radius-lg);
  padding: var(--tree-space-3);
  color: var(--tree-text-primary);
}
```

```bash
# 校验：`bun run lint` 里的 node scripts/check-css.mjs 已固化全部口径（零依赖只读）：
#   - 未定义 --tree-* 变量引用 = ERROR（fallback 不豁免）
#   - 裸 hex 颜色（tokens.css 之外）= ERROR（mask-image 行豁免）
#   - !important = WARN（prefers-reduced-motion 块内免）
#   - 全局 CSS 类双向 + *.module.css 导出键双向（定义无引用 / 引用无定义）= WARN
#   - className 模板静态段里的裸花括号（漏写 $ 插值）= WARN
# bun test：bunfig.toml 预加载 scripts/bun-css-modules.ts，把 *.module.css 映射成「驼峰键→原 kebab 名」供断言（构建才哈希）
# 需要手查时：
rg -n '#[0-9a-fA-F]{3,8}\b' src/styles.css src/styles/*.css src/**/*.module.css  # 期望仅 mask-image 行
rg -n '!\s*important' src/styles.css src/styles/*.css src/**/*.module.css  # 期望仅 reduced-motion 块
```

## 7. 本轮延后项

- 图标系统统一：行内 SVG 图标（`TrashIcon`／`ArchiveIcon` 等手写路径）与状态图元（`ThreadIcon`／`StatusBlock`）尚未收敛为同一套图标接口，本轮不动。
- 尺度外间距裸值：除 `--tree-space-*` 外的裸值间距／圆角（见 §2.6 例外清单）只登记不迁移，后续按类族分批收敛。
- 深色 token 双写结构：`html[data-theme="dark"]` 与 `prefers-color-scheme` 回落块双写同一套深色值，本轮保留双写不重构（`light-dark()` 需要确认壳的 WebView 版本，暂不换）。
- 断点已收敛三档（2026-12-31）：窄屏 ≤720（原 560/768 并入，JS matchMedia 同步）、中屏 ≤1100（原 899 并入，Git 单列与 msg-nav 同档）、宽屏 ≥1500（1499 为其互补）。图标 viewBox 仍两套（16/24）由目录自带、调用点透传 strokeWidth——文本符号（›/⌄/✓/＋）已全换 SVG 图标；viewBox 物理统一牵动全站粗细，继续延后。

## 8. 样式组织规矩（分层 · 归属 · 原始件）

借鉴 pi roam（`../pi/apps/roam/docs/page.md` "The look"）的精简版，**三层分工，每层只归一个负责人**：

| 层 | 谁负责 | 位置 | 规则 |
|---|---|---|---|
| 色卡／尺子（token） | 品牌自持，唯一真相 | `styles/tokens.css` | 组件只许 `var(--tree-*)`；裸 hex 由 `check-css` 拦（ERROR）；新增值先加 token |
| 重置与第三方（底层） | 浏览器归一化 + 库自带 CSS | `styles/reset.css`、`styles/vendor.css` | 全部进 `@layer reset, vendor`；第三方 CSS 只在这里 `@import ... layer(vendor)`，组件里不裸 `import "xxx.css"` |
| 树自己的样式（顶层） | 各组件／各域 | `styles.css`（基座 body/@property）、Tailwind 工具类 + 域类常量（全部类） | utilities 进 `@layer utilities`；同属性冲突不靠生成顺序，状态类用条件叠加或完整串，级联钉死处才用 `!` 后缀 |

- **层序**：`@layer reset, vendor;` 在 `vendor.css` 首行声明（越前越弱）。`main.tsx` 把 `vendor.css` 放第一个 import；之后 `tokens.css` → `styles.css`（基座）→ `styles/tailwind.css`（theme+utilities，`@theme inline` 把 `--tree-*` 映射为主题，不引 preflight）。
- **归属（域常量）**：跨组件共享的样式归域常量文件：`components/primitives.tsx` 的 `ui`（按钮三态／badge／icon-btn／card／dialog／set-* kit 原语）、`components/shellClasses.ts`（壳层）、`components/streamClasses.ts`（流／编辑器）、`components/git/gitUi.ts`；单组件样式直接内联工具类（如 CommentsRail、FilesPane、settings 各页）。新增类先查已有基座（`ui.btn*`、`ui.badge`、`ui.dialog`、`ui.set*`）是否已有。
- **样式就近归属（Tailwind，全量迁移完成）**：2027-01-01 九个 `*.module.css`（2039 行）已全部迁为 Tailwind 工具类并删除，剩余 module CSS 0 行。域常量键名沿用旧 CSS Module 驼峰键，值首词保留原 kebab 标记类（无样式，只作 DOM 查询钩子与上下文变体锚点）。上下文规则用 arbitrary variant（`[&.active]:`、`[.tree-row:hover_&]:`、`[&_p]:` 等）；第三方类（`.ProseMirror`、`.tiptap`、`.xterm`、`.katex-*`）用 `[&_.tiptap]:` 式后代变体；keyframes 与 `::highlight` 全局规则在 `styles/tailwind.css` 末尾。`check-css` 校验未定义 `--tree-*`、裸 hex 与工具类白名单。
- **原始件优先**：能复用已有原始件（按钮三态、badge、弹窗、设置行）就不新写一份；同一种件只留一个实现（图标系统统一是 §7 的待办）。
- **改样式前的三问**：① 这个值从哪来？→ 先查 `tokens.css`，没有再**加 token** 并映射进 `tailwind.css` 主题；② 这段样式归谁？→ 内联工具类或它服务的域常量文件，不往“大文件”里塞；③ 这个原始件是不是已经有了？→ 先搜再写。
