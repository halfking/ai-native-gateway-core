#!/usr/bin/env bash
# =============================================================================
# mock_only_pg_image_probe_test.sh — tests/mock-system-test/run-mock-only.sh
#                                 的 PG 基镜像探测顺序契约门
#
# 为什么要有这个门（判据纪律）：
#   模拟供应商栈的 pg 数据卷一旦被 citus 基镜像初始化过，卷里的
#   postgresql.conf 就固化了 `shared_preload_libraries = 'citus'`。
#   之后若换用不含 citus.so 的基镜像（如 pgvector/pgvector:pg17）启动，
#   postgres 在 entrypoint 之前就直接 FATAL：
#     FATAL: could not access file "citus": No such file or directory
#   这个失败点早于任何 init 脚本，看不到 init 日志，很难反推是基镜像选错。
#   本门把「探测顺序」钉成契约：citus 能力镜像必须排在纯 pgvector 之前，
#   纯 pgvector 只能当最后兜底。
#
# 纯 bash、离线：不碰 docker、不起栈、不连任何机器。
# 被测函数 pick_env 从脚本里原样抽取出来驱动，注入假的 image_exists，
# 因此测的是脚本真实逻辑，而不是复述一份副本。
# =============================================================================
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# 被测脚本路径可被环境变量覆盖 —— 只给变异验证用（把改坏的副本喂给门，
# 证明门确实在测东西而不是恒绿）。
SCRIPT="${MOCK_ONLY_RUNNER:-$ROOT/tests/mock-system-test/run-mock-only.sh}"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

pass=0; fail=0
ok()   { pass=$((pass+1)); printf '  ok   %s\n' "$1"; }
bad()  { fail=$((fail+1)); printf '  FAIL %s (期望=%s 实得=%s)\n' "$1" "$2" "$3"; }
check(){ if [[ "$2" == "$3" ]]; then ok "$1"; else bad "$1" "$2" "$3"; fi; }

[[ -f "$SCRIPT" ]] || { echo "找不到 $SCRIPT"; exit 1; }

# ── 抽取被测函数 ──────────────────────────────────────────────────────────
sed -n '/^pick_env()/,/^}/p' "$SCRIPT" > "$TMP/pick_env.sh"
if [[ ! -s "$TMP/pick_env.sh" ]]; then
  echo "无法从 $SCRIPT 抽取 pick_env()"; exit 1
fi

# ── 驱动桩 ───────────────────────────────────────────────────────────────
# 用例：把「本机存在的镜像集合」喂进去，看 pick_env 选中了哪一个 PG 基镜像。
# AVAILABLE 以空格分隔；其余四类镜像固定存在（保证 pick_env 不在其它变量上失败）。
run_probe() {
  local available="$1"
  AVAILABLE="$available" bash -c '
    set -uo pipefail
    SCRIPT_DIR="'"$TMP"'/nowhere"      # 故意指向一个没有 .env 的目录
    GATEWAY_HOST_PORT=18781
    say() { :; }
    die() { echo "DIE: $*" >&2; exit 9; }
    image_exists() { [[ " $AVAILABLE " == *" $1 "* ]]; }
    source "'"$TMP"'/pick_env.sh"
    pick_env >/dev/null 2>&1 || exit 8
    printf "%s" "${MOCK_PG_IMAGE:-<unset>}"
  ' 2>/dev/null
}

# ── 判据 1：本机同时有 citus 镜像和纯 pgvector 时，必须选 citus ─────────
got="$(run_probe 'pgvector/pgvector:pg17 kx-citus-pg17-vector:arm64 redis:7-alpine python:3.12-alpine golang:1.27.4-alpine alpine:3.22')"
check "本机同时存在 citus 与纯 pgvector 时优先选 citus 基镜像" \
      "kx-citus-pg17-vector:arm64" "$got"

# ── 判据 2：只有纯 pgvector 时，才允许兜底到 pgvector ───────────────────
got="$(run_probe 'pgvector/pgvector:pg17 redis:7-alpine python:3.12-alpine golang:1.27.4-alpine alpine:3.22')"
check "本机只有纯 pgvector 时兜底选 pgvector" \
      "pgvector/pgvector:pg17" "$got"

# ── 判据 3：只有 citus 镜像时选 citus ───────────────────────────────────
got="$(run_probe 'kx-citus-pg17:offline-arm64 redis:7-alpine python:3.12-alpine golang:1.27.4-alpine alpine:3.22')"
check "本机只有 citus 变体时选中该变体" \
      "kx-citus-pg17:offline-arm64" "$got"

# ── 判据 4：调用方显式指定的镜像优先于一切探测 ──────────────────────────
got="$(MOCK_PG_IMAGE=caller/pinned:pg17 bash -c '
    set -uo pipefail
    SCRIPT_DIR="'"$TMP"'/nowhere"
    GATEWAY_HOST_PORT=18781
    say() { :; }
    die() { exit 9; }
    image_exists() { [[ " $AVAILABLE " == *" $1 "* ]]; }
    AVAILABLE="kx-citus-pg17-vector:arm64 redis:7-alpine python:3.12-alpine golang:1.27.4-alpine alpine:3.22"
    source "'"$TMP"'/pick_env.sh"
    pick_env >/dev/null 2>&1 || exit 8
    printf "%s" "${MOCK_PG_IMAGE:-<unset>}"
  ' 2>/dev/null)"
check "调用方显式设置的 MOCK_PG_IMAGE 覆盖探测结果" \
      "caller/pinned:pg17" "$got"

# ── 判据 5：探测顺序在源码里也成立（防止有人把 pgvector 挪回第一位）────
probe_block="$(sed -n '/MOCK_PG_IMAGE:-/,/^  fi$/p' "$SCRIPT")"
first_pgvector_line="$(printf '%s\n' "$probe_block" | grep -n 'pgvector/pgvector:pg17' | head -1 | cut -d: -f1)"
first_citus_line="$(printf '%s\n' "$probe_block" | grep -n 'kx-citus-pg17' | head -1 | cut -d: -f1)"
if [[ -n "$first_pgvector_line" && -n "$first_citus_line" && "$first_citus_line" -lt "$first_pgvector_line" ]]; then
  ok "源码探测列表中 citus 候选排在 pgvector 之前"
else
  bad "源码探测列表中 citus 候选排在 pgvector 之前" \
      "citus<$first_pgvector_line" "citus=$first_citus_line pgvector=$first_pgvector_line"
fi

echo
printf '结果: %d 通过, %d 失败\n' "$pass" "$fail"
(( fail == 0 )) || exit 1
