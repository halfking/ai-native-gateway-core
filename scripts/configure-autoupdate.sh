#!/usr/bin/env bash
# configure-autoupdate.sh — 自更新接线的**诊断**与**应急注入**工具
#
# ★ 2026-12-06（自更新审计轮）重写：旧版脚本的前提全是错的，已订正。
#
#   旧版脚本的问题（逐条实测）：
#   ① 它找的 env 位置（/opt/llm-gateway-go/.env、/opt/llm-gateway-go/config/.env、
#      /etc/llm-gateway-go/.env）**没有一个是 211 的真实 env 文件**
#      （211 的真实位置是 /opt/llm-gateway-go-211/env/gateway.env）
#      ⇒ 找不到就「创建 /opt/llm-gateway-go/.env」⇒ **写了个没人读的文件**；
#   ② 它 systemctl restart llm-gateway-go ⇒ **211 上没有这个单元**（211 是 docker 形态）；
#   ③ 它交互式 read -p ⇒ 在部署链路里没法用；
#   ④ 它写进的是**运行时副本** ⇒ 245 的副本每次部署都被 SSOT 整文件覆盖 ⇒ 白写；
#   ⑤ 它把发布源写成 https://maintain.kxpms.cn ⇒ 实测**不可达/404**（见下）。
#
#   ★ 现在的正路：**接线已经进仓内构建/部署链路**（本轮改动）
#      · 211（容器）：scripts/deploy-seamless-docker.sh 注入 SOURCE_URL + 间隔；
#      · 245/154（systemd）：scripts/deploy-seamless.sh 注入 **SSOT**；
#      · 安装面落点（BIN_PATH/SERVICE_NAME）：deploy/*.service 的 ExecStart（%i 跟随槽位）；
#      · 本地形态：docker-compose.yml。
#      ⇒ 常规路径**不需要**本脚本。
#
#   ★ 本脚本现在的用途：
#      ① --check（默认，只读）：把「这台机器此刻的接线」和「发布源可达性」读出来；
#      ② --apply（应急）：在 **systemd 形态**的主机上把缺失的键补进 **SSOT**；
#         ★ 容器形态（211）**拒绝** --apply ⇒ 那里没有 systemd 安装面，
#           而且 env 文件每次部署都被整文件重写 ⇒ 手改必丢 ⇒ 只能走标准部署脚本。
#
# 用法：
#   sudo bash scripts/configure-autoupdate.sh --check
#   sudo bash scripts/configure-autoupdate.sh --target 245 --apply
#   sudo bash scripts/configure-autoupdate.sh --target 154 --apply
#   sudo bash scripts/configure-autoupdate.sh --target 211 --apply      # ⇒ 拒绝并说明
#
# 退出码：0=成功/只读诊断完成；1=失败；2=用法错误；3=目标形态不支持该动作
set -uo pipefail

# ── 发布源默认值 ──────────────────────────────────────────────────────────
# ★ 真机实测（2026-12-06）：**只有 211 上的 maintain 载有已发布版本**
#   （maintain.releases 最新一行 2.6.20 / build_seq 3220）；
#   154/245 本机的 maintain 里**没有任何已发布版本**
#   （/api/v1/updates/latest?current_version=0.0.1 ⇒ 200 且**无 version 字段**）
#   ⇒ 三端统一指向 211 的 maintain。
# ★ 不需要令牌：/api/v1/updates/latest 是 maintain 的**公开路由**
#   （ai-native-maintain/internal/httpapi/server.go:310，无鉴权中间件）⇒ 实测 200。
DEFAULT_SOURCE_URL="http://192.168.31.211:8082"
DEFAULT_CHECK_INTERVAL="1h"
SSOT="/etc/llm-gateway-go/env"
RUNTIME_245="/opt/llm-gateway-go/.env"

