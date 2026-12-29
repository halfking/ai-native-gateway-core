#!/usr/bin/env bash
# maestro/run-default-sidebar-245.sh —— 新左侧边栏默认入口 245 真机验收 runner
#
# 三层（合并给唯一判定，口径走 maestro/tools/result.mjs）：
#   ① Maestro flow 28（默认入口 / 旧版回退 / 侧栏交互 /users）—— 视口 1440x1400
#   ② Maestro flow 28b（恰好 1024px 侧栏可见，回归 1px 断点真空）—— 视口 1024x1400
#   ③ CDP 探针 assert-default-ia.mjs —— 布局/DOM/存储/1024-1023 断点/抽屉导航
#
# 预置会话（无口令路径）：
#   · 在目标机本机现签短期 super_admin JWT
#     （密钥与 token 不出机器；token 只经 ssh stdout 落到本机 0600 临时文件，跑完删除）；
#     - 默认 SEED_MINT_MODE=envfile（245）：读 /opt/llm-gateway-go/.env 的密钥，
#       用 maestro/tools/mint-jwt-envfile.py 经 ssh stdin 执行；
#     - SEED_MINT_MODE=container（211）：读 211 活跃容器 env 的 LLM_GATEWAY_SECRET_KEY，
#       用 maestro/tools/mint-jwt-token.py 经 ssh stdin 执行（211 环境文件无密钥键）；
#   · 通过 maestro/tools/seed-session.mjs 注入 Maestro 自起 Chrome 与探针 Chrome。
#
# ★ 判定口径（L506／第 375 轮，12 小时修订审计 2026-12-27 §8.4 行 8 收口）：
#   「预置会话注入成功（seed=ok）」是 flow 层判 PASS（rc=0）的**前置条件**：
#   · seed 未注入（seed=no）而 flow 返回 0 ⇒ 断言可能跑在访客态上（假绿）
#     ⇒ 改判量具失效（rc=2），不计 PASS；
#   · seed 注入成功且 flow 返回 1 ⇒ 仍判产品红（rc=1）；
#   · seed 未注入且 flow 失败 ⇒ 仍判量具失效（rc=2，不冒充产品红）。
#
# 用法：
#   bash maestro/run-default-sidebar-245.sh
#   bash maestro/run-default-sidebar-211.sh   # 211 薄包装（换目标机与现签模式）
#   BASE_URL=https://llmgo.kxpms.cn bash maestro/run-default-sidebar-245.sh
#
# 环境变量：
#   BASE_URL            默认 https://llmgo.kxpms.cn（245；★ 154 的 llm.kxpms.cn 不是 245）
#   SEED_SSH_HOST       现签 JWT 的主机（默认 245；密钥不出该机）
#   SEED_MINT_MODE      现签方式：envfile（默认，245）| container（211 容器 env 密钥）
#   SEED_MINT_SCRIPT    覆盖现签工具路径（默认按模式选 mint-jwt-envfile.py / mint-jwt-token.py）
#   SEED_ENV_FILE       245 上的环境文件（默认 /opt/llm-gateway-go/.env；仅 envfile 模式用）
#   SEED_TTL            现签令牌 TTL 秒（默认 1800）
#   ADMIN_USER          默认 admin（仅 UI 登录回退路径用）
#   ADMIN_DISPLAY_NAME  默认 系统管理员
#   MAESTRO_SCREEN_SIZE 默认 1440x1400；1024 flow 固定 1024x1400
#   PROBE_CDP_PORT      默认 9224（被占用则顺延；Maestro 自起 Chrome 走 DevToolsActivePort）
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

BASE_URL="${BASE_URL:-https://llmgo.kxpms.cn}"
SEED_SSH_HOST="${SEED_SSH_HOST:-245}"
SEED_MINT_MODE="${SEED_MINT_MODE:-envfile}"
SEED_MINT_SCRIPT="${SEED_MINT_SCRIPT:-}"
SEED_ENV_FILE="${SEED_ENV_FILE:-/opt/llm-gateway-go/.env}"
SEED_TTL="${SEED_TTL:-1800}"
ADMIN_USER="${ADMIN_USER:-admin}"
ADMIN_DISPLAY_NAME="${ADMIN_DISPLAY_NAME:-系统管理员}"
PROBE_CDP_PORT="${PROBE_CDP_PORT:-9224}"
SCREEN_SIZE="${MAESTRO_SCREEN_SIZE:-1440x1400}"
MAESTRO_BIN="${MAESTRO_BIN:-maestro}"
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

