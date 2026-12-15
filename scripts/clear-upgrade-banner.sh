#!/usr/bin/env bash
# =====================================================================
# scripts/clear-upgrade-banner.sh — 手动清除升级页面
#
# 用法:
#   bash scripts/clear-upgrade-banner.sh 245
#   bash scripts/clear-upgrade-banner.sh 154
# =====================================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$PROJECT_ROOT"

TARGET="${1:-}"
[[ -n "$TARGET" ]] || { echo "用法: clear-upgrade-banner.sh <245|154>" >&2; exit 1; }

case "$TARGET" in
  154|245) ;;
  *) echo "不支持的目标: $TARGET (仅 154|245)" >&2; exit 1 ;;
esac

# Load envs
# ★ 2026-11-05：与 deploy-seamless.sh 同源 ⇒ 解析收口到 scripts/envs-resolve.sh
#   （候选链的**单一真相**在那一个文件里；失败语义 rc=64 + 可执行提示）。
#   ★ 历史包袱（留档）：此处原本内联**两候选链**（ai-native-workspace/envs →
#     ai-native-tools/envs）且兜底默认值指向 ai-native-workspace ⇒ 工作区重组后
#     两个候选全落空 ⇒ 报出一条本机从来不存在的死路径（看起来像「envs 丢了」）。
# shellcheck source=envs-resolve.sh
source "$SCRIPT_DIR/envs-resolve.sh"
case "$TARGET" in
  245) ENV_SERVER="8.136.114.245" ;;
  154) ENV_SERVER="47.97.111.154" ;;
esac

source "$ENVS_ROOT/loader.sh" --all --project llm-gateway-go --server "$ENV_SERVER"

# SSH setup
SSH_PORT="${LLM_GATEWAY_SSH_PORT:-${SSH_PORT:-25022}}"
case "$TARGET" in
  245) SSH_KEY_FILE="${SSH_KEY_245:-${SSH_KEY_FILE:-}}" ;;
  154) SSH_KEY_FILE="${SSH_KEY_154:-${SSH_KEY_FILE:-}}" ;;
esac

if [[ -z "$SSH_KEY_FILE" || ! -f "$SSH_KEY_FILE" ]]; then
  echo "missing SSH key for target $TARGET" >&2
  exit 1
fi
# ★ 2026-12-05：ssh 参数统一走 deploy-lib/targets.sh 的 ssh_target_prepare ——
#   245 的 sshd 只放行 252 源地址，直连 25022 必被关闭连接。
# ★ 2026-12-15（L433 轮 · 245 部署实测）：★ **必须走 SSOT 解析器**、★ 不能直连仓内软链 ★
#   ★ `scripts/deploy-lib` 是**相对软链**（★ ../../../deploy-lib ★）⇒ ★ 只在规范 checkout
#     ★ 深度下解析得到 ⇒ ★ 隔离 worktree（★ /tmp/lgw-* ★）里**悬空** ★
#   ★ 解析器候选链第一顺位＝ `$AIAN_DEPLOY_LIB`（★ 调用方说了算 ★）★
# shellcheck source=../deploy-lib-resolve.sh
source "$SCRIPT_DIR/deploy-lib-resolve.sh"
# shellcheck source=../deploy-lib/targets.sh
source "$AIAN_DEPLOY_LIB/targets.sh"
ssh_target_prepare "$TARGET" "root@$ENV_SERVER" "$SSH_KEY_FILE" || { echo "解析 ssh 参数失败" >&2; exit 1; }

echo "清除 $TARGET 的升级页面..."

# Clear main server
ssh "${SSH_TARGET_OPTS[@]}" \
  "$SSH_TARGET_HOST" \
  "set -e; rm -f /opt/llm-gateway-go/maintenance/index.html; test ! -e /opt/llm-gateway-go/maintenance/index.html; rm -f /opt/llm-gateway-go/maintenance/UPGRADING" \
  && echo "  ✓ $TARGET 升级静态页已清除"

# Clear 252 proxy if target is 154
if [[ "$TARGET" == "154" ]]; then
  echo "清除 252 代理服务器的升级页面..."
  SSH_KEY_252="${SSH_KEY_252:-${HOME}/.ssh/id_ed25519}"
  if [[ -f "$SSH_KEY_252" ]]; then
    ssh -i "$SSH_KEY_252" -p "$SSH_PORT" -o BatchMode=yes -o StrictHostKeyChecking=accept-new \
      root@115.29.212.252 \
      "set -e; rm -f /var/www/llm-gateway-maintenance/index.html; test ! -e /var/www/llm-gateway-maintenance/index.html; rm -f /var/www/llm-gateway-maintenance/UPGRADING" \
      && echo "  ✓ 252 代理升级静态页已清除"
  else
    echo "  ⚠ 252 SSH key not found: $SSH_KEY_252" >&2
  fi
fi

echo "完成！请刷新浏览器验证升级页面已消失。"
