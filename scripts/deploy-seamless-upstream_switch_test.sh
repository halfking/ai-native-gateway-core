#!/usr/bin/env bash
# scripts/deploy-seamless-upstream_switch_test.sh —— 蓝绿「切流」语义守卫门。
#
# ★ 缘起（★ 2026-12-15 154 生产 502 事故 ★）：
#   21:25:52 目标机 nginx 报 `[emerg] host not found in upstream
#   "rm-bp1ogfdwdq304ubea.mysql.rds.aliyuncs.com:3306"`（★ 与网关无关的第三方
#   upstream 写死在 nginx.conf 的 stream 块里 ★ ⇒ 它的 DNS 抖动会让**每一次
#   nginx reload 都可能失败**）⇒ 部署回滚路径 `zd_switch_upstream` 走进失败分支
#   ⇒ **把 upstream 片段还原成候选端口** ⇒ 而调用方 `_bluegreen_abort` 用
#   `|| true` 吞掉失败、**照样停了候选** ⇒ ⇒ nginx 指向一个已停端口 ⇒
#   **生产全量 502**。
#
# ★ 本门把修法钉成常设判据 ★（★ 判据要指名形态，不只是断言退出码非零 ★）：
#   ① 瞬时失败（DNS 抖动）**必须重试**、并最终切到目标端口；
#   ② 持续失败 ⇒ **必须判失败**、且 **upstream 片段还原为切流前的内容**；
#   ③ reload 返回 0 但生效配置里没有目标端口 ⇒ **必须判失败**（半切换态）；
#   ④ `_bluegreen_abort` 在**路由没恢复**时 ⇒ **不许停候选**（不许制造 502）。
#
# 用法: bash scripts/deploy-seamless-upstream_switch_test.sh [engine]
set -uo pipefail
ENGINE="${1:-scripts/deploy-seamless.sh}"
PASS=0; FAIL=0
ok()  { echo "  ✓ $1"; PASS=$((PASS+1)); }
bad() { echo "  ✗ $1"; FAIL=$((FAIL+1)); }

[[ -f "$ENGINE" ]] || { echo "✗ 找不到引擎：$ENGINE"; exit 2; }

FNS="$(sed -n '/^host_switch_upstream_verified() {/,/^}/p' "$ENGINE")"
[[ -n "$FNS" ]] || { echo "✗ 引擎里提取不到 host_switch_upstream_verified() —— 切流修法被搬走了"; exit 2; }
ABORT_FN="$(sed -n '/^_bluegreen_abort() {/,/^}/p' "$ENGINE")"
[[ -n "$ABORT_FN" ]] || { echo "✗ 引擎里提取不到 _bluegreen_abort() —— 回滚保护被搬走了"; exit 2; }

# ── 沙箱：假目标机 ───────────────────────────────────────────────────────────
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT
FRAG="$TMP/run/active-upstream.conf"
mkdir -p "$TMP/run" "$TMP/releases/old" "$TMP/releases/new"

STATE="$TMP/state"; : > "$STATE"
log_state() { echo "$1" >> "$STATE"; }
# 取某个键的最新值（形如 key=value ⇒ 只返回 value）
state_get() { sed -n "s/^$1=//p" "$STATE" 2>/dev/null | tail -n1; }

reset_host() {
  : > "$STATE"
  printf 'server 127.0.0.1:8781 max_fails=3 fail_timeout=10s;\n' > "$FRAG"
  log_state "effective=server 127.0.0.1:8781 max_fails=3 fail_timeout=10s;"
  log_state "nginx_t_fail=0"
  log_state "nginx_reload_fail=0"
  log_state "stops=0"
  log_state "marker=0"
  log_state "links=0"
}

