#!/usr/bin/env bash
# 推送前本地门禁：与 .github/workflows/ci.yml 同口径，推 main 前先在本地跑一遍，
# 把 CI 会红的失败尽量在推送前拦下（CI 红了再修要多一个提交、多等一轮）。
#
# 对应关系（ci.yml job -> 本脚本段）：
#   go       -> gofmt(cmd internal) + go vet ./... + go test ./internal/... ./cmd/...
#   go-race  -> go test -race domain/engine/transport/events
#   web      -> web: bun install --frozen-lockfile + bun run lint + bun run build + bun test src/
#               + go build -tags release（校验 release 专属的 webdist embed 分支能编过）
#   worker   -> worker: bun install --frozen-lockfile + bunx tsc --noEmit + bun test
#   desktop  -> gofmt(desktop/*.go) + (cd desktop && go vet -tags purego ./...)
#
# 用法：
#   scripts/pre-push.sh                 # 全量
#   scripts/pre-push.sh --skip-web --skip-worker   # 只跑 Go 侧（改后端时常用）
#   SKIP_RACE=1 scripts/pre-push.sh     # 环境变量同样可跳段：SKIP_GO/SKIP_RACE/SKIP_WEB/SKIP_WORKER/SKIP_DESKTOP
#
# git hook：本仓库 core.hooksPath 指到 web/.husky/_，web/.husky/pre-push 直接 exec 本脚本；
# 不要再 ln -s 到 .git/hooks（hooksPath 生效时 git 不读那里）。别的 checkout 想挂用
#   git config core.hooksPath web/.husky
#   紧急绕过：git push --no-verify（绕过后 CI 仍会拦，慎用）
#
# root 环境误报：以 root 运行时只读目录仍可写、umask 影响权限位，
# 下列权限位类测试必挂而 CI（非 root）不挂。脚本在 uid=0 时把且仅把
# 这些已知失败降级为警告；出现白名单外失败照常红。非 root 运行不启用白名单。
set -uo pipefail
cd "$(dirname "$0")/.."

SKIP_GO=${SKIP_GO:-} SKIP_RACE=${SKIP_RACE:-} SKIP_WEB=${SKIP_WEB:-}
SKIP_WORKER=${SKIP_WORKER:-} SKIP_DESKTOP=${SKIP_DESKTOP:-}
for arg in "$@"; do
  case "$arg" in
    --skip-go) SKIP_GO=1 ;;
    --skip-race) SKIP_RACE=1 ;;
    --skip-web) SKIP_WEB=1 ;;
    --skip-worker) SKIP_WORKER=1 ;;
    --skip-desktop) SKIP_DESKTOP=1 ;;
    -h|--help) sed -n '2,26p' "$0"; exit 0 ;;
    *) echo "未知参数: $arg（--help 看用法）" >&2; exit 2 ;;
  esac
done

command -v go >/dev/null || { echo "缺 go：先安装 Go（版本见 go.mod）" >&2; exit 1; }

fail=0
section() { echo; echo "== $1 =="; }
run() { echo "+ $*"; "$@" || fail=1; }

# root 已知环境失败白名单（见头注）：仅 uid=0 时生效。
ROOT_KNOWN_FAILS="TestRotateWriterRenameFailureKeepsHandle TestRotateWriterReopenFailureNoPanic TestWindowsFDCacheNotWritable TestWriteAtomicDoesNotFollowSymlink TestWriteAtomicModePreservesExistingPerm TestWriteEditKeepsPermBits"

go_test() {
  echo "+ go test $*"
  local out rc
  out=$(go test "$@" 2>&1); rc=$?
  echo "$out" | grep -E '^(--- FAIL|FAIL|ok)' || true
  [ $rc -eq 0 ] && return 0
  if [ "$(id -u)" = "0" ]; then
    local bad
    bad=$(echo "$out" | sed -n 's/^--- FAIL: \([A-Za-z0-9_]*\).*/\1/p' | sort -u)
    local unexpected=""
    for t in $bad; do
      case " $ROOT_KNOWN_FAILS " in *" $t "*) ;; *) unexpected="$unexpected $t" ;; esac
    done
    if [ -n "$bad" ] && [ -z "$unexpected" ]; then
      echo "警告：root 环境已知误报（CI 非 root 不挂），已降级：$bad"
      return 0
    fi
    echo "白名单外失败：$unexpected" >&2
  fi
  echo "$out" | tail -50 >&2
  return 1
}

if [ -z "$SKIP_GO" ]; then
  section "go: gofmt / vet / 单测（ci: go）"
  unformatted=$(gofmt -l cmd internal)
  if [ -n "$unformatted" ]; then echo "gofmt 未通过:"; echo "$unformatted"; fail=1; fi
  run go vet ./...
  go_test ./internal/... ./cmd/... || fail=1
fi

if [ -z "$SKIP_RACE" ]; then
  section "go-race: domain/engine/transport/events（ci: go-race）"
  go_test -race ./internal/domain/... ./internal/engine/... ./internal/transport/... ./internal/events/... || fail=1
fi

if [ -z "$SKIP_WEB" ]; then
  section "web: lint + build + 单测（ci: web）"
  run bash -c 'cd web && bun install --frozen-lockfile && bun run lint && bun run build && bun test src/'
  # release 标签只在发版时编（webdist_release.go 的 //go:embed all:web/dist）；趁 dist 刚产出
  # 顺手编一次，别让 embed/编译错拖到推 tag 才发现。
  run go build -tags release -o /dev/null ./cmd/tree
fi

if [ -z "$SKIP_WORKER" ]; then
  section "worker: tsc + 单测（ci: worker）"
  # bunx 是 setup-bun/官方安装附带的别名，部分环境只有 bun 本体，回退 bun x。
  BUNX=bunx; command -v bunx >/dev/null || BUNX="bun x"
  run bash -c "cd worker && bun install --frozen-lockfile && $BUNX tsc --noEmit && bun test"
fi

if [ -z "$SKIP_DESKTOP" ]; then
  section "desktop: gofmt + vet（ci: desktop）"
  unformatted=$(gofmt -l desktop/*.go)
  if [ -n "$unformatted" ]; then echo "gofmt 未通过:"; echo "$unformatted"; fail=1; fi
  run bash -c 'cd desktop && go vet -tags purego ./...'
fi

echo
if [ $fail -ne 0 ]; then
  echo "门禁未通过：修好再推（或 --skip-* 跳过无关段，CI 仍会全量跑）" >&2
  exit 1
fi
echo "门禁全绿，可以推送。"
