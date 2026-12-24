# tree-web —— TreeAgent 官网

`https://tree.xcrong.me` 的静态站点，assets-only Worker（没有 Worker 脚本，全部文件在 `public/`）。
文案与图形遵循根 `BRAND.md`：产品名 TreeAgent、命令 `ta`、品牌句 `World is a Tree.`、苔绿主色、状态对照表。

## 文件

- `public/index.html` —— 单页官网，中英双份静态内容（`data-lang="zh" / "en"`），`app.js` 按偏好 / 浏览器语言显隐。
- `public/styles.css` —— 浅/深双主题（tokens 档位），品牌色苔绿 `#4c7a57` / `#82b28d`。
- `public/brand/` —— 从 `web/public/brand/` 复制的 logo 与社交预览；`brand/states/*.svg` 是状态对照表的
  4 棵像素树（pending 幼苗 / running 生长小树 / succeeded 挂果橡树 / failed 光秃橡树），由
  `web/src/components/PixelTree.tsx` 的网格与明暗规则生成。
- `public/screenshots/` —— 复制自 `docs/screenshots/`（`ui-light.png` / `ui-dark.png`）。
- favicon / apple-touch-icon / icon / `site.webmanifest` 复制自 `web/public/`。
- `cloudflare.config.ts` —— Worker 名 `tree-web`、自定义域名 `tree.xcrong.me`、`notFoundHandling: 404-page`。

改 `web/public` 或 `docs/screenshots` 的对应资产后，记得同步复制到这里；改品牌文案先改 `BRAND.md`。

## 部署

```sh
cd workers/web
bun install
bun run deploy:dry   # cf deploy ./public --dry-run
bun run deploy       # cf deploy ./public（assets-only：跳过构建，直接传静态资产）
```

`cf deploy ./public` 会读取同目录的 `cloudflare.config.ts` 拿 Worker 名、域名与静态资产路由设置。

## 自动部署（Workers Builds）

已通过 `cf builds` 绑到 GitHub `xcrong/tree` 的 `main`，**只监听 `workers/web/**`**：

- Root directory `workers/web`；build `bun install`；deploy `bunx cf deploy ./public`；previews 关闭。
- Script tag 是 Worker 的 tag `ba470d90060f44c7a0ad63d61bcfe67d`（`cf builds` 的 `<worker>` 参数传 tag，不是名字）。
- 复用账号已有的 build token `tree-update build token`（`11eee5bb-5f68-4ac5-b21f-d7651e27335d`）。