# 假 remote_ssh：按命令串分派，模拟一台 nginx + systemd 的目标机
remote_ssh() {
  local cmd="$1"
  case "$cmd" in
    *"cat "*active-upstream.conf*|*"cat '"*active-upstream.conf*)
      cat "$FRAG" 2>/dev/null || true
      return 0
      ;;
    *active-upstream.conf.tmp*)
      # 写片段有两种形态：
      #   ① `printf 'server 127.0.0.1:%s ...' '<port>' > tmp && mv`（切流）
      #   ② `printf '%s\n' '<content>' > tmp && mv`（失败还原）
      if printf '%s' "$cmd" | grep -q "server 127.0.0.1:%s"; then
        local port
        port="$(printf '%s' "$cmd" | grep -o "'[0-9]\{1,5\}'" | tail -n1 | tr -d "'")"
        [[ -n "$port" ]] || port=0
        printf 'server 127.0.0.1:%s max_fails=3 fail_timeout=10s;\n' "$port" > "$FRAG"
        log_state "frag_written=$port"
      else
        local content
        content="$(printf '%s' "$cmd" | sed -n "s/.*printf '%s\\\\n' '\(.*\)' > .*/\1/p")"
        [[ -n "$content" ]] || content="$(cat "$FRAG" 2>/dev/null)"
        printf '%s\n' "$content" > "$FRAG"
        log_state "frag_restored=1"
      fi
      return 0
      ;;
    *"nginx -t"*)
      local n; n="$(state_get 'nginx_t_fail')"; n="${n:-0}"
      if [[ "$n" -gt 0 ]]; then
        log_state "nginx_t_fail=$((n-1))"
        echo 'nginx: [emerg] host not found in upstream "rm-xxxx.mysql.rds.aliyuncs.com:3306" in /etc/nginx/nginx.conf:13'
        return 1
      fi
      echo 'nginx: configuration file /etc/nginx/nginx.conf test is successful'
      return 0
      ;;
    *"nginx -s reload"*)
      local n; n="$(state_get 'nginx_reload_fail')"; n="${n:-0}"
      if [[ "$n" -gt 0 ]]; then
        log_state "nginx_reload_fail=$((n-1))"
        echo 'nginx: [emerg] host not found in upstream "rm-xxxx.mysql.rds.aliyuncs.com:3306" in /etc/nginx/nginx.conf:13'
        return 1
      fi
      # reload 成功 ⇒ 生效配置＝当前片段内容
      local cur; cur="$(cat "$FRAG" 2>/dev/null)"
      log_state "effective=$cur"
      return 0
      ;;
    *"nginx -T"*)
      local port; port="$(printf '%s' "$cmd" | sed -n "s/.*127\.0\.0\.1:\([0-9]*\).*/\1/p")"
      local eff; eff="$(state_get 'effective')"
      if printf '%s' "$eff" | grep -q "127.0.0.1:$port"; then return 0; fi
      return 1
      ;;
    *"systemctl stop"*)
      log_state "stops=$(( $(state_get 'stops') + 1 ))"
      return 0
      ;;
    *"ABORT-ROUTE-UNRESTORED"*)
      log_state "marker=1"
      return 0
      ;;
    *"ln -sfn"*)
      log_state "links=1"
      return 0
      ;;
    *)
      return 0
      ;;
  esac
}

# 引擎的日志桩（与本门自己的 ok/bad 计数同名会互相遮蔽 ⇒ 改名隔离）
engine_ok()   { echo "  [engine ok] $1"; }
engine_warn() { echo "  [engine warn] $1"; }
engine_err()  { echo "  [engine err] $1"; }
zd_stop_candidate() { remote_ssh "systemctl stop '$2'"; }
REMOTE_ROOT="$TMP"; BIN_NAME="gateway"; SERVICE_NAME="svc"; TARGET="test"; SSH_CMD="remote_ssh"

# 载入被测函数（离线、不触网）；把引擎里的 ok/warn/err 调用改指向 engine_* 桩
load_fn() { # <函数文本>
  printf '%s\n' "$1" | sed -E 's/^([[:space:]]*)(ok|warn|err) /\1engine_\2 /'
}
eval "$(load_fn "$FNS")"
eval "$(load_fn "$ABORT_FN")"

# ── [1] 瞬时 DNS 失败 ⇒ 必须重试并最终切到目标端口 ───────────────────────────
echo "[1] 瞬时失败（nginx -t 连续 2 次失败）后重试成功"
reset_host
log_state "nginx_t_fail=2"
NGINX_SWITCH_ATTEMPTS=6 NGINX_SWITCH_RETRY_DELAY=0 \
  host_switch_upstream_verified "$FRAG" 8782 "switch" >/dev/null 2>&1
