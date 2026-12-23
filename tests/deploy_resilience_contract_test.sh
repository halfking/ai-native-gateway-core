#!/usr/bin/env bash
# =============================================================================
# tests/deploy_resilience_contract_test.sh — 部署失败/中断时的「站点不掉线」门
# （2026-12-22 蓝绿韧性轮）
#
# 锁三件事（都以**事实**为准，可重复执行）：
#   A. 收尾自愈 dd_recover_deploy_state：任何没走到完成标记的退出（die / 隐式
#      失败 / 被中断）都要把现场收敛回「入口有人服务 + 副节点在位 + 未服务的
#      候选槽不占端口」；已完成或非 deploy 模式 ⇒ 什么都不做；重复执行幂等。
#   B. 入口自愈 dd_heal_upstream_slot_lines：主行不就绪而另一槽就绪 ⇒ 切到就绪
#      槽；块里残留另一个槽端口行 ⇒ 摘掉（否则下一次部署卡死在「无法安全替换
#      候选槽」）；拿不准就不动。
#   C. 旧槽/副节点停机前等在途连接排空 dd_wait_old_slot_drained：无连接立即
#      返回；有连接等到自然结束或预算用尽（超时只告警，不阻断）。
#   D. 预构建镜像已在目标机（DD_PREBUILT_IMAGE_PRESENT=1）⇒ 跳过上传与 load，
#      但仍 fail-closed 复核镜像 ID 与平台。
# =============================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ENGINE="$REPO_ROOT/scripts/deploy-seamless-docker.sh"

PASS=0; FAIL=0; FAILED_NAMES=()
ok()  { PASS=$((PASS + 1)); printf '  ✓ %s\n' "$1"; }
bad() { FAIL=$((FAIL + 1)); FAILED_NAMES+=("$1"); printf '  ✗ %s\n' "$1"; }

TMP="$(mktemp -d "${TMPDIR:-/tmp}/deploy-resilience.XXXXXX")"
nuke() { [[ -e "${1:-}" ]] && { find "$1" -depth -mindepth 1 -delete 2>/dev/null; rmdir "$1" 2>/dev/null || true; }; return 0; }
trap 'nuke "$TMP"' EXIT

[[ -f "$ENGINE" ]] && bash -n "$ENGINE" 2>/dev/null && ok "引擎语法通过" || bad "引擎缺失或语法错误"

