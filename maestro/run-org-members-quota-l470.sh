#!/usr/bin/env bash
# maestro/run-org-members-quota-l470.sh —— L470 权限层级/组织成员/额度用量 211 真机 Maestro 验收
#
# 用法：
#   TEST_USER_ID=123 TEST_USERNAME=maestro_l470_u1 ORG_ID=1314488 \
#     BASE_URL=https://llm.itestu.cn SEED_SSH_HOST=211 \
#     bash maestro/run-org-members-quota-l470.sh
#
# 说明：
#   · 登录走 CDP 预置会话（在 211 容器内现签短期 JWT；密钥不出 211）；
#     种子注入方式与 run-users-role-governance.sh 同款（Maestro web 驱动自起 Chrome）。
#   · 需要已经预置夹具：测试用户 + org 的 monthly 周期额度（见 README / 调用方脚本）。
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

BASE_URL="${BASE_URL:-https://llm.itestu.cn}"
ORG_ID="${ORG_ID:-1314488}"
TEST_USERNAME="${TEST_USERNAME:-maestro_l470_u1}"
TEST_USER_ID="${TEST_USER_ID:?需要 TEST_USER_ID（前置夹具创建的测试用户 id）}"
ADMIN_USER="${ADMIN_USER:-admin}"
ADMIN_DISPLAY_NAME="${ADMIN_DISPLAY_NAME:-系统管理员}"
DRIVER_PORT="${MAESTRO_DRIVER_PORT:-9222}"
SCREEN_SIZE="${MAESTRO_SCREEN_SIZE:-1440x1400}"
MAESTRO_BIN="${MAESTRO_BIN:-maestro}"
SEED_SSH_HOST="${SEED_SSH_HOST:-211}"
SEED_MODE="${SEED_MODE:-expert}"
REPORT_ROOT="${ROOT}/maestro/reports"
mkdir -p "${REPORT_ROOT}"
export PATH="${HOME}/.maestro/bin:${PATH}"