rc=$?
if [[ "${rc}" -eq 0 ]]; then ok "重试后判定成功（rc=0）"; else bad "重试后仍判失败（rc=${rc}）—— 瞬时 DNS 失败被当成判死理由"; fi
if grep -q "127.0.0.1:8782" "$FRAG"; then ok "upstream 片段＝目标端口 8782"; else bad "upstream 片段不是目标端口：$(cat "$FRAG")"; fi
if printf '%s' "$(state_get 'effective')" | grep -q "127.0.0.1:8782"; then ok "生效配置已读回确认 8782"; else bad "生效配置读回不到 8782：$(state_get 'effective')"; fi

# ── [2] 持续失败 ⇒ 判失败 ＋ 片段还原 ────────────────────────────────────────
echo "[2] 持续失败（nginx -t 一直失败）"
reset_host
log_state "nginx_t_fail=99"
before="$(cat "$FRAG")"
NGINX_SWITCH_ATTEMPTS=3 NGINX_SWITCH_RETRY_DELAY=0 \
  host_switch_upstream_verified "$FRAG" 8782 "switch" >/dev/null 2>&1
rc=$?
if [[ "${rc}" -ne 0 ]]; then ok "判定失败（rc=${rc}）"; else bad "持续失败却判成功（rc=0）—— 会带着没切流的假象上线"; fi
after="$(cat "$FRAG")"
if [[ "$after" == "$before" ]]; then ok "upstream 片段已还原为切流前的内容"; else bad "upstream 片段未还原：[$before] → [$after]"; fi
if printf '%s' "$(state_get 'effective')" | grep -q "127.0.0.1:8781"; then ok "生效配置仍指向旧端口 8781"; else bad "生效配置被改动：$(state_get 'effective')"; fi

# ── [3] reload 返回 0 但生效配置没换 ⇒ 判失败（半切换态）────────────────────
echo "[3] reload 返回 0 但 nginx -T 读回不到目标端口 ⇒ 判失败"
reset_host
remote_ssh_orig="$(declare -f remote_ssh)"
remote_ssh() {
  case "$1" in
    *"nginx -T"*) return 1 ;;
    *) remote_ssh_orig "$1" ;;
  esac
}
NGINX_SWITCH_ATTEMPTS=2 NGINX_SWITCH_RETRY_DELAY=0 \
  host_switch_upstream_verified "$FRAG" 8782 "switch" >/dev/null 2>&1
rc=$?
eval "$remote_ssh_orig"
if [[ "${rc}" -ne 0 ]]; then ok "半切换态被判失败（rc=${rc}）"; else bad "半切换态被判成功（rc=0）—— 文件说新、流量走旧会被放过"; fi

# ── [4] 回滚：路由没恢复 ⇒ 不许停候选 ───────────────────────────────────────
echo "[4] _bluegreen_abort 在路由恢复失败时保留候选（不许制造 502）"
reset_host
log_state "nginx_t_fail=99"
NGINX_SWITCH_ATTEMPTS=2 NGINX_SWITCH_RETRY_DELAY=0 \
  _bluegreen_abort "test" "old" 8781 8782 "svc-canary@8782" "$FRAG" "svc@8781" >/dev/null 2>&1
stops="$(state_get 'stops')"
if [[ "${stops:-0}" -eq 0 ]]; then ok "候选实例未被停止（stops=0）⇒ 不会 502"; else bad "候选实例被停了（stops=${stops}）⇒ nginx 会指向死端口"; fi
if [[ "$(state_get 'marker')" == "1" ]]; then ok "已写 ABORT-ROUTE-UNRESTORED 标记"; else bad "缺 ABORT-ROUTE-UNRESTORED 标记 ⇒ 运维看不到异常"; fi

# ── [5] 回滚：路由恢复成功 ⇒ 停候选 + 符号链接还原 ───────────────────────────
echo "[5] _bluegreen_abort 在路由恢复成功时完成回滚"
reset_host
NGINX_SWITCH_ATTEMPTS=3 NGINX_SWITCH_RETRY_DELAY=0 \
  _bluegreen_abort "test" "old" 8781 8782 "svc-canary@8782" "$FRAG" "svc@8781" >/dev/null 2>&1
stops="$(state_get 'stops')"
if [[ "${stops:-0}" -ge 1 ]]; then ok "候选实例已停（stops=${stops}）"; else bad "路由已恢复却没停候选（stops=${stops}）"; fi
if printf '%s' "$(state_get 'effective')" | grep -q "127.0.0.1:8781"; then ok "生效上游已回到旧端口 8781"; else bad "生效上游没回到旧端口：$(state_get 'effective')"; fi

