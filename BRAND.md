# TreeAgent 品牌规范（BRAND）

> 范围：对外品牌文案、命名、语气与视觉资产指针。UI token 与组件规范在 `web/DESIGN_SYSTEM.md`。
> 本文件是品牌文案的唯一真源：README 首屏、GitHub description、页面 title、CLI 文案、changelog 都按这里派生——改对外文案先改本文件。

## 1. 命名

| 场景 | 写法 |
|---|---|
| 正式产品名 | **TreeAgent**（不写 treeagent / Tree Agent） |
| 字标 / 配置与数据路径 | **tree**（`~/.config/tree/`、`~/.local/share/tree/`） |
| 命令 / 二进制 | **ta**（`ta web`、`ta tray`、`ta open`；避开系统自带的 `tree` 命令。release 资产名与源码目录仍叫 `tree-<os>-<arch>` / `cmd/tree`） |
| 英文 descriptor | `self-hosted, browser-based coding agent harness` |
| 中文 descriptor | 自托管、浏览器里的编码 Agent 调度台 |
| 三层术语 | `Branch → Thread → SubThread` 专名不译；工具名 `spawn` / `codemode` / `steer` / `exec` 原样 |

## 2. 定位一句话

- 中文：TreeAgent（`ta`）是一个自托管、跑在浏览器里的编码 Agent 调度台：用 Branch → Thread → SubThread 三层结构派活，像素树的形态即状态，单二进制自带工具与模型接入。
- English: TreeAgent (`ta`) is a self-hosted, browser-based coding agent harness: Branch → Thread → SubThread delegation, pixel trees whose shape is the state, and a single binary with fully automatic local tools.
- 短版（GitHub description）：`TreeAgent (ta): self-hosted browser coding agent harness. World is a Tree.`

## 3. 品牌句

主句：**World is a Tree.**（中文释义：世界是一棵树）

- 品牌句是氛围句，不承载功能承诺；对外与 descriptor 成对出现（`World is a Tree.` + `self-hosted, browser-based coding agent harness`），不单独当产品说明。
- 产品机制仍要用事实说清：`Branch → Thread → SubThread` 三层委派、形态即状态（`web/src/components/ThreadIcon.tsx`：running 生长小树 / succeeded 挂果橡树 / failed 光秃橡树 / pending 幼苗）。
- 轮换副句（场景化，不替代主句）：一棵树，一层层派活 / One tree, delegated layer by layer.
- 「形态即状态」对外出现时至少配一次状态对照表，不要孤立使用。

## 4. 语气与禁用词

- 中文优先：界面、CLI 帮助与错误、changelog、AGENTS.md 全中文；根 `README.md` 英文。
- 写机制 + 边界，不写形容词；每条特性交代限制与代价（范本：`README.md` 的 `--allow-remote` 警告）。
- 安全口径三件连写，不省略：默认只监听本机 loopback、无鉴权、`--allow-remote` 显式开启；工具全自动放行、无审批、无路径沙箱，以 OS 权限为准。
- 幽默只在装饰位（`web/src/components/GroveMotto.tsx`、空态树林），不进错误提示、安全警告、两步确认、配置说明。
- 禁用词：`Viva`、`agent harness for coding agents`（同义反复）、`treeagent` / `Tree Agent` 混写；不加限定的「全自动 / 自主完成 / 安全沙箱 / 无限并行 / 开箱即用」。
- 许可：MIT（根 `LICENSE`）；对外可用「开源 / open source（MIT）」表述。

## 5. 视觉真源

