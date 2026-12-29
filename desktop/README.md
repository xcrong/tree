# TreeAgent 桌面壳（Wails 3）

`desktop/` 把 TreeAgent 包装成桌面应用：进程内起一份与 `ta web` 完全同源的服务（`internal/serve`），
原生 webview 窗口加载本机地址 `http://127.0.0.1:<port>`，REST/SSE/WebSocket/终端全部同源，
前端不需要为桌面版改一行。

## 行为

- 默认监听 `127.0.0.1:3417`（与 `ta web/tray` 同默认）；该端口被占时退回系统分配的空闲端口，
  窗口按实际地址打开，不与已有服务抢端口。显式给了 `--addr`/`--port` 则不退回，端口被占直接报错退出。
- 关窗 = 隐藏到托盘，后台 Thread 继续跑；托盘菜单「退出」或 macOS Cmd+Q 才同步落盘（`svc.Shutdown`）。
- 全局单实例（`application.SingleInstance`）：再开一次会把已有实例的窗口调到前台后退出，
  不会跑到 `serve.Start` 去抢 Thread 目录。
- 桌面壳支持在线自更新（`/api/version`、`/api/update`、`/api/rollback`）：下载对应平台的
  `TreeAgent-*` 归档 → `checksums.txt` 校验 → 换包 → 自动重启，保留 `.backup` 可回滚；
  重启前落盘收尾并让旧进程退干净（避开单实例锁）。开发模式（go-build/临时目录）与本地构建
  （路径向上可见 `wails.yaml` 或 `.git`）拒绝在线更新，需手动替换发布归档；`--version`
  可打印版本供排查。

## 远程访问

桌面壳带的是一份完整服务，默认只监听本机（与 `ta web` 同策略）；要远程连就用同名 flag 启动：

| flag | 说明 |
|---|---|
| `--addr` | 监听地址，默认 `127.0.0.1:3417` |
| `--port` | 只换端口、保留 `--addr` 的 host |
| `--allow-remote` | 监听非本机地址（`0.0.0.0:3417`、`:3417`、LAN IP）必须显式加上，否则拒启；同时放开终端 WS 的非本机来源（不加时终端只认 loopback） |
| `--trusted-host` | 反代/自定义域名（可多次给或逗号分隔）；默认只认 IP 字面量与 localhost |
| `--static` | 静态目录（一般不用，默认内嵌前端） |

```bash
# macOS：先从托盘退掉已开实例，再用参数重新启动（Finder 双击不带参数 → 默认仅本机）
open -na /Applications/TreeAgent.app --args --addr 0.0.0.0:3417 --allow-remote
# 或直接跑 .app 内的可执行文件
/Applications/TreeAgent.app/Contents/MacOS/TreeAgent --addr 0.0.0.0:3417 --allow-remote

# Windows（快捷方式属性里追参数，或终端）：
TreeAgent.exe --addr 0.0.0.0:3417 --allow-remote

# Linux：
./TreeAgent --addr 0.0.0.0:3417 --allow-remote
```

- 远程地址：局域网机器访问 `http://<本机LAN-IP>:3417`（IP 字面量默认就在来源圃栏信任范围）；
  通过域名/反代访问时用 `--trusted-host example.com` 声明。
- 窗口本身始终加载 `http://127.0.0.1:<port>`（监听 `0.0.0.0` 时本机环回照样通）。
- **安全提醒**：服务没有任何鉴权，`--allow-remote` 等于把读写工作区文件、执行命令的能力向网络开放；
  请自行用防火墙/反代隔扇，或在可信局域网内使用。

## 构建

前置：Go 1.27+、Bun、Wails 3 CLI。

```bash
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0
scripts/build-desktop.sh              # 四端 → desktop/dist/ 归档
scripts/build-desktop.sh darwin/arm64 # 或只打某个 target
```

产物（`desktop/dist/`）：