# ── [6] 结构：旧实现不得复活（`|| true` 吞掉切流失败）───────────────────────
echo "[6] 结构守卫：_bluegreen_abort 不得再出现 zd_switch_upstream"
if sed -n '/^_bluegreen_abort() {/,/^}/p' "$ENGINE" | grep -q 'zd_switch_upstream'; then
  bad "_bluegreen_abort 里仍直接调 zd_switch_upstream（失败被吞的老路）"
else
  ok "_bluegreen_abort 不再走 zd_switch_upstream（改走带验证的切流）"
fi

# ── [7] 结构守卫：切流失败分支不得无条件停候选 ────────────────────────────
echo "[7] 结构守卫：do_deploy 的切流失败分支必须按「生效配置是否已回到旧端口」分流"
BRANCH="$(sed -n '/if ! host_switch_upstream_verified/,/^  fi$/p' "$ENGINE")"
if [[ -z "$BRANCH" ]]; then
  bad "提取不到 do_deploy 的切流失败分支（★ 分支形态被搬走了 ★）"
elif printf '%s' "$BRANCH" | grep -q 'NGINX_ROUTE_RESTORED'; then
  ok "切流失败分支按 NGINX_ROUTE_RESTORED 分流（★ 不再无条件停候选 ★）"
else
  bad "切流失败分支没有按 NGINX_ROUTE_RESTORED 分流 ⇒ 无条件停候选 ⇒ nginx 可能指向已停端口 ⇒ 全量 502"
fi
if printf '%s' "$BRANCH" | grep -q 'ABORT-ROUTE-UNRESTORED'; then
  ok "切流失败分支在路由未恢复时落 ABORT-ROUTE-UNRESTORED 标记"
else
  bad "切流失败分支缺 ABORT-ROUTE-UNRESTORED 标记 ⇒ 运维看不到异常"
fi

# ── [8] 行为：路由未确认恢复 ⇒ 不许停候选（不许制造 502）──────────────────
echo "[8] 行为：切流失败且生效配置未回到旧端口 ⇒ 不许停候选"
reset_host
log_state "nginx_t_fail=99"   # ★ nginx -t 一直失败 ⇒ 切流必败、还原后的 reload 也失败
BRANCH="${BRANCH//exit 1/return 1}"
do_deploy_switch_failure_branch() { eval "$(load_fn "$BRANCH")"; }
upstream_fragment="$FRAG"; candidate_port=8782; candidate_service="svc-canary@8782"; old_version="old"
NGINX_SWITCH_ATTEMPTS=2 NGINX_SWITCH_RETRY_DELAY=0 \
  do_deploy_switch_failure_branch >/dev/null 2>&1
stops="$(state_get 'stops')"
if [[ "${stops:-0}" -eq 0 ]]; then ok "候选实例未被停止（stops=0）⇒ 不会 502"; else bad "候选实例被停了（stops=${stops}）⇒ nginx 会指向死端口"; fi
if [[ "$(state_get 'marker')" == "1" ]]; then ok "已写 ABORT-ROUTE-UNRESTORED 标记"; else bad "缺 ABORT-ROUTE-UNRESTORED 标记 ⇒ 运维看不到异常"; fi

# ── [9] 行为：路由**已确认**恢复 ⇒ 才停候选（不许过度保守）────────────────
echo "[9] 行为：切流失败但生效配置已确认回到旧端口 ⇒ 停候选"
reset_host
log_state "nginx_t_fail=2"    # ★ 两次切流尝试都失败；第 3 次（还原后的 reload）成功
NGINX_SWITCH_ATTEMPTS=2 NGINX_SWITCH_RETRY_DELAY=0 \
  do_deploy_switch_failure_branch >/dev/null 2>&1
stops="$(state_get 'stops')"
if [[ "${stops:-0}" -ge 1 ]]; then ok "路由已确认恢复 ⇒ 候选实例已停（stops=${stops}）"; else bad "路由已恢复却没停候选（stops=${stops}）⇒ 旧实例抢不到流量"; fi
if printf '%s' "$(state_get 'effective')" | grep -q "127.0.0.1:8781"; then ok "生效上游已回到旧端口 8781"; else bad "生效上游没回到旧端口：$(state_get 'effective')"; fi

echo ""
echo "PASS=${PASS} FAIL=${FAIL}"
[[ "${FAIL}" -eq 0 ]] || exit 1