extract_fn() {
  local fn="$1" start
  start="$(grep -nE "^${fn}\(\)[[:space:]]*\{" "$ENGINE" | head -1 | cut -d: -f1)"
  [[ -n "$start" ]] || return 1
  sed -n "${start},/^}/p" "$ENGINE"
}

echo "== A. 静态结构 =="
# ⚠ python 判据段若崩（例如某个 s.index(...) 找不到 ⇒ ValueError），
#   static.txt 会是空的 ⇒ **所有**静态判据一起红（看不出真因）⇒
#   这里显式把 python 的 stderr 留下来并在失败时提示。
python3 - "$ENGINE" <<'PY' > "$TMP/static.txt" 2> "$TMP/static.err"
import sys
s = open(sys.argv[1], encoding="utf-8").read()
res = {}
# 守卫里必须先自愈再放锁
guard = s[s.index("dd_install_exit_guard() {"): s.index("dd_install_exit_guard() {") + 1200]
res["guard_order"] = ("dd_recover_deploy_state" in guard
                      and guard.index("dd_recover_deploy_state") < guard.index("dd_release_target_lock"))
# 入口自愈必须在绑定体检前、候选槽替换前各挂一次
i_heal1 = s.index("dd_heal_upstream_slot_lines || warn \"入口自愈未完成")
i_bind = s.index("dd_check_slot_binding\ndd_require_211_live_primary")
i_heal2 = s.index("dd_heal_upstream_slot_lines || warn \"替换候选槽前的入口自愈未完成")
i_rm = s.index('dd_remove_inactive_slot "$DD_CANDIDATE_CONTAINER" "$DD_CANDIDATE_PORT"')
res["heal_hooks"] = (i_heal1 < i_bind < i_heal2 < i_rm)
# 停旧槽 / 停副节点前必须先等排空
res["drain_before_old_stop"] = ('dd_wait_old_slot_drained "$DD_ACTIVE_PORT_NOW"; dd_stop_container "$DD_ACTIVE_CONTAINER"' in s)
res["drain_before_secondary_stop"] = ('dd_wait_old_slot_drained "$_port"; dd_stop_container "$_c"' in s)
# 预构建镜像「已在目标机」分支
res["present_branch"] = ('DD_PREBUILT_IMAGE_PRESENT:-0}" == "1"' in s
                         and "DD_PREBUILT_IMAGE_PRESENT='1'" in s)
# 部署机侧公网门：策略性拦截不判失败
res["policy_block"] = ("策略性拦截" in s and "DD_STRICT_DEPLOYER_PUBLIC_CHECK" in s)
# ★ 2026-12-22（中断演练轮）：收尾自愈**不能依赖 stdout** ——
#   真机死法：本地 ssh 客户端被 TERM ⇒ 远端 stdout 管道断开 ⇒ trap 里第一次
#   log() 写 stdout 触发 SIGPIPE ⇒ 进程当场死 ⇒ 副节点没补挂、候选槽没清理。
#   ⇒ 判据：收尾块必须被重定向到**远端文件**（动作与输出都不走断掉的管道）。
res["guard_redirect"] = ("deploy-recover-" in guard and '>>"$_dlog"' in guard)
# ★ 2026-12-22（中断演练轮）：**孤儿副节点**（upstream 无副节点行、但副节点容器
#   在跑）也必须被识别为双活形态 ⇒ 否则部署不收、部署后不重挂 ⇒ 站点永久单活。
res["orphan_secondary"] = ("_dd_secondary_orphan" in s
                            and "dd_secondary_active" in s
                            and 'DD_DUAL_ACTIVE_EXTRA" || "$_dd_secondary_orphan" == "1"' in s)
# ★ 2026-12-22（中断演练轮）：候选槽与在役槽**同构建**时，严判据的「版本身份
#   不同」永远不成立 ⇒ 候选槽退役被拒 ⇒ 残留占端口 ⇒ 下一次部署 FATAL
#   「无法安全替换候选槽 b」。⇒ 必须有**候选槽专用退役**（判据：不在 upstream
#   + 不是主槽端口），且**两处**都要用它（部署前替换候选槽 / 收尾自愈）。
res["force_retire_candidate"] = (s.count("dd_force_retire_candidate_slot") >= 3
                                  and 'dd_force_retire_candidate_slot "$DD_CANDIDATE_CONTAINER" "$DD_CANDIDATE_PORT"' in s
                                  and 'dd_force_retire_candidate_slot "$_cand_name" "$_cand_port"' in s)
for k, v in res.items():
    print(f"{k}={'OK' if v else 'BAD'}")
PY
for key in guard_order heal_hooks drain_before_old_stop drain_before_secondary_stop present_branch policy_block guard_redirect orphan_secondary force_retire_candidate; do
  grep -qx "${key}=OK" "$TMP/static.txt" && ok "静态：${key}" || bad "静态：${key}"
done
if [[ -s "$TMP/static.err" ]]; then
  bad "静态判据段（python）报错：$(head -n 3 "$TMP/static.err" | tr '\n' ' ')"
fi

echo "== B. 收尾自愈（真函数 + 替身） =="
mkdir -p "$TMP/bin"
cat > "$TMP/lib_recover.sh" <<'SHIM'
DD_TARGET=211
MODE=deploy
DD_DEPLOY_COMPLETED=0
DD_RECOVERY_RAN=0
DD_CANDIDATE_CREATED=0
DD_CANDIDATE_SLOT=""
DD_ACTIVE_SLOT=""
DD_DUAL_ACTIVE_WAS_ACTIVE=0
DD_SLOT_A_PORT=8781
DD_SLOT_B_PORT=8783
CALLS="$TMP/calls.log"
: > "$CALLS"
log()  { printf '[%s] %s\n' "$DD_TARGET" "$*" >&2; }
warn() { printf '[%s] WARN: %s\n' "$DD_TARGET" "$*" >&2; }
dd_slot_port() { case "$1" in a) printf '8781' ;; b) printf '8783' ;; esac; }
dd_container_name() { printf 'llm-gateway-211-%s' "$1"; }
dd_upstream_port() { printf '%s' "${STUB_MAIN_PORT:-8781}"; }
dd_slot_ready() { [[ "$1" == "${STUB_READY_PORT:-8781}" ]]; }
dd_wait_ready_identity() { [[ "${STUB_OLD_READY:-0}" == "1" ]] && printf '["old", "1"]' || return 1; }
dd_switch_upstream() { printf 'switch %s\n' "$1" >> "$CALLS"; [[ "${STUB_SWITCH_OK:-1}" == "1" ]]; }
dd_remove_inactive_slot() { printf 'remove %s %s\n' "$1" "$2" >> "$CALLS"; return "${STUB_REMOVE_RC:-0}"; }
dd_start_secondary() { printf 'start_secondary\n' >> "$CALLS"; return "${STUB_SECONDARY_RC:-0}"; }
docker() { printf 'docker %s\n' "$*" >> "$CALLS"; return 0; }
SHIM
extract_fn dd_recover_deploy_state >> "$TMP/lib_recover.sh" || bad "抽取不到 dd_recover_deploy_state"

