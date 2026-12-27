#!/usr/bin/env bash
# maestro/run-default-sidebar-211.sh —— 新左侧边栏默认入口 211 真机验收 runner
#
# 薄包装：三层判定（Maestro flow 28 / 28b + CDP 探针 assert-default-ia.mjs）与
# 退出码口径全部复用 maestro/run-default-sidebar-245.sh，只把目标机语境换成 211：
#   · BASE_URL=https://llm.itestu.cn（211 实际域名，不是 llm.kxpms.cn）
#   · SEED_SSH_HOST=211
#   · SEED_MINT_MODE=container：211 的 /opt/llm-gateway-go-211/env/gateway.env 不含
#     LLM_GATEWAY_JWT_SECRET / LLM_GATEWAY_SECRET_KEY 键，改由
#     maestro/tools/mint-jwt-token.py 经 ssh stdin 到 211 后 docker exec 活跃容器
#     读 LLM_GATEWAY_SECRET_KEY 现签短期 super_admin JWT（密钥不出 211）。
#
# 用法：
#   bash maestro/run-default-sidebar-211.sh
#   BASE_URL=https://llm.itestu.cn bash maestro/run-default-sidebar-211.sh
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

BASE_URL="${BASE_URL:-https://llm.itestu.cn}"
SEED_SSH_HOST="${SEED_SSH_HOST:-211}"
SEED_MINT_MODE="${SEED_MINT_MODE:-container}"
export BASE_URL SEED_SSH_HOST SEED_MINT_MODE

exec "${BASH:-bash}" "${ROOT}/maestro/run-default-sidebar-245.sh" "$@"
