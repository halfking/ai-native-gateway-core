#!/usr/bin/env bash
# 多级额度管控体系验证脚本（2026-12-21 批判式审计修订版）
#
# 修订要点（相对 2026-12-19 初版）：
#   1. 入口统一走 SSH 到 211（默认 192.168.31.211），本地起端口转发访问网关；
#      不再使用本机不可达的 ns.itestu.cn:12112。
#   2. 指标名对齐代码真实定义：maas_three_tier_*（旧版漏了 three_tier_ 前缀）；
#      /metrics 鉴权使用容器内 LLM_GATEWAY_ADMIN_API_KEY。
#   3. 队列/账本 SQL 对齐真实 schema：
#      - 补扣队列表 = billing_retry_queue（旧版 credit_deduction_queue 不存在）
#      - 账本两表都要查：写入真源是 credit_ledger_hot（maas/service.go 直接 INSERT），
#        由 promote_credit_ledger_hot_to_partition 以 DELETE+INSERT 迁入分区父表
#        credit_ledger ⇒ 只查父表会漏掉最近（默认保留期内）的流水与负余额
#      - psql 走 acc-pg17 / acc_super / llm_gateway
#   4. 钱包查询对齐真实 Admin API：
#      - 租户：GET /api/admin/tenants/{code}/wallet        → .wallet.balance_credits
#      - 组织：GET /api/admin/orgs/{id}/quotas             → .[0].balance_credits
#      - 用户：GET /api/admin/orgs/{id} → members[].user_wallet.balance_credits
#      不再使用不存在的 /api/admin/organizations/{id} 与 /api/admin/users/{id}，
#      也不再把「HTTP 401」当作端点存在的证据（未知路径同样 401）。
#   5. 凭据：DD_ADMIN_USER / DD_ADMIN_PASSWORD 可由环境变量提供，否则按行读取
#      本机或 211 的 ~/.llm-gateway-211.env（只取这两个键，不 source 文件）。
#   6. 每个检查项都有 PASS/FAIL/WARN 结论与退出码；不再只打印不断言。
#
# 用法：
#   ./scripts/verify-three-tier-quota-system.sh
#
# 可覆盖的环境变量：
#   DD_SSH_TARGET       默认 192.168.31.211
#   DD_DB_CONTAINER     默认 acc-pg17
#   DD_DB_USER          默认 acc_super
#   DD_DB_NAME          默认 llm_gateway
#   DD_WHITELIST_TENANT 默认 quota-e2e-20261216
#   DD_WHITELIST_ORG_ID 默认 113
#   DD_WHITELIST_USER_ID 默认 181
#   DD_GATEWAY_PORT     默认自动探测 nginx upstream 的主 server 端口
#   DD_LOCAL_PORT       默认 18781（SSH 隧道本地端口）
#   DD_GATEWAY_URL      显式给出网关 URL 时跳过 SSH 隧道
#
# 退出码：0 = 无 FAIL；1 = 至少一项 FAIL；2 = 前置条件失败（SSH/认证）。

set -u

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

PASS_COUNT=0
FAIL_COUNT=0
WARN_COUNT=0

log_section() {
  echo ""
  echo -e "${BLUE}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
  echo -e "${BLUE}  $*${NC}"
  echo -e "${BLUE}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
}
log_info() { echo -e "${BLUE}[INFO]${NC} $*"; }
pass() { PASS_COUNT=$((PASS_COUNT + 1)); echo -e "${GREEN}[PASS]${NC} $*"; }
fail() { FAIL_COUNT=$((FAIL_COUNT + 1)); echo -e "${RED}[FAIL]${NC} $*"; }
warn() { WARN_COUNT=$((WARN_COUNT + 1)); echo -e "${YELLOW}[WARN]${NC} $*"; }

SSH_TARGET="${DD_SSH_TARGET:-192.168.31.211}"
DB_CONTAINER="${DD_DB_CONTAINER:-acc-pg17}"
DB_USER="${DD_DB_USER:-acc_super}"
DB_NAME="${DD_DB_NAME:-llm_gateway}"
TENANT="${DD_WHITELIST_TENANT:-quota-e2e-20261216}"
ORG_ID="${DD_WHITELIST_ORG_ID:-113}"
USER_ID="${DD_WHITELIST_USER_ID:-181}"
GATEWAY_PORT="${DD_GATEWAY_PORT:-}"
LOCAL_PORT="${DD_LOCAL_PORT:-18781}"
GATEWAY_URL="${DD_GATEWAY_URL:-}"

