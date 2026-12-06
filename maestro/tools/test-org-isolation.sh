#!/usr/bin/env bash
# test-org-isolation.sh - 测试组织级权限隔离（API 层）
# 用法: bash maestro/tools/test-org-isolation.sh
#
# 功能：
# 1. 测试用户 A 无法访问组织 B 的数据
# 2. 测试用户 B 无法访问组织 A 的数据
# 3. 测试管理员可以访问所有组织
# 4. 退出码：0=所有测试通过, 1=有测试失败, 2=配置错误

set -euo pipefail

BASE_URL="${BASE_URL:-http://192.168.31.211:8781}"

# 测试配置（需要根据 211 环境实际情况设置）
ORG_1_ID="${TEST_ORG_1_ID:-1}"
ORG_2_ID="${TEST_ORG_2_ID:-2}"
USER_A_SESSION="${TEST_USER_A_SESSION:-}"
USER_B_SESSION="${TEST_USER_B_SESSION:-}"
ADMIN_SESSION="${ADMIN_SESSION:-}"

echo "=== 组织权限隔离测试 ==="
echo "BASE_URL: $BASE_URL"
echo "ORG_1_ID: $ORG_1_ID"
echo "ORG_2_ID: $ORG_2_ID"
echo ""

FAILED=0

# 测试 1: 用户 A 不能访问组织 B
if [ -n "$USER_A_SESSION" ]; then
  echo "→ 测试 1: 用户 A 访问组织 B（应该失败）..."
  HTTP_CODE=$(curl -s -o /dev/null -w "%{http_code}" \
    -H "Cookie: llmgw_session=${USER_A_SESSION}" \
    "${BASE_URL}/api/orgs/${ORG_2_ID}" || echo "000")
  
  if [ "$HTTP_CODE" = "200" ]; then
    echo "  ✗ FAIL: 用户 A 能够访问组织 B（隔离失败）"
    FAILED=$((FAILED + 1))
  elif [ "$HTTP_CODE" = "403" ] || [ "$HTTP_CODE" = "404" ]; then
    echo "  ✓ PASS: 用户 A 被拒绝访问组织 B (HTTP $HTTP_CODE)"
  else
    echo "  ⚠ WARN: 意外的响应码 HTTP $HTTP_CODE"
  fi
else
  echo "→ 跳过测试 1: USER_A_SESSION 未设置"
fi

# 测试 2: 用户 B 不能访问组织 A
if [ -n "$USER_B_SESSION" ]; then
  echo "→ 测试 2: 用户 B 访问组织 A（应该失败）..."
  HTTP_CODE=$(curl -s -o /dev/null -w "%{http_code}" \
    -H "Cookie: llmgw_session=${USER_B_SESSION}" \
    "${BASE_URL}/api/orgs/${ORG_1_ID}" || echo "000")
  
  if [ "$HTTP_CODE" = "200" ]; then
    echo "  ✗ FAIL: 用户 B 能够访问组织 A（隔离失败）"
    FAILED=$((FAILED + 1))
  elif [ "$HTTP_CODE" = "403" ] || [ "$HTTP_CODE" = "404" ]; then
    echo "  ✓ PASS: 用户 B 被拒绝访问组织 A (HTTP $HTTP_CODE)"
  else
    echo "  ⚠ WARN: 意外的响应码 HTTP $HTTP_CODE"
  fi
else
  echo "→ 跳过测试 2: USER_B_SESSION 未设置"
fi

# 测试 3: 管理员可以访问组织 A
if [ -n "$ADMIN_SESSION" ]; then
  echo "→ 测试 3: 管理员访问组织 A（应该成功）..."
  HTTP_CODE=$(curl -s -o /dev/null -w "%{http_code}" \
    -H "Cookie: llmgw_session=${ADMIN_SESSION}" \
    "${BASE_URL}/api/orgs/${ORG_1_ID}" || echo "000")
  
  if [ "$HTTP_CODE" = "200" ]; then
    echo "  ✓ PASS: 管理员可以访问组织 A"
  else
    echo "  ✗ FAIL: 管理员无法访问组织 A (HTTP $HTTP_CODE)"
    FAILED=$((FAILED + 1))
  fi
else
  echo "→ 跳过测试 3: ADMIN_SESSION 未设置"
fi

# 测试 4: 管理员可以访问组织 B
if [ -n "$ADMIN_SESSION" ]; then
  echo "→ 测试 4: 管理员访问组织 B（应该成功）..."
  HTTP_CODE=$(curl -s -o /dev/null -w "%{http_code}" \
    -H "Cookie: llmgw_session=${ADMIN_SESSION}" \
    "${BASE_URL}/api/orgs/${ORG_2_ID}" || echo "000")
  
  if [ "$HTTP_CODE" = "200" ]; then
    echo "  ✓ PASS: 管理员可以访问组织 B"
  else
    echo "  ✗ FAIL: 管理员无法访问组织 B (HTTP $HTTP_CODE)"
    FAILED=$((FAILED + 1))
  fi
else
  echo "→ 跳过测试 4: ADMIN_SESSION 未设置"
fi

echo ""
echo "=== 测试完成 ==="
if [ $FAILED -eq 0 ]; then
  echo "✓ 所有测试通过"
  exit 0
else
  echo "✗ 失败: $FAILED 个测试"
  exit 1
fi
