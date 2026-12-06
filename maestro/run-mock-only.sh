#!/usr/bin/env bash
# maestro/run-mock-only.sh — 把既有 01..09 Maestro flow 指向 mock-only 网关。
#
# 与 run-local.sh 的唯一差别：凭据与 BASE_URL 不读仓根 .env.local（那是
# 本地开发网关的口令），而是用 mock-only 栈自己的凭据（可被环境变量覆盖）。
# 其余（JDK 探测 / CDP Chrome / resolve-ids / 逐 flow 实跑 / 慢页量具）全部复用。
#
# 前置：tests/mock-system-test/run-mock-only.sh up 已经把 mock-only 网关拉起来。
# 用法：
#   maestro/run-mock-only.sh                      # 跑 01..09
#   maestro/run-mock-only.sh --list
#   BASE_URL=http://192.168.31.211:18781 maestro/run-mock-only.sh   # 打 211
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT}"

BASE_URL="${BASE_URL:-http://127.0.0.1:${MOCK_GATEWAY_PORT:-18781}}"
DRIVER_PORT="${MAESTRO_DRIVER_PORT:-9223}"   # 独立 CDP 口，不与 run-local.sh 的 9222 抢
# 视口：web 驱动默认只有 1024×625，折叠线以下的内容不可见 ⇒ 放大到桌面尺寸
# （与 maestro/run-simple-overview.sh、maestro/run-stage-tree.sh 同一惯例）。
SCREEN_SIZE="${MAESTRO_SCREEN_SIZE:-1440x1400}"
ADMIN_USER="${MOCK_ADMIN_USER:-admin}"
ADMIN_PASSWORD="${MOCK_ADMIN_PASSWORD:-mock-only-admin-password}"
# ★ login.yaml 判据②③的顶栏 display_name（默认值放调用侧）
ADMIN_DISPLAY_NAME="${ADMIN_DISPLAY_NAME:-系统管理员}"

# ★ 必须 export：子进程 `resolve-ids.mjs` 要靠这两个环境变量问**本栈**要动态 ID。
#   不 export ⇒ 子进程拿不到 BASE_URL ⇒ 回落成 resolve-ids 自己的默认值
#   http://127.0.0.1:8782（本地开发网关）⇒ 把**别的网关**的 provider/key/tenant id
#   灌给本栈的 flow ⇒ 三个详情页（供应商/租户/密钥）全部打不开
#   （实测：invalid provider id / tenant not found / invalid id —— 全是「id 属于别的栈」）。
#   凭据同理：不 export ⇒ resolve-ids 回落读仓根 .env.local（本地开发口令）⇒ 登录失败。
export BASE_URL
export LLM_GATEWAY_ADMIN_USER="${ADMIN_USER}"
export LLM_GATEWAY_ADMIN_PASSWORD="${ADMIN_PASSWORD}"
REPORT_ROOT="${ROOT}/maestro/reports"

WITH_DEV=0
FLOWS=()
LIST_ONLY=0
for arg in "$@"; do
  case "${arg}" in
    --with-dev) WITH_DEV=1 ;;
    --list) LIST_ONLY=1 ;;
    *) FLOWS+=("${arg}") ;;
  esac
done

if [ "${#FLOWS[@]}" -eq 0 ]; then
  FLOWS=(
    maestro/flows/01-public-guest.yaml
    maestro/flows/02-overview-live.yaml
    maestro/flows/03-providers-models.yaml
    maestro/flows/04-tenants-portal.yaml
    maestro/flows/05-routing.yaml
    maestro/flows/06-keys-requests.yaml
    maestro/flows/07-admin-config.yaml
    maestro/flows/08-admin-data-ops.yaml
    maestro/flows/09-ops-maintain.yaml
  )
  if [ "${WITH_DEV}" -eq 1 ]; then
    FLOWS+=( maestro/flows/90-dev-only.yaml )
  fi
fi