MODE="check"
TARGET=""
APPLY=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --check) MODE="check" ;;
    --apply) MODE="apply"; APPLY=1 ;;
    --target) TARGET="${2:-}"; shift ;;
    --source-url) DEFAULT_SOURCE_URL="${2:-}"; shift ;;
    --interval) DEFAULT_CHECK_INTERVAL="${2:-}"; shift ;;
    -h|--help) sed -n '2,60p' "$0"; exit 0 ;;
    *) echo "未知参数：$1" >&2; exit 2 ;;
  esac
  shift
done

log_info() { printf '[INFO] %s\n' "$*"; }
log_warn() { printf '[WARN] %s\n' "$*"; }
log_error() { printf '[ERROR] %s\n' "$*" >&2; }
log_step() { printf '\n── %s\n' "$*"; }

if [[ "$MODE" == "apply" && "$APPLY" != "1" ]]; then
  MODE="check"
fi

# ── 形态识别 ──────────────────────────────────────────────────────────────
# 容器形态（211）：没有 systemd 网关单元，但有 docker 容器。
is_container_form=0
if command -v docker >/dev/null 2>&1; then
  if docker ps --format '{{.Names}}' 2>/dev/null | grep -q '^llm-gateway-211-'; then
    is_container_form=1
  fi
fi

# systemd 形态：找蓝绿候选单元（154 = llm-gateway-go-canary@*.service，
# 245 = llmgo-245-canary@*.service）。
active_unit=""
for prefix in llm-gateway-go-canary llmgo-245-canary; do
  if command -v systemctl >/dev/null 2>&1; then
    unit="$(systemctl list-units --type=service --no-legend --no-pager 2>/dev/null \
      | awk -v p="${prefix}@" '$1 ~ p {print $1; exit}')"
    if [[ -n "$unit" ]]; then
      active_unit="$unit"
      break
    fi
  fi
done

detect_target() {
  if [[ "$is_container_form" == "1" ]]; then
    echo "211"
    return
  fi
  case "$active_unit" in
    llmgo-245-canary@*) echo "245" ;;
    llm-gateway-go-canary@*) echo "154" ;;
    *) echo "unknown" ;;
  esac
}

detected="$(detect_target)"
if [[ -z "$TARGET" ]]; then
  TARGET="$detected"
fi

log_info "自更新接线诊断（mode=${MODE}）"
log_info "  形态：容器=${is_container_form} 活跃单元=${active_unit:-（无）} 判定环境=${TARGET}"

# ── 只读诊断 ──────────────────────────────────────────────────────────────
show_env_keys() {
  local f="$1" label="$2"
  if [[ ! -f "$f" ]]; then
    log_warn "${label}：${f} 不存在"
    return
  fi
  log_info "${label}：${f}"
  grep -nE '^(export )?LLM_GATEWAY_UPDATE_[A-Z_]+=' "$f" 2>/dev/null | sed 's/^/    /' || true
}

probe_source() {
  local url="$1"
  local code
  code="$(curl -s -m 5 -o /tmp/.autoupdate_probe.$$ -w '%{http_code}' \
    "${url%/}/api/v1/updates/latest?current_version=0.0.1&channel=stable&platform=linux&arch=amd64" 2>/dev/null)"
  local body=""
  [[ -f /tmp/.autoupdate_probe.$$ ]] && body="$(cat /tmp/.autoupdate_probe.$$)"
  rm -f /tmp/.autoupdate_probe.$$
  log_info "  发布源探测 ${url} ⇒ HTTP ${code}"
  if [[ "$code" == "200" ]]; then
    if [[ "$body" == *'"version"'* ]]; then
      log_info "  ⇒ 该源**载有已发布版本**（响应里有 version 字段）"
    else
      log_warn "  ⇒ 该源可达但**没有任何已发布版本**（响应里没有 version 字段）⇒ 永远查不到更新"
    fi
  else
    log_warn "  ⇒ 该源不可达或非 200 ⇒ 检索会失败（界面显示「状态未知」，不是「已是最新」）"
  fi
}