run_recover() {
  : > "$TMP/calls.log"
  ( set +e
    # shellcheck source=/dev/null
    source "$TMP/lib_recover.sh"
    local kv
    for kv in "$@"; do export "$kv"; done
    dd_recover_deploy_state
  ) > "$TMP/out.txt" 2>&1
  RC=$?
  OUT="$(cat "$TMP/out.txt")"
  CALLS="$(cat "$TMP/calls.log")"
}

# R1 已完成 ⇒ 什么都不做
run_recover DD_DEPLOY_COMPLETED=1
[[ -z "$CALLS" ]] && ok "已完成（完成标记=1）⇒ 自愈不做任何动作" || bad "已完成却动了现场：$CALLS"

# R2 非 deploy 模式 ⇒ 不做
run_recover MODE=status
[[ -z "$CALLS" ]] && ok "非 deploy 模式 ⇒ 自愈不做任何动作" || bad "非 deploy 模式却动了现场：$CALLS"

# R3 主行就绪 + 候选未服务 + 副节点被摘 ⇒ 保持服务、清候选、补挂副节点
run_recover DD_CANDIDATE_CREATED=1 DD_CANDIDATE_SLOT=b DD_DUAL_ACTIVE_WAS_ACTIVE=1
if [[ "$CALLS" == *"remove llm-gateway-211-b 8783"* && "$CALLS" == *"start_secondary"* &&
      "$CALLS" != *"switch "* && "$OUT" == *"保持不动"* ]]; then
  ok "主行就绪 ⇒ 不回滚；未服务候选槽清理；副节点补挂"
else
  bad "R3 不符：calls=$CALLS out=$OUT"
fi

# R4 主行不就绪 + 旧槽可拉起 ⇒ 拉起旧槽并切回
run_recover DD_ACTIVE_SLOT=a STUB_MAIN_PORT=8783 STUB_READY_PORT=8781 STUB_OLD_READY=1 DD_CANDIDATE_CREATED=1 DD_CANDIDATE_SLOT=b
if [[ "$CALLS" == *"docker start llm-gateway-211-a"* && "$CALLS" == *"switch 8781"* && "$OUT" == *"已拉起旧槽并切回"* ]]; then
  ok "主行不就绪 ⇒ 拉起旧槽并切回入口"
else
  bad "R4 不符：calls=$CALLS out=$OUT"
fi