TMP_DIR="$(mktemp -d)"
SSH_TUNNEL_PID=""
TOKEN_FILE="${TMP_DIR}/token"
API_BODY=""
API_CODE=""

cleanup() {
  if [[ -n "${SSH_TUNNEL_PID}" ]]; then
    kill "${SSH_TUNNEL_PID}" 2>/dev/null || true
  fi
  rm -rf "${TMP_DIR}"
}
trap cleanup EXIT

remote() {
  ssh -o BatchMode=yes -o ConnectTimeout=10 "${SSH_TARGET}" "$@"
}

# ---------------------------------------------------------------------------
# 前置：SSH、活动端口、端口转发、管理员凭据
# ---------------------------------------------------------------------------
detect_active_port() {
  if [[ -n "${GATEWAY_PORT}" ]]; then
    return 0
  fi
  local p
  p=$(remote 'grep -A6 "^upstream ns_llm_gateway_upstream" /etc/nginx/conf.d/ns-gateway-211.conf 2>/dev/null | grep -oE "127\.0\.0\.1:[0-9]+" | head -1 | cut -d: -f2' 2>/dev/null | tr -d '\r\n') || true
  if [[ -z "${p}" ]]; then
    p="8781"
  fi
  GATEWAY_PORT="${p}"
}

start_tunnel() {
  if [[ -n "${GATEWAY_URL}" ]]; then
    log_info "使用显式网关地址：${GATEWAY_URL}"
    return 0
  fi
  GATEWAY_URL="http://127.0.0.1:${LOCAL_PORT}"
  ssh -o BatchMode=yes -o ConnectTimeout=10 -o ExitOnForwardFailure=yes -N \
    -L "${LOCAL_PORT}:127.0.0.1:${GATEWAY_PORT}" "${SSH_TARGET}" &
  SSH_TUNNEL_PID=$!
  local i=0
  while [[ "${i}" -lt 30 ]]; do
    if curl -s -o /dev/null --max-time 2 "${GATEWAY_URL}/" 2>/dev/null; then
      log_info "SSH 隧道就绪：127.0.0.1:${LOCAL_PORT} → ${SSH_TARGET}:${GATEWAY_PORT}"
      return 0
    fi
    sleep 0.3
    i=$((i + 1))
  done
  fail "SSH 隧道建立失败（${SSH_TARGET} → 127.0.0.1:${GATEWAY_PORT}）"
  return 1
}

load_credentials() {
  local line
  if [[ ( -z "${DD_ADMIN_USER:-}" || -z "${DD_ADMIN_PASSWORD:-}" ) && -f "${HOME}/.llm-gateway-211.env" ]]; then
    while IFS= read -r line || [[ -n "${line}" ]]; do
      line="${line%$'\r'}"
      case "${line}" in
        DD_ADMIN_USER=*) [[ -z "${DD_ADMIN_USER:-}" ]] && DD_ADMIN_USER="${line#DD_ADMIN_USER=}" ;;
        DD_ADMIN_PASSWORD=*) [[ -z "${DD_ADMIN_PASSWORD:-}" ]] && DD_ADMIN_PASSWORD="${line#DD_ADMIN_PASSWORD=}" ;;
      esac
    done < "${HOME}/.llm-gateway-211.env"
  fi
  if [[ -z "${DD_ADMIN_USER:-}" || -z "${DD_ADMIN_PASSWORD:-}" ]]; then
    local creds
    creds=$(remote 'sed -n "/^DD_ADMIN_USER=/p; /^DD_ADMIN_PASSWORD=/p" "$HOME/.llm-gateway-211.env" 2>/dev/null' 2>/dev/null || true)
    while IFS= read -r line || [[ -n "${line}" ]]; do
      line="${line%$'\r'}"
      case "${line}" in
        DD_ADMIN_USER=*) [[ -z "${DD_ADMIN_USER:-}" ]] && DD_ADMIN_USER="${line#DD_ADMIN_USER=}" ;;
        DD_ADMIN_PASSWORD=*) [[ -z "${DD_ADMIN_PASSWORD:-}" ]] && DD_ADMIN_PASSWORD="${line#DD_ADMIN_PASSWORD=}" ;;
      esac
    done <<< "${creds}"
  fi
  if [[ -z "${DD_ADMIN_USER:-}" || -z "${DD_ADMIN_PASSWORD:-}" ]]; then
    return 1
  fi
  return 0
}