| 归档 | 内容 |
|---|---|
| `TreeAgent-darwin-arm64.zip` / `TreeAgent-darwin-amd64.zip` | `TreeAgent.app` |
| `TreeAgent-linux-amd64.tar.gz` | `TreeAgent`（需运行库 GTK3/WebKitGTK，纯 Go 后端运行时 dlopen） |
| `TreeAgent-windows-amd64.zip` | `TreeAgent.exe`（WebView2） |

- 构建是纯 Go：`desktop/wails.yaml` 里 `build.tags: [release, purego]` → `CGO_ENABLED=0`，
  可从任意宿主交叉编译四端（沿用仓库单二进制的 CGO_ENABLED=0 口径）；但 darwin `.app`
  的收尾（去 Wails 模板图标、ad-hoc 封包）依赖 macOS 自带的 codesign/PlistBuddy，
  所以带 darwin 目标时必须在 macOS 上跑 `scripts/build-desktop.sh`（CI 的 desktop job 用
  macos runner，Linux/Windows 目标在 macOS 上照样交叉编译）。
- `release` tag 让根模块的 `webdist_release.go` 内嵌 `web/dist`：所以构建前需先在 `web/` 跑
  `bun run build`（脚本在缺 `web/dist/index.html` 或 `REBUILD_WEB=1` 时会自动补）。
- 开发时 `cd desktop && WAILS_EXP_USE_WAKE=1 wails3 dev`（或 `wails3 run`）：非 release 构建
  没有内嵌 dist，`main.go` 的 `resolveStaticDir()` 会把 `../web/dist` 指给服务。

## 文件

| 文件 | 说明 |
|---|---|
| `main.go` | Wails 应用：单实例、窗口（加载服务 URL）、`WindowClosing` 钩子隐藏到托盘、托盘菜单、`OnShutdown` 关服务、在线更新接线与 `--version` |
| `wails.yaml` | Wails 3 项目清单（名字/图标/版本/构建 tags；`frontend.disabled: true`，壳不自带前端） |
| `assets/appicon.png` | App 图标（源自 `web/public/icon-512.png`，品牌生成链见 `BRAND.md` §5） |
| `assets/trayicon.png` | 托盘图标（与 `cmd/tree/trayicon.png` 同一资产） |
| `go.mod` | 独立模块（`github.com/xcrong/tree/desktop`，`replace github.com/xcrong/tree => ../`）；Wails 依赖不进主 `go.mod` |

## 版本号

`wails.yaml` 的 `project.version` 与仓库根 `VERSION` 同步，格式 `2026.12.24+8`（对应
`YYYY.MM.DD.N`，Wails 清单只认三段 semver，当日序号写 build metadata）；漏改由
`internal/version` 的单测拦住。

## 已知限制

- 只做 ad-hoc 封包签名、未做 Developer ID 签名 / 公证：`.app` 已整包封签（Go 链接器
  只签可执行文件不加包封时，浏览器下载会被 Gatekeeper 直接判「已损坏」，无法放行），
  但首次从浏览器下载仍会被 Gatekeeper 拦：在提示框点 Done 后到 系统设置 → 隐私与安全性 →
  「仍要打开」放行，或 `xattr -dr com.apple.quarantine /Applications/TreeAgent.app`。
- Wails 3.2.0 管线会把模板自带的 `darwin/Assets.car`（Wails 默认 W 图标）原样塞进
  `.app` 并写 `CFBundleIconName`，而 macOS 优先读 `Assets.car`；构建脚本会删掉
  `Assets.car` 与 `CFBundleIconName`，让它回落到 `CFBundleIconFile=icons`（由
  `assets/appicon.png` 生成的真实橡树 `icons.icns`）。
- Wails 依赖 alpha 期特性（`WAILS_EXP_USE_WAKE=1` 的 Wake 构建管线），升级 Wails 时请重跑
  `scripts/build-desktop.sh` 核对产物。
