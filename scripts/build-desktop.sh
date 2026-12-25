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

if [ ! -f web/dist/index.html ] || [ "${REBUILD_WEB:-0}" = "1" ]; then
  (cd web && bun install && bun run build)
fi

# 默认四端；也可传自定义 targets，例如 scripts/build-desktop.sh darwin/arm64
TARGETS=${1:-darwin/arm64,darwin/amd64,linux/amd64,windows/amd64}
(cd desktop && wails3 build --targets "$TARGETS")

OUT="$ROOT/desktop/dist"
rm -rf "$OUT" && mkdir -p "$OUT"

for arch in arm64 amd64; do
  src="desktop/bin/darwin-$arch"
  if [ -d "$src/TreeAgent.app" ]; then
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