authenticate() {
  log_section "1. 认证（POST /api/auth/token）"
  local body resp code tok
  body=$(python3 - "${DD_ADMIN_USER}" "${DD_ADMIN_PASSWORD}" <<'PY'
import json, sys
print(json.dumps({"username": sys.argv[1], "password": sys.argv[2]}))
PY
)
  resp=$(curl -sS --max-time 20 -w '\n%{http_code}' -X POST "${GATEWAY_URL}/api/auth/token" \
    -H 'Content-Type: application/json' --data-binary "${body}" 2>/dev/null) || true
  code=$(printf '%s\n' "${resp}" | tail -n1)
  body=$(printf '%s\n' "${resp}" | sed '$d')
  if [[ "${code}" != "200" ]]; then
    fail "管理员认证失败：HTTP ${code}"
    return 1
  fi
  tok=$(printf '%s' "${body}" | python3 -c 'import sys,json; d=json.load(sys.stdin); print(d.get("access_token") or d.get("token") or "")' 2>/dev/null || true)
  if [[ -z "${tok}" ]]; then
    fail "认证响应未包含 access_token"
    return 1
  fi
  printf '%s' "${tok}" > "${TOKEN_FILE}"
  chmod 600 "${TOKEN_FILE}"
  pass "管理员认证成功（返回 access_token，长度 ${#tok}）"
  return 0
}

api_get() {
  local path="$1" resp
  resp=$(curl -sS --max-time 20 -w '\n%{http_code}' -H "Authorization: Bearer $(cat "${TOKEN_FILE}")" "${GATEWAY_URL}${path}" 2>/dev/null) || true
  API_CODE=$(printf '%s\n' "${resp}" | tail -n1)
  API_BODY=$(printf '%s\n' "${resp}" | sed '$d')
  [[ "${API_CODE}" == "200" ]]
}

get_json_field() {
  # $1 = python expression applied to parsed JSON object `d`
  printf '%s' "${API_BODY}" | python3 -c '
import sys, json
d = json.load(sys.stdin)
try:
    v = eval(sys.argv[1], {"d": d})
except Exception as e:
    print("__ERR__:" + str(e))
    sys.exit(1)
if v is None:
    print("")
elif v is True:
    print("true")
elif v is False:
    print("false")
else:
    print(v)
' "$1" 2>/dev/null
}

# ---------------------------------------------------------------------------
# 2. 配置层
# ---------------------------------------------------------------------------
verify_config() {
  log_section "2. 配置层（GET /api/admin/settings/{key}）"

  local enabled observe whitelist blacklist src

  if api_get "/api/admin/settings/billing.three_tier_deduction_enabled"; then
    enabled=$(get_json_field 'd.get("value")')
    src=$(get_json_field 'd.get("source")')
    if [[ "${enabled}" == "true" ]]; then
      pass "billing.three_tier_deduction_enabled = true（source=${src}）"
    else
      fail "billing.three_tier_deduction_enabled = ${enabled}（预期 true，source=${src}）"
    fi
  else
    fail "读取 billing.three_tier_deduction_enabled 失败（HTTP ${API_CODE}）"
  fi

  if api_get "/api/admin/settings/billing.three_tier_observe_only"; then
    observe=$(get_json_field 'd.get("value")')
    src=$(get_json_field 'd.get("source")')
    if [[ "${observe}" == "false" ]]; then
      pass "billing.three_tier_observe_only = false（source=${src}）"
    else
      fail "billing.three_tier_observe_only = ${observe}（预期 false，source=${src}）"
    fi
  else
    fail "读取 billing.three_tier_observe_only 失败（HTTP ${API_CODE}）"
  fi

  if api_get "/api/admin/settings/billing.three_tier_tenant_whitelist"; then
    whitelist=$(get_json_field 'd.get("value")')
    src=$(get_json_field 'd.get("source")')
    if printf '%s' "${whitelist}" | python3 -c '
import sys
vals = [x.strip() for x in sys.stdin.read().split(",") if x.strip()]
sys.exit(0 if sys.argv[1] in vals else 1)
' "${TENANT}"; then
      pass "billing.three_tier_tenant_whitelist 包含 ${TENANT}（value=${whitelist}，source=${src}）"
    else
      fail "billing.three_tier_tenant_whitelist 不含 ${TENANT}（value=${whitelist}）⇒ 三层扣减不会对该租户生效"
    fi
  else
    fail "读取 billing.three_tier_tenant_whitelist 失败（HTTP ${API_CODE}）"
  fi

  if api_get "/api/admin/settings/billing.three_tier_org_blacklist"; then
    blacklist=$(get_json_field 'd.get("value")')
    src=$(get_json_field 'd.get("source")')
    if printf '%s' "${blacklist}" | python3 -c '
import sys
vals = [x.strip() for x in sys.stdin.read().split(",") if x.strip()]
sys.exit(1 if sys.argv[1] in vals else 0)
' "${ORG_ID}"; then
      pass "billing.three_tier_org_blacklist 不含 org ${ORG_ID}（value=\"${blacklist}\"，source=${src}）"
    else
      fail "billing.three_tier_org_blacklist 含 org ${ORG_ID} ⇒ 组织层会被跳过（value=${blacklist}）"
    fi
  else
    fail "读取 billing.three_tier_org_blacklist 失败（HTTP ${API_CODE}）"
  fi
}

