-- ============================================================
-- 迁移 1004A: 默认组织支持（三级配额制完整性保障）
-- 目的：确保每个租户至少有一个默认组织，用户必须属于某个组织
-- 日期：2026-12-02
-- 依赖：1003（organizations 表已存在）
-- 影响：organizations.is_default（新列）、自动创建默认组织、用户自动分配
-- 优先级：P0（三级钱包扣费前置条件）
-- ============================================================

BEGIN;

-- 锁守卫（同 1003 规范：5s lock_timeout + 10s statement_timeout）
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10s';

-- ══════════════════════════════════════════════════════════
-- 步骤1：为 organizations 表添加 is_default 标记
-- ══════════════════════════════════════════════════════════

ALTER TABLE organizations 
ADD COLUMN IF NOT EXISTS is_default BOOLEAN NOT NULL DEFAULT false;

COMMENT ON COLUMN organizations.is_default IS
  '是否为租户的默认组织（每租户唯一，通过唯一索引约束）；用户未显式分配时使用默认组织，保证三级配额制完整性';

-- ══════════════════════════════════════════════════════════
-- 步骤2：为每个现有租户创建默认组织
-- ══════════════════════════════════════════════════════════

INSERT INTO organizations (tenant_id, code, name, description, is_default, enabled, created_at, updated_at)
SELECT 
    t.code as tenant_id,
    'default' as code,
    t.code || '_default_org' as name,
    'Default organization for tenant ' || t.code || ' (auto-created by migration 1004A for three-tier quota integrity)' as description,
    true as is_default,
    true as enabled,
    now() as created_at,
    now() as updated_at
FROM tenants t
WHERE NOT EXISTS (
    SELECT 1 FROM organizations o 
    WHERE o.tenant_id = t.code AND o.is_default = true
)
ON CONFLICT (tenant_id, code) DO NOTHING;

-- ══════════════════════════════════════════════════════════
-- 步骤3：为每个默认组织创建钱包（如果不存在）
-- ══════════════════════════════════════════════════════════

INSERT INTO org_credit_wallets (org_id, tenant_id, balance_credits, locked_credits, credit_limit_credits, credit_policy, updated_at)
SELECT 
    o.id as org_id,
    o.tenant_id,
    0 as balance_credits,
    0 as locked_credits,
    NULL as credit_limit_credits,  -- NULL = 无限额（默认组织不限制）
    'warn' as credit_policy,       -- warn = 允许负债（默认组织不阻断）
    now() as updated_at
FROM organizations o
WHERE o.is_default = true
  AND NOT EXISTS (
      SELECT 1 FROM org_credit_wallets w WHERE w.org_id = o.id
  );

-- ══════════════════════════════════════════════════════════
-- 步骤4：为所有 org_id=NULL 的用户分配到租户的默认组织
-- ══════════════════════════════════════════════════════════

-- 使用CTE避免相关子查询性能问题
WITH default_orgs AS (
    SELECT id as org_id, tenant_id
    FROM organizations
    WHERE is_default = true
)
UPDATE users u
SET org_id = d.org_id,
    updated_at = now()
FROM default_orgs d
WHERE u.tenant_id = d.tenant_id
  AND u.org_id IS NULL;

-- ══════════════════════════════════════════════════════════
-- 步骤5：添加唯一约束（每租户只能有一个默认组织）
-- ══════════════════════════════════════════════════════════

CREATE UNIQUE INDEX IF NOT EXISTS idx_orgs_tenant_default_unique
    ON organizations(tenant_id)
    WHERE is_default = true;

COMMENT ON INDEX idx_orgs_tenant_default_unique IS
  '保证每个租户只有一个默认组织（部分唯一索引，仅对 is_default=true 生效）';

-- ══════════════════════════════════════════════════════════
-- 步骤6：添加普通索引（优化查询性能）
-- ══════════════════════════════════════════════════════════

CREATE INDEX IF NOT EXISTS idx_orgs_is_default
    ON organizations(is_default)
    WHERE is_default = true;

