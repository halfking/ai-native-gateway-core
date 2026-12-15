#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# ★ 2026-12-15（L433 轮）：★ **必须走 SSOT 解析器**、★ 不能直连仓内相对软链 ★
#   ★ `scripts/deploy-lib` 是**相对软链**（★ ../../../deploy-lib ★）⇒ ★ 只在规范 checkout
#     ★ 深度下解析得到 ⇒ ★ 隔离 worktree（★ /tmp/lgw-* ★）里**悬空** ⇒ ★ 本测试直接
#     ★ 报 `No such file or directory` ★ ⇒ ★ 走解析器（★ 候选链含规范 checkout 软链 ★
#     ★ ＋ 当前布局 ★ ⇒ 两处都拿得到同一份 zero-downtime.sh ★）
# shellcheck source=../../deploy-lib-resolve.sh
source "$ROOT/scripts/deploy-lib-resolve.sh"
# shellcheck source=../../deploy-lib/zero-downtime.sh
source "$AIAN_DEPLOY_LIB/zero-downtime.sh"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fragment="$tmp/active-upstream.conf"
printf 'server 127.0.0.1:8781;\n' >"$fragment"
log="$tmp/commands"
runner() { printf '%s\n' "$1" >>"$log"; bash -c "$1"; }

zd_switch_upstream runner "$fragment" 8782 true true
[[ "$(cat "$fragment")" == 'server 127.0.0.1:8782 max_fails=3 fail_timeout=10s;' ]]

# A validation failure restores the prior fragment.
printf 'server 127.0.0.1:8781;\n' >"$fragment"
if zd_switch_upstream runner "$fragment" 8782 false true; then
  echo 'expected failed nginx validation' >&2
  exit 1
fi
[[ "$(cat "$fragment")" == 'server 127.0.0.1:8781;' ]]

record=$(zd_handoff_record 8781 8782 42 old new)
printf '%s\n' "$record" | python3 -c 'import json,sys; d=json.load(sys.stdin); assert d["handoff_elapsed_ms"] == 42'
printf 'PASS zero_downtime_test\n'