# ---------------------------------------------------------------------------
# 3. 钱包层（真实 Admin API）
# ---------------------------------------------------------------------------
WALLET_TENANT=""
WALLET_ORG=""
WALLET_USER=""

verify_wallets() {
  log_section "3. 钱包层（Admin API 实测）"

  local v
  if api_get "/api/admin/tenants/${TENANT}/wallet"; then
    v=$(get_json_field 'd["wallet"]["balance_credits"]')
    if [[ "${v}" =~ ^-?[0-9]+$ ]]; then
      WALLET_TENANT="${v}"
      pass "租户 ${TENANT} 余额 = ${v}（GET /api/admin/tenants/${TENANT}/wallet）"
    else
      fail "租户钱包响应缺少 wallet.balance_credits（得到 ${v}）"
    fi
  else
    fail "GET /api/admin/tenants/${TENANT}/wallet 失败（HTTP ${API_CODE}）"
  fi

  if api_get "/api/admin/orgs/${ORG_ID}/quotas"; then
    v=$(get_json_field 'd[0]["balance_credits"] if isinstance(d, list) and d else None')
    if [[ "${v}" =~ ^-?[0-9]+$ ]]; then
      WALLET_ORG="${v}"
      pass "组织 ${ORG_ID} 余额 = ${v}（GET /api/admin/orgs/${ORG_ID}/quotas）"
    else
      fail "组织配额响应缺少 balance_credits（得到 ${v}）"
    fi
  else
    fail "GET /api/admin/orgs/${ORG_ID}/quotas 失败（HTTP ${API_CODE}）"
  fi

  if api_get "/api/admin/orgs/${ORG_ID}"; then
    v=$(printf '%s' "${API_BODY}" | python3 -c '
import sys, json
d = json.load(sys.stdin)
uid = int(sys.argv[1])
for m in d.get("members", []):
    try:
        if int(m.get("id", -1)) == uid:
            w = m.get("user_wallet") or {}
            val = w.get("balance_credits")
            print("" if val is None else val)
            sys.exit(0)
    except Exception:
        pass
print("__NOT_FOUND__")
' "${USER_ID}" 2>/dev/null || true)
    if [[ "${v}" =~ ^-?[0-9]+$ ]]; then
      WALLET_USER="${v}"
      pass "用户 ${USER_ID} 余额 = ${v}（GET /api/admin/orgs/${ORG_ID} → members[].user_wallet）"
    else
      fail "组织 ${ORG_ID} 成员中未取到用户 ${USER_ID} 的 user_wallet.balance_credits（得到 ${v}）"
    fi
  else
    fail "GET /api/admin/orgs/${ORG_ID} 失败（HTTP ${API_CODE}）"
  fi
}

# ---------------------------------------------------------------------------
# 4. 账本与队列（真实表）
# ---------------------------------------------------------------------------
run_sql() {
  local sql="$1"
  printf '%s\n' "${sql}" | ssh -o BatchMode=yes -o ConnectTimeout=10 "${SSH_TARGET}" \
    "timeout 40 docker exec -i ${DB_CONTAINER} psql -U ${DB_USER} -d ${DB_NAME} -X -q -tA -F '|'" 2>/dev/null
}

verify_ledger_queue() {
  log_section "4. 补扣队列与账本（credit_ledger / billing_retry_queue）"

  local sql out
  # 账本写入真源是 credit_ledger_hot（独立表），由 promote_credit_ledger_hot_to_partition
  # 定期迁入分区父表 credit_ledger；两表都要查，否则最新流水与负余额会漏看。
  sql="SELECT 'retry_pending', COUNT(*) FROM billing_retry_queue WHERE status IN ('pending','retrying')
UNION ALL SELECT 'retry_failed', COUNT(*) FROM billing_retry_queue WHERE status = 'failed'
UNION ALL SELECT 'ledger_total', COUNT(*) FROM credit_ledger
UNION ALL SELECT 'ledger_negative', COUNT(*) FROM credit_ledger WHERE balance_after < 0
UNION ALL SELECT 'ledger_hot_total', COUNT(*) FROM credit_ledger_hot
UNION ALL SELECT 'ledger_hot_negative', COUNT(*) FROM credit_ledger_hot WHERE balance_after < 0;"

  out=$(run_sql "${sql}") || true
  if [[ -z "${out}" ]]; then
    fail "账本/队列 SQL 执行失败（ssh ${SSH_TARGET} → ${DB_CONTAINER}）"
    return 0
  fi

  local k v
  local retry_pending="" retry_failed="" ledger_total="" ledger_negative="" hot_total="" hot_negative=""
  while IFS='|' read -r k v; do
    case "${k}" in
      retry_pending) retry_pending="${v}" ;;
      retry_failed) retry_failed="${v}" ;;
      ledger_total) ledger_total="${v}" ;;
      ledger_negative) ledger_negative="${v}" ;;
      ledger_hot_total) hot_total="${v}" ;;
      ledger_hot_negative) hot_negative="${v}" ;;
    esac
  done <<< "${out}"

  if [[ "${retry_pending}" == "0" ]]; then
    pass "billing_retry_queue pending/retrying = 0（历史 failed 行 = ${retry_failed}）"
  else
    fail "billing_retry_queue pending/retrying = ${retry_pending}（预期 0）"
  fi

  if [[ "${ledger_negative}" == "0" ]]; then
    pass "credit_ledger 负余额行 = 0（总行数 ${ledger_total}）"
  else
    fail "credit_ledger 负余额行 = ${ledger_negative}（预期 0）"
  fi

  if [[ "${hot_negative}" == "0" ]]; then
    if [[ "${hot_total}" == "0" ]]; then
      pass "credit_ledger_hot 负余额行 = 0（热表当前 0 行；本次无未迁出流水）"
    else
      pass "credit_ledger_hot 负余额行 = 0（热表 ${hot_total} 行未迁出，已纳入检查）"
    fi
  else
    fail "credit_ledger_hot 负余额行 = ${hot_negative}（预期 0）"
  fi

  # 最近三层同事务流水：同一 ref_id、同一事务时间戳、租户/组织/用户三层齐全
  # ★ 判据不写死「3 行 / 3 pool」：租户层可跨池拆分
  #   （subscription_quota → granted → purchased，见 maas/deduct_credits.go）
  #   ⇒ 合法的跨池扣减是 4 行 / 4 pool；写死 3 会把正常扣减误判成 FAIL。
  # ★ 必须合并 hot（权威写表）+ 父表（已迁入分区），否则看不到最近流水。
  local ref_sql refs
  ref_sql="WITH all_ledger AS (
  SELECT ref_id, pool, amount, created_at FROM credit_ledger
    WHERE tenant_id = '${TENANT}' AND ref_id IS NOT NULL AND entry_type = 'consume'
  UNION ALL
  SELECT ref_id, pool, amount, created_at FROM credit_ledger_hot
    WHERE tenant_id = '${TENANT}' AND ref_id IS NOT NULL AND entry_type = 'consume'
)
SELECT ref_id,
       to_char(MIN(created_at) AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI:SS'),
       COUNT(*),
       COUNT(DISTINCT created_at),
       SUM(CASE WHEN pool IN ('subscription_quota','granted','purchased') THEN -amount ELSE 0 END),
       SUM(CASE WHEN pool = 'org_wallet' THEN -amount ELSE 0 END),
       SUM(CASE WHEN pool = 'user_wallet' THEN -amount ELSE 0 END)
FROM all_ledger
GROUP BY ref_id
HAVING COUNT(DISTINCT created_at) = 1
   AND SUM(CASE WHEN pool IN ('subscription_quota','granted','purchased') THEN 1 ELSE 0 END) > 0
   AND SUM(CASE WHEN pool = 'org_wallet' THEN 1 ELSE 0 END) > 0
   AND SUM(CASE WHEN pool = 'user_wallet' THEN 1 ELSE 0 END) > 0
ORDER BY MIN(created_at) DESC
LIMIT 3;"
  refs=$(run_sql "${ref_sql}") || true
  if [[ -z "${refs}" ]]; then
    fail "未找到租户 ${TENANT} 的三层同事务流水（同 ref_id / 同事务 / 三层齐全）"
  else
    local first="1" rid ts cnt ts_cnt t_amt o_amt u_amt
    while IFS='|' read -r rid ts cnt ts_cnt t_amt o_amt u_amt; do
      if [[ "${first}" == "1" ]]; then
        first="0"
        if [[ "${ts_cnt}" != "1" ]]; then
          fail "最近三层流水不在同一事务：ref_id=${rid} distinct_ts=${ts_cnt}"
        elif [[ "${t_amt}" == "${o_amt}" && "${o_amt}" == "${u_amt}" ]]; then
          pass "最近三层流水同事务且三层金额一致：ref_id=${rid} 时间=${ts}（${cnt} 行 / 1 时间戳 / 三层各扣 ${t_amt}）"
        else
          fail "最近三层流水金额不一致：ref_id=${rid} tenant=${t_amt} org=${o_amt} user=${u_amt}"
        fi
      else
        log_info "  更早三层流水：${ts} ref_id=${rid} rows=${cnt} tenant=${t_amt} org=${o_amt} user=${u_amt}"
      fi
    done <<< "${refs}"
  fi

  # 三层钱包余额 vs 各自最近一笔流水 balance_after 对账（租户 / 组织 / 用户）
  # ★ 租户层取「三池中最近一笔」而不是固定 granted：
  #   账本 balance_after = granted_balance + purchased_balance（= API 的 balance_credits），
  #   额度耗尽后最近一笔会落在 purchased / subscription_quota ⇒ 只看 granted 会拿陈旧行假失败。
  local rec_sql rec
  rec_sql="WITH all_ledger AS (
  SELECT pool, note, balance_after, created_at, id FROM credit_ledger WHERE tenant_id = '${TENANT}'
  UNION ALL
  SELECT pool, note, balance_after, created_at, id FROM credit_ledger_hot WHERE tenant_id = '${TENANT}'
), tiered AS (
  SELECT CASE WHEN pool IN ('subscription_quota','granted','purchased') THEN 'tenant'
              WHEN pool = 'org_wallet' THEN 'org'
              WHEN pool = 'user_wallet' THEN 'user' END AS tier,
         pool, balance_after, created_at, id
  FROM all_ledger
  WHERE pool IN ('subscription_quota','granted','purchased')
     OR (pool = 'org_wallet' AND note = 'org_id:${ORG_ID}')
     OR (pool = 'user_wallet' AND note = 'user_id:${USER_ID}')
)
SELECT tier, pool, balance_after FROM (
  SELECT DISTINCT ON (tier) tier, pool, balance_after
  FROM tiered ORDER BY tier, created_at DESC, id DESC
) t;"
  rec=$(run_sql "${rec_sql}") || true
  local tier pool_name b ledger_tenant="" ledger_org="" ledger_user="" pool_tenant="" pool_org="" pool_user=""
  while IFS='|' read -r tier pool_name b; do
    case "${tier}" in
      tenant) ledger_tenant="${b}"; pool_tenant="${pool_name}" ;;
      org) ledger_org="${b}"; pool_org="${pool_name}" ;;
      user) ledger_user="${b}"; pool_user="${pool_name}" ;;
    esac
  done <<< "${rec}"

  if [[ -z "${ledger_tenant}" ]]; then
    warn "账本里没有租户层流水（subscription_quota/granted/purchased）⇒ 无法对账"
  elif [[ -n "${WALLET_TENANT}" ]]; then
    if [[ "${ledger_tenant}" == "${WALLET_TENANT}" ]]; then
      pass "租户钱包余额与最近一笔租户层流水 balance_after 一致（${WALLET_TENANT}，该笔落在 ${pool_tenant} 池）"
    else
      fail "租户钱包余额 ${WALLET_TENANT} ≠ 最近一笔租户层流水 balance_after ${ledger_tenant}（${pool_tenant} 池）"
    fi
  fi
  if [[ -z "${ledger_org}" ]]; then
    warn "账本里没有 org ${ORG_ID} 的 org_wallet 流水（note=org_id:${ORG_ID}）⇒ 无法对账"
  elif [[ -n "${WALLET_ORG}" ]]; then
    if [[ "${ledger_org}" == "${WALLET_ORG}" ]]; then
      pass "组织 ${ORG_ID} 钱包余额与最近一笔 org_wallet 流水 balance_after 一致（${WALLET_ORG}）"
    else
      fail "组织 ${ORG_ID} 钱包余额 ${WALLET_ORG} ≠ 最近一笔 org_wallet 流水 balance_after ${ledger_org}"
    fi
  fi
  if [[ -z "${ledger_user}" ]]; then
    warn "账本里没有 user ${USER_ID} 的 user_wallet 流水（note=user_id:${USER_ID}）⇒ 无法对账"
  elif [[ -n "${WALLET_USER}" ]]; then
    if [[ "${ledger_user}" == "${WALLET_USER}" ]]; then
      pass "用户 ${USER_ID} 钱包余额与最近一笔 user_wallet 流水 balance_after 一致（${WALLET_USER}）"
    else
      fail "用户 ${USER_ID} 钱包余额 ${WALLET_USER} ≠ 最近一笔 user_wallet 流水 balance_after ${ledger_user}"
    fi
  fi
}

