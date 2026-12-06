#!/usr/bin/env bash
# cleanup-test-org-data.sh - 清理 Maestro 组织管理测试数据
# 用法: bash maestro/tools/cleanup-test-org-data.sh [--force]
#
# 功能：
# 1. 删除测试用户（ID 9001-9099）
# 2. 删除测试组织（ID 9001-9099）
# 3. 验证清理完成
#
# 安全措施：
# - 默认需要确认（除非使用 --force）
# - 只删除 test-* 前缀和特定 ID 范围
# - 使用事务确保原子性

set -euo pipefail

FORCE=false
if [ "${1:-}" = "--force" ]; then
  FORCE=true
fi

# 数据库连接参数（可通过环境变量覆盖）
PGHOST="${PGHOST:-192.168.31.211}"
PGPORT="${PGPORT:-5432}"
PGDATABASE="${PGDATABASE:-llm_gateway}"
PGUSER="${PGUSER:-llm_gateway}"

echo "=== Maestro 测试数据清理工具 ==="
echo "目标数据库: ${PGHOST}:${PGPORT}/${PGDATABASE}"
echo "清理范围: ID 9001-9099 + test-* 前缀"
echo ""

# 检查要删除的数据
echo "→ 检查测试数据..."
USER_COUNT=$(psql -h "$PGHOST" -p "$PGPORT" -U "$PGUSER" -d "$PGDATABASE" -t -c \
  "SELECT COUNT(*) FROM users WHERE id BETWEEN 9001 AND 9099 OR username LIKE 'test-%';" \
  2>/dev/null || echo "0")

ORG_COUNT=$(psql -h "$PGHOST" -p "$PGPORT" -U "$PGUSER" -d "$PGDATABASE" -t -c \
  "SELECT COUNT(*) FROM organizations WHERE id BETWEEN 9001 AND 9099 OR name LIKE 'test-%';" \
  2>/dev/null || echo "0")

USER_COUNT=$(echo "$USER_COUNT" | tr -d ' ')
ORG_COUNT=$(echo "$ORG_COUNT" | tr -d ' ')

echo "  测试用户: ${USER_COUNT} 条"
echo "  测试组织: ${ORG_COUNT} 条"
echo ""

if [ "$USER_COUNT" = "0" ] && [ "$ORG_COUNT" = "0" ]; then
  echo "✓ 没有测试数据需要清理"
  exit 0
fi

# 确认删除
if [ "$FORCE" = false ]; then
  echo "⚠️  即将删除上述测试数据，此操作不可撤销！"
  read -p "确认继续？(yes/no): " CONFIRM
  if [ "$CONFIRM" != "yes" ]; then
    echo "✗ 已取消"
    exit 1
  fi
fi

# 执行清理
echo "→ 执行清理..."

psql -h "$PGHOST" -p "$PGPORT" -U "$PGUSER" -d "$PGDATABASE" << 'SQL'
BEGIN;

-- 删除测试用户
DELETE FROM users 
WHERE id BETWEEN 9001 AND 9099 
   OR username LIKE 'test-%';

-- 删除测试组织
DELETE FROM organizations 
WHERE id BETWEEN 9001 AND 9099 
   OR name LIKE 'test-%';

-- 验证清理结果
DO $$
DECLARE
  remaining_users INT;
  remaining_orgs INT;
BEGIN
  SELECT COUNT(*) INTO remaining_users 
  FROM users WHERE id BETWEEN 9001 AND 9099 OR username LIKE 'test-%';
  
  SELECT COUNT(*) INTO remaining_orgs 
  FROM organizations WHERE id BETWEEN 9001 AND 9099 OR name LIKE 'test-%';
  
  IF remaining_users > 0 OR remaining_orgs > 0 THEN
    RAISE EXCEPTION 'Cleanup verification failed: % users, % orgs remaining', 
      remaining_users, remaining_orgs;
  END IF;
  
  RAISE NOTICE 'Cleanup successful: all test data removed';
END $$;

COMMIT;
SQL

EXIT_CODE=$?

if [ $EXIT_CODE -eq 0 ]; then
  echo "✓ 清理完成"
  echo "  已删除: ${USER_COUNT} 个用户, ${ORG_COUNT} 个组织"
  exit 0
else
  echo "✗ 清理失败，请检查数据库日志" >&2
  exit 1
fi
