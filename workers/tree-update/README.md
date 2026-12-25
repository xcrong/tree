# tree-update Worker

tree 的更新清单、安装脚本与产物下载镜像，跑在 Cloudflare Workers 上，域名 `update.tree.xcrong.me`。
用途是把 GitHub 直连变成同域边缘缓存，一行安装和自动更新快且稳，失败时调用方（`cmd/tree/updater.go`、
`scripts/install.sh` / `install.ps1`）自动回退 GitHub 直连。

## 路由

| 路径 | 作用 |
| --- | --- |
| `/latest` | 把 GitHub `releases/latest` 裁成 updater 需要的子集，资产 URL 改写成同域 `/download/<tag>/<asset>` |
| `/download/<tag>/<asset>` | 白名单资产名后流式透传 GitHub release 下载（不缓冲）；`<tag>` 支持 `latest` 别名 |
| `/tools/<tool>/<tag>/<asset>` | 受管搜索工具 `fd` / `rg` / `ast-grep` 的 release 资产镜像：仓库固定 + tag 与资产名白名单（`TOOLS`），白名单外 404；Go 侧默认先打它再回退 GitHub |
| `/install.sh`（别名 `/install`） | 透传仓库 main 分支的 `scripts/install.sh` 原文 |
| `/install.ps1` | 透传仓库 main 分支的 `scripts/install.ps1` 原文 |
| `/healthz` | 存活探针，回 `ok` |

只有 `GET` / `HEAD`，其余 405；白名单外路径 404（防止变成开放代理）。

## 配置

- `cloudflare.config.ts`：Worker 定义（入口 `src/index.js`、`compatibilityDate`、`cache.enabled`、
  自定义域名、`GITHUB_TOKEN` secret 绑定）。等价于原来的 `wrangler.jsonc`，由 `cf migrate` 生成。
- `cache.enabled` 开 Workers Cache：带 `Cache-Control` 的响应在边缘直接回，命中时不运行本 Worker，
  也就不再打 GitHub。清单 10 分钟、脚本 5 分钟、资产 1 天（带 tag 不可变）、latest 资产 5 分钟。
- `GITHUB_TOKEN`：GitHub API 用（匿名配额 60 次/小时/IP，Worker 出口共享会被打爆）。**值不在配置里**，
  单独设置：`cf workers secrets update GITHUB_TOKEN`（已设置的 secret 会保留，`/latest` 带 `Authorization` 头）。
- `wrangler` 仍是 devDependency：`cf` 的 `build` / `dev` / `deploy` 要委托给 Cloudflare dev server，
  这个 Worker 是纯 JS 无构建，走 wrangler（>= 4.163）这个 legacy 委托即可，不用 vite 插件。

## 常用命令

在 `workers/tree-update` 下（依赖用 bun 装）：

```sh
bun install
cf build             # 构建输出写到 .cloudflare/
cf deploy --dry-run  # 只构建+校验，不上传
cf deploy            # 真实部署（换版本；推送前先确认）
bun run cf-typegen   # 由 cloudflare.config.ts 生成 .cloudflare/types（推导 env 类型）
```

需要 `cf` CLI（`cf auth login` 一次性授权）与 `bun`。`cf build` 输出 `Delegating to Wrangler` 属正常。

## 自动部署（Workers Builds）

仓库已通过 `cf builds` 绑到 GitHub `xcrong/tree` 的 `main`，推送改动自动构建部署：

- **只监听** `workers/tree-update/**`（path includes），动别的目录不触发。
- **Root directory** `workers/tree-update`；build `bun install && bun run build`；
  deploy `bunx cf deploy --prebuilt`，previews 关闭。
- **Script tag 是 Worker 的 tag**（不变量 ID，`a2b48cc8b8d541e49d5d300dc04bcbf8`），不是名字
  `tree-update`——`cf builds` 所有 `<worker>` 参数都要传 tag，传名字会建出一个查不到
  Worker 的幽灵配置，构建直接 cancelled。
- 构建 token：`tree-update build token`（用户 API token，含 Workers Scripts/KV/R2 写、
  Workers Routes 写、Account Settings 读、User Details 读）。

查看与手动触发（`TAG=a2b48cc8b8d541e49d5d300dc04bcbf8`）：

```sh
cf builds workers get $TAG          # 构建配置
cf builds list --worker $TAG        # 构建记录
cf builds logs <build-uuid>         # 构建日志
cf builds create $TAG --branch main # 手动触发一次生产构建
```

## 改动注意

- 资产白名单 `ASSET_RE`、工具白名单 `TOOLS` 与脚本映射 `SCRIPTS` 在 `src/index.js` 顶部，加资产/工具/脚本要同步改（`TOOLS` 的仓库、tag、资产名须与 `internal/tools/toolsmanager.go` 的 `managedToolSpecs` 一致）。
- 缓存命中时不跑 Worker，所以 `cache.enabled` 下改响应头逻辑需要换 URL 或等 TTL 过期。
- 清单/下载/脚本上游失败一律不回 `Cache-Control`，避免把错误缓存住。
