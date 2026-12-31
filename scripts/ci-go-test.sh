#!/usr/bin/env bash
# CI 专用 go test 包装：失败可定位 + 自动重跑一次标记 flaky。
#
# 背景：2026-12-31 release build engine 包偶发 FAIL，同提交 CI 绿，
# 日志尾部看不到 --- FAIL 行，定位靠猜。此后所有 CI/release 的 go test
# 走本脚本：
#   1. 输出 tee 落日志文件（CI 上传 artifact），失败时提取 --- FAIL
#      测试名进 ::error:: annotations 与 step summary，一眼定位；
#   2. 首次失败自动重跑一次：重跑绿 = flaky，放行但 ::warning::
#      标记失败测试名写进 summary，不无声消失；重跑仍红 = 真失败。
#
# 用法：scripts/ci-go-test.sh <label> -- <go test 参数...>
# 环境：CI_GO_TEST_LOG 指定日志路径（缺省 /tmp/ci-go-test-<label>.log）；
#       CI_GO_TEST_RETRY=0 关闭重跑（本地调试用）。
# 本地 pre-push 不走本脚本：本地失败要当场看全量输出，不靠重跑掩盖。
set -uo pipefail

label=${1:-go-test}
[ "${2:-}" = "--" ] && shift 2 || shift 1
log=${CI_GO_TEST_LOG:-/tmp/ci-go-test-${label}.log}
summary=${GITHUB_STEP_SUMMARY:-/dev/null}

extract_fails() { sed -n 's/^--- FAIL: \([A-Za-z0-9_./]*\).*/\1/p' "$1" | sort -u; }

run_once() {
  echo "+ go test $*"
  go test "$@" 2>&1 | tee "$log"
  return "${PIPESTATUS[0]}"
}

if run_once "$@"; then
  exit 0
fi

fails=$(extract_fails "$log")
echo "::error title=go test 失败（${label}）::失败测试: ${fails:-（无 --- FAIL 行，见日志 artifact）}"
{
  echo "### ❌ go test 失败：${label}"
  echo ""
  echo '```'
  echo "${fails:-（无 --- FAIL 行）}"
  echo '```'
} >>"$summary"

if [ "${CI_GO_TEST_RETRY:-1}" = "0" ]; then
  exit 1
fi

echo "首次失败，自动重跑一次区分 flaky 与真失败…"
if run_once "$@"; then
  echo "::warning title=flaky（${label}）::首次失败、重跑通过，失败测试: ${fails:-未知}。请按 AGENTS.md 测试时序规矩加固，不要无视。"
  {
    echo "### ⚠️ flaky：${label} 首次失败、重跑通过"
    echo ""
    echo "失败测试：\`${fails:-未知}\`。已放行，但须登记加固（见 AGENTS.md §5）。"
  } >>"$summary"
  exit 0
fi

fails2=$(extract_fails "$log")
echo "::error title=go test 重跑仍失败（${label}）::失败测试: ${fails2:-（无 --- FAIL 行，见日志 artifact）}"
{
  echo "### ❌ go test 重跑仍失败：${label}（真失败）"
  echo ""
  echo '```'
  echo "${fails2:-（无 --- FAIL 行）}"
  echo '```'
} >>"$summary"
exit 1
