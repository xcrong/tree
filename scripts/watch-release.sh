#!/bin/bash
# 看住一次 release run：轮询到 completed 为止，打印各 job 结论与 Release 资产。
# 用法: scripts/watch-release.sh <run-id> [timeout_secs] [interval_secs]
# 退出码: 0=全部成功且 Release 四二进制齐，1=失败/超时/资产不齐。
set -u
RUN_ID="${1:?用法: $0 <run-id> [timeout_secs] [interval_secs]}"
TIMEOUT="${2:-1500}"
INTERVAL="${3:-25}"
REPO="xcrong/tree"
WANT=("tree-darwin-arm64" "tree-darwin-amd64" "tree-linux-amd64" "tree-windows-amd64.exe")
elapsed=0
while true; do
  line=$(gh run view "$RUN_ID" --repo "$REPO" --json status,conclusion --jq '"\(.status) \(.conclusion // "-")"' )
  read -r st co <<< "$line"
  echo "[+${elapsed}s] run $RUN_ID status=$st conclusion=$co"
  if [ "$st" = "completed" ]; then break; fi
  if [ "$elapsed" -ge "$TIMEOUT" ]; then echo "TIMEOUT: run 仍未完成"; exit 1; fi
  sleep "$INTERVAL"
  elapsed=$((elapsed + INTERVAL))
done
echo "===== jobs ====="
gh run view "$RUN_ID" --repo "$REPO" --json jobs --jq '.jobs[] | "\(.name) :: \(.conclusion // .status)"'
echo "===== release 资产 ====="
names=$(gh release view v0.4.1 --repo "$REPO" --json assets --jq '.assets[].name')
echo "$names"
miss=0
for b in "${WANT[@]}"; do
  echo "$names" | grep -qx "$b" || { echo "缺资产: $b"; miss=1; }
done
if [ "$miss" -ne 0 ]; then echo "ASSETS-INCOMPLETE"; exit 1; fi
conc=$(gh run view "$RUN_ID" --repo "$REPO" --json conclusion --jq '.conclusion')
if [ "$conc" = "success" ]; then echo "RELEASE-OK"; exit 0; else echo "RUN-CONCLUSION=$conc"; exit 1; fi