COMMENT ON INDEX idx_orgs_is_default IS
  '优化默认组织查询（扣费流程中的 resolveUserOrgWithDefault）';

-- ══════════════════════════════════════════════════════════
-- 步骤7：数据完整性验证（迁移后自动检查）
-- ══════════════════════════════════════════════════════════

DO $$
DECLARE
    tenants_without_default INT;
    users_without_org INT;
    default_orgs_without_wallet INT;
BEGIN
    -- 检查1：每个租户都有默认组织
    SELECT COUNT(DISTINCT t.code) - COUNT(DISTINCT o.tenant_id)
    INTO tenants_without_default
    FROM tenants t
    LEFT JOIN organizations o ON o.tenant_id = t.code AND o.is_default = true;
    
    IF tenants_without_default > 0 THEN
        RAISE WARNING 'Migration 1004A: % tenants without default organization', tenants_without_default;
    END IF;
    
    -- 检查2：所有用户都有组织
    SELECT COUNT(*) INTO users_without_org
    FROM users WHERE org_id IS NULL;
    
    IF users_without_org > 0 THEN
        RAISE WARNING 'Migration 1004A: % users without organization (org_id=NULL)', users_without_org;
    END IF;
    
    -- 检查3：所有默认组织都有钱包
    SELECT COUNT(*)
    INTO default_orgs_without_wallet
    FROM organizations o
    WHERE o.is_default = true
      AND NOT EXISTS (
          SELECT 1 FROM org_credit_wallets w WHERE w.org_id = o.id
      );
    
    IF default_orgs_without_wallet > 0 THEN
        RAISE WARNING 'Migration 1004A: % default organizations without wallet', default_orgs_without_wallet;
    END IF;
    
    -- 汇总报告
    RAISE NOTICE 'Migration 1004A validation complete:';
    RAISE NOTICE '  - Tenants without default org: %', tenants_without_default;
    RAISE NOTICE '  - Users without org: %', users_without_org;
    RAISE NOTICE '  - Default orgs without wallet: %', default_orgs_without_wallet;
END $$;

-- ══════════════════════════════════════════════════════════
-- 步骤8：台账自登记（≥952 双账本纪律）
-- ══════════════════════════════════════════════════════════

INSERT INTO public.schema_migrations (version, description)
VALUES ('1004A_default_org_support', 'default organization support: is_default flag + auto-create default org per tenant + auto-assign users + org wallets (three-tier quota integrity P0)')
ON CONFLICT (version) DO UPDATE 
SET description = EXCLUDED.description,
    applied_at = now();

COMMIT;

-- ══════════════════════════════════════════════════════════
-- 迁移后验证查询（手动执行确认）
-- ══════════════════════════════════════════════════════════

-- 查询1：统计默认组织覆盖率
-- SELECT 
--     COUNT(DISTINCT t.code) as total_tenants,
--     COUNT(DISTINCT o.tenant_id) as tenants_with_default_org,
--     COUNT(DISTINCT t.code) - COUNT(DISTINCT o.tenant_id) as missing_default_org
-- FROM tenants t
-- LEFT JOIN organizations o ON o.tenant_id = t.code AND o.is_default = true;

-- 查询2：检查用户组织分布
-- SELECT 
--     CASE WHEN o.is_default THEN 'default_org' ELSE 'custom_org' END as org_type,
--     COUNT(*) as user_count
-- FROM users u
-- LEFT JOIN organizations o ON o.id = u.org_id
-- GROUP BY CASE WHEN o.is_default THEN 'default_org' ELSE 'custom_org' END;

-- 查询3：检查默认组织钱包
-- SELECT o.id, o.tenant_id, o.code, o.is_default,
--        w.balance_credits, w.credit_limit_credits, w.credit_policy
-- FROM organizations o
-- LEFT JOIN org_credit_wallets w ON w.org_id = o.id
-- WHERE o.is_default = true
-- LIMIT 10;
