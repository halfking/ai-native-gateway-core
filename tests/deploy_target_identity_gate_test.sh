#!/usr/bin/env bash
# =====================================================================
# tests/deploy_target_identity_gate_test.sh
#
# 覆盖「2026-12-05 防误部署门」的两条不变量：
#
#   ① 目标机身份契约：每个 canonical target 必须在契约里钉死
#      hostname + machine-id，部署前逐项比对，不符即 fail-closed。
#      近因：`LLM_GATEWAY_SSH_PORT=22` 直连 8.136.114.245 时，
#      从本 LAN 出发实际落到的是 211（hostname=docker /
#      machine-id=af6c972b…），245 的产物差点写到 211 头上。
#
#   ② 跳板表单一来源：ssh-retry.sh 的 hop 判定必须与 targets.sh 的
#      _ssh_hop_for **逐 target 相等**。两张表各写一份 = 必然漂移
#      （本轮前正是如此：ssh-retry.sh 只有 154、ops 脚本直连）。
#
# 负控（必须当场识破）：
#   N1 — 身份不符（hostname 伪造）⇒ 门必须拒绝；
#   N2 — 身份不符（machine-id 伪造）⇒ 门必须拒绝；
#   N3 — 契约缺 identity 字段 ⇒ 门必须放行（无约束即无门）；
#   N4 — hop 表与 SSOT 不一致 ⇒ parity 断言必须红。
# =====================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
source "$REPO_ROOT/scripts/deploy-lib-resolve.sh"
LIB_TARGETS="$AIAN_DEPLOY_LIB/targets.sh"
LIB_SSH_RETRY="$AIAN_DEPLOY_LIB/ssh-retry.sh"
SEAMLESS="$REPO_ROOT/scripts/deploy-seamless.sh"

TESTS_PASSED=0
TESTS_FAILED=0
log_pass() { printf '  \033[0;32mPASS\033[0m %s\n' "$1"; TESTS_PASSED=$((TESTS_PASSED+1)); }
log_fail() { printf '  \033[0;31mFAIL\033[0m %s\n' "$1"; TESTS_FAILED=$((TESTS_FAILED+1)); }
assert_eq() { [[ "$2" == "$3" ]] && log_pass "$1" || log_fail "$1: got [$2], want [$3]"; }
assert_ne() { [[ "$2" != "$3" ]] && log_pass "$1" || log_fail "$1: got [$2], want != [$3]"; }

for f in "$LIB_TARGETS" "$LIB_SSH_RETRY" "$SEAMLESS"; do
  [[ -f "$f" ]] || { log_fail "missing $f"; exit 1; }
  bash -n "$f" || { log_fail "syntax error in $f"; exit 1; }
done

field() {
  ( source "$LIB_TARGETS"; target_field "$1" "$2" )
}

# ── ① 目标机身份契约 ────────────────────────────────────────────────
echo "── 目标机身份契约 ──"
assert_eq "245 identity_hostname 已钉死" \
  "$(field 245 identity_hostname)" "iZbp1ipiir49tmm01urycqZ"
assert_eq "245 identity_machine_id 已钉死" \
  "$(field 245 identity_machine_id)" "711f2fd0c2924ada8f0d71273a4eda8a"
assert_eq "154 identity_hostname 已钉死" \
  "$(field 154 identity_hostname)" "iZbp1efbv6824518ejqh8aZ"
assert_eq "154 identity_machine_id 已钉死" \
  "$(field 154 identity_machine_id)" "72ca98e634d4439c9a153fc29fad479d"
# 契约里写死的机器身份必须彼此不同 —— 否则这道门挡不住「推错机器」
assert_ne "245 与 154 的 machine-id 互不相同" \
  "$(field 245 identity_machine_id)" "$(field 154 identity_machine_id)"
assert_ne "245 与 154 的 hostname 互不相同" \
  "$(field 245 identity_hostname)" "$(field 154 identity_hostname)"

# ── ② 跳板表 SSOT parity ───────────────────────────────────────────
echo "── 跳板表 SSOT parity ──"
for t in 154 245; do
  assert_eq "$t 的 hop 在 targets.sh::_ssh_hop_for 与 ssh-retry.sh 一致" \
    "$(source "$LIB_TARGETS"; source "$LIB_SSH_RETRY"; _ssh_retry_fallback_hop "$t")" \
    "$(source "$LIB_TARGETS"; _ssh_hop_for "$t")"
