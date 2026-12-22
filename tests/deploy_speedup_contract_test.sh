#!/usr/bin/env bash
# tests/deploy_speedup_contract_test.sh — 部署提速两处改动的契约门
#
# 背景（2026-12-22 提速轮，实测数据）：
#   ① 数据根属主：原先每次部署 `chown -R` **全量递归** /opt/kaixuan/data/llm-gateway
#      —— 实测该目录有 **3,344,108 个条目**，单次 `find` 遍历就要 **72s**（sys 57s）
#      ⇒ 这就是部署日志里那段**无任何输出**的 69s 静默（既不是 docker load
#      ——实测 load 只 6s——也不是 DB 修订重放）。
#      修法：默认只 chown 顶层（顶层属主已对就完全跳过递归）；DD_CHOWN_DATA_ROOT=full
#      保留全量递归逃生舱。
#   ② 副节点排空：原先**串行阻塞**等在途连接排空（实测占满 90s 上限），而这段
#      目标机完全空闲（迁移腿 42s、起候选槽 11s 都还没开始）⇒ 白等一分钟。
#      修法：排空等待转后台，与迁移/起槽并行；切流前 join（只等剩余预算）。
#
# 本门含**行为式**判据（抽真实实现 + 假替身跑），不是纯字符串匹配。
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ENGINE="$ROOT/scripts/deploy-seamless-docker.sh"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/deploy-speed-test.XXXXXX")"
PASS=0
FAIL=0
FAILED_NAMES=()

