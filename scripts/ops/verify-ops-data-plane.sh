#!/usr/bin/env bash
# Verify 252 shared data-plane tables and gateway_instances regions.
set -euo pipefail

TARGET="${1:-154}"
SSH_PORT="${LLM_GATEWAY_SSH_PORT:-25022}"
SSH_KEY_FILE="${SSH_KEY_FILE:-}"
for k in ~/.ssh/id_ed25519 ~/.ssh/56_id_rsa ~/.ssh/71_id_rsa; do
  [[ -f "$k" ]] && SSH_KEY_FILE="$k" && break
done
case "$TARGET" in
  154) SSH_HOST="${LLM_GATEWAY_154_SSH:-root@47.97.111.154}"; ENV_FILE="/etc/llm-gateway-go/env" ;;
  245) SSH_HOST="${LLM_GATEWAY_245_SSH:-root@8.136.114.245}"; ENV_FILE="/opt/llm-gateway-go/.env" ;;
  *) echo "用法: $0 <154|245>" >&2; exit 1 ;;
esac
# ★ 2026-12-05：ssh 参数统一走 deploy-lib/targets.sh 的 ssh_target_prepare ——
#   245 的 sshd 只放行 252 源地址（直连 25022 连续 3 次「Connection closed」），
#   自拼直连选项的运维脚本全部撞墙 ⇒ 改走唯一入口（含跳板 ProxyCommand）。
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
# ★ 2026-12-15（L433 轮）：★ 走 SSOT 解析器（★ 仓内相对软链在隔离 worktree 里悬空 ★）
# shellcheck source=../deploy-lib-resolve.sh
source "$ROOT/scripts/deploy-lib-resolve.sh"
# shellcheck source=../../deploy-lib/targets.sh
source "$AIAN_DEPLOY_LIB/targets.sh"
# ★ 2026-12-16（L306 轮实测修正）：★ 第 2 参是 **host_override（入参）** ★
#   ssh_target_prepare <target> [host_override] [key_override] ⇒ 出参才是
#   SSH_TARGET_HOST / SSH_TARGET_OPTS。原文传的是 "$SSH_TARGET_HOST"
#   （此刻还没定义）⇒ set -u 下直接报 "SSH_TARGET_HOST: unbound variable"
#   ⇒ verify-245-full.sh 尾部串联本脚本时崩在第 26 行。改为传 "$SSH_HOST"。
ssh_target_prepare "$TARGET" "$SSH_HOST" "$SSH_KEY_FILE" || { echo "ERROR: 解析 ssh 参数失败" >&2; exit 1; }
SSH_OPTS=("${SSH_TARGET_OPTS[@]}")

echo "[verify-ops-data-plane] 通过 $TARGET 查询 252 数据面..."
ssh "${SSH_OPTS[@]}" "$SSH_TARGET_HOST" "ENV='$ENV_FILE'; DB=\$(grep '^LLM_GATEWAY_DATABASE_URL=' \"\$ENV\" | cut -d= -f2-); \
psql \"\$DB\" -v ON_ERROR_STOP=1 <<'SQL'
\\echo '--- gateway_instances by region ---'
SELECT COALESCE(NULLIF(TRIM(region), ''), 'unknown') AS region, status, COUNT(*)::int
FROM gateway_instances GROUP BY 1, 2 ORDER BY 1, 2;
\\echo '--- latest nodes ---'
SELECT region, hostname, status, last_heartbeat::text
FROM gateway_instances ORDER BY last_heartbeat DESC LIMIT 10;
\\echo '--- data-plane table counts ---'
SELECT 'gateway_instances' AS tbl, COUNT(*)::bigint FROM gateway_instances
UNION ALL SELECT 'instance_heartbeats', COUNT(*)::bigint FROM instance_heartbeats
UNION ALL SELECT 'download_events', COUNT(*)::bigint FROM download_events
UNION ALL SELECT 'offline_activation_requests', COUNT(*)::bigint FROM offline_activation_requests
UNION ALL SELECT 'license_devices', COUNT(*)::bigint FROM license_devices
UNION ALL SELECT 'licenses_active', COUNT(*)::bigint FROM licenses WHERE revoked_at IS NULL;
SQL"