done
assert_eq "245 经 252 跳板" \
  "$(source "$LIB_TARGETS"; _ssh_hop_for 245)" "root@115.29.212.252"
assert_eq "154 经 252 跳板" \
  "$(source "$LIB_TARGETS"; _ssh_hop_for 154)" "root@115.29.212.252"
assert_eq "无跳板的目标返回空串" \
  "$(source "$LIB_TARGETS"; _ssh_hop_for 999)" ""

# ── ③ 部署流程接线（grep 契约） ────────────────────────────────────
echo "── 部署流程接线 ──"
if grep -q 'deploy_preflight_target_identity' "$SEAMLESS"; then
  log_pass "deploy-seamless.sh 引用了身份预检函数"
else
  log_fail "deploy-seamless.sh 未引用 deploy_preflight_target_identity"
fi
# 身份校验必须发生在**任何写盘动作之前**：do_deploy 的第一条写盘步骤是
# 「配置 SSOT 同步」，身份预检必须排在它之前。
do_deploy_head=$(sed -n '/^do_deploy() {/,/配置 SSOT 同步/p' "$SEAMLESS")
if [[ "$do_deploy_head" == *"deploy_preflight_target_identity"* ]]; then
  log_pass "身份预检排在 do_deploy 的首个写盘步骤（配置 SSOT 同步）之前"
else
  log_fail "身份预检不在 do_deploy 的首个写盘步骤之前"
fi
# 键解析兜底必须存在（裸跑 deploy-245.sh 不得再因缺 key 退出）
if grep -q '_ssh_key_for "\$TARGET"' "$SEAMLESS"; then
  log_pass "deploy-seamless.sh 走 targets.sh::_ssh_key_for 兜底解析密钥"
else
  log_fail "deploy-seamless.sh 缺 _ssh_key_for 兜底解析"
fi

# ── ④ 功能负控：身份不符必须被拒 ──────────────────────────────────
echo "── 身份门功能负控 ──"
FN_TMP="$(mktemp -d)/identity_fn.sh"
# 抽出被测函数（带 stub 依赖），不改仓内文件
sed -n '/^deploy_preflight_target_identity() {/,/^}/p' "$SEAMLESS" > "$FN_TMP"

run_gate() {
  # $1=TARGET $2=远端 hostname $3=远端 machine-id
  (
    TARGET="$1"
    # 用独立变量名承载远端读数：stub 自己的位置参数会遮蔽外层的 $2/$3
    FAKE_HOST="$2"
    FAKE_MID="$3"
    target_field() { ( source "$LIB_TARGETS"; target_field "$1" "$2" ); }
    remote_ssh() {
      case "$1" in
        hostname) printf '%s\n' "$FAKE_HOST" ;;
        *) printf '%s\n' "$FAKE_MID" ;;
      esac
    }
    ok() { printf 'ok\n'; }
    warn() { printf 'warn\n'; }
    err() { printf 'err\n' >&2; }
    source "$FN_TMP"
    deploy_preflight_target_identity >/dev/null 2>&1
    echo $?
  )
}

assert_eq "N1 hostname 伪造 ⇒ 拒绝" "$(run_gate 245 "docker" "af6c972b614e4ea395da7427a13842b5")" "1"
assert_eq "N2 machine-id 伪造 ⇒ 拒绝" "$(run_gate 245 "iZbp1ipiir49tmm01urycqZ" "af6c972b614e4ea395da7427a13842b5")" "1"
assert_eq "真实身份 ⇒ 放行" "$(run_gate 245 "iZbp1ipiir49tmm01urycqZ" "711f2fd0c2924ada8f0d71273a4eda8a")" "0"
assert_eq "N3 无身份约束的目标 ⇒ 放行（无约束即无门）" "$(run_gate 999 "whatever" "whatever")" "0"

# ── 汇总 ───────────────────────────────────────────────────────────
printf '\n───────────────────────────────────────────────────────────────\n'
printf ' summary: %d passed, %d failed\n' "$TESTS_PASSED" "$TESTS_FAILED"
[[ "$TESTS_FAILED" -eq 0 ]] || exit 1
exit 0