# ★ 跑法守卫：`10-mcp-gateway.yaml` **不属于本 SPA 回归集**（与 run-local.sh 同一条守卫，2026-12-07 补齐）。
#   它验的是 MCP 网关自带的运营看板：那个网关由 tests/mcp-gateway-maestro/run.sh **自己起**
#   （带演示上游、给出 MCP_ADMIN_TOKEN），页面令牌从 URL 的 ?token= 读。
#   ⇒ 拿本脚本去跑它 ⇒ 没有那套网关与令牌 ⇒ 必然假红 ⇒ 这里显式剔除，并在汇总里留一行指路，
#     而不是把假红算进回归结论（全量跑时 43 个 flow 一个不少：42 个在这里、1 个在专用 harness）。
DEDICATED_HARNESS_SKIPPED=""
RUNNABLE=()
for flow in ${FLOWS[@]+"${FLOWS[@]}"}; do
  if [ "$(basename "${flow}")" = "10-mcp-gateway.yaml" ]; then
    DEDICATED_HARNESS_SKIPPED="10-mcp-gateway"
    echo "!! 跳过 ${flow}：它由专用 harness 跑（bash tests/mcp-gateway-maestro/run.sh —— 自起 MCP 网关 ＋ L1/L2/L3 三层），不是本 SPA 回归集的一员。" >&2
    continue
  fi
  RUNNABLE+=("${flow}")
done
FLOWS=( ${RUNNABLE[@]+"${RUNNABLE[@]}"} )

if [ "${LIST_ONLY}" = "1" ]; then
  printf '%s\n' "${FLOWS[@]}"
  exit 0
fi