command -v "$MAESTRO_BIN" >/dev/null 2>&1 || { echo "!! 找不到 maestro（${MAESTRO_BIN}）⇒ 量具失效"; exit 2; }
command -v node >/dev/null 2>&1 || { echo "!! 找不到 node ⇒ 量具失效"; exit 2; }
command -v ssh >/dev/null 2>&1 || { echo "!! 找不到 ssh ⇒ 量具失效"; exit 2; }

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
PROBE_PROFILE=""
PROBE_PID=""
cleanup() {
  if [ -n "${PROBE_PID}" ]; then kill "${PROBE_PID}" 2>/dev/null || true; fi
  # 临时物清理用绝对路径 /bin/rm：本机裸 rm 可能被 mavis-trash 回收站 shim 接管
  # （沙箱/无回收站权限时移入失败会留残留；仓内先例见 scripts/252-monitor/pg17-disk-watch.sh）。
  if [ -n "${PROBE_PROFILE}" ] && [ -d "${PROBE_PROFILE}" ]; then /bin/rm -rf "${PROBE_PROFILE}"; fi
  if [ -n "${TOKEN_FILE}" ] && [ -f "${TOKEN_FILE}" ]; then /bin/rm -f "${TOKEN_FILE}"; fi
}
trap cleanup EXIT INT TERM

STAMP="$(date +%Y%m%d-%H%M%S)"
OUT="${REPORT_ROOT}/${STAMP}-default-sidebar"
mkdir -p "$OUT"
SUMMARY="${OUT}/summary.txt"
: >"${SUMMARY}"

# ── 2. 在目标机本机现签短期 JWT（密钥与 token 不出远端）──────────────────────
# ★ 脚本经 ssh stdin 送入远端 python3（远端不落临时脚本/令牌文件 ⇒ 无固定
#   /tmp 路径与 TOCTOU）；token 只经 ssh stdout 落到本机 0600 临时文件。
case "${SEED_MINT_MODE}" in
  envfile)
    # 245：环境文件带密钥键（默认分支，保持与既有 go 行为门逐字一致）。
    MINT_SCRIPT="${SEED_MINT_SCRIPT:-${ROOT}/maestro/tools/mint-jwt-envfile.py}"
    MINT_REMOTE_CMD="python3 - --env-file '${SEED_ENV_FILE}' --ttl ${SEED_TTL} --stdout"
    ;;
  container)
    # 211：环境文件无 LLM_GATEWAY_JWT_SECRET / LLM_GATEWAY_SECRET_KEY 键 ⇒
    # 从活跃容器 env 读 LLM_GATEWAY_SECRET_KEY（密钥仍在 211 本机，不出机器）。
    MINT_SCRIPT="${SEED_MINT_SCRIPT:-${ROOT}/maestro/tools/mint-jwt-token.py}"
    MINT_REMOTE_CMD="python3 - --ttl ${SEED_TTL}"
    ;;
  *)
    echo "!! SEED_MINT_MODE 只支持 envfile|container（当前 ${SEED_MINT_MODE}）⇒ 量具失效" >&2
    exit 2
    ;;
esac
[ -f "${MINT_SCRIPT}" ] || { echo "!! 找不到 ${MINT_SCRIPT}" >&2; exit 2; }
TOKEN_FILE="$(mktemp "${TMPDIR:-/tmp}/llmgw-jwt.XXXXXX")"
chmod 600 "${TOKEN_FILE}"
echo "== 预置会话：在 ${SEED_SSH_HOST} 本机现签 JWT（mode=${SEED_MINT_MODE}，ttl=${SEED_TTL}s，密钥不出机器）"
ssh -o ConnectTimeout=10 "${SEED_SSH_HOST}" \
  "${MINT_REMOTE_CMD}" \
  <"${MINT_SCRIPT}" >"${TOKEN_FILE}" 2>"${OUT}/mint.err" \
  || { echo "!! 现签 JWT 失败 ⇒ 量具失效（见 ${OUT}/mint.err）" >&2; exit 2; }
[ -s "${TOKEN_FILE}" ] || { echo "!! 现签 JWT 为空 ⇒ 量具失效" >&2; exit 2; }

SEED_ME_RC="$(curl -s -m 15 -o /dev/null -w '%{http_code}' \
  -H "Cookie: llmgw_session=$(cat "${TOKEN_FILE}")" "${BASE_URL}/api/auth/me" 2>/dev/null || echo 000)"
if [ "${SEED_ME_RC}" != "200" ]; then
  echo "!! 令牌未被后端认（/api/auth/me=${SEED_ME_RC}）⇒ 量具失效" >&2
  exit 2