# R5 候选槽正在服务 ⇒ 保留（不删正在服务的槽）
run_recover DD_CANDIDATE_CREATED=1 DD_CANDIDATE_SLOT=a STUB_MAIN_PORT=8781 STUB_READY_PORT=8781
if [[ "$CALLS" != *"remove "* && "$OUT" == *"正在服务"* ]]; then
  ok "候选槽正在服务 ⇒ 保留不删"
else
  bad "R5 不符：calls=$CALLS out=$OUT"
fi

# R6 主行与旧槽都不就绪 ⇒ 如实告警、不做破坏性动作、副节点仍补挂
run_recover STUB_MAIN_PORT=8783 STUB_READY_PORT=9999 STUB_OLD_READY=0 DD_CANDIDATE_CREATED=1 DD_CANDIDATE_SLOT=b DD_DUAL_ACTIVE_WAS_ACTIVE=1
if [[ "$CALLS" != *"switch "* && "$OUT" == *"需人工介入"* && "$CALLS" == *"start_secondary"* ]]; then
  ok "都起不来 ⇒ 告警 + 不乱切 + 仍补挂副节点"
else
  bad "R6 不符：calls=$CALLS out=$OUT"
fi

echo "== C. 入口自愈（真函数 + 替身） =="
cat > "$TMP/lib_heal.sh" <<'SHIM'
DD_TARGET=211
DD_SLOT_A_PORT=8781
DD_SLOT_B_PORT=8783
DD_NGINX_CONF="$TMP/nginx.conf"
DD_NGINX_UPSTREAM=ns_llm_gateway_upstream
DD_UPSTREAM_PORT_HELPER="$TMP/helper.sh"
CALLS="$TMP/calls.log"
: > "$CALLS"
log()  { printf '[%s] %s\n' "$DD_TARGET" "$*" >&2; }
warn() { printf '[%s] WARN: %s\n' "$DD_TARGET" "$*" >&2; }
dd_upstream_servers() {
  if [[ -s "$TMP/mainport" ]]; then printf '%s\n' "$(cat "$TMP/mainport")"; else printf '%s\n' "${STUB_PORTS:-8781}"; fi
}
dd_upstream_port() {
  if [[ -s "$TMP/mainport" ]]; then printf '%s' "$(cat "$TMP/mainport")"; else printf '%s' "${STUB_MAIN_PORT:-8781}"; fi
}
dd_slot_ready() { [[ "$1" == "${STUB_READY_PORT:-8781}" ]]; }
dd_switch_upstream() {
  printf 'switch %s\n' "$1" >> "$CALLS"
  [[ "${STUB_SWITCH_OK:-0}" == "0" ]] || return 1
  printf '%s' "$1" > "$TMP/mainport"
  return 0
}
nginx() { printf 'nginx %s\n' "$*" >> "$CALLS"; return "${STUB_NGINX_RC:-0}"; }
cp() { printf 'cp %s\n' "$*" >> "$CALLS"; command cp "$@"; }
SHIM
cat > "$TMP/helper.sh" <<'SHIM'
import os, sys
with open(os.environ.get("CALLS", "/dev/null"), "a", encoding="utf-8") as fh:
    fh.write("helper " + " ".join(sys.argv[1:]) + "\n")
sys.exit(int(os.environ.get("STUB_HELPER_RC", "0")))
SHIM
: > "$TMP/nginx.conf"
extract_fn dd_heal_upstream_slot_lines >> "$TMP/lib_heal.sh" || bad "抽取不到 dd_heal_upstream_slot_lines"

run_heal() {
  : > "$TMP/calls.log"
  : > "$TMP/mainport"
  ( set +e
    export CALLS="$TMP/calls.log"
    # shellcheck source=/dev/null
    source "$TMP/lib_heal.sh"
    local kv
    for kv in "$@"; do export "$kv"; done
    dd_heal_upstream_slot_lines
  ) > "$TMP/out.txt" 2>&1
  RC=$?
  OUT="$(cat "$TMP/out.txt")"
  CALLS="$(cat "$TMP/calls.log")"
}

