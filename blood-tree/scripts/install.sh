#!/bin/sh
# Blood Tree 安装：构建并安装到 ~/.local/bin/blood-tree（+ app.wasm 同目录），
# 生成桌面入口 ~/.local/share/applications/blood-tree.desktop（Linux）。
set -e
cd "$(dirname "$0")/.."
mkdir -p "$HOME/.local/bin" "$HOME/.local/share/applications" "$HOME/.local/share/icons"
./scripts/build.sh "$HOME/.local/bin/blood-tree"
cp web/app.wasm "$HOME/.local/bin/app.wasm"
cp assets/blood-tree.svg "$HOME/.local/share/icons/blood-tree.svg" 2>/dev/null || true
cat > "$HOME/.local/share/applications/blood-tree.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=Blood Tree
Comment=Tree agent harness (Blood edition)
Exec=$HOME/.local/bin/blood-tree
Icon=$HOME/.local/share/icons/blood-tree.svg
Terminal=false
Categories=Development;
EOF
echo "installed: $HOME/.local/bin/blood-tree (+ app.wasm, desktop entry)"
echo "run: blood-tree   # http://127.0.0.1:8090/"