log_step "1/3 各处 env 文件里的自更新键"
if [[ "$is_container_form" == "1" ]]; then
  show_env_keys "/opt/llm-gateway-go-211/env/gateway.env" "211 宿主 env 文件"
  log_info "  ★ 211 的容器实际拿到的环境由 deploy-seamless-docker.sh 的 GW_ENV 注入 ⇒"
  log_info "    用 docker exec <容器> env | grep LLM_GATEWAY_UPDATE 看**容器里**的真实值。"
else
  show_env_keys "$SSOT" "SSOT（唯一持久落点）"
  show_env_keys "$RUNTIME_245" "245 运行时副本（每次部署被 SSOT 整文件覆盖）"
  if [[ -n "$active_unit" ]]; then
    log_info "  活跃单元：${active_unit}"
    systemctl show "$active_unit" -p Environment --no-pager 2>/dev/null \
      | tr ' ' '\n' | grep -E '^LLM_GATEWAY_UPDATE_' | sed 's/^/    /' || true
  fi
fi

log_step "2/3 发布源可达性"
if [[ "$is_container_form" == "1" ]]; then
  probe_source "http://$(docker network inspect llm-gateway-net -f '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null || echo 172.21.0.1):8082"
  probe_source "$DEFAULT_SOURCE_URL"
else
  probe_source "$DEFAULT_SOURCE_URL"
fi

log_step "3/3 结论"
if [[ "$MODE" == "check" ]]; then
  log_info "只读诊断结束。正路是**用标准部署脚本**把接线落进仓内链路："
  log_info "  · 211：bash scripts/deploy-211.sh"
  log_info "  · 245：bash scripts/deploy-245.sh"
  log_info "  · 154：bash scripts/deploy-154.sh"
  exit 0
fi

# ── 应急注入（只允许 systemd 形态）────────────────────────────────────────
if [[ "$is_container_form" == "1" ]]; then
  log_error "容器形态不支持 --apply："
  log_error "  ① 211 的 env 文件由 deploy-seamless-docker.sh **整文件重写** ⇒ 手改的下次部署即丢；"
  log_error "  ② 容器内没有 systemd ⇒ 安装面（换二进制 + 重启）不成立。"
  log_error "  ⇒ 请用：bash scripts/deploy-211.sh（接线已进仓内链路）"
  exit 3
fi

if [[ ! -f "$SSOT" ]]; then
  log_error "SSOT ${SSOT} 不存在 ⇒ 不凭空造一份 env（该环境没有这套形态）"
  exit 1
fi

backup="${SSOT}.bak.$(date +%Y%m%d-%H%M%S)"
cp -p "$SSOT" "$backup" && log_info "已备份 SSOT ⇒ ${backup}"

changed=0
ensure_key() {
  local key="$1" value="$2"
  if grep -qE "^(export )?${key}=" "$SSOT"; then
    log_info "  ${key} 已声明（保留运维声明）"
    return 0
  fi
  printf '%s=%s\n' "$key" "$value" >> "$SSOT"
  log_info "  ${key} 已注入 SSOT ⇒ ${value}"
  changed=1
}

log_info "注入自更新接线到 SSOT（${SSOT}）"
ensure_key "LLM_GATEWAY_UPDATE_SOURCE_URL" "$DEFAULT_SOURCE_URL"
ensure_key "LLM_GATEWAY_UPDATE_CHECK_INTERVAL" "$DEFAULT_CHECK_INTERVAL"
ensure_key "LLM_GATEWAY_UPDATE_ENV_FILE" "$SSOT"

if [[ "$changed" == "1" ]]; then
  log_info "SSOT 已变更 ⇒ 生效需要两步（都**不是**本脚本该替你做的）："
  log_info "  ① 245 的运行时副本：cp -p ${SSOT} ${RUNTIME_245} && chmod 0600 ${RUNTIME_245}"
  log_info "  ② 重启活跃单元：systemctl restart ${active_unit:-<活跃单元>}"
  log_info "  ★ 常规做法是用标准部署脚本（deploy-245.sh / deploy-154.sh）⇒ 同步与重启由它统一做。"
else
  log_info "SSOT 无需变更"
fi

exit 0
