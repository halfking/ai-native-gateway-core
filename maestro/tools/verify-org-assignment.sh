#!/usr/bin/env bash
# verify-org-assignment.sh - API 层验证 org_id 分配
# 用法: bash maestro/tools/verify-org-assignment.sh <user_id> <expected_org_id> <base_url> <session_token>
#
# 功能：
# 1. 查询用户端点获取当前 org_id
# 2. 对比期望值
# 3. 退出码：0=验证通过, 1=不匹配, 2=API 错误

set -euo pipefail

USER_ID="${1:-}"
EXPECTED_ORG_ID="${2:-}"
BASE_URL="${3:-http://192.168.31.211:8781}"
SESSION_TOKEN="${4:-}"

if [ -z "$USER_ID" ] || [ -z "$EXPECTED_ORG_ID" ]; then
  echo "用法: $0 <user_id> <expected_org_id> [base_url] [session_token]" >&2
  echo "示例: $0 123 456 http://192.168.31.211:8781 'session_token_here'" >&2
  exit 2
fi

# 构造认证头
AUTH_HEADER=""
if [ -n "$SESSION_TOKEN" ]; then
  AUTH_HEADER="Cookie: llmgw_session=${SESSION_TOKEN}"
fi

echo "→ 查询用户 ID=${USER_ID} 的 org_id..."

# 查询用户信息
RESPONSE=$(curl -s -w "\n%{http_code}" \
  -H "$AUTH_HEADER" \
  "${BASE_URL}/api/admin/users/${USER_ID}" 2>&1 || echo "000")

HTTP_CODE=$(echo "$RESPONSE" | tail -n 1)
BODY=$(echo "$RESPONSE" | sed '$d')

if [ "$HTTP_CODE" != "200" ]; then
  echo "✗ API 错误: HTTP ${HTTP_CODE}" >&2
  echo "响应: $BODY" >&2
  exit 2
fi

# 提取 org_id（使用 jq 如果可用，否则用 grep/sed）
if command -v jq &>/dev/null; then
  ACTUAL_ORG_ID=$(echo "$BODY" | jq -r '.org_id // 0')
else
  # 备用：简单的 grep/sed 提取
  ACTUAL_ORG_ID=$(echo "$BODY" | grep -o '"org_id":[0-9]*' | cut -d: -f2 || echo "0")
fi

echo "→ 实际 org_id: ${ACTUAL_ORG_ID}"
echo "→ 期望 org_id: ${EXPECTED_ORG_ID}"

if [ "$ACTUAL_ORG_ID" = "$EXPECTED_ORG_ID" ]; then
  echo "✓ org_id 验证通过"
  exit 0
else
  echo "✗ org_id 不匹配: expected=${EXPECTED_ORG_ID}, actual=${ACTUAL_ORG_ID}" >&2
  exit 1
fi
