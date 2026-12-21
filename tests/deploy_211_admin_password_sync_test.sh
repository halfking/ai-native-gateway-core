#!/usr/bin/env bash
# =============================================================================
# deploy_211_admin_password_sync_test.sh —— dd_sync_admin_password 的离线契约门
# =============================================================================
# 纯 bash：不碰 docker、不碰 192.168.31.211、不碰任何库。把引擎里新增的
# 「admin 密码同步」这条腿（dd_pg_super_auth / dd_pg_run_sql / dd_redact /
# dd_sync_admin_password）**从真引擎里抠出来**，用假的 docker / curl 驱动，
# 钉住 2026-12-04 211 凭据漂移根治真正容易回归的契约。
#
# 为什么要有这个门（判据纪律）：
#   · 「已一致 ⇒ 零写」是这条腿的核心承诺：若被改成无条件 UPDATE，每次部署都会
#     改写 users.updated_at 并把一次**生产写**塞进发布路径 —— 写测试时若只断言
#     「最后登录 200」，这种回归会**假绿**。
#   · 「口令不进 argv」与「失败输出先脱敏」是本轮实测踩出来的两条纪律：
#     psql 报错会回显语句片段（⇒ 带出口令）。只断言 rc 的测试对这两条**无牙**。
#   · 「users 表没有该行」必须给出**可执行**的失败原因，而不是把 401 甩给下游门。
#
# 与 deploy_211_contract_test.sh 同款：测的是引擎里的真代码（按函数名抠出来跑），
# 不是复制品；被测引擎路径可用 DEPLOY_211_ENGINE 覆盖（只给变异验证用）。
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="${DEPLOY_211_ENGINE:-$ROOT/scripts/deploy-seamless-docker.sh}"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

pass=0; fail=0
ok()   { pass=$((pass+1)); printf '  ok   %s\n' "$1"; }
bad()  { fail=$((fail+1)); printf '  FAIL %s\n' "$1"; }
check(){ if [[ "$2" == "$3" ]]; then ok "$1"; else bad "$1 (期望=$2 实得=$3)"; fi; }

[[ -f "$SCRIPT" ]] || { echo "找不到 $SCRIPT"; exit 1; }

