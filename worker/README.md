# worker —— TreeAgent 官网 + 在线更新通道（单一 Cloudflare Worker）

`tree.xcrong.me` 的官网静态站、在线更新清单、产物/工具镜像与安装脚本入口，全部由这一个
Worker（名字 `tree-edge`）承载：静态文件在 `public/`，动态路由在 `src/index.js`。

原本拆成 `workers/tree-update`（更新清单/镜像）与 `workers/web`（官网 assets-only）两个 Worker，
合并后只剩一个域名、一套配置与一条自动部署：官网与更新通道同域，安装命令更短
（`https://tree.xcrong.me/install.sh`），以后需要线上依赖的能力（如配置同步 `/api/*`）也直接加在
这里——assets-only Worker 放不了脚本，早晚要合。

## 路由

静态资产（`public/`）命中时由 Cloudflare assets 直接返回，**不运行 Worker 脚本**、
不占 Worker 调用配额。只有未命中资产的请求才进 `src/index.js`，脚本只接管下面这些更新路由，
其余一律 `env.ASSETS.fetch(request)` 交回静态站（`notFoundHandling: 404-page` 给出 404 页）：

| 路径 | 作用 |
| --- | --- |
| `/latest` | 把 GitHub `releases/latest` 裁成 updater 需要的子集，资产 URL 改写成同域 `/download/<tag>/<asset>` |
| `/download/<tag>/<asset>` | 白名单资产名后流式透传 GitHub release 下载（不缓冲）；`<tag>` 支持 `latest` 别名 |
| `/tools/<tool>/<tag>/<asset>` | 受管搜索工具 `fd` / `rg` / `ast-grep` 的 release 资产镜像：仓库固定 + tag 与资产名白名单（`TOOLS`），白名单外 404；Go 侧默认先打它再回退 GitHub |
| `/install.sh`（别名 `/install`） | 透传仓库 main 分支的 `scripts/install.sh` 原文 |
| `/install.ps1` | 透传仓库 main 分支的 `scripts/install.ps1` 原文 |
| `/healthz` | 存活探针，回 `ok` |
| 其余路径 | `env.ASSETS.fetch`：`public/` 里的静态站文件（`/`、`/app.js`、`/styles.css`、`/brand/*`、`/screenshots/*`、favicon…），未命中给 `public/404.html` + 404 |

只有 `GET` / `HEAD`（更新路由；其余方法 405）；白名单外路径 404（防止变成开放代理）。

## 文件

- `cloudflare.config.ts` —— Worker 名 `tree-edge`、`entrypoint`、`domains`、`cache.enabled`、
  `assets` 路由行为（`htmlHandling: auto-trailing-slash`、`notFoundHandling: 404-page`、
  `runWorkerFirst: false`）、`env`（`ASSETS: bindings.assets()` + `GITHUB_TOKEN` secret）。
- `wrangler.config.ts` —— cf 项目的「工具链配置」，只放 wrangler 专属项：
  `assetsDirectory: "./public"`。`cloudflare.config.ts` 的 `worker.assets` 没有 `directory` 字段，
  静态资产源目录由这里合并进去；缺了它 `cf build` 会报 `assets property ... missing directory`。
- `src/index.js` —— 更新路由脚本（见上表）。
- `public/` —— 官网单页（中英双份静态内容，`app.js` 按偏好 / 浏览器语言显隐）、浅/深双主题
  `styles.css`（tokens 档位，品牌色苔绿 `#4c7a57` / `#82b28d`）、`brand/`（logo 与
  `brand/states/*.svg` 状态对照表 4 棵像素树，由 `web/src/components/PixelTree.tsx` 的网格与
  明暗规则生成）、`screenshots/`（复制自 `docs/screenshots/`）、favicon / icon /
  `site.webmanifest`（复制自 `web/public/`）、`404.html`。
- `tsconfig.json` / `package.json` / `bun.lock` —— 一份脚手架（`cf` + `typescript` + `wrangler`，
  依赖用 bun 装）。

文案与图形遵循根 `BRAND.md`：产品名 TreeAgent、命令 `ta`、品牌句 `World is a Tree.`、苔绿主色、
状态对照表。改 `web/public` 或 `docs/screenshots` 的对应资产后记得同步复制到 `public/`；
改品牌文案先改 `BRAND.md`。

## 配置与缓存约定