# ── JDK（与 run-local.sh 同源）───────────────────────────────────────────
find_jdk() {
  local c
  for c in "${MAESTRO_JAVA_HOME:-}" "${JAVA_HOME:-}"; do
    [ -n "${c}" ] && [ -x "${c}/bin/java" ] && { printf '%s' "${c}"; return; }
  done
  if command -v /usr/libexec/java_home >/dev/null 2>&1; then
    c="$(/usr/libexec/java_home -v 17 2>/dev/null || true)"
    [ -n "${c}" ] && [ -x "${c}/bin/java" ] && { printf '%s' "${c}"; return; }
  fi
  for c in /opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home \
           "${HOME}"/kaixuan/jdk17/Contents/Home \
           "${HOME}"/jdk*/Contents/Home \
           /Library/Java/JavaVirtualMachines/*/Contents/Home; do
    [ -x "${c}/bin/java" ] && { printf '%s' "${c}"; return; }
  done
  printf ''
}
JAVA_HOME_CANDIDATE="$(find_jdk)"
if [ -z "${JAVA_HOME_CANDIDATE}" ]; then
  echo "!! 找不到 JDK 17。请设 MAESTRO_JAVA_HOME=<jdk 根>。" >&2
  exit 2
fi
export JAVA_HOME="${JAVA_HOME_CANDIDATE}"
export PATH="${JAVA_HOME}/bin:${PATH}"

if ! command -v maestro >/dev/null 2>&1; then
  echo "!! PATH 里没有 maestro。" >&2
  exit 2
fi

# ── 前置：mock-only 网关必须活着 ────────────────────────────────────────
if ! curl -sf --max-time 3 "${BASE_URL}/healthz" >/dev/null 2>&1; then
  echo "!! mock-only 网关不可达：${BASE_URL}（先跑 tests/mock-system-test/run-mock-only.sh up）" >&2
  exit 2
fi

# ── 前置：把栈状态归一化（gate 会跑 normalize_after_boot）──────────────
#   为什么必须先跑：mock 栈的 seed 管理员口令是一次性的，网关播种时写了
#   must_change_password=TRUE ⇒ 浏览器登录后被「修改密码」弹窗接管，
#   且其余管理 API 被 errPasswordChangeRequired 全拒 ⇒ 供应商/租户/密钥
#   三个详情页的断言必红（与本仓代码无关，是栈状态问题）。
if [ -x "${ROOT}/tests/mock-system-test/run-mock-only.sh" ] || [ -f "${ROOT}/tests/mock-system-test/run-mock-only.sh" ]; then
  echo "== 归一化 mock-only 栈状态（run-mock-only.sh gate）"
  bash "${ROOT}/tests/mock-system-test/run-mock-only.sh" gate 2>&1 | sed 's/^/   /' || \
    echo "   （栈门未全绿，仍继续跑 flows —— 失败归因见下面的逐 flow 结果）"
fi

# ── Chrome（CDP）─────────────────────────────────────────────────────────
find_chrome() {
  if [ -n "${MAESTRO_CHROME_BIN:-}" ]; then printf '%s' "${MAESTRO_CHROME_BIN}"; return; fi
  if command -v chromium >/dev/null 2>&1; then command -v chromium; return; fi
  if command -v google-chrome >/dev/null 2>&1; then command -v google-chrome; return; fi
  for c in "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
           "/Applications/Chromium.app/Contents/MacOS/Chromium"; do
    [ -x "${c}" ] && { printf '%s' "${c}"; return; }
  done
  printf ''
}
CHROME_BIN="$(find_chrome)"
if [ -z "${CHROME_BIN}" ]; then
  echo "!! 找不到 Chrome。用 MAESTRO_CHROME_BIN 指定。" >&2
  exit 2
fi
# ★ 2026-11-17（245 部署后验收轮）：**profile 默认每次运行都是新的**。
#
#   改动理由（**真因不是它**，见下）：Chrome 的 profile 目录被跨运行复用时，
#   HTTP 缓存里会留着**上一次部署的旧 bundle** ⇒ 前端改版后，flow 可能读到
#   **被测对象的旧版本** ⇒ 症状具有欺骗性（看起来像「部署后前端坏了」）。
#   ⇒ 该隐患**本身成立**，故默认 profile 改为**带时间戳的全新目录**；
#     需要复现旧行为时用 MAESTRO_CHROME_PROFILE 显式指定固定目录。
#
#   ⚠ ★ 但本轮 245 上 flow 01/02/09 的失败**与缓存无关**（已用全新 profile
#     复跑，失败集合逐项相同）⇒ 真因是 **245 的公网入口把 `/` 与运维域页面
#     交给了 Maintain 平台**（`/` → 302 → `/maintain/home`；`/ops/licenses`
#     渲染的是「AI Native 运维中心」的 License 管理页）⇒ 而仓内 flow 的断言
#     面向的是**网关自带 UI** ⇒ ⇒ 那三个 flow 在 245 上**不适用**（量具边界），
#     不是产品回归 ⇒ 见审计主档 §8.13。
CHROME_PROFILE="${MAESTRO_CHROME_PROFILE:-/tmp/maestro-mock-only-chrome-profile-$(date +%Y%m%d-%H%M%S)-$$}"
if ! curl -s --max-time 3 "http://127.0.0.1:${DRIVER_PORT}/json/version" >/dev/null 2>&1; then
  echo "== 自起 Chrome（CDP :${DRIVER_PORT}）"
  mkdir -p "${CHROME_PROFILE}"
  nohup "${CHROME_BIN}" \
    --headless=new --remote-debugging-port="${DRIVER_PORT}" \
    --user-data-dir="${CHROME_PROFILE}" \
    --no-first-run --no-default-browser-check --disable-gpu \
    about:blank >"${REPORT_ROOT}-mock-only.chrome.log" 2>&1 &
  for _ in $(seq 1 30); do
    curl -s --max-time 2 "http://127.0.0.1:${DRIVER_PORT}/json/version" >/dev/null 2>&1 && break
    sleep 1
  done
  if ! curl -s --max-time 3 "http://127.0.0.1:${DRIVER_PORT}/json/version" >/dev/null 2>&1; then
    echo "!! Chrome 起不来（看 ${REPORT_ROOT}-mock-only.chrome.log）" >&2
    exit 2
  fi
fi

# ── 动态路由真实 ID（从 mock-only 网关解析；压测后库里有真实数据）─────────
ID_ARGS=()
if node "${ROOT}/maestro/tools/resolve-ids.mjs" >/tmp/maestro-mock-only-ids.txt 2>/tmp/maestro-mock-only-ids.err; then
  while IFS= read -r line; do
    case "${line}" in
      [A-Z_]*=*) ID_ARGS+=( -e "${line}" ) ;;
    esac
  done </tmp/maestro-mock-only-ids.txt
  echo "== 动态路由 ID：$(wc -l </tmp/maestro-mock-only-ids.txt | tr -d ' ') 个"
else
  echo "   解析动态路由 ID 失败（flows 会退化为空 URL 断言页骨架）" >&2
fi

# ── 前置：Maestro flow 需要、而 mock 栈自带种子没有的数据 ────────────────────
#   mock 栈的种子只有「default 租户 + admin + 4 个 mock 供应商」。仓内不少 flow 的断言是对着
#   有完整数据的环境写的（租户 acme / chenb、组织「平台组」、账号 demoadmin / demo / chenb）
#   ⇒ 不补数据，它们红在「没数据 / 登不上」，与被测页面无关。幂等；缺什么建什么、已有则跳过。
#   ★ 口令只走环境变量、不落 flow：下面的默认值是 mock 栈专用的测试口令（与上面的
#     mock-only-admin-password 同一性质），由本脚本 -e 传给 Maestro，flow 里只写 ${DEMO_PASSWORD} 这类引用。
MOCK_DEMOADMIN_PASSWORD="${MOCK_DEMOADMIN_PASSWORD:-MockOnly-Demoadmin-1}"
MOCK_DEMO_PASSWORD="${MOCK_DEMO_PASSWORD:-MockOnly-Demo-1}"
MOCK_CHENB_PASSWORD="${MOCK_CHENB_PASSWORD:-MockOnly-Chenb-1}"
if DEMOADMIN_PASSWORD="${MOCK_DEMOADMIN_PASSWORD}" DEMO_PASSWORD="${MOCK_DEMO_PASSWORD}" CHENB_PASSWORD="${MOCK_CHENB_PASSWORD}" \
   node "${ROOT}/maestro/tools/seed-mock-fixtures.mjs" >/tmp/maestro-mock-only-seed.log 2>&1 </dev/null; then
  echo "== 前置数据：$(tail -1 /tmp/maestro-mock-only-seed.log)"
  # 端点协议夹具供应商的 id 与两行的 base_url（种子工具在末行里报；见 maestro/tools/seed-mock-fixtures.mjs「端点协议夹具」）。
  # flow 23 用这两条 URL 做**行级**断言 —— 协议字面量在同一页的「自适应可用协议」清单里常驻，分不出端点表的一行。
  ENDPOINT_PROVIDER_ID="$(sed -n 's/.*ENDPOINT_PROVIDER_ID=\([0-9][0-9]*\).*/\1/p' /tmp/maestro-mock-only-seed.log | tail -1)"
  ENDPOINT_A_BASE_URL="$(sed -n 's/.*ENDPOINT_A_BASE_URL=\([^ ；]*\).*/\1/p' /tmp/maestro-mock-only-seed.log | tail -1)"
  ENDPOINT_B_BASE_URL="$(sed -n 's/.*ENDPOINT_B_BASE_URL=\([^ ；]*\).*/\1/p' /tmp/maestro-mock-only-seed.log | tail -1)"
  FIXTURE_ARGS=(
    -e "DEMOADMIN_USER=${DEMOADMIN_USER:-demoadmin}"
    -e "DEMOADMIN_PASSWORD=${MOCK_DEMOADMIN_PASSWORD}"
    -e "DEMOADMIN_DISPLAY_NAME=${DEMOADMIN_DISPLAY_NAME:-演示管理员}"
    -e "DEMO_USER=${DEMO_USER:-demo}"
    -e "DEMO_PASSWORD=${MOCK_DEMO_PASSWORD}"
    -e "DEMO_DISPLAY_NAME=${DEMO_DISPLAY_NAME:-演示用户}"
    -e "CHENB_USER=${CHENB_USER:-chenb}"
    -e "CHENB_PASSWORD=${MOCK_CHENB_PASSWORD}"
    -e "TEST_USER_A=${DEMO_USER:-demo}"
    -e "TEST_USER_A_PASSWORD=${MOCK_DEMO_PASSWORD}"
    -e "TEST_USER_A_DISPLAY_NAME=${DEMO_DISPLAY_NAME:-演示用户}"
  )
else
  echo "!! 前置数据没种上（依赖它们的 flow 会红在登录 / 缺数据，这是环境问题不是产品红）：$(tail -2 /tmp/maestro-mock-only-seed.log | tr '\n' ' ')" >&2
  FIXTURE_ARGS=()
  ENDPOINT_PROVIDER_ID=""
  ENDPOINT_A_BASE_URL=""
  ENDPOINT_B_BASE_URL=""
fi
: "${ENDPOINT_PROVIDER_ID:=}" "${ENDPOINT_A_BASE_URL:=}" "${ENDPOINT_B_BASE_URL:=}"

# ★ 视口按 flow 对齐各自专用 runner 的口径（README §6.6：web 驱动只看得到视口内的元素）。
#   下面这些 flow 的判据落在折叠线以下，在默认的 1440x1400 下会红在「没滚到」；它们的专用
#   runner 早就用更高的视口跑。通用 runner 全量跑时在这里对齐同一口径，免得同一份 flow 两套结果。
#   （取值逐个抄自对应 runner 的 SCREEN_SIZE / --screen-size；改那边时记得同步这里。）
screen_size_for() {
  case "$(basename "$1" .yaml)" in
    11-simple-overview|19-request-logs-time-ranges)  printf '1440x2200' ;;   # run-simple-overview.sh / run-request-logs-time-ranges.sh
    15-board-probe-scope)                           printf '1440x2000' ;;   # run-board-probe-scope.sh
    16-session-analytics-system)                    printf '1440x4800' ;;   # run-session-analytics.sh
    18-stats-range-and-scope-hint)                  printf '1440x3600' ;;   # run-stats-range-picker.sh
    # ★ 2026-12-07 实测：手册条目现在是 11 条（995 的 5 条 ＋ 6 条长标题的「数据维护｜…」）⇒ 标题列被撑宽，
    #   第 11 列「查看详情」在 1440 宽视口下被横向挤出可视区（1440 不可见 / 1920 可见，逐档探针实测）。
    #   表格在内部容器里横向滚 ⇒ 驱动滚不到 ⇒ 按宽视口跑。
    17-error-playbook)                              printf '1920x1400' ;;
    *)                                              printf '%s' "${SCREEN_SIZE}" ;;
  esac
}