# H1 双槽残留行（主行 8781 就绪）⇒ 摘掉 8783 并 reload
run_heal STUB_PORTS=$'8781\n8783' STUB_MAIN_PORT=8781 STUB_READY_PORT=8781
if [[ ${RC} -eq 0 && "$CALLS" == *"--remove-server 8783"* && "$CALLS" == *"nginx -s reload"* && "$OUT" == *"已摘除并 reload"* ]]; then
  ok "双槽残留行 ⇒ 摘除非主行并 reload"
else
  bad "H1 不符（rc=${RC}）：calls=$CALLS out=$OUT"
fi

# H2 主行不就绪、另一槽就绪 ⇒ 切到就绪槽
run_heal STUB_PORTS=8781 STUB_MAIN_PORT=8781 STUB_READY_PORT=8783
if [[ ${RC} -eq 0 && "$CALLS" == *"switch 8783"* && "$OUT" == *"已切到就绪的槽 8783"* ]]; then
  ok "主行不就绪 ⇒ 切到就绪的另一槽"
else
  bad "H2 不符（rc=${RC}）：calls=$CALLS out=$OUT"
fi

# H3 两槽都不就绪 ⇒ 不动现场，返回非 0
run_heal STUB_PORTS=8781 STUB_MAIN_PORT=8781 STUB_READY_PORT=9999
if [[ ${RC} -ne 0 && "$CALLS" != *"switch "* && "$CALLS" != *"--remove-server"* && "$OUT" == *"不动现场"* ]]; then
  ok "两槽都不就绪 ⇒ 不动现场并如实告警"
else
  bad "H3 不符（rc=${RC}）：calls=$CALLS out=$OUT"
fi

# H4 单主行且就绪 ⇒ 无动作
run_heal STUB_PORTS=8781 STUB_MAIN_PORT=8781 STUB_READY_PORT=8781
[[ ${RC} -eq 0 && -z "$CALLS" ]] && ok "单主行且就绪 ⇒ 无动作" || bad "H4 不符（rc=${RC}）：calls=$CALLS"

echo "== E. stdout 断开时收尾自愈仍执行（真机死法回归） =="
# ★ 真机死法（2026-12-22 中断演练）：本地 ssh 客户端被 TERM ⇒ 远端 stdout 管道
#   断开 ⇒ trap 里第一次 log() 写 stdout 触发 SIGPIPE ⇒ 进程当场死 ⇒
#   副节点没补挂、候选槽没清理（现场：upstream 缺 8784 行、候选槽仍占端口）。
#   ⇒ 修法：整段收尾重定向到**远端文件**。本段用「stdout 已关闭」模拟死法，
#   断言两件事：① 收尾动作（recover / 放锁）**照做**；② 收尾输出**落到远端文件**
#   （负控：去掉重定向 ⇒ 输出随 stdout 一起丢失 ⇒ 判红）。
_trap_stmt="$(sed -n '/^dd_install_exit_guard() {/,/^}/p' "$ENGINE" | grep -m1 "trap '")"
if [[ -z "$_trap_stmt" ]]; then
  bad "抽不出 dd_install_exit_guard 的 trap 语句"
else
  ok "已抽取真实 trap 语句"
  : > "$TMP/trace"
  rm -rf "$TMP/state"; mkdir -p "$TMP/state"
  cat > "$TMP/guard-test.sh" <<'EOF'