- `cache.enabled` 开 Workers Cache：脚本返回且带 `Cache-Control` 的响应在边缘直接回，命中时不跑
  Worker、不再打 GitHub（匿名 API 配额 60 次/小时/IP 会被共享出口打爆，所以 `/latest` 带
  `GITHUB_TOKEN` 的 `Authorization` 头）。TTL：清单 10 分钟、脚本 5 分钟、带 tag 资产 1 天
  （不可变）、latest 资产 5 分钟。
- 清单/下载/脚本上游失败一律**不带** `Cache-Control`，避免把错误缓存住；以后加 `/api/*`
  这类在线能力必须 `Cache-Control: no-store`（或干脆不设 `Cache-Control`），不然会被 Workers Cache
  缓存住。
- 缓存命中时不跑脚本，所以改响应头逻辑要么换 URL 要么等 TTL 过期。
- 官网和下载/更新共用 `tree.xcrong.me`：以后给官网加 WAF / Rate limiting / Bot Fight / Cache
  Rules 时，记得豁免 `/download/*`、`/tools/*`、`/latest`，否则会把自动更新一起挡住。
- `GITHUB_TOKEN`：GitHub API 用。**值不在配置里**，单独设置：
  `cf workers secrets update GITHUB_TOKEN --worker tree-edge --type secret_text --text <token>`
  （首次建 Worker 也可以 `cf deploy --secrets-file <file>`，文件里一行 `GITHUB_TOKEN=...`）。
  换 token 后要重新 deploy 才会进新版本。
- `domains` 里过渡期保留了旧域名 `update.tree.xcrong.me`：已发布二进制的清单/工具镜像默认常量还指它
  （`internal/updater/release.go`、`internal/tools/toolsmanager.go`），等用户自动更新过一轮后把
  `update.tree.xcrong.me` 从 `domains` 里删掉并 `cf deploy` 即彻底收成一个域名。
- 资产白名单 `isAllowedDownloadAsset`（`CLI_ASSET_RE` / `DESKTOP_ASSET_RE`）、工具白名单 `TOOLS` 与脚本
  映射 `SCRIPTS` 在 `src/index.js` 顶部，加资产/工具/脚本要同步改（`TOOLS` 的仓库、tag、资产名须与
  `internal/tools/toolsmanager.go` 的 `managedToolSpecs` 一致）。

## 常用命令

在 `worker/` 下（依赖用 bun 装）：

```sh
bun install
cf build             # 构建输出写到 .cloudflare/（Wrangler 委托，输出 Build Output）
cf deploy --dry-run  # 只构建+校验，不上传
cf deploy            # 真实部署（换版本；推送前先确认）
bun run cf-typegen   # 由 cloudflare.config.ts 生成 .cloudflare/types（推导 env 类型）
bun test             # 白名单等纯函数的回归测试（src/*.test.js）
```

需要 `cf` CLI（`cf auth login` 一次性授权）与 `bun`。`cf build` 输出 `Delegating to Wrangler` 属
正常（纯 JS 无构建，走 wrangler 这个 legacy 委托，不必上 vite）。

## 自动部署（Workers Builds）

已通过 `cf builds` 绑到 GitHub `xcrong/tree` 的 `main`，推送 `worker/**` 下的改动自动构建部署：

- **Script tag** 是 Worker 的 tag（不变量 ID）`97311ede76214017a6d5a0d166c7e65c`，不是名字
  `tree-edge`——`cf builds` 所有 `<worker>` 参数都要传 tag，传名字会建出一个查不到 Worker 的
  幽灵配置，构建直接 cancelled。
- **Root directory** `worker`；path includes `worker/**`；build `bun install && bun run build`；
  deploy `bunx cf deploy --prebuilt`；previews 关闭。
- 复用账号已有的 build token `tree-update build token`（`11eee5bb-5f68-4ac5-b21f-d7651e27335d`）。
- Script tag 生成方式：Worker 首次建出来时分配，`cf workers get tree-edge` 的 `id` 字段就是。

查看与手动触发（`TAG=97311ede76214017a6d5a0d166c7e65c`）：

```sh
cf builds workers get $TAG          # 构建配置
cf builds list --worker $TAG        # 构建记录
cf builds logs <build-uuid>         # 构建日志
cf builds create $TAG --branch main # 手动触发一次生产构建
```