# ── 从被测引擎里抠函数（保证测的是真代码）───────────────────────────────
extract_fn() {
  local fn="$1" hit start end
  hit="$(grep -nE "^${fn}\(\)[[:space:]]*\{" "$SCRIPT")"
  [[ -n "$hit" ]] || return 1
  start="${hit%%:*}"
  end="$(awk -v s="$start" 'NR>s && /^\}$/ {print NR; exit}' "$SCRIPT")"
  [[ -n "$end" ]] || return 1
  sed -n "${start},${end}p" "$SCRIPT" > "$TMP/fn-$fn.sh"
}

for fn in dd_admin_login_body dd_pg_super_auth dd_pg_run_sql dd_redact dd_sync_admin_password; do
  extract_fn "$fn" || { echo "抠不出 ${fn}（引擎形态变了？先更新本门）"; exit 1; }
done
# shellcheck disable=SC1090
source "$TMP/fn-dd_admin_login_body.sh"
# shellcheck disable=SC1090
source "$TMP/fn-dd_pg_super_auth.sh"
# shellcheck disable=SC1090
source "$TMP/fn-dd_pg_run_sql.sh"
# shellcheck disable=SC1090
source "$TMP/fn-dd_redact.sh"
# shellcheck disable=SC1090
source "$TMP/fn-dd_sync_admin_password.sh"

# ── 夹具 ────────────────────────────────────────────────────────────────
# 口令故意含 $ ' & " 与空格：验证 dollar-quote 不需要任何转义、脱敏按字面匹配。
PW='p@ss$w'"'"'rd&1 "q" z'
PG_CONTAINER=acc-pg17
DD_PG_DB=llm_gateway
DD_CANDIDATE_PORT=8781
DD_ADMIN_USER=admin
DD_ADMIN_PASSWORD="$PW"
# ★ 必须清掉调用方环境里的回退源：引擎的口令读法是
#   DD_ADMIN_PASSWORD → LLM_GATEWAY_ADMIN_PASSWORD，**空值也算未设**（`:-`）。
#   若不 unset，用例⑥「无口令 ⇒ 完全不碰 docker」会被环境里的回退值**假绿/假红**。
unset LLM_GATEWAY_ADMIN_PASSWORD
MODE=insync
DD_SYNC_PW=""
DD_PG_AUTH_USER=""
DD_PG_AUTH_PW=""
DD_PG_LAST_ERR=""
DD_PG_SQL_OUT=""

log()  { printf '%s\n' "$*" >> "$TMP/logs.log"; }
warn() { printf '%s\n' "$*" >> "$TMP/logs.log"; }

# 假 docker：只认本腿用到的那几种形态；SQL 从 **stdin** 读（真实现走 herestring）。
docker() {
  printf '%s\n' "$*" >> "$TMP/args.log"
  if [[ "$*" == *" printenv POSTGRES_USER"* ]]; then printf 'acc_super\n'; return 0; fi
  if [[ "$*" == *" printenv POSTGRES_PASSWORD"* ]]; then printf 'pg-secret\n'; return 0; fi
  if [[ "$*" == *"-c SELECT 1"* ]]; then return 0; fi
  local sql; sql="$(cat)"
  printf '%s\n' "$sql" >> "$TMP/sql.log"
  case "$MODE" in
    insync|login401)
      if [[ "$sql" == SELECT* ]]; then printf 't\n'; else printf 'UPDATE 1\n'; fi
      return 0
      ;;
    drift)
      if [[ "$sql" == SELECT* ]]; then printf 'f\n'; else printf 'UPDATE 1\n'; fi
      return 0
      ;;
    norow)
      if [[ "$sql" == SELECT* ]]; then printf '\n'; else printf 'UPDATE 0\n'; fi
      return 0
      ;;
    sqlerr)
      # ★ 复刻真 psql 的形态：报错**回显语句片段**（⇒ 带出口令）
      printf 'psql:<stdin>:1: ERROR:  syntax error at or near "%s"\n' "$PW" >&2
      return 1
      ;;
  esac
  return 1
}

# 假 curl：请求体从 stdin 读（真实现走 herestring），响应体写 -o 指定的文件。
curl() {
  printf '%s\n' "$*" >> "$TMP/args.log"
  local out="" code="200" body
  while (( $# )); do
    case "$1" in
      -o) out="$2"; shift 2 ;;
      -w|-X|-H|--data-binary) shift 2 ;;
      *) shift ;;
    esac
  done
  body="$(cat)"
  printf '%s\n' "$body" >> "$TMP/curl.log"
  [[ "$MODE" == "login401" ]] && code="401"
  [[ -n "$out" ]] && printf '%s' '{"access_token":"tok","user":{"username":"admin"}}' > "$out"
  printf '%s' "$code"
  return 0
}

run_case() {
  MODE="$1"
  : > "$TMP/sql.log"; : > "$TMP/args.log"; : > "$TMP/curl.log"
  : > "$TMP/logs.log"; : > "$TMP/reason"
  (
    dd_fail() { printf '%s' "$1" > "$TMP/reason"; exit 9; }
    dd_sync_admin_password
  ) >/dev/null 2>&1
  RC=$?
}

count_in() {  # $1=文件 $2=字面量；无管道
  local n; n="$(grep -cF -- "$2" "$1" 2>/dev/null)" || n=0
  printf '%s' "$n"
}
has_in() { grep -qF -- "$2" "$1" 2>/dev/null; }