# ---------------------------------------------------------------------------
# 5. 监控指标（maas_three_tier_*，需 Admin API Key）
# ---------------------------------------------------------------------------
verify_metrics() {
  log_section "5. 监控指标（/metrics，maas_three_tier_*）"

  local container started
  container=$(remote "docker ps --format '{{.Names}} {{.Ports}}' | grep ':${GATEWAY_PORT}->' | head -1 | awk '{print \$1}'" 2>/dev/null | tr -d '\r\n') || true
  if [[ -z "${container}" ]]; then
    fail "未找到映射端口 ${GATEWAY_PORT} 的运行容器"
    return 0
  fi
  started=$(remote "docker inspect --format '{{.State.StartedAt}}' ${container}" 2>/dev/null | tr -d '\r\n') || true
  log_info "活动容器：${container}（端口 ${GATEWAY_PORT}），StartedAt=${started}"

  local lines
  lines=$(ssh -o BatchMode=yes -o ConnectTimeout=10 "${SSH_TARGET}" "C='${container}' P='${GATEWAY_PORT}' bash -s" <<'REMOTE' 2>/dev/null || true
KEY=$(docker exec "$C" printenv LLM_GATEWAY_ADMIN_API_KEY | tr -d '\r\n')
if [ -z "$KEY" ]; then echo "__NO_KEY__"; exit 0; fi
curl -s -H "Authorization: Bearer $KEY" "http://127.0.0.1:${P}/metrics" | grep -E '^(# (HELP|TYPE) )?maas_three_tier'
REMOTE
)
  if [[ -z "${lines}" ]]; then
    fail "未取到 maas_three_tier_* 指标（可能 Admin API Key 缺失或 /metrics 鉴权失败）"
    return 0
  fi
  if [[ "${lines}" == "__NO_KEY__" ]]; then
    fail "容器 ${container} 未配置 LLM_GATEWAY_ADMIN_API_KEY，/metrics 返回 401"
    return 0
  fi

  local observe
  observe=$(printf '%s\n' "${lines}" | awk '/^maas_three_tier_observe_mode_hits_total /{print $2; exit}')
  if [[ -z "${observe}" ]]; then
    fail "指标输出缺少 maas_three_tier_observe_mode_hits_total"
  elif [[ "${observe}" == "0" ]]; then
    pass "maas_three_tier_observe_mode_hits_total = 0（observe_only=false 下无观测模式命中）"
  else
    fail "maas_three_tier_observe_mode_hits_total = ${observe}（预期 0）"
  fi

  local has_deduction
  has_deduction=$(printf '%s\n' "${lines}" | grep -c '^maas_three_tier_deduction_total{' || true)
  if [[ "${has_deduction}" == "0" ]]; then
    warn "maas_three_tier_deduction_total 尚无样本（容器自 ${started} 启动后无白名单租户流量；Counter 是进程内内存计数、容器重启即清零）⇒ 不是失败，但也不能据此声称「指标已验证采集」；扣减是否发生以账本（credit_ledger_hot + credit_ledger）为准"
  else
    local succ failc credits_t credits_o credits_u
    succ=$(printf '%s\n' "${lines}" | awk '/^maas_three_tier_deduction_total\{.*result="success"/{s+=$NF} END{print s+0}')
    failc=$(printf '%s\n' "${lines}" | awk '/^maas_three_tier_deduction_total\{.*result="failure"/{s+=$NF} END{print s+0}')
    credits_t=$(printf '%s\n' "${lines}" | awk '/^maas_three_tier_deduction_credits_total\{.*tier="tenant"/{s+=$NF} END{print s+0}')
    credits_o=$(printf '%s\n' "${lines}" | awk '/^maas_three_tier_deduction_credits_total\{.*tier="org"/{s+=$NF} END{print s+0}')
    credits_u=$(printf '%s\n' "${lines}" | awk '/^maas_three_tier_deduction_credits_total\{.*tier="user"/{s+=$NF} END{print s+0}')
    if [[ "${failc}" == "0" ]]; then
      pass "three_tier_deduction failure = 0（success=${succ}）"
    else
      fail "three_tier_deduction failure = ${failc}（success=${succ}）"
    fi
    pass "three_tier_deduction_credits_total：tenant=${credits_t} org=${credits_o} user=${credits_u}"
  fi

  local degr_nonobserve
  degr_nonobserve=$(printf '%s\n' "${lines}" | awk '/^maas_three_tier_degradation_total\{/ && !/reason="observe_only"/{s+=$NF} END{print s+0}')
  if [[ "${degr_nonobserve}" == "0" ]]; then
    pass "maas_three_tier_degradation_total（reason≠observe_only）合计 = 0"
  else
    fail "maas_three_tier_degradation_total（reason≠observe_only）合计 = ${degr_nonobserve}（触发 L3 暂停扩围阈值）"
  fi

  local wl bl
  wl=$(printf '%s\n' "${lines}" | awk '/^maas_three_tier_whitelist_skip_total\{/{s+=$NF} END{print s+0}')
  bl=$(printf '%s\n' "${lines}" | awk '/^maas_three_tier_blacklist_skip_total\{/{s+=$NF} END{print s+0}')
  log_info "  whitelist_skip_total=${wl} blacklist_skip_total=${bl}"
}

