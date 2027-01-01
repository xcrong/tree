#!/bin/sh
# Blood Tree 构建：后端原生二进制 + Wasm 前端（web/app.wasm）
# 用法：scripts/build.sh [输出二进制路径，默认 /tmp/blood-tree-bin]
set -e
cd "$(dirname "$0")/.."
OUT="${1:-/tmp/blood-tree-bin}"
BLOOD="$(command -v blood || echo "$HOME/workspace/tools/blood/bin/blood")"
"$BLOOD" check
"$BLOOD" test
"$BLOOD" build blood_tree.webapp.main -o web/app.wasm --emit cdylib --target wasm32-unknown-unknown --opt z
"$BLOOD" build -o "$OUT"
echo "built: $OUT + web/app.wasm ($(wc -c < web/app.wasm) bytes wasm)"