# ── 1. JDK ────────────────────────────────────────────────────────────────
find_jdk() {
  local c
  for c in "${MAESTRO_JAVA_HOME:-}" "${JAVA_HOME:-}"; do
    [ -n "$c" ] && [ -x "$c/bin/java" ] && { printf '%s' "$c"; return; }
  done
  if command -v /usr/libexec/java_home >/dev/null 2>&1; then
    c="$(/usr/libexec/java_home -v 17 2>/dev/null || true)"
    [ -n "$c" ] && [ -x "$c/bin/java" ] && { printf '%s' "$c"; return; }
  fi
  for c in /opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home \
           /usr/local/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home \
           "${HOME}"/jdk*/Contents/Home \
           /Library/Java/JavaVirtualMachines/*/Contents/Home; do
    [ -x "$c/bin/java" ] && { printf '%s' "$c"; return; }
  done
  printf ''
}
JAVA_HOME_CANDIDATE="$(find_jdk)"
if [ -z "${JAVA_HOME_CANDIDATE}" ]; then
  echo "!! 找不到 JDK。设 MAESTRO_JAVA_HOME=<jdk 根>。" >&2
  exit 2
fi
export JAVA_HOME="${JAVA_HOME_CANDIDATE}"
export PATH="${JAVA_HOME}/bin:${PATH}"

command -v "$MAESTRO_BIN" >/dev/null 2>&1 || { echo "!! 找不到 maestro（${MAESTRO_BIN}）⇒ 量具失效" >&2; exit 2; }
command -v node >/dev/null 2>&1 || { echo "!! 找不到 node ⇒ 量具失效" >&2; exit 2; }

find_chrome() {
  if [ -n "${MAESTRO_CHROME_BIN:-}" ]; then printf '%s' "${MAESTRO_CHROME_BIN}"; return; fi
  command -v chromium >/dev/null 2>&1 && { command -v chromium; return; }
  command -v google-chrome >/dev/null 2>&1 && { command -v google-chrome; return; }
  for c in "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
           "/Applications/Chromium.app/Contents/MacOS/Chromium" \
           "/usr/bin/google-chrome" "/usr/bin/chromium-browser"; do
    [ -x "$c" ] && { printf '%s' "$c"; return; }
  done
  printf ''
}
CHROME_BIN="$(find_chrome)"
[ -n "${CHROME_BIN}" ] || { echo "!! 找不到 Chrome。" >&2; exit 2; }

TOKEN_FILE=""
cleanup() {
  if [ -n "${TOKEN_FILE}" ] && [ -f "${TOKEN_FILE}" ]; then rm -f "${TOKEN_FILE}"; fi
}
trap cleanup EXIT INT TERM

STAMP="$(date +%Y%m%d-%H%M%S)-org-members-quota"
OUT="${REPORT_ROOT}/${STAMP}"
mkdir -p "$OUT"
SUMMARY="${OUT}/summary.txt"
: >"${SUMMARY}"

# ── 2. 现签 JWT（在 211 本机；密钥不出机器）─────────────────────────────────
SEED_MINT_SCRIPT="${ROOT}/maestro/tools/mint-jwt-token.py"
TOKEN_FILE="$(mktemp "${TMPDIR:-/tmp}/llmgw-jwt.XXXXXX")"
chmod 600 "${TOKEN_FILE}"
echo "== 预置会话：在 ${SEED_SSH_HOST} 本机现签 JWT（ttl=1800s）"
scp -q -o ConnectTimeout=10 "${SEED_MINT_SCRIPT}" "${SEED_SSH_HOST}:/tmp/mint-jwt-token.py" 2>/dev/null || { echo "!! scp mint-jwt-token.py 失败" >&2; exit 2; }
ssh -o ConnectTimeout=10 "${SEED_SSH_HOST}" "python3 /tmp/mint-jwt-token.py --ttl 1800 --output /tmp/llmgw-jwt-mint-l470.txt >/dev/null && cat /tmp/llmgw-jwt-mint-l470.txt && rm -f /tmp/llmgw-jwt-mint-l470.txt" >"${TOKEN_FILE}" 2>/dev/null || { echo "!! 现签 JWT 失败" >&2; exit 2; }
[ -s "${TOKEN_FILE}" ] || { echo "!! 现签 JWT 为空" >&2; exit 2; }
SEED_ME_RC="$(curl -s -m 15 -o /dev/null -w '%{http_code}' -H "Cookie: llmgw_session=$(cat "${TOKEN_FILE}")" "${BASE_URL}/api/auth/me" 2>/dev/null || echo 000)"
if [ "${SEED_ME_RC}" != "200" ]; then echo "!! 令牌未被后端认（/api/auth/me=${SEED_ME_RC}）" >&2; exit 2; fi
echo "== 预置会话：令牌有效（/api/auth/me=200）"

# ── 3. 启动 Maestro（web 驱动自起 Chrome；随后 CDP 注入会话）────────────────
echo "== 第一层：Maestro flow（24-org-members-quota-l470.yaml）"
"$MAESTRO_BIN" test \
  --driver-host-port "${DRIVER_PORT}" \
  --headless --no-ansi \
  --screen-size "$SCREEN_SIZE" \
  --test-output-dir "${OUT}/flow" \
  -e BASE_URL="$BASE_URL" \
  -e ADMIN_USER="$ADMIN_USER" \
  -e ADMIN_PASSWORD="" \
  -e ADMIN_DISPLAY_NAME="$ADMIN_DISPLAY_NAME" \
  -e ORG_ID="$ORG_ID" \
  -e TEST_USERNAME="$TEST_USERNAME" \
  -e TEST_USER_ID="$TEST_USER_ID" \
  maestro/flows/24-org-members-quota-l470.yaml >"${OUT}/flow.log" 2>&1 &
MAESTRO_PID=$!

maestro_chrome_profile() {
  local pid="$1" drv chrome args dir
  for drv in $(pgrep -P "${pid}" 2>/dev/null); do
    ps -p "${drv}" -o args= 2>/dev/null | grep -q "chromedriver" || continue
    for chrome in $(pgrep -P "${drv}" 2>/dev/null); do
      args="$(ps -p "${chrome}" -o args= 2>/dev/null)"
      case "${args}" in
        *--user-data-dir=*)
          dir="${args#*--user-data-dir=}"
          dir="${dir%% *}"
          printf '%s' "${dir}"
          return 0
          ;;
      esac
    done
  done
  return 1
}

maestro_cdp_port() {
  local pid="$1" profile port i
  for i in $(seq 1 80); do
    profile="$(maestro_chrome_profile "${pid}" 2>/dev/null || true)"
    if [ -n "${profile}" ] && [ -f "${profile}/DevToolsActivePort" ]; then
      port="$(head -1 "${profile}/DevToolsActivePort" 2>/dev/null || true)"
      if [ -n "${port}" ]; then printf '%s' "${port}"; return 0; fi
    fi
    kill -0 "${pid}" 2>/dev/null || return 1
    sleep 0.5
  done
  return 1
}

SEED_MAESTRO="no"
echo "== 预置会话：等 Maestro 的 Chrome 起来（往它自己的浏览器注入）"
if MAESTRO_CDP="$(maestro_cdp_port "${MAESTRO_PID}")"; then
  if node "${ROOT}/maestro/tools/seed-session.mjs" \
    --cdp "http://127.0.0.1:${MAESTRO_CDP}" \
    --url "${BASE_URL}" \
    --token-file "${TOKEN_FILE}" \
    --mode "${SEED_MODE}" \
    --reuse-tab >"${OUT}/seed-session-maestro.txt" 2>&1; then
    echo "== 预置会话：Maestro 的浏览器已注入（CDP :${MAESTRO_CDP}，mode=${SEED_MODE}）"
    SEED_MAESTRO="ok"
  else
    echo "!! 注入 Maestro 浏览器失败（见 ${OUT}/seed-session-maestro.txt）" >&2
  fi
else
  echo "!! 没找到 Maestro 的 Chrome（DevToolsActivePort）" >&2
fi
printf 'seed-maestro=%s\n' "${SEED_MAESTRO}" >>"${SUMMARY}"

wait "${MAESTRO_PID}"
FLOW_RC=$?
tail -12 "${OUT}/flow.log" | sed 's/^/  /'

VERDICT="$FLOW_RC"
NOTE=""
if [ "$FLOW_RC" != "0" ]; then
  if grep -qE "Unknown Property|YamlException|ParseException|Unable to parse" "${OUT}/flow.log" 2>/dev/null; then
    VERDICT=2
    NOTE="flow 解析阶段失败（YAML/命令不合法）⇒ 判据未跑到页面 ⇒ 量具失效"
  fi
fi
{
  printf 'flow rc=%s verdict=%s\n' "$FLOW_RC" "$VERDICT"
  [ -n "$NOTE" ] && printf 'note: %s\n' "$NOTE"
  printf 'report dir: %s\n' "$OUT"
} >>"${SUMMARY}"
echo "---- 汇总 ----"
cat "${SUMMARY}"
case "$VERDICT" in
  0) echo "VERDICT: PASS（Maestro flow 全绿）"; exit 0 ;;
  1) echo "VERDICT: FAIL（页面断言/操作失败，见 ${OUT}/flow.log）"; exit 1 ;;
  *) echo "VERDICT: 量具失效（见 ${OUT}/flow.log）"; exit 2 ;;
esac