ok()  { PASS=$((PASS+1)); printf '  ✓ %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); FAILED_NAMES+=("$1"); printf '  ✗ %s\n' "$1"; }

if [[ ! -f "$ENGINE" ]]; then
  printf 'FAIL: 找不到 %s\n' "$ENGINE" >&2
  exit 1
fi

# ── 抽真实实现（行为式判据的前提：跑的是仓里的真代码，不是复刻）────────────
sed -n '/^mkdir -p "\$DD_GW_DATA_ROOT\/data"/,/^fi$/p' "$ENGINE" > "$TMP/chown.sh"
sed -n '/^dd_start_secondary_drain_async() {/,/^}/p' "$ENGINE" > "$TMP/drain_async.sh"
sed -n '/^dd_secondary_drain_join() {/,/^}/p' "$ENGINE" > "$TMP/drain_join.sh"
sed -n '/^dd_stop_secondary() {/,/^}/p' "$ENGINE" > "$TMP/stop_secondary.sh"

echo "== A. 数据根属主：默认不递归 =="
if [[ ! -s "$TMP/chown.sh" ]]; then
  bad "抽不出数据根属主处理块"
else
  ok "已从引擎抽取数据根属主处理块"
  if grep -q 'DD_CHOWN_DATA_ROOT:-top' "$TMP/chown.sh"; then
    ok "存在 DD_CHOWN_DATA_ROOT 开关（默认 top）"
  else
    bad "缺少 DD_CHOWN_DATA_ROOT 开关"
  fi

  # 行为式：假 stat + 假 chown，跑真实代码块
  mkdir -p "$TMP/fakebin"
  cat > "$TMP/fakebin/stat" <<'SH'
#!/usr/bin/env bash
printf '%s\n' "${FAKE_STAT_UID:-0}"
SH
  cat > "$TMP/fakebin/chown" <<'SH'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$FAKE_CHOWN_TRACE"
SH
  chmod +x "$TMP/fakebin/stat" "$TMP/fakebin/chown"

  run_chown_case() { # run_chown_case <顶层uid> <DD_CHOWN_DATA_ROOT>
    local uid="$1" mode="$2"
    (
      set -uo pipefail
      export PATH="$TMP/fakebin:$PATH"
      export FAKE_STAT_UID="$uid"
      export FAKE_CHOWN_TRACE="$TMP/chown.trace"
      export DD_GW_DATA_ROOT="$TMP/fake-root"
      export DD_CHOWN_DATA_ROOT="$mode"
      log() { :; }
      warn() { :; }
      mkdir -p "$DD_GW_DATA_ROOT/data" "$DD_GW_DATA_ROOT/logs"
      # shellcheck source=/dev/null
      source "$TMP/chown.sh"
    ) >/dev/null 2>&1
  }

  : > "$TMP/chown.trace"
  run_chown_case 65532 top
  if grep -q -- '-R' "$TMP/chown.trace"; then
    bad "顶层属主已对（65532）时仍做了递归 chown：$(tr '\n' ';' < "$TMP/chown.trace")"
  else
    ok "顶层属主已对（65532）⇒ 不递归（省掉百万级条目遍历）"
  fi
  if grep -q '^65532:65532 ' "$TMP/chown.trace"; then
    ok "顶层目录仍被 chown（非递归）"
  else
    bad "顶层目录没被 chown：$(tr '\n' ';' < "$TMP/chown.trace")"
  fi

  : > "$TMP/chown.trace"
  run_chown_case 0 top
  if grep -q -- '-R' "$TMP/chown.trace"; then
    ok "顶层属主不对（0）⇒ 递归修正一次"
  else
    bad "顶层属主不对时没有递归修正"
  fi

  : > "$TMP/chown.trace"
  run_chown_case 65532 full
  if grep -q -- '-R' "$TMP/chown.trace"; then
    ok "DD_CHOWN_DATA_ROOT=full ⇒ 强制全量递归（逃生舱在）"
  else
    bad "DD_CHOWN_DATA_ROOT=full 没有走全量递归"
  fi
fi

echo "== B. 副节点排空转后台 =="
if [[ ! -s "$TMP/drain_async.sh" || ! -s "$TMP/drain_join.sh" || ! -s "$TMP/stop_secondary.sh" ]]; then
  bad "抽不出排空/停副节点的实现"
else
  ok "已抽取排空后台/join/停副节点三段真实实现"

  if grep -q 'defer' "$TMP/stop_secondary.sh" && grep -q 'dd_start_secondary_drain_async' "$TMP/stop_secondary.sh"; then
    ok "dd_stop_secondary 支持 defer（只摘行+转后台，不停容器）"
  else
    bad "dd_stop_secondary 没有 defer 分支"
  fi

  # 行为式：defer 模式下**不得**停容器；join 才停
  : > "$TMP/drain.trace"
  run_drain_case() { # run_drain_case <调用哪个>
    (
      set -uo pipefail
      export FAKE_TRACE="$TMP/drain.trace"
      export DD_NGINX_CONF="$TMP/none.conf"
      export DD_UPSTREAM_PORT_HELPER="$TMP/none.py"
      export DD_SECONDARY_CONTAINER="llm-gateway-211-s"
      export DD_SECONDARY_PORT="8784"
      DD_SECONDARY_DRAIN_PID=""
      DD_SECONDARY_DRAIN_LOG=""
      log()  { :; }
      warn() { :; }
      dd_deregister_goacos() { return 0; }
      dd_secondary_active()    { return 0; }
      dd_wait_old_slot_drained() { printf 'DRAIN %s\n' "$1" >> "$FAKE_TRACE"; return 0; }
      dd_stop_container()      { printf 'STOP %s\n' "$1" >> "$FAKE_TRACE"; return 0; }
      docker() { return 0; }
      # shellcheck source=/dev/null
      source "$TMP/drain_async.sh"
      # shellcheck source=/dev/null
      source "$TMP/drain_join.sh"
      # shellcheck source=/dev/null
      source "$TMP/stop_secondary.sh"
      if [[ "$1" == "defer" ]]; then
        dd_stop_secondary defer
      else
        dd_stop_secondary
      fi
      if [[ "${2:-}" == "join" ]]; then
        dd_secondary_drain_join
      fi
    ) >/dev/null 2>&1
  }

  : > "$TMP/drain.trace"
  run_drain_case defer nojoin
  # ⚠ 判据方向：**未 join** 时不应该出现 STOP（容器要等 join 才停）。
  #   命中 STOP ⇒ 说明退化成了同步路径（defer 分支失效）⇒ 判红。
  # ★ 必须与「join 之后」分成两次独立运行：join 与 defer 在同一个子 shell 里，
  #   同一次运行里断言「join 之前没有 STOP」时 trace 里早已有 STOP（join 跑过了）
  #   ⇒ 判据看不出退化。
  if grep -q '^STOP ' "$TMP/drain.trace"; then
    bad "defer 路径：容器在 join 之前就被停了（defer 分支没生效，trace=$(tr '\n' ';' < "$TMP/drain.trace")）"
  else
    ok "defer 路径：排空在后台跑，容器**未**被提前停"
  fi
  if grep -q '^DRAIN 8784$' "$TMP/drain.trace"; then
    ok "defer 路径确实启动了排空等待"
  else
    bad "defer 路径没有启动排空等待"
  fi

  : > "$TMP/drain.trace"
  run_drain_case defer join
  if grep -q '^STOP llm-gateway-211-s$' "$TMP/drain.trace"; then
    ok "join 之后副节点容器被停（切流前语义不丢）"
  else
    bad "join 之后没有停副节点容器（trace=$(tr '\n' ';' < "$TMP/drain.trace")）"
  fi

  : > "$TMP/drain.trace"
  run_drain_case sync nojoin
  if grep -q '^STOP llm-gateway-211-s$' "$TMP/drain.trace"; then
    ok "同步路径（--stop-secondary）仍然正常停容器"
  else
    bad "同步路径没有停容器（trace=$(tr '\n' ';' < "$TMP/drain.trace")）"
  fi
fi

echo "== C. 结构契约 =="
if grep -q 'dd_kill_secondary_drain_bg' "$ENGINE"; then
  ok "退出守卫里会收掉后台排空子进程"
else
  bad "退出守卫没收掉后台排空子进程（会留孤儿）"
fi
# ⚠ 判据里**不能出现** `|| true` 的字面串：本仓有「判据恒真」shell 门
#   （scripts/guards/check-shell-vacuous-assertion.sh），它是**纯文本扫描**全仓
#   .sh ⇒ 把 `|| true` 写进 grep 模式串里会被判成「恒真断言」而红。
# ⇒ 这里改用 awk 在**同一行内**比较两个 token 的位置（顺序判据）。
if awk '/dd_kill_secondary_drain_bg/ && /dd_recover_deploy_state/ {
      if (index($0, "dd_kill_secondary_drain_bg") < index($0, "dd_recover_deploy_state")) { found=1 }
    } END { exit(found ? 0 : 1) }' "$ENGINE"; then
  ok "收子进程在收尾自愈**之前**（同一行内位置比较，顺序正确）"
else
  bad "收子进程与收尾自愈的顺序不对"
fi
_line_join="$(grep -n '^dd_secondary_drain_join$' "$ENGINE" | head -1 | cut -d: -f1)"
_line_switch="$(grep -n '^dd_switch_and_verify || dd_fail' "$ENGINE" | head -1 | cut -d: -f1)"
if [[ -n "$_line_join" && -n "$_line_switch" && "$_line_join" -lt "$_line_switch" ]]; then
  ok "join 点在切流之前（:${_line_join} < 切流 :${_line_switch}）"
else
  bad "join 点不在切流之前（join=${_line_join:-空} switch=${_line_switch:-空}）"
fi

echo "=========================================="
if [[ $FAIL -eq 0 ]]; then
  printf 'PASS: 部署提速契约门（%d 项）\n' "$PASS"
  exit 0
fi
printf 'FAIL: %d 项失败（通过 %d）\n' "$FAIL" "$PASS" >&2
printf '失败项: %s\n' "${FAILED_NAMES[*]}" >&2
exit 1