DD_STATE_DIR="$GUARD_STATE"
mkdir -p "$DD_STATE_DIR"
log()  { printf 'LOG %s\n' "$*" >> "$GUARD_TRACE"; }
warn() { printf 'WARN %s\n' "$*" >> "$GUARD_TRACE"; }
dd_kill_secondary_drain_bg() { printf 'KILLBG\n' >> "$GUARD_TRACE"; }
# ★ recover 的替身要**写 stdout**（真实实现里 log() 就是写 stdout）：
#   重定向生效 ⇒ 这行落进远端 recover 日志文件；重定向没生效 ⇒ stdout 已断 ⇒ 丢失。
dd_recover_deploy_state()    { printf 'RECOVER\n' >> "$GUARD_TRACE"; printf '收尾自愈：正在恢复现场\n'; }
dd_release_target_lock()     { printf 'UNLOCK\n' >> "$GUARD_TRACE"; }
dd_exit_guard_finalize()     { exit "${1:-0}"; }
# ★ 模拟死法：stdout 已断（ssh 客户端被杀）
exec 1>&-
eval "$GUARD_TRAP_STMT"
exit 3
EOF
  GUARD_STATE="$TMP/state" GUARD_TRACE="$TMP/trace" GUARD_TRAP_STMT="$_trap_stmt" \
    bash "$TMP/guard-test.sh" >/dev/null 2>&1
  rc=$?
  if grep -q 'RECOVER' "$TMP/trace" && grep -q 'UNLOCK' "$TMP/trace"; then
    ok "stdout 断开时收尾自愈与放锁**仍然执行**"
  else
    bad "stdout 断开时收尾没执行（trace=$(tr '\n' ';' < "$TMP/trace") rc=${rc}）"
  fi
  if grep -q 'KILLBG' "$TMP/trace"; then
    ok "收尾先收后台排空子进程"
  else
    bad "收尾没收后台排空子进程"
  fi
  _rlog="$(ls "$TMP/state"/deploy-recover-*.log 2>/dev/null | head -1)"
  if [[ -n "$_rlog" && -s "$_rlog" ]] && grep -q '收尾自愈' "$_rlog"; then
    ok "收尾输出落到远端文件（断管道也不丢证据）"
  else
    bad "收尾输出没落到远端文件（文件=${_rlog:-<无>}）"
  fi
fi

echo "== F. 候选槽专用退役（同构建时严判据不适用） =="
extract_fn dd_force_retire_candidate_slot >> "$TMP/lib_force.sh" 2>/dev/null \
  || { bad "抽取不到 dd_force_retire_candidate_slot"; }
if [[ -s "$TMP/lib_force.sh" ]]; then
  ok "已抽取 dd_force_retire_candidate_slot"
  cat > "$TMP/lib_force_shim.sh" <<'SHIM'
log()  { printf '[%s] %s\n' "$DD_TARGET" "$*" >&2; }
warn() { printf '[%s] WARN: %s\n' "$DD_TARGET" "$*" >&2; }
dd_single_slot_port() { printf '%s\n' "$STUB_MAIN_PORT"; }
dd_upstream_servers() { printf '%s\n' "$STUB_UPSTREAM_PORTS"; }
dd_stop_container() { printf 'STOP %s\n' "$1" >> "$STUB_TRACE"; return 0; }
docker() {
  case "${1:-}" in
    inspect) [[ "${STUB_CONTAINER_EXISTS:-1}" == "1" ]] && return 0; return 1 ;;
    rm) printf 'RM %s\n' "$*" >> "$STUB_TRACE"; return 0 ;;
    *) return 0 ;;
  esac
}
SHIM
  run_force() { # run_force <主槽端口> <upstream端口列表> <待退役端口>
    local _main="$1" _ports="$2" _p="$3"
    (
      set -uo pipefail
      export STUB_MAIN_PORT="$_main" STUB_UPSTREAM_PORTS="$_ports" STUB_TRACE="$TMP/force.trace"
      export STUB_CONTAINER_EXISTS=1 DD_TARGET=211
      # shellcheck source=/dev/null
      source "$TMP/lib_force_shim.sh"
      # shellcheck source=/dev/null
      source "$TMP/lib_force.sh"
      dd_force_retire_candidate_slot "llm-gateway-211-x" "$_p"
    ) >/dev/null 2>&1
  }
  # F1 端口不在 upstream 且不是主槽 ⇒ 退役
  : > "$TMP/force.trace"
  run_force 8781 "8781" 8783
  if grep -q '^STOP llm-gateway-211-x$' "$TMP/force.trace"; then
    ok "候选槽不在 upstream 且不是主槽 ⇒ 退役（停+删）"
  else
    bad "候选槽该退役却没退役（trace=$(tr '\n' ';' < "$TMP/force.trace")）"
  fi
  # F2 端口就是主槽 ⇒ 拒绝
  : > "$TMP/force.trace"
  run_force 8781 "8781" 8781
  if [[ ! -s "$TMP/force.trace" ]]; then
    ok "待退役端口就是主槽 ⇒ 拒绝（在役槽保护）"
  else
    bad "主槽被当成候选槽退役了（trace=$(tr '\n' ';' < "$TMP/force.trace")）"
  fi
  # F3 端口仍在 upstream ⇒ 拒绝
  : > "$TMP/force.trace"
  run_force 8781 "8781