# ---------------------------------------------------------------------------
# 6. 版本与角色
# ---------------------------------------------------------------------------
verify_version() {
  log_section "6. 在役版本"
  local resp
  resp=$(curl -sS --max-time 10 "${GATEWAY_URL}/version" 2>/dev/null) || true
  if [[ -z "${resp}" ]]; then
    fail "GET /version 无响应"
    return 0
  fi
  local ver seq sha role
  ver=$(printf '%s' "${resp}" | python3 -c 'import sys,json; d=json.load(sys.stdin); print(d.get("version",""))' 2>/dev/null || true)
  seq=$(printf '%s' "${resp}" | python3 -c 'import sys,json; d=json.load(sys.stdin); print(d.get("build_seq",""))' 2>/dev/null || true)
  sha=$(printf '%s' "${resp}" | python3 -c 'import sys,json; d=json.load(sys.stdin); print(d.get("git_sha",""))' 2>/dev/null || true)
  role=$(printf '%s' "${resp}" | python3 -c 'import sys,json; d=json.load(sys.stdin); print(d.get("runtime_role",""))' 2>/dev/null || true)
  if [[ -n "${ver}" ]]; then
    pass "在役版本：${ver}（build_seq=${seq} git_sha=${sha} role=${role} port=${GATEWAY_PORT}）"
  else
    fail "/version 响应缺少 version 字段"
  fi
}