# ── ① 已一致 ⇒ 零写 + 登录验证通过 ─────────────────────────────────────
run_case insync
check "① 已一致：同步腿成功返回" "0" "$RC"
check "① 已一致：未触发 dd_fail" "" "$(cat "$TMP/reason")"
check "① 已一致：**零写**（没有发出 UPDATE）" "0" "$(count_in "$TMP/sql.log" 'UPDATE users')"
check "① 已一致：也不写审计（零写路径不产生假审计行）" "0" "$(count_in "$TMP/sql.log" 'INSERT INTO routing_audit_log')"
if has_in "$TMP/logs.log" '零写'; then ok "① 已一致：日志明说零写"; else bad "① 已一致：日志没写零写"; fi
# ★ 请求体是 JSON：口令含 " ⇒ 原文被 json.dumps 转义，**不能**用字面 grep 判「带上了口令」
#   ⇒ 解析 JSON 后逐字比对（同时证明 body 是合法 JSON）。
body_pw="$(python3 -c 'import json,sys; print(json.loads(open(sys.argv[1]).read().strip().splitlines()[-1])["password"])' "$TMP/curl.log" 2>/dev/null)"
check "① 登录请求体走 stdin 且口令逐字完整" "$PW" "$body_pw"
if has_in "$TMP/args.log" "$PW"; then bad "① ★ 口令泄漏进 argv（docker/curl 命令行）"; else ok "① 口令未出现在任何 argv"; fi
if has_in "$TMP/args.log" '-e PGPASSWORD=pg-secret'; then ok "① 超级用户口令取容器 POSTGRES_PASSWORD"; else bad "① 没按 pg_probe_container 口径取 PG 口令"; fi

# ── ② 漂移 ⇒ 恰好一次 UPDATE，形态正确，且登录验证通过 ─────────────────
run_case drift
check "② 漂移：同步腿成功返回" "0" "$RC"
check "② 漂移：未触发 dd_fail" "" "$(cat "$TMP/reason")"
check "② 漂移：恰好发出一次 UPDATE" "1" "$(count_in "$TMP/sql.log" 'UPDATE users SET password_hash')"
check "② 漂移：先做只读比对（SELECT）" "1" "$(count_in "$TMP/sql.log" 'SELECT (password_hash = crypt(')"
if has_in "$TMP/sql.log" "gen_salt('bf', 10)"; then ok "② 漂移：bcrypt cost 10（与 154/245 同口径）"; else bad "② 漂移：gen_salt 形态不对"; fi
if has_in "$TMP/sql.log" 'must_change_password = false'; then ok "② 漂移：清 must_change_password"; else bad "② 漂移：漏了 must_change_password"; fi
if has_in "$TMP/sql.log" 'updated_at = now()'; then ok "② 漂移：更新 updated_at（留可审计痕迹）"; else bad "② 漂移：漏了 updated_at"; fi
# ★ 2026-12-21 R1：漂移同步必须落 routing_audit_log（actor=deploy-sync），否则
#   凭据漂移无法归因（03:03 事故）。变异：删掉 INSERT 语句 ⇒ 本断言红。
if has_in "$TMP/sql.log" 'INSERT INTO routing_audit_log'; then ok "② 漂移：同步落 routing_audit_log 审计行"; else bad "② 漂移：漏了 routing_audit_log 审计"; fi
if has_in "$TMP/sql.log" "'deploy-sync', 'user.reset_password'"; then ok "② 漂移：审计 actor=deploy-sync / action=user.reset_password"; else bad "② 漂移：审计 actor/action 形态不对"; fi
audit_line="$(grep -F 'INSERT INTO routing_audit_log' "$TMP/sql.log" 2>/dev/null || true)"
if [[ -n "$audit_line" ]] && ! grep -qF -- "$PW" <<<"$audit_line"; then ok "② 审计语句不含口令"; else bad "② ★ 审计语句意外带上了口令"; fi
# dollar-quote 标签：SELECT（第 1 行）与 UPDATE（第 2 行）必须用同一个标签，
# 且口令原样出现在标签之间
tag_sel="$(sed -n '1s/.*crypt(\$\([a-zA-Z0-9_]*\)\$.*/\1/p' "$TMP/sql.log")"
tag_upd="$(sed -n '2s/.*crypt(\$\([a-zA-Z0-9_]*\)\$.*/\1/p' "$TMP/sql.log")"
if [[ -n "$tag_sel" && "$tag_sel" == "$tag_upd" ]]; then
  ok "② 漂移：dollar-quote 标签非空且两侧一致（${tag_sel}）"
else
  bad "② 漂移：dollar-quote 标签缺失或两侧不一致（sel=${tag_sel} upd=${tag_upd}）"