8783" 8783
  if [[ ! -s "$TMP/force.trace" ]]; then
    ok "待退役端口仍在 upstream ⇒ 拒绝（还有流量会过去）"
  else
    bad "upstream 里的端口被退役了（trace=$(tr '\n' ';' < "$TMP/force.trace")）"
  fi
  # F4 ★ upstream 列表**读不出来**（conf 不可读）⇒ 必须不动现场
  #   （否则会把「读不到」误当成「不在 upstream」⇒ 误删在役槽）
  : > "$TMP/force.trace"
  run_force 8781 "" 8783
  if [[ ! -s "$TMP/force.trace" ]]; then
    ok "upstream 列表读不出来 ⇒ 拒绝退役（宁可不删，也不误删在役槽）"
  else
    bad "读不到 upstream 列表却仍退役了（trace=$(tr '\n' ';' < "$TMP/force.trace")）"
  fi
fi

echo "== D. 停机前等在途连接排空 =="
cat > "$TMP/bin/ss" <<'SHIM'
#!/usr/bin/env bash
n="${STUB_SS_SEQ:-0}"
# 依次返回 STUB_SS_SEQ 个连接，每次少一条；用尽后恒为 0
if [[ "$n" == "always" ]]; then printf 'ESTAB\n'; exit 0; fi
if (( n > 0 )); then
  i=0; while (( i < n )); do printf 'ESTAB\n'; i=$((i+1)); done
  exit 0
fi
exit 0
SHIM
cat > "$TMP/bin/sleep" <<'SHIM'
#!/usr/bin/env bash
exit 0
SHIM
chmod +x "$TMP/bin/ss" "$TMP/bin/sleep"
cat > "$TMP/lib_drain.sh" <<'SHIM'
DD_TARGET=211
log()  { printf '[%s] %s\n' "$DD_TARGET" "$*" >&2; }
warn() { printf '[%s] WARN: %s\n' "$DD_TARGET" "$*" >&2; }
SHIM
extract_fn dd_wait_old_slot_drained >> "$TMP/lib_drain.sh" || bad "抽取不到 dd_wait_old_slot_drained"

# D1 有连接 ⇒ 等到排空（sleep 垫片让等待瞬时完成），返回 0
( set +e
  export PATH="$TMP/bin:$PATH" STUB_SS_SEQ=0
  # shellcheck source=/dev/null
  source "$TMP/lib_drain.sh"
  dd_wait_old_slot_drained 8781
) > "$TMP/out.txt" 2>&1
[[ $? -eq 0 ]] && ok "无在途连接 ⇒ 立即返回 0" || bad "D1 rc≠0：$(cat "$TMP/out.txt")"

( set +e
  export PATH="$TMP/bin:$PATH" STUB_SS_SEQ=always DD_OLD_SLOT_DRAIN_WAIT=6
  # shellcheck source=/dev/null
  source "$TMP/lib_drain.sh"
  dd_wait_old_slot_drained 8781
) > "$TMP/out.txt" 2>&1
rc=$?
if [[ $rc -eq 0 && "$(cat "$TMP/out.txt")" == *"将被切断"* ]]; then
  ok "预算用尽仍有连接 ⇒ 告警但不阻断（rc=0）"
