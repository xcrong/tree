#!/usr/bin/env bash
# 构建 TreeAgent 桌面版（Wails 3 壳）并产出发布用归档到 desktop/dist/：
#   TreeAgent-darwin-arm64.zip   （TreeAgent.app）
#   TreeAgent-darwin-amd64.zip
#   TreeAgent-linux-amd64.tar.gz （TreeAgent）
#   TreeAgent-windows-amd64.zip  （TreeAgent.exe）
#
# 前置：go 1.27+、bun；wails3 CLI（go install github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0）。
# 依赖 web/dist（release 构建把 dist 烤进二进制），缺失或 REBUILD_WEB=1 时先构建前端。
set -euo pipefail
cd "$(dirname "$0")/.."
ROOT=$PWD

export WAILS_EXP_USE_WAKE=1
command -v wails3 >/dev/null || {
  echo "缺 wails3 CLI：go install github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0" >&2
  exit 1
}

# 桌面壳是独立 Go 模块，根模块的 gofmt/vet 覆盖不到它；构建前补上（AGENTS §4）。
if [ -n "$(gofmt -l desktop/*.go)" ]; then
  echo "gofmt 未通过：$(gofmt -l desktop/*.go)" >&2
  exit 1
fi
(cd desktop && go vet ./...)

if [ ! -f web/dist/index.html ] || [ "${REBUILD_WEB:-0}" = "1" ]; then
  (cd web && bun install && bun run build)
fi

# macOS .app 后处理：
# 1) Wails 3.2.0 管线会把模板 build_assets 里的 darwin/Assets.car（Wails 默认 W 图标）
#    塞进产物并写入 CFBundleIconName，而 macOS 优先读 Assets.car，结果 Dock/Finder
#    全是 Wails 的 W；删掉 Assets.car 和 CFBundleIconName，让系统回落到
#    CFBundleIconFile=icons（由 assets/appicon.png 生成的真实橡树 icons.icns）。
# 2) Go 链接器只给可执行文件做了 ad-hoc 签名，没封 Info.plist 和 Resources，
#    浏览器下载带 quarantine 时 Gatekeeper 直接判「TreeAgent.app 已损坏」；
#    对整包重做 ad-hoc 签名才有「隐私与安全性 → 仍要打开」的放行路径。
# 两步都依赖 macOS 自带 codesign/PlistBuddy，所以 darwin 目标只能在 macOS 宿主构建
# （CI 走 macos runner；Linux/Windows 目标在 macOS 上照样纯 Go 交叉编译）。
seal_darwin_app() {
  local app=$1 plist="$1/Contents/Info.plist"
  rm -f "$app/Contents/Resources/Assets.car"
  if [ -n "$(/usr/libexec/PlistBuddy -c "Print :CFBundleIconName" "$plist" 2>/dev/null || true)" ]; then
    /usr/libexec/PlistBuddy -c "Delete :CFBundleIconName" "$plist"
  fi
  codesign --force --sign - --timestamp=none "$app"
}

# 默认四端；也可传自定义 targets，例如 scripts/build-desktop.sh darwin/arm64
TARGETS=${1:-darwin/arm64,darwin/amd64,linux/amd64,windows/amd64}
case ",$TARGETS," in
  *,darwin/*)
    if ! command -v codesign >/dev/null || [ ! -x /usr/libexec/PlistBuddy ]; then
      echo "darwin 桌面产物必须在 macOS 上构建：需要 codesign 封包，否则下载后 Gatekeeper 报「已损坏」" >&2
      exit 1
    fi
    ;;
esac

# 清掉上一次构建的 bin/：单 target 构建只写 bin/TreeAgent.app，多 target 才分写
# bin/<os>-<arch>/，不清会把旧 per-arch .app（旧版本号/旧图标）混进归档。
rm -rf desktop/bin
(cd desktop && wails3 build --targets "$TARGETS")

# 单 target 的 wails3 产地把 macOS .app 放在 bin/ 根，归一成 bin/darwin-<arch>/。
if [ -d desktop/bin/TreeAgent.app ]; then
  case "$(file -b desktop/bin/TreeAgent.app/Contents/MacOS/TreeAgent)" in
    *arm64*) arch=arm64 ;;
    *x86_64*) arch=amd64 ;;
    *) echo "无法识别 TreeAgent.app 的架构：$(file -b desktop/bin/TreeAgent.app/Contents/MacOS/TreeAgent)" >&2; exit 1 ;;
  esac
  mkdir -p "desktop/bin/darwin-$arch"
  mv desktop/bin/TreeAgent.app "desktop/bin/darwin-$arch/TreeAgent.app"
fi

OUT="$ROOT/desktop/dist"
rm -rf "$OUT" && mkdir -p "$OUT"

for arch in arm64 amd64; do
  src="desktop/bin/darwin-$arch"
  if [ -d "$src/TreeAgent.app" ]; then
    seal_darwin_app "$src/TreeAgent.app"
    codesign --verify --strict "$src/TreeAgent.app"
    (cd "$src" && zip -qry "$OUT/TreeAgent-darwin-$arch.zip" TreeAgent.app)
  fi
done
if [ -f desktop/bin/linux-amd64/TreeAgent ]; then
  tar -C desktop/bin/linux-amd64 -czf "$OUT/TreeAgent-linux-amd64.tar.gz" TreeAgent
fi
if [ -f desktop/bin/windows-amd64/TreeAgent.exe ]; then
  (cd desktop/bin/windows-amd64 && zip -qry "$OUT/TreeAgent-windows-amd64.zip" TreeAgent.exe)
fi

ls -lh "$OUT"