fi
echo "== 预置会话：令牌有效（/api/auth/me=200）"
printf 'seed-me=200\n' >>"${SUMMARY}"

# ── 通用：找 Maestro 自起 Chrome 的 DevToolsActivePort ─────────────────────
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
  # ★ 600 × 0.5s = 300s：Maestro 首次启动（驱动/浏览器冷启动）实测可达 3~4 分钟，
  #   旧上限 40s 会错过 Chrome ⇒ 预置会话来不及注入 ⇒ flow 在访客态跑（假红）。
  for i in $(seq 1 600); do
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

port_busy() {
  curl -s --max-time 2 "http://127.0.0.1:$1/json/version" >/dev/null 2>&1
}
pick_free_port() {
  local base="$1" exclude="${2:-}" p
  for p in $(seq "$base" $((base + 20))); do
    [ -n "${exclude}" ] && [ "${p}" = "${exclude}" ] && continue
    if ! port_busy "$p"; then printf '%s' "$p"; return 0; fi
  done
  return 1
}

run_with_timeout() {
  local secs="$1"; shift
  "$@" &
  local pid=$! watchdog rc
  ( sleep "${secs}"; kill -9 "${pid}" 2>/dev/null ) &
  watchdog=$!
  wait "${pid}"
  rc=$?
  kill "${watchdog}" 2>/dev/null
  wait "${watchdog}" 2>/dev/null
  return ${rc}
}

# ── 3. Maestro 层：flow 28（1440）与 flow 28b（1024）─────────────────────────
run_maestro_flow() {
  local label="$1" flow="$2" screen="$3" outdir="$4"
  local rc log seed_note="no"
  mkdir -p "${outdir}"
  log="${outdir}/flow.log"
  echo "== Maestro ${label}（${flow} @ ${screen}）"
  "$MAESTRO_BIN" test \
    --headless --no-ansi \
    --screen-size "$screen" \
    --test-output-dir "${outdir}" \
    -e BASE_URL="$BASE_URL" \
    -e ADMIN_USER="$ADMIN_USER" \
    -e ADMIN_PASSWORD="" \
    -e ADMIN_DISPLAY_NAME="$ADMIN_DISPLAY_NAME" \
    "maestro/flows/${flow}" >"${log}" 2>&1 &
  local mpid=$!
  local mcdp
  if mcdp="$(maestro_cdp_port "${mpid}")"; then
    if run_with_timeout 60 node "${ROOT}/maestro/tools/seed-session.mjs" \
      --cdp "http://127.0.0.1:${mcdp}" \
      --url "${BASE_URL}" \
      --token-file "${TOKEN_FILE}" \
      --mode "expert" \
      --reuse-tab >"${outdir}/seed-session.txt" 2>&1; then
      seed_note="ok"
    fi
  fi
  wait "${mpid}"
  rc=$?
  tail -8 "${log}" | sed 's/^/  /'
  # 登录段红 / YAML 解析失败 ⇒ 判量具失效（非产品红）
  if [ "${rc}" != "0" ]; then
    if grep -q "Run _shared/login.yaml.*FAILED" "${log}" 2>/dev/null; then
      rc=2
    elif grep -qE "Unknown Property|YamlException|ParseException|Unable to parse" "${log}" 2>/dev/null; then
      rc=2
    elif [ "${seed_note}" != "ok" ]; then
      # 预置会话没注入成功 ⇒ 后续断言跑在访客态 ⇒ 判量具失效，不冒充产品红。
      echo "  !! 预置会话未注入（seed=no）且 flow 失败 ⇒ 判量具失效" >&2
      rc=2
    fi
  elif [ "${seed_note}" != "ok" ]; then
    # ★ L506／第 375 轮：预置会话未注入（seed=no）而 flow 返回 0 ⇒ 断言可能跑在
    #   访客态上（假绿）⇒ 不能计 PASS ⇒ 改判量具失效（rc=2）。
    #   （旧实现只在 rc≠0 分支看 seed_note ⇒ flow 意外通过会被计成 PASS。）
    echo "  !! 预置会话未注入（seed=no）而 flow 返回 0 ⇒ 判量具失效（可能访客态假绿）" >&2
    rc=2
  fi
  # ★ 汇总行记**判定后**的 rc（旧实现写在调整之前 ⇒ 汇总与最终结论不一致）。
  printf '%s-flow rc=%s seed=%s\n' "${label}" "${rc}" "${seed_note}" >>"${SUMMARY}"
  return "${rc}"
}