else
  bad "D2 不符（rc=${rc}）：$(cat "$TMP/out.txt")"
fi

echo "== E. 预构建镜像已在目标机（跳过上传与 load） =="
cat > "$TMP/bin/docker" <<'SHIM'
#!/usr/bin/env bash
case "$1 $2" in
  "image inspect")
    shift 2
    fmt=""; ref=""
    while [[ $# -gt 0 ]]; do
      case "$1" in
        --format) fmt="$2"; shift 2 ;;
        *) ref="$1"; shift ;;
      esac
    done
    [[ "${STUB_IMG_EXISTS:-1}" == "1" ]] || exit 1
    case "$fmt" in
      *".Id"*) printf '%s\n' "${STUB_IMG_ID:-sha256:abc}" ;;
      *".Os"*) printf 'linux/amd64\n' ;;
      "") exit 0 ;;
      *) exit 0 ;;
    esac
    ;;
  "tag "*) printf 'tag %s\n' "$*" >> "${CALLS:-/dev/null}" ;;
  *) exit 0 ;;
esac
SHIM
chmod +x "$TMP/bin/docker"
cat > "$TMP/lib_load.sh" <<'SHIM'
DD_TARGET=211
DD_GW_IMAGE=llm-gateway-211
log()  { printf '[%s] %s\n' "$DD_TARGET" "$*" >&2; }
warn() { printf '[%s] WARN: %s\n' "$DD_TARGET" "$*" >&2; }
die()  { printf '[%s] FATAL: %s\n' "$DD_TARGET" "$*" >&2; exit 1; }
SHIM
extract_fn dd_load_prebuilt_image >> "$TMP/lib_load.sh" || bad "抽取不到 dd_load_prebuilt_image"

run_load() {
  : > "$TMP/calls.log"
  ( set +e
    export PATH="$TMP/bin:$PATH" CALLS="$TMP/calls.log"
    # shellcheck source=/dev/null
    source "$TMP/lib_load.sh"
    local kv
    for kv in "$@"; do export "$kv"; done
    dd_load_prebuilt_image
  ) > "$TMP/out.txt" 2>&1
  RC=$?
  OUT="$(cat "$TMP/out.txt")"
}

run_load DD_PREBUILT_IMAGE_PRESENT=1 DD_PREBUILT_IMAGE_REF=llm-gateway-local:x DD_PREBUILT_IMAGE_ID=sha256:abc
if [[ ${RC} -eq 0 && "$OUT" == *"跳过上传与 load"* && "$(cat "$TMP/calls.log")" == *"tag llm-gateway-local:x llm-gateway-211"* ]]; then
  ok "镜像已在目标机 ⇒ 跳过 load，复核 ID/平台后 tag"
else
  bad "E1 不符（rc=${RC}）：out=$OUT calls=$(cat "$TMP/calls.log")"
fi

run_load DD_PREBUILT_IMAGE_PRESENT=1 DD_PREBUILT_IMAGE_REF=llm-gateway-local:x DD_PREBUILT_IMAGE_ID=sha256:other
[[ ${RC} -ne 0 && "$OUT" == *"ID 不一致"* ]] && ok "镜像已在目标机但 ID 不符 ⇒ fail-closed" || bad "E2 不符（rc=${RC}）：$OUT"

run_load DD_PREBUILT_IMAGE_PRESENT=1 DD_PREBUILT_IMAGE_REF=llm-gateway-local:x DD_PREBUILT_IMAGE_ID=sha256:abc STUB_IMG_EXISTS=0
[[ ${RC} -ne 0 && "$OUT" == *"找不到"* ]] && ok "声明已在场但镜像不存在 ⇒ fail-closed" || bad "E3 不符（rc=${RC}）：$OUT"

echo "=========================================="
printf '通过 %d / 失败 %d\n' "$PASS" "$FAIL"
if (( FAIL > 0 )); then
  printf '失败项：\n'; printf '  - %s\n' "${FAILED_NAMES[@]}"
  exit 1
fi
