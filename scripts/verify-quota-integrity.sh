#!/usr/bin/env bash
# 三级配额体系数据完整性验证脚本
# 生成时间: 2026-12-08
# 用途: 验证租户→组织→用户三级配额数据的完整性

set -euo pipefail

# 颜色输出
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

# 检查环境变量
if [ -z "${DATABASE_URL:-}" ]; then
    echo -e "${RED}ERROR: DATABASE_URL environment variable not set${NC}"
    echo "Usage: DATABASE_URL=postgresql://... $0"
    exit 1
fi

echo "================================================"
echo "三级配额体系数据完整性验证"
echo "================================================"
echo ""

# 1. 检查配额表存在性
echo -e "${YELLOW}[1/7] 检查配额表存在性...${NC}"
psql "$DATABASE_URL" -c "
SELECT tablename, schemaname
FROM pg_tables
WHERE tablename IN (
    'organizations',
    'org_credit_wallets',
    'user_credit_wallets',
    'tenant_credit_wallets',
    'tenant_budgets'
)
ORDER BY tablename;
" || {
    echo -e "${RED}✗ 配额表检查失败${NC}"
    exit 1
}
echo -e "${GREEN}✓ 配额表检查完成${NC}"
echo ""

# 2. 检查migration状态
echo -e "${YELLOW}[2/7] 检查migration状态...${NC}"
psql "$DATABASE_URL" -c "
SELECT version, description, applied_at
FROM schema_migrations
WHERE version IN ('1003', '1004A', '938', '007')
ORDER BY version;
" || {
    echo -e "${RED}✗ Migration状态检查失败${NC}"
    exit 1
}
echo -e "${GREEN}✓ Migration状态检查完成${NC}"
echo ""

# 3. 检查默认组织覆盖率
echo -e "${YELLOW}[3/7] 检查默认组织覆盖率...${NC}"
psql "$DATABASE_URL" -c "
SELECT
    COUNT(DISTINCT t.code) as total_tenants,
    COUNT(DISTINCT o.tenant_id) as tenants_with_default_org,
    ROUND(100.0 * COUNT(DISTINCT o.tenant_id) / NULLIF(COUNT(DISTINCT t.code), 0), 2) as coverage_pct
FROM tenants t
LEFT JOIN organizations o ON o.tenant_id = t.code AND o.is_default = true;
" || {
    echo -e "${RED}✗ 默认组织覆盖率检查失败${NC}"
    exit 1
}
echo -e "${GREEN}✓ 默认组织覆盖率检查完成${NC}"
echo ""

# 4. 检查钱包覆盖率
echo -e "${YELLOW}[4/7] 检查钱包覆盖率...${NC}"
psql "$DATABASE_URL" -c "
SELECT
    'tenant_wallets' as wallet_type,
    COUNT(DISTINCT t.code) as total_entities,
    COUNT(w.tenant_id) as entities_with_wallet,
    ROUND(100.0 * COUNT(w.tenant_id) / NULLIF(COUNT(DISTINCT t.code), 0), 2) as coverage_pct
FROM tenants t
LEFT JOIN tenant_credit_wallets w ON w.tenant_id = t.code
UNION ALL
SELECT
    'org_wallets',
    COUNT(*),
    COUNT(w.org_id),
    ROUND(100.0 * COUNT(w.org_id) / NULLIF(COUNT(*), 0), 2)
FROM organizations o
LEFT JOIN org_credit_wallets w ON w.org_id = o.id
UNION ALL
SELECT
    'user_wallets',
    COUNT(*),
    COUNT(w.user_id),
    ROUND(100.0 * COUNT(w.user_id) / NULLIF(COUNT(*), 0), 2)
FROM users u
LEFT JOIN user_credit_wallets w ON w.user_id = u.id;
" || {
    echo -e "${RED}✗ 钱包覆盖率检查失败${NC}"
    exit 1
}
echo -e "${GREEN}✓ 钱包覆盖率检查完成${NC}"
echo ""

# 5. 检查用户的org_id完整性
echo -e "${YELLOW}[5/7] 检查用户的org_id完整性...${NC}"
psql "$DATABASE_URL" -c "
SELECT
    COUNT(*) as total_users,
    COUNT(org_id) as users_with_org,
    COUNT(*) - COUNT(org_id) as users_without_org,
    ROUND(100.0 * COUNT(org_id) / NULLIF(COUNT(*), 0), 2) as coverage_pct
FROM users;
" || {
    echo -e "${RED}✗ 用户org_id完整性检查失败${NC}"
    exit 1
}
echo -e "${GREEN}✓ 用户org_id完整性检查完成${NC}"
echo ""

# 6. 检查索引存在性
echo -e "${YELLOW}[6/7] 检查索引存在性...${NC}"
psql "$DATABASE_URL" -c "
SELECT
    schemaname,
    tablename,
    indexname
FROM pg_indexes
WHERE indexname IN (
    'idx_org_credit_wallets_tenant',
    'idx_user_credit_wallets_tenant',
    'idx_organizations_tenant_default'
)
ORDER BY tablename, indexname;
" || {
    echo -e "${RED}✗ 索引存在性检查失败${NC}"
    exit 1
}
echo -e "${GREEN}✓ 索引存在性检查完成${NC}"
echo ""

# 7. 检查credit_policy字段分布
echo -e "${YELLOW}[7/7] 检查credit_policy字段分布...${NC}"
psql "$DATABASE_URL" -c "
SELECT 'tenant_wallets' as level, credit_policy, COUNT(*) as count
FROM tenant_credit_wallets
GROUP BY credit_policy
UNION ALL
SELECT 'org_wallets', credit_policy, COUNT(*)
FROM org_credit_wallets
GROUP BY credit_policy
UNION ALL
SELECT 'user_wallets', credit_policy, COUNT(*)
FROM user_credit_wallets
GROUP BY credit_policy
ORDER BY level, credit_policy;
" || {
    echo -e "${RED}✗ credit_policy字段分布检查失败${NC}"
    exit 1
}
echo -e "${GREEN}✓ credit_policy字段分布检查完成${NC}"
echo ""

echo "================================================"
echo -e "${GREEN}✓ 所有检查完成！${NC}"
echo "================================================"