STAMP="$(date +%Y%m%d-%H%M%S)-mock-only"
OUT="${REPORT_ROOT}/${STAMP}"
mkdir -p "${OUT}"
SUMMARY="${OUT}/summary.txt"
: >"${SUMMARY}"
if [ -n "${DEDICATED_HARNESS_SKIPPED}" ]; then
  printf '%-28s skipped（专用 harness：bash tests/mcp-gateway-maestro/run.sh）\n' "${DEDICATED_HARNESS_SKIPPED}" >>"${SUMMARY}"
fi

# ★ 第二层 CDP 探针登记表（flow 文件 ⇒ maestro/tools 下的探针）。每个登记项的理由写在对应 flow 的头注里：
#   · 22-reconciliation-business-traffic-toggle：按钮状态是 aria-pressed / URL 参数 / 页面请求，
#     全是驱动侧断不到的层级。
cdp_probe_for() {
  case "$(basename "$1" .yaml)" in
    22-reconciliation-business-traffic-toggle) printf '%s' "${ROOT}/maestro/tools/assert-reconciliation-business-toggle.mjs" ;;
  esac
}

overall=0
for flow in "${FLOWS[@]}"; do
  name="$(basename "${flow}" .yaml)"
  echo "==================== ${name} (mock-only) ===================="
  # ★ 23-provider-endpoint-table 的头注写明「前提由调用方预置」：它要的 PROVIDER_ID 是那个
  #   「带两条协议端点的临时供应商」，不是别的 flow 用的 mock 厂商 ⇒ 这个 flow 单独注入，
  #   并把 ID_ARGS 里那个通用的 PROVIDER_ID 摘掉（同一个变量传两次，谁生效取决于 Maestro 的解析顺序）。
  #   夹具没种上（ENDPOINT_PROVIDER_ID 为空）⇒ 原样跑：flow 会红在页面 404，原因见上面的「!! 前置数据」。
  if [ "${name}" = "23-provider-endpoint-table" ] && [ -n "${ENDPOINT_PROVIDER_ID:-}" ]; then
    # ID_ARGS 是「-e、NAME=value」成对摆的扁平数组 ⇒ 必须成对摘（只摘值会留下一个没有参数的 -e）。
    flow_args=()
    for ((i = 0; i < ${#ID_ARGS[@]}; i += 2)); do
      case "${ID_ARGS[$((i + 1))]}" in PROVIDER_ID=*) ;; *) flow_args+=( -e "${ID_ARGS[$((i + 1))]}" ) ;; esac
    done
    flow_args+=( -e "PROVIDER_ID=${ENDPOINT_PROVIDER_ID}" -e "ENDPOINT_A_BASE_URL=${ENDPOINT_A_BASE_URL}" -e "ENDPOINT_B_BASE_URL=${ENDPOINT_B_BASE_URL}" )
  else
    flow_args=( ${ID_ARGS[@]+"${ID_ARGS[@]}"} )
  fi
  set +e
  maestro test \
    --driver-host-port "${DRIVER_PORT}" \
    --headless \
    --no-ansi \
    --screen-size "$(screen_size_for "${flow}")" \
    --test-output-dir "${OUT}/${name}" \
    -e "BASE_URL=${BASE_URL}" \
    -e "ADMIN_USER=${ADMIN_USER}" \
    -e "ADMIN_PASSWORD=${ADMIN_PASSWORD}" \
    -e "ADMIN_DISPLAY_NAME=${ADMIN_DISPLAY_NAME}" \
    ${flow_args[@]+"${flow_args[@]}"} \
    "${FIXTURE_ARGS[@]+"${FIXTURE_ARGS[@]}"}" \
    "${flow}" 2>&1 | tee "${OUT}/${name}.log"
  rc=${PIPESTATUS[0]}
  set -e
  failed="$(grep -c 'FAILED' "${OUT}/${name}.log" || true)"
  warned="$(grep -c 'WARNED' "${OUT}/${name}.log" || true)"
  printf '%-28s rc=%-3s FAILED=%-4s WARNED=%s\n' "${name}" "${rc}" "${failed}" "${warned}" >>"${SUMMARY}"
  echo "--- ${name}: rc=${rc} FAILED=${failed} WARNED=${warned}"
  [ "${rc}" -ne 0 ] && overall=1
  # ★ 第二层（CDP 探针）：有些判据（DOM 属性 / URL / 页面自己发出的请求）Maestro 2.11 的 web 驱动断不到
  #   （层级快照只有 text / id；web 驱动不支持 evalScript）⇒ 这些 flow 配一条仓内 CDP 探针，
  #   在第一层跑完后接到**同一个** Chrome（CDP 口 = DRIVER_PORT）上跑；没登记的 flow 不受影响。
  #   退出码三态走 maestro/tools/result.mjs 的口径：0 绿 / 1 红 / 2 量具失效（没测到）。
  #   ★ 量具失效也算这一轮没过（overall=1）——「没有结论」永远不是「绿」。
  #   登记表（flow 名 ⇒ 探针）：接入 / 摘除只改 cdp_probe_for。
  probe="$(cdp_probe_for "${flow}")"
  if [ -n "${probe}" ]; then
    echo "--- ${name}：第二层 CDP 探针（$(basename "${probe}")）"
    if ! curl -s --max-time 3 "http://127.0.0.1:${DRIVER_PORT}/json/version" >/dev/null 2>&1; then
      prc=2
      echo "   量具失效：CDP :${DRIVER_PORT} 上没有浏览器 ⇒ 探针没跑（这不是产品缺陷）" | tee "${OUT}/${name}.cdp-probe.txt"
    else
      set +e
      ADMIN_USER="${ADMIN_USER}" ADMIN_PASSWORD="${ADMIN_PASSWORD}" node "${probe}" \
        --cdp "http://127.0.0.1:${DRIVER_PORT}" --url "${BASE_URL}" >"${OUT}/${name}.cdp-probe.txt" 2>&1 </dev/null
      prc=$?
      set -e
      sed 's/^/   /' "${OUT}/${name}.cdp-probe.txt"
    fi
    case "${prc}" in
      0) ptxt="PASS" ;;
      1) ptxt="FAIL（产品红）"; overall=1 ;;
      *) ptxt="量具失效（没测到）"; overall=1 ;;
    esac
    printf '%-28s cdp-probe rc=%-3s %s\n' "${name}" "${prc}" "${ptxt}" >>"${SUMMARY}"
    echo "--- ${name}: cdp-probe rc=${prc} ${ptxt}"
  fi
done

echo
echo "==== 汇总（mock-only）===="
cat "${SUMMARY}"
echo "产物目录：${OUT}"
exit "${overall}"