run_maestro_flow "28" "28-default-sidebar-ia.yaml" "${SCREEN_SIZE}" "${OUT}/flow28"
FLOW28_RC=$?
run_maestro_flow "28b" "28b-default-sidebar-1024.yaml" "1024x1400" "${OUT}/flow28b"
FLOW28B_RC=$?

# ── 4. 探针层：独立 Chrome + seed-session + assert-default-ia.mjs ────────────
echo "== 探针层：assert-default-ia.mjs（1440 / 1024 / 1023 断点）"
PROBE_RC=2
PROBE_CDP_PORT="$(pick_free_port "${PROBE_CDP_PORT}")" || {
  echo "  !! ${PROBE_CDP_PORT} 起 20 个端口全占用 ⇒ 量具失效"
}
if [ -n "${PROBE_CDP_PORT}" ]; then
  PROBE_PROFILE="/tmp/defia-probe-chrome-${STAMP}-${PROBE_CDP_PORT}"
  mkdir -p "${PROBE_PROFILE}"
  nohup "${CHROME_BIN}" --headless=new --remote-debugging-port="${PROBE_CDP_PORT}" \
    --user-data-dir="${PROBE_PROFILE}" --no-first-run --no-default-browser-check \
    --disable-gpu --lang=zh-CN --window-size=1440,1400 about:blank \
    >"${OUT}/probe-chrome.log" 2>&1 &
  PROBE_PID=$!
  for _ in $(seq 1 30); do
    port_busy "${PROBE_CDP_PORT}" && break
    sleep 1
  done
  if port_busy "${PROBE_CDP_PORT}"; then
    if run_with_timeout 60 node "${ROOT}/maestro/tools/seed-session.mjs" \
      --cdp "http://127.0.0.1:${PROBE_CDP_PORT}" \
      --url "${BASE_URL}" \
      --token-file "${TOKEN_FILE}" \
      --mode "expert" >"${OUT}/probe-seed.txt" 2>&1; then
      run_with_timeout 240 node "${ROOT}/maestro/tools/assert-default-ia.mjs" \
        --cdp "http://127.0.0.1:${PROBE_CDP_PORT}" --url "${BASE_URL}" >"${OUT}/probe.log" 2>&1
      PROBE_RC=$?
      tail -12 "${OUT}/probe.log" | sed 's/^/  /'
    else
      echo "  !! 探针 Chrome 注入会话失败（见 ${OUT}/probe-seed.txt）⇒ 量具失效"
    fi
  else
    echo "  !! 探针 Chrome 起不来（见 ${OUT}/probe-chrome.log）⇒ 量具失效"
  fi
fi
printf 'probe rc=%s\n' "${PROBE_RC}" >>"${SUMMARY}"

# ── 5. 判定（唯一口径：result.mjs）──────────────────────────────────────────
MERGED_OUT="$(node -e "
import('node:url').then(async (u) => {
  const m = await import(u.pathToFileURL('${ROOT}/maestro/tools/result.mjs').href)
  const codes = [${FLOW28_RC}, ${FLOW28B_RC}, ${PROBE_RC}]
  process.stdout.write(m.unexpectedExitCodes(codes).join(',') + '\n' + String(m.mergeExitCodes(codes)))
})
" 2>/dev/null)"
UNEXPECTED_RC="${MERGED_OUT%%$'\n'*}"
MERGED_RC="${MERGED_OUT#*$'\n'}"
if [ -z "${MERGED_RC}" ]; then
  echo "!! 判定口径调用失败（result.mjs）⇒ 量具失效"
  exit 2
fi
printf 'merged rc=%s\n' "${MERGED_RC}" >>"${SUMMARY}"

echo "---- 汇总 ----"
cat "${SUMMARY}"
echo "report dir: ${OUT}"
case "${MERGED_RC}" in
  0) echo "VERDICT: PASS（flow28=${FLOW28_RC} flow28b=${FLOW28B_RC} probe=${PROBE_RC}）"; exit 0 ;;
  1) echo "VERDICT: FAIL（flow28=${FLOW28_RC} flow28b=${FLOW28B_RC} probe=${PROBE_RC}${UNEXPECTED_RC:+；未知退出码=${UNEXPECTED_RC}}）"; exit 1 ;;
  2) echo "VERDICT: 量具失效（flow28=${FLOW28_RC} flow28b=${FLOW28B_RC} probe=${PROBE_RC}：断言未完整评估）"; exit 2 ;;
  *) echo "VERDICT: 量具失效（merged rc=${MERGED_RC} 不在 0/1/2）"; exit 2 ;;
esac