main() {
  log_section "多级额度管控体系验证（2026-12-21 修订版）"
  log_info "SSH 目标：${SSH_TARGET}｜租户：${TENANT}｜org=${ORG_ID}｜user=${USER_ID}"

  if ! remote 'echo ok' >/dev/null 2>&1; then
    echo -e "${RED}[FAIL]${NC} SSH 不可达：${SSH_TARGET}" >&2
    exit 2
  fi
  detect_active_port
  log_info "活动槽端口：${GATEWAY_PORT}"

  if ! load_credentials; then
    echo -e "${RED}[FAIL]${NC} 缺少管理员凭据：请设置 DD_ADMIN_USER / DD_ADMIN_PASSWORD，或确保本机/211 的 ~/.llm-gateway-211.env 含这两个键" >&2
    exit 2
  fi

  if ! start_tunnel; then
    exit 2
  fi
  if ! authenticate; then
    exit 2
  fi

  verify_config
  verify_wallets
  verify_ledger_queue
  verify_metrics
  verify_version

  log_section "验证汇总"
  echo "PASS=${PASS_COUNT}  FAIL=${FAIL_COUNT}  WARN=${WARN_COUNT}"
  if [[ "${FAIL_COUNT}" -gt 0 ]]; then
    echo -e "${RED}结果：失败（${FAIL_COUNT} 项 FAIL）${NC}"
    exit 1
  fi
  echo -e "${GREEN}结果：通过（${PASS_COUNT} 项 PASS，${WARN_COUNT} 项 WARN）${NC}"
  exit 0
}

main "$@"
