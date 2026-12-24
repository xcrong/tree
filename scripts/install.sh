#!/bin/sh
# TreeAgent 一行安装（macOS / Linux）：
#   curl -fsSL https://update.tree.xcrong.me/install.sh | sh
# 脚本与产物都走自建镜像 update.tree.xcrong.me（Cloudflare Worker 边缘缓存，workers/tree-update），
# 镜像不可用时自动回退 GitHub 直连。
# 装出来的命令名是 ta（release 资产仍叫 tree-<os>-<arch>），避开系统自带的 tree 命令。
# 可选环境变量：TREE_INSTALL_DIR 指定安装目录（默认 /usr/local/bin 可写则用它，否则 ~/.local/bin）。
set -eu

REPO="xcrong/tree"
MIRROR="https://update.tree.xcrong.me/download/latest"
BASE="https://github.com/${REPO}/releases/latest/download"

fail() {
	echo "install: $*" >&2
	exit 1
}

# fetch <asset> <dest>：先打自建镜像（同域代理 + 边缘缓存），失败回退 GitHub 直连。
fetch() {
	if curl -fL --proto '=https' --tlsv1.2 -sS -o "$2" "$MIRROR/$1" 2>/dev/null; then
		return 0
	fi
	curl -fL --proto '=https' --tlsv1.2 -sS -o "$2" "$BASE/$1"
}

os=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m)
case "$arch" in
arm64 | aarch64) arch=arm64 ;;
x86_64 | amd64) arch=amd64 ;;
esac

case "$os/$arch" in
darwin/arm64 | darwin/amd64 | linux/amd64) ;;
*) fail "当前平台 $os/$arch 暂无预编译产物（支持 darwin/arm64、darwin/amd64、linux/amd64；Windows 用 install.ps1）" ;;
esac

asset="tree-${os}-${arch}"

install_dir="${TREE_INSTALL_DIR:-}"
if [ -z "$install_dir" ]; then
	if [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
		install_dir=/usr/local/bin
	else
		install_dir="${HOME}/.local/bin"
	fi
fi
mkdir -p "$install_dir"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

echo "→ 下载 ${asset}（latest release）"
fetch "$asset" "$tmp/$asset" ||
	fail "下载失败：$MIRROR/$asset（回退 $BASE/$asset 也失败）"

# checksums.txt 有则必验（与内置 updater 同口径），旧 release 无此资产则跳过。
if fetch checksums.txt "$tmp/checksums.txt" 2>/dev/null; then
	want=$(awk -v f="$asset" '$2 == f || $2 == "*" f { print tolower($1); exit }' "$tmp/checksums.txt")
	if [ -n "$want" ]; then
		got=""
		if command -v sha256sum >/dev/null 2>&1; then
			got=$(sha256sum "$tmp/$asset" | awk '{ print tolower($1) }')
		elif command -v shasum >/dev/null 2>&1; then
			got=$(shasum -a 256 "$tmp/$asset" | awk '{ print tolower($1) }')
		fi
		[ -n "$got" ] || fail "找不到 sha256sum/shasum，无法校验 $asset"
		[ "$got" = "$want" ] || fail "$asset 校验和不匹配（期望 ${want}，实际 ${got}）"
	fi
fi

chmod 755 "$tmp/$asset"
cp "$tmp/$asset" "$install_dir/.ta.tmp.$$"
chmod 755 "$install_dir/.ta.tmp.$$"
mv -f "$install_dir/.ta.tmp.$$" "$install_dir/ta"

echo "✓ 已安装：$install_dir/ta（$("$install_dir/ta" --version 2>/dev/null || echo '版本查询失败')）"
case ":${PATH}:" in
*":$install_dir:"*) ;;
*) echo "注意：$install_dir 不在 PATH 中，请加入后重开终端：export PATH=\"$install_dir:\$PATH\"" ;;
esac
echo "下一步：ta tray（桌面托盘）或 ta web --open（headless），首次使用先写 ~/.config/tree/config.toml"