- 图形：像素树资产族 `web/src/components/PixelTree.tsx`（sprout/sapling/oak）。品牌标由同一网格派生：`oak-brand`（16×16、去抖动、粗干）+ 5×7 像素小写 `tree` 字标。
- 生成链：`scripts/brand-grid.mjs`（唯一 16×16 oak-brand 网格、23×7 字标、浅/深/单色表与 App Icon 裁剪参数；纯 Node stdlib）→ `scripts/gen-brand.mjs`（SVG）、`scripts/gen-icons.mjs`（PNG/ICO/webmanifest/托盘 PNG）、`scripts/gen-social.mjs`（1280×640 预览 SVG+PNG）、`scripts/gen-winsyso.go`（`//go:build ignore`，纯 Go stdlib，从 `brand-grid.mjs` 读网格生成 Windows `.rsrc`）；产物提交在 `web/public/brand/`、`web/public/`、`cmd/tree/`，改网格只能改生成器后重生成。
- 色：品牌主色 = 苔绿 `#4c7a57` / `#82b28d`（logo、README、social preview 等品牌场景，不用树蓝）；树蓝 `--tree-accent` 只作 UI 行动色。UI 色值一律 `var(--tree-*)`，真源 `web/src/styles/tokens.css`，用法见 `web/DESIGN_SYSTEM.md`。
- 图标：`web/public/brand/{oak-brand,oak-brand-dark,oak-brand-mono,oak-brand-mono-dark}.svg`、`{wordmark,wordmark-dark}.svg`、`logo-horizontal{,-dark,-mono,-mono-dark}.svg`、`logo-stacked{,-dark,-mono,-mono-dark}.svg`；`web/public/{favicon-16,favicon-32}.png`、`apple-touch-icon.png`（180，不透明底，整数倍 11 + 2px 边）、`icon-192.png`、`icon-512.png`、`favicon.ico`（16+32）、`site.webmanifest`；`web/public/favicon.svg` 是保持原几何的 SVG favicon，`web/index.html` 同时保留 SVG link 并追加 32 PNG / apple-touch-icon / manifest。托盘 `cmd/tree/trayicon.png` 为 oak-brand 冠部 rows 0..11 × cols 2..13（5× 最近邻 → 60×60 居中 64×64 透明底，保 22pt 可读）；Windows 资源 `cmd/tree/icon_windows_amd64.syso`（RT_ICON 16/32/48/256 DIB + RT_GROUP_ICON，Windows 构建自动链入）。
- 方形 App Icon：`#0e1310` 底 + 亮色 oak，16×16 网格按 `size/16` 整数倍最近邻导出（16/32/48/64/128/192/256/512）；180 非 16 整数倍，取 11×（176）+ 2px 同色墨边，绝不小数缩放。
- Logo 规范：横排 lockup 为主（`viewBox 0 0 102 48`，u=2），竖排 `0 0 62 70`；四周安全边距 4u；最小尺寸 u=2（字标最小 u=2，禁止 u=1）；不改网格比例、不加渐变/阴影/圆角容器；浅色版字标用木三档、字形内左亮右暗（col0=H `#ab875d`、col1-3=W `#97754b`、col4=L `#7d5f3f`，与树干同光影、非单一平色）；三档对纸 `#fafafa` / 墨 `#0e1310` 均 ≥ 3:1（H 3.2/5.6、W 4.1/4.4、L 5.6/3.2），可叠任意底（README 无底色也清晰）；纯墨/纯纸场景用 mono 版。
- 社交预览：1280×640，`web/public/brand/social-preview.png`（SVG 源同目录，标签句 = §3 品牌句 + descriptor），只能在 GitHub 仓库网页手动上传。
- README badge：`web/public/brand/badges/` 本地 SVG（go 1.27+ / bun web ui / single binary / license MIT），不引 shields.io 外链。
- README 截图：`docs/screenshots/`（`ui-light.png` / `ui-dark.png`，2880×1920 ＝ 逻辑 1440×960 的 2× 超采样；纯代码绘制，不是真实界面截图：`node scripts/gen-readme-shots.mjs` 按 `tokens.css` 双主题 token 与 `brand-grid.mjs`／`PixelTree.tsx` 像素资产画出侧栏森林、Thread 文档、SubThread/toolrun 卡与底栏，示意内容恒定不含真实工作区）。

## 6. 版本与准确披露

- 版本号唯一真源：根 `VERSION` + `internal/version/version.go`；界面/托盘展示读 `version.Product` / `version.Version`，禁止硬编码。

## 7. 变更流程

- 改对外文案/命名/descriptor → 先改本文件，再同步派生物：`README.md` 首屏、GitHub description、`web/index.html` title、`cmd/tree/cli.go` Short。
- 新增图形复用像素树网格或 `web/src/components/icons.tsx`；新增颜色只用 `var(--tree-*)`。
- 用户可见改动 commit body 带 `Release-Note: 一句话`；发版按 `.agents/skills/release/SKILL.md`。
