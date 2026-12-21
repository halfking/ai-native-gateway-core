#!/usr/bin/env bash
# ============================================================
# scripts/verify-migration-1017.sh
# 验证迁移1017是否成功应用到211生产库
# ============================================================
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# 211数据库只读查询辅助函数
query_211_db() {
    local sql="$1"
    ssh 211 "docker exec -i acc-pg17 psql -U acc_super -d llm_gateway -t -A -c \"$sql\"" 2>/dev/null
}

echo "════════════════════════════════════════════════════════"
echo "迁移1017验证 —— 211生产库只读取证"
echo "════════════════════════════════════════════════════════"
echo

# ① 验证 schema_migrations 中有1017行
echo "【1/8】验证 schema_migrations 中的1017登记..."
SQL_CHECK_VERSION="
SELECT version, description 
FROM public.schema_migrations 
WHERE version = '1017';
"
RESULT=$(query_211_db "$SQL_CHECK_VERSION")
if echo "$RESULT" | grep -q "1017"; then
    echo "✓ schema_migrations 包含版本1017"
    echo "$RESULT"
else
    echo "✗ schema_migrations 中未找到版本1017"
    exit 1
fi
echo

# ② 验证 credentials 表新增的4列
echo "【2/8】验证 credentials 表的4个新列..."
SQL_CHECK_COLUMNS="
SELECT column_name, data_type, is_nullable, column_default
FROM information_schema.columns
WHERE table_schema = 'public' 
  AND table_name = 'credentials'
  AND column_name IN (
      'balance_expiring_usd', 
      'balance_expires_at', 
      'balance_period_value_usd', 
      'balance_spend_mode'
  )
ORDER BY column_name;
"
RESULT=$(query_211_db "$SQL_CHECK_COLUMNS")
COLUMN_COUNT=$(echo "$RESULT" | grep -c "balance_" || true)
if [ "$COLUMN_COUNT" -eq 4 ]; then
    echo "✓ credentials 表包含全部4个新列"
    echo "$RESULT"
else
    echo "✗ credentials 表缺少部分列（预期4列，实际${COLUMN_COUNT}列）"
    echo "$RESULT"
    exit 1
fi
echo

# ③ 验证 credentials_balance_spend_mode_check 约束
echo "【3/8】验证 credentials 表的 CHECK 约束..."
SQL_CHECK_CONSTRAINT="
SELECT conname, pg_get_constraintdef(oid) AS definition
FROM pg_constraint
WHERE conname = 'credentials_balance_spend_mode_check'
  AND conrelid = 'public.credentials'::regclass;
"
RESULT=$(query_211_db "$SQL_CHECK_CONSTRAINT")
if echo "$RESULT" | grep -q "credentials_balance_spend_mode_check"; then
    echo "✓ CHECK 约束 credentials_balance_spend_mode_check 存在"
    echo "$RESULT"
else
    echo "✗ CHECK 约束不存在"
    exit 1
fi
echo

# ④ 验证 access_packages 表
echo "【4/8】验证 access_packages 表..."
SQL_CHECK_TABLE_1="
SELECT table_name, 
       (SELECT count(*) FROM information_schema.columns 
        WHERE table_schema='public' AND table_name='access_packages') AS column_count
FROM information_schema.tables
WHERE table_schema = 'public' AND table_name = 'access_packages';
"
RESULT=$(query_211_db "$SQL_CHECK_TABLE_1")
if echo "$RESULT" | grep -q "access_packages"; then
    echo "✓ access_packages 表存在"
    echo "$RESULT"
else
    echo "✗ access_packages 表不存在"
    exit 1
fi
echo

# ⑤ 验证 access_package_members 表及索引
echo "【5/8】验证 access_package_members 表及索引..."
SQL_CHECK_TABLE_2="
SELECT table_name FROM information_schema.tables
WHERE table_schema = 'public' AND table_name = 'access_package_members';
"
SQL_CHECK_INDEX_1="
SELECT indexname FROM pg_indexes
WHERE schemaname = 'public' 
  AND tablename = 'access_package_members'
  AND indexname = 'idx_access_package_members_member';
"
RESULT_TABLE=$(query_211_db "$SQL_CHECK_TABLE_2")
RESULT_INDEX=$(query_211_db "$SQL_CHECK_INDEX_1")
if echo "$RESULT_TABLE" | grep -q "access_package_members" && \
   echo "$RESULT_INDEX" | grep -q "idx_access_package_members_member"; then
    echo "✓ access_package_members 表及索引存在"
else
    echo "✗ access_package_members 表或索引缺失"
    exit 1
fi
echo

# ⑥ 验证 access_package_grants 表及索引
echo "【6/8】验证 access_package_grants 表及索引..."
SQL_CHECK_TABLE_3="
SELECT table_name FROM information_schema.tables
WHERE table_schema = 'public' AND table_name = 'access_package_grants';
"
SQL_CHECK_INDEX_2="
SELECT indexname FROM pg_indexes
WHERE schemaname = 'public' 
  AND tablename = 'access_package_grants'
  AND indexname = 'idx_access_package_grants_tenant';
"
RESULT_TABLE=$(query_211_db "$SQL_CHECK_TABLE_3")
RESULT_INDEX=$(query_211_db "$SQL_CHECK_INDEX_2")
if echo "$RESULT_TABLE" | grep -q "access_package_grants" && \
   echo "$RESULT_INDEX" | grep -q "idx_access_package_grants_tenant"; then
    echo "✓ access_package_grants 表及索引存在"
else
    echo "✗ access_package_grants 表或索引缺失"
    exit 1
fi
echo

# ⑦ 验证 access_package_prices 表及索引
echo "【7/8】验证 access_package_prices 表及索引..."
SQL_CHECK_TABLE_4="
SELECT table_name FROM information_schema.tables
WHERE table_schema = 'public' AND table_name = 'access_package_prices';
"
SQL_CHECK_INDEX_3="
SELECT indexname FROM pg_indexes
WHERE schemaname = 'public' 
  AND tablename = 'access_package_prices'
  AND indexname = 'idx_access_package_prices_package';
"
RESULT_TABLE=$(query_211_db "$SQL_CHECK_TABLE_4")
RESULT_INDEX=$(query_211_db "$SQL_CHECK_INDEX_3")
if echo "$RESULT_TABLE" | grep -q "access_package_prices" && \
   echo "$RESULT_INDEX" | grep -q "idx_access_package_prices_package"; then
    echo "✓ access_package_prices 表及索引存在"
else
    echo "✗ access_package_prices 表或索引缺失"
    exit 1
fi
echo

# ⑧ 统计四表行数（新表预期为0）
echo "【8/8】统计四张新表的行数..."
SQL_COUNT_ROWS="
SELECT 
    'access_packages' AS table_name,
    (SELECT count(*) FROM public.access_packages) AS row_count
UNION ALL
SELECT 
    'access_package_members',
    (SELECT count(*) FROM public.access_package_members)
UNION ALL
SELECT 
    'access_package_grants',
    (SELECT count(*) FROM public.access_package_grants)
UNION ALL
SELECT 
    'access_package_prices',
    (SELECT count(*) FROM public.access_package_prices);
"
RESULT=$(query_211_db "$SQL_COUNT_ROWS")
echo "$RESULT"
echo

echo "════════════════════════════════════════════════════════"
echo "✓ 迁移1017验证通过"
echo "════════════════════════════════════════════════════════"