fi
if has_in "$TMP/sql.log" "\$${tag_sel}\$${PW}\$${tag_sel}\$"; then
  ok "② 漂移：口令原样包在 dollar-quote 里（含 \$ ' & \" 空格也无需转义）"
else
  bad "② 漂移：口令没有被 dollar-quote 原样包住"
fi
if has_in "$TMP/logs.log" '已同步进 users'; then ok "② 漂移：日志明说已同步"; else bad "② 漂移：日志没写已同步"; fi
if has_in "$TMP/args.log" "$PW"; then bad "② ★ 口令泄漏进 argv"; else ok "② 口令未出现在任何 argv"; fi

# ── ③ users 表没有该行 ⇒ 可执行失败，且不写库 ──────────────────────────
run_case norow
check "③ 无该行：dd_fail 退出" "9" "$RC"
if has_in "$TMP/reason" 'admin'; then ok "③ 无该行：原因点名了用户名"; else bad "③ 无该行：原因没点名用户名"; fi
if has_in "$TMP/reason" '建号'; then ok "③ 无该行：给出可执行下一步（建号/核对 DD_ADMIN_USER）"; else bad "③ 无该行：没给可执行下一步"; fi
check "③ 无该行：**没有**发出 UPDATE" "0" "$(count_in "$TMP/sql.log" 'UPDATE users')"

# ── ④ psql 报错回显口令 ⇒ 失败信息必须脱敏 ─────────────────────────────
run_case sqlerr
check "④ psql 报错：dd_fail 退出" "9" "$RC"
if has_in "$TMP/reason" "$PW"; then bad "④ ★★ 失败信息里泄漏了口令（脱敏失效）"; else ok "④ 失败信息不含口令"; fi
if has_in "$TMP/reason" '<REDACTED>'; then ok "④ 失败信息带 <REDACTED> 标记（证明走的是脱敏路径）"; else bad "④ 失败信息没有脱敏标记"; fi

# ── ⑤ 同步后登录仍 401 ⇒ 失败并给出可执行诊断 ──────────────────────────
run_case login401
check "⑤ 登录 401：dd_fail 退出" "9" "$RC"
if has_in "$TMP/reason" 'HTTP 401'; then ok "⑤ 登录 401：原因带 HTTP 401"; else bad "⑤ 登录 401：原因没带 HTTP 401"; fi
if has_in "$TMP/reason" "$PW"; then bad "⑤ ★ 失败信息里泄漏了口令"; else ok "⑤ 失败信息不含口令"; fi

# ── ⑥ 没有口令 ⇒ 明说没同步，且不碰 docker、不失败 ─────────────────────
DD_ADMIN_PASSWORD=""
run_case insync
check "⑥ 无口令：正常返回（不 dd_fail）" "0" "$RC"
check "⑥ 无口令：未触发 dd_fail" "" "$(cat "$TMP/reason")"
check "⑥ 无口令：**完全不碰** docker/curl" "0" "$(grep -c '' "$TMP/args.log")"
if has_in "$TMP/logs.log" '未执行'; then ok "⑥ 无口令：日志明说本次未同步（不让「没跑」被读成「跑过了」）"; else bad "⑥ 无口令：日志没明说未同步"; fi
DD_ADMIN_PASSWORD="$PW"

# ── ⑦ 引擎里必须真的接线（防止函数被抠出来能跑、但调用点被删）──────────
if grep -qE '^[[:space:]]*dd_sync_admin_password[[:space:]]*$' "$SCRIPT"; then
  ok "⑦ 引擎里存在 dd_sync_admin_password 调用点"
else
  bad "⑦ 引擎里找不到 dd_sync_admin_password 的调用点（函数在、腿没接）"
fi
if grep -qF 'DD_SYNC_ADMIN_PASSWORD' "$SCRIPT"; then
  ok "⑦ 引擎认 DD_SYNC_ADMIN_PASSWORD 开关"
else
  bad "⑦ 引擎不认 DD_SYNC_ADMIN_PASSWORD 开关"
fi

printf '\n结果: %d 通过, %d 失败\n' "$pass" "$fail"
(( fail == 0 )) || exit 1
